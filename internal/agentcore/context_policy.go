package agentcore

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A task may require stricter consent, but cannot weaken registry policy or make
// unavailable capabilities available. Hashing this effective policy also binds
// consent to the additional restriction.
func effectiveCapability(c Capability, require bool) Capability {
	if require && !approvalRequired(c) {
		c.Risk = "sensitive"
		if c.MaxLevel > 4 {
			c.MaxLevel = 4
		}
	}
	return c
}
func contextCurrent(ctx context.Context, tx *sql.Tx, source string, generation int64, now time.Time) (bool, error) {
	if source == "" {
		return generation == 0, nil
	}
	var current int64
	var active int
	err := tx.QueryRowContext(ctx, `SELECT generation,active FROM agent_context_sources WHERE source=?`, source).Scan(&current, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if active != 1 || current != generation {
		return false, nil
	}
	metadata, err := readContextMetadata(ctx, tx, source)
	if err != nil {
		return false, err
	}
	return metadata == nil || metadata.current(now), nil
}
func cancelTask(ctx context.Context, tx *sql.Tx, t *Task, now time.Time, code string) error {
	clearLease(t)
	t.Status = "cancelled"
	t.ErrorCode = code
	if t.ApprovalID != "" {
		a, err := readApproval(ctx, tx, t.ApprovalID)
		if err != nil {
			return err
		}
		if a.Status == "pending" || a.Status == "approved" {
			a.Status = "cancelled"
			if err = writeApproval(ctx, tx, a); err != nil {
				return err
			}
		}
	}
	return save(ctx, tx, t, now, "cancelled", code)
}

// CancelUnstarted is an atomic comparison-and-cancel for perception updates.
// An approval/claim racing cancellation cannot revoke already running work.
func (s *Store) CancelUnstarted(ctx context.Context, id string) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.Attempts != 0 || (t.Status != "queued" && t.Status != "waiting_approval" && t.Status != "blocked") {
			return ErrConflict
		}
		return cancelTask(ctx, tx, &t, now, "")
	})
}
