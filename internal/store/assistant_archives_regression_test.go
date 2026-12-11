package store_test

import (
	"context"
	"fmt"
	"github.com/DituLin/Atrium/internal/archive"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/store"
	"github.com/DituLin/Atrium/internal/store/testutil"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestMemberArchiveEvidenceRejectsForeignSourceDocument(t *testing.T) {
	ctx := context.Background()
	d := testutil.NewDB(t)
	r := d.ArchiveTasksWithClock(&archiveClock{now: archiveNow})
	operator := archiveActor(t, d)
	_, err := d.SQL().Exec(`UPDATE local_household SET household_id='home-1'`)
	require.NoError(t, err)
	require.NoError(t, d.FamilyRecords().PutMember(ctx, domain.FamilyMember{ID: "scoped-child", Name: "Scoped Synthetic Child"}, archiveNow))
	legacy, _, err := d.FamilyRecords().Record(ctx, "review", "legacy", domain.FamilyRecordInput{MemberID: "scoped-child", Category: "note", Title: "Synthetic scope", OccurredAt: archiveNow}, archiveNow)
	require.NoError(t, err)
	require.NoError(t, d.ProjectLegacyArchive(ctx, legacy.ID))
	var memberEntity string
	require.NoError(t, d.SQL().QueryRow(`SELECT entity_id FROM archive_legacy_entities WHERE household_id='home-1' AND legacy_member_id='scoped-child'`).Scan(&memberEntity))
	docs := []string{}
	for i, name := range []string{"Synthetic Target Owner", "Foreign Synthetic Owner"} {
		rec, f, x := publicationFixture(t, d, r, fmt.Sprintf("review-cross-%d", i), domain.ArchiveInputText)
		docs = append(docs, rec.DocumentID)
		f = saveBundle(t, r, f, literalBundle(t, name, []publicationLiteral{{"transaction_id", "0012"}, {"transaction_type", "payment"}, {"issuer", "Synthetic Bank"}, {"amount", "70"}}, "SGD"))
		_, err = r.PublishExtraction(ctx, f, x.ID)
		require.NoError(t, err)
	}

	// Establish a real primary-document link through the authorized merge API;
	// rejection must be due to the foreign dependency, not a missing subject.
	var targetEntity string
	require.NoError(t, d.SQL().QueryRow(`SELECT matched_entity_id FROM archive_entity_links WHERE household_id='home-1' AND document_id=? AND status='linked'`, docs[0]).Scan(&targetEntity))
	var sourceVersion, targetVersion int64
	require.NoError(t, d.SQL().QueryRow(`SELECT version FROM archive_entities WHERE household_id='home-1' AND id=?`, targetEntity).Scan(&sourceVersion))
	require.NoError(t, d.SQL().QueryRow(`SELECT version FROM archive_entities WHERE household_id='home-1' AND id=?`, memberEntity).Scan(&targetVersion))
	_, err = d.ArchiveEntities().Merge(ctx, operator, "home-1", targetEntity, memberEntity, sourceVersion, targetVersion, "synthetic confirmed target identity")
	require.NoError(t, err)
	var obs string
	require.NoError(t, d.SQL().QueryRow(`SELECT id FROM archive_observations WHERE slot_key='supported-transaction-amount/1'`).Scan(&obs))
	_, err = r.ReviseArchive(ctx, operator, "home-1", docs[1], 2, store.ArchiveRevision{Kind: "value", ObservationID: obs, Value: "71", Reason: "synthetic foreign source assertion"})
	require.NoError(t, err)
	_, err = r.ReviseArchive(ctx, operator, "home-1", docs[0], 2, store.ArchiveRevision{Kind: "reassign", ObservationID: obs, EntityID: memberEntity, Reason: "synthetic target owner assertion"})
	require.NoError(t, err)
	scoped := newArchiveActor(t, d, "scoped-review", []string{"archive.member.search", "archive.member.evidence"}, []string{"home-1"})
	require.NoError(t, d.Integrations().UpdatePolicy(ctx, scoped.PrincipalID, domain.IntegrationPolicy{Permissions: []string{"archive.member.search", "archive.member.evidence"}, HouseholdIDs: []string{"home-1"}, MemberIDs: []string{"scoped-child"}}, archiveNow))
	// The source document is independently unavailable to this member.
	_, err = r.MemberArchivePage(ctx, scoped, "home-1", "scoped-child", docs[1], archive.SearchFilter{}, []byte("review-key"))
	require.ErrorIs(t, err, domain.ErrNotFound)
	page, err := r.MemberArchivePage(ctx, scoped, "home-1", "scoped-child", docs[0], archive.SearchFilter{Limit: 20}, []byte("review-key"))
	require.NoError(t, err)
	require.NotEmpty(t, page.Items)
	require.NotEmpty(t, page.Items[0].Evidence, "local target facts must remain available")
	for _, item := range page.Items {
		for _, ev := range item.Evidence {
			require.NotEqual(t, docs[1], ev.DocumentID, "member scope leaked an excerpt from a source document independently denied to the same principal")
		}
	}

	_, err = indexAllArchiveSearch(ctx, r, "home-1")
	require.NoError(t, err)
	page, err = r.MemberArchivePage(ctx, scoped, "home-1", "scoped-child", "", archive.SearchFilter{Query: "71"}, []byte("review-key"))
	require.NoError(t, err)
	require.Empty(t, page.Items, "foreign-source asserted value cannot become a scoped search oracle")
}

func TestMemberArchivePublishedEvidenceAndMergeFence(t *testing.T) {
	ctx := context.Background()
	d := testutil.NewDB(t)
	r := d.ArchiveTasksWithClock(&archiveClock{now: archiveNow})
	operator := archiveActor(t, d)
	_, err := d.SQL().Exec(`UPDATE local_household SET household_id='home-1'`)
	require.NoError(t, err)
	memberEntity := map[string]string{}
	for _, member := range []string{"child-a", "child-b"} {
		require.NoError(t, d.FamilyRecords().PutMember(ctx, domain.FamilyMember{ID: member, Name: member}, archiveNow))
		record, _, err := d.FamilyRecords().Record(ctx, "review", member, domain.FamilyRecordInput{MemberID: member, Category: "note", Title: "Synthetic member", OccurredAt: archiveNow}, archiveNow)
		require.NoError(t, err)
		require.NoError(t, d.ProjectLegacyArchive(ctx, record.ID))
		var entity string
		require.NoError(t, d.SQL().QueryRow(`SELECT entity_id FROM archive_legacy_entities WHERE household_id='home-1' AND legacy_member_id=?`, member).Scan(&entity))
		memberEntity[member] = entity
	}
	rec, f, x := publicationFixture(t, d, r, "review-positive", domain.ArchiveInputText)
	f = saveBundle(t, r, f, literalBundle(t, "New Synthetic Patient", []publicationLiteral{{"diagnosis", "GOOD_SYNTHETIC_FACT"}}, ""))
	_, err = r.PublishExtraction(ctx, f, x.ID)
	require.NoError(t, err)
	var docEntity string
	require.NoError(t, d.SQL().QueryRow(`SELECT matched_entity_id FROM archive_entity_links WHERE household_id='home-1' AND document_id=? AND status='linked'`, rec.DocumentID).Scan(&docEntity))
	merge := func(source, target string) string {
		var sv, tv int64
		require.NoError(t, d.SQL().QueryRow(`SELECT version FROM archive_entities WHERE household_id='home-1' AND id=?`, source).Scan(&sv))
		require.NoError(t, d.SQL().QueryRow(`SELECT version FROM archive_entities WHERE household_id='home-1' AND id=?`, target).Scan(&tv))
		id, err := d.ArchiveEntities().Merge(ctx, operator, "home-1", source, target, sv, tv, "synthetic confirmed identity")
		require.NoError(t, err)
		return id
	}
	merge(docEntity, memberEntity["child-a"])
	scoped := newArchiveActor(t, d, "scoped-positive", []string{"archive.member.search", "archive.member.evidence"}, []string{"home-1"})
	require.NoError(t, d.Integrations().UpdatePolicy(ctx, scoped.PrincipalID, domain.IntegrationPolicy{Permissions: []string{"archive.member.search", "archive.member.evidence"}, HouseholdIDs: []string{"home-1"}, MemberIDs: []string{"child-a"}}, archiveNow))
	checkPositive := func() {
		_, err := indexAllArchiveSearch(ctx, r, "home-1")
		require.NoError(t, err)
		page, err := r.MemberArchivePage(ctx, scoped, "home-1", "child-a", "", archive.SearchFilter{Query: "GOOD_SYNTHETIC_FACT"}, []byte("review-key"))
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		require.Equal(t, rec.DocumentID, page.Items[0].DocumentID)
		require.Empty(t, page.Items[0].Evidence)
		page, err = r.MemberArchivePage(ctx, scoped, "home-1", "child-a", rec.DocumentID, archive.SearchFilter{}, []byte("review-key"))
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		require.NotEmpty(t, page.Items[0].Evidence)
		for _, ev := range page.Items[0].Evidence {
			require.Equal(t, rec.DocumentID, ev.DocumentID)
			require.True(t, ev.Confirmed)
			require.NotEqual(t, "original", ev.SourceKind)
			require.Equal(t, "GOOD_SYNTHETIC_FACT", ev.Excerpt)
		}
	}
	checkPositive()
	badMerge := merge(memberEntity["child-b"], memberEntity["child-a"])
	_, err = r.MemberArchivePage(ctx, scoped, "home-1", "child-a", rec.DocumentID, archive.SearchFilter{}, []byte("review-key"))
	require.ErrorIs(t, err, domain.ErrNotFound)
	require.NoError(t, d.ArchiveEntities().UndoMerge(ctx, operator, "home-1", badMerge, 1, "synthetic undo"))
	checkPositive()
}
