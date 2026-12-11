package store

import (
	"context"
	"time"

	"github.com/DituLin/Atrium/internal/domain"
)

// CurrentFeedingCandidates returns current canonical records, never their
// archive projections. Revisions and retractions are removed before pagination.
// Callers classify conservatively and must disclose a bounded scan's coverage.
func (r *FamilyRecords) CurrentFeedingCandidates(ctx context.Context, member string, from, until, after time.Time, afterID string, limit int) ([]domain.FamilyRecord, error) {
	if member == "" || limit < 1 || limit > 1001 || (!from.IsZero() && !until.After(from)) || (afterID != "" && after.IsZero()) {
		return nil, domain.Errorf(domain.CodeInvalidRequest, "invalid feeding query")
	}
	query := familyRecordSelect + `WHERE r.member_id=? AND COALESCE(json_extract(r.payload_json,'$.retracted'),0)=0 AND NOT EXISTS(SELECT 1 FROM family_records s WHERE s.supersedes_id=r.id)`
	args := []any{member}
	const layout = "2006-01-02T15:04:05.000000000Z"
	if !from.IsZero() {
		query += ` AND r.occurred_at>=? AND r.occurred_at<?`
		args = append(args, from.UTC().Format(layout), until.UTC().Format(layout))
	}
	if afterID != "" {
		query += ` AND (r.occurred_at<? OR (r.occurred_at=? AND r.id<?))`
		at := after.UTC().Format(layout)
		args = append(args, at, at, afterID)
	}
	query += ` ORDER BY r.occurred_at DESC,r.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.db.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return readFamilyRecords(rows)
}
