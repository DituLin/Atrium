package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DituLin/Atrium/internal/archive"
	"github.com/DituLin/Atrium/internal/domain"
)

// MemberArchivePage reuses the current search projection while authorizing the
// member and operation inside the same transaction as the protected evidence.
func (r *ArchiveTasks) MemberArchivePage(ctx context.Context, actor domain.IntegrationActor, household, member, document string, filter archive.SearchFilter, key []byte) (archive.SearchPage, error) {
	if member == "" || filter.EntityID != "" || filter.Ownership != "" {
		return archive.SearchPage{}, domain.Errorf(domain.CodeInvalidRequest, "invalid member archive query")
	}
	a := archiveSearchActor{Integration: actor, MemberID: member, MemberPermission: "archive.member.search"}
	if document != "" {
		a.MemberPermission = "archive.member.evidence"
		return r.archiveEvidence(ctx, a, household, false, document, filter, key)
	}
	return r.searchArchives(ctx, a, household, false, filter, key, "")
}

func archiveOnlySubject(item archive.SearchItem, entity string) bool {
	return item.Ownership == "confirmed" && len(item.EntityIDs) == 1 && item.EntityIDs[0] == entity
}

func memberArchiveEntity(ctx context.Context, tx *sql.Tx, household, member string) (string, error) {
	var entity string
	err := tx.QueryRowContext(ctx, `SELECT entity_id FROM archive_legacy_entities WHERE household_id=? AND legacy_member_id=?`, household, member).Scan(&entity)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	entity, err = archiveCanonicalIn(ctx, tx, household, entity)
	if err != nil {
		return "", err
	}
	// A merged entity associated with two family members cannot enforce a
	// single-member grant. Check all former entity IDs as well as the root.
	var others int
	err = tx.QueryRowContext(ctx, `WITH RECURSIVE equivalent(id) AS (
		SELECT ? UNION SELECT r.source_id FROM archive_entity_redirects r
		JOIN equivalent e ON r.target_id=e.id WHERE r.household_id=?
	) SELECT count(*) FROM archive_legacy_entities WHERE household_id=? AND legacy_member_id<>? AND entity_id IN (SELECT id FROM equivalent)`, entity, household, household, member).Scan(&others)
	if err == nil && others != 0 {
		return "", domain.ErrNotFound
	}
	return entity, err
}

func memberArchiveObservationAllowed(observation ArchiveCurrentObservation, document, entity string, owners []string, value, ownership *ArchiveAssertionProvenance) bool {
	return memberArchiveObservationLocal(observation, document, owners, value, ownership) && owners[0] == entity
}

// Source locality and single ownership are established before following redirects.
// A merge must not turn a cross-document or multi-person fact into permission.
func memberArchiveObservationLocal(observation ArchiveCurrentObservation, document string, owners []string, value, ownership *ArchiveAssertionProvenance) bool {
	return observation.SourceDocumentID == document && len(owners) == 1 && owners[0] != "" &&
		(value == nil || value.DocumentID == document) && (ownership == nil || ownership.DocumentID == document)
}

// A related-party link is not enough to turn the document into a member's
// archive. Confirm at least one primary subject and reject a different subject.
func archiveDocumentSubjectIn(ctx context.Context, tx *sql.Tx, household, document, entity string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT role,status,coalesce(matched_entity_id,'') FROM archive_entity_links WHERE household_id=? AND document_id=? LIMIT 2049`, household, document)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var matches, inspected int
	for rows.Next() {
		var role, status, target string
		if err := rows.Scan(&role, &status, &target); err != nil {
			return false, err
		}
		inspected++
		if inspected > 2048 {
			return false, nil
		}
		switch archive.NameKey(role) {
		case "patient", "患者", "student", "学生", "owner", "业主", "occupant", "居住人", "account_holder", "账户持有人", "subject", "child":
			if status != "linked" {
				return false, nil
			}
			resolved, err := archiveCanonicalIn(ctx, tx, household, target)
			if err != nil {
				return false, err
			}
			if resolved != entity {
				return false, nil
			}
			matches++
		}
	}
	return matches > 0, rows.Err()
}
