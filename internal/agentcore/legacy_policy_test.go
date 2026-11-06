package agentcore

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Insert the JSON layout actually persisted before generation binding/URL consent.
func legacyTask(t *testing.T, s *Store, kind, key, status string, deps ...string) Task {
	t.Helper()
	task := Task{ID: newID(), Kind: kind, Title: "Synthetic migration fixture", SourceKey: key, Input: []byte(`{"url":"https://example.com/private-context"}`), Status: status, Dependencies: deps, Risk: "read", Level: 5, MaxAttempts: 3, CreatedAt: s.opts.Now(), UpdatedAt: s.opts.Now(), AvailableAt: s.opts.Now()}
	require.NoError(t, s.transact(context.Background(), func(tx *sql.Tx, now time.Time) error {
		_, err := tx.Exec(`INSERT INTO agent_tasks VALUES(?,?,?,?)`, task.ID, key, "legacy", encode(task))
		return err
	}))
	return task
}
func legacyCapabilities(s *Store) {
	for _, kind := range []string{"task.plan", "document.draft", "research.fetch", "browser.inspect"} {
		s.capabilities[kind] = Capability{Name: kind, Risk: "read", MaxLevel: 5, Available: true}
	}
}
func TestLegacyGeneratedNetworkAlwaysRequiresExactURLConsent(t *testing.T) {
	for _, status := range []string{"queued", "failed", "cancelled", "retry_wait"} {
		t.Run(status, func(t *testing.T) {
			s, _, _ := setup(t)
			legacyCapabilities(s)
			ctx := context.Background()
			parent := legacyTask(t, s, "task.plan", "manual-plan", "succeeded")
			child := legacyTask(t, s, "research.fetch", "plan:"+parent.ID+":fetch", status, parent.ID)
			if status == "failed" || status == "cancelled" {
				require.NoError(t, s.Retry(ctx, child.ID))
			}
			run, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.Nil(t, run, "old model URL must never execute before exact consent")
			got, err := s.Get(ctx, child.ID)
			require.NoError(t, err)
			require.True(t, got.RequireApproval)
			require.Equal(t, "waiting_approval", got.Status)
			require.Equal(t, "sensitive", got.Risk)
			snap, err := s.Snapshot(ctx)
			require.NoError(t, err)
			require.Len(t, snap.Outbox, 1)
			a := snap.Outbox[0]
			require.Contains(t, string(a.Payload), "https://example.com/private-context")
			require.Contains(t, string(a.Payload), `"require_approval":true`)
			require.NoError(t, s.Decide(ctx, a.ID, a.Digest, true, "human"))
			run, err = s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.NotNil(t, run)
		})
	}
}
func TestLegacySourceDescendantsCannotClaimOrRetryOutsideSnapshot(t *testing.T) {
	s, _, _ := setup(t)
	legacyCapabilities(s)
	ctx := context.Background()
	parent := legacyTask(t, s, "task.plan", "source:removed:old-revision:plan", "succeeded")
	for i := 0; i < 210; i++ {
		legacyTask(t, s, "read", fmt.Sprintf("history-%d", i), "succeeded")
	}
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	for _, task := range snap.Tasks {
		require.NotEqual(t, parent.ID, task.ID)
	}
	for _, status := range []string{"queued", "failed", "cancelled"} {
		child := legacyTask(t, s, "document.draft", "plan:"+parent.ID+":"+status, status, parent.ID)
		if status != "queued" {
			require.ErrorIs(t, s.Retry(ctx, child.ID), ErrConflict)
		} else {
			run, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.Nil(t, run)
		}
		got, err := s.Get(ctx, child.ID)
		require.NoError(t, err)
		require.Equal(t, "cancelled", got.Status)
		require.Equal(t, "context_replan_required", got.ErrorCode)
	}
}
func TestLegacyManualNonNetworkAndAlreadyRunningWorkPreserved(t *testing.T) {
	s, _, _ := setup(t)
	legacyCapabilities(s)
	ctx := context.Background()
	parent := legacyTask(t, s, "task.plan", "manual-plan", "succeeded")
	child := legacyTask(t, s, "document.draft", "plan:"+parent.ID+":draft", "queued", parent.ID)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, child.ID, run.ID)
	// Model work already executing retains its lease even when ancestry is legacy.
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		p, err := get(ctx, tx, parent.ID)
		if err != nil {
			return err
		}
		p.SourceKey = "source:old:rev:plan"
		_, err = tx.Exec(`UPDATE agent_tasks SET body=? WHERE id=?`, encode(p), p.ID)
		return err
	}))
	_, err = s.Claim(ctx, "other", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "already approved historical work"}))
}

func TestLegacyConsentReconciliationPersistsAndRevokesExistingApprovals(t *testing.T) {
	s, _, path := setup(t)
	legacyCapabilities(s)
	ctx := context.Background()
	// An old source-plan consent must not be accepted, even before startup scanning.
	s.capabilities["task.plan"] = Capability{Name: "task.plan", Risk: "sensitive", MaxLevel: 4, Available: true}
	source, _, err := s.Enqueue(ctx, spec("task.plan", "source:private:old:plan"))
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	a := snap.Outbox[0]
	require.ErrorIs(t, s.Decide(ctx, a.ID, a.Digest, true, "human"), ErrConflict)
	got, err := s.Get(ctx, source.ID)
	require.NoError(t, err)
	require.Equal(t, "context_replan_required", got.ErrorCode)
	parent := legacyTask(t, s, "task.plan", "manual", "succeeded")
	child := legacyTask(t, s, "browser.inspect", "plan:"+parent.ID+":browse", "queued", parent.ID)
	require.NoError(t, s.ReconcileLegacyPolicy(ctx))
	require.NoError(t, s.ReconcileLegacyPolicy(ctx))
	got, err = s.Get(ctx, child.ID)
	require.NoError(t, err)
	require.True(t, got.RequireApproval)
	require.Equal(t, "waiting_approval", got.Status)
	version := got.Version
	opts := s.opts
	for _, c := range s.capabilities {
		if c.Name == "task.plan" || c.Name == "document.draft" || c.Name == "research.fetch" || c.Name == "browser.inspect" {
			opts.Capabilities = append(opts.Capabilities, c)
		}
	}
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	defer s.Close()
	require.NoError(t, s.ReconcileLegacyPolicy(ctx))
	got, err = s.Get(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, version, got.Version)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	require.ErrorIs(t, s.Retry(ctx, source.ID), ErrConflict)
}

func TestLegacyExpiredNetworkLeaseRequiresExplicitRecoveryConsent(t *testing.T) {
	s, now, _ := setup(t)
	legacyCapabilities(s)
	ctx := context.Background()
	parent := legacyTask(t, s, "task.plan", "manual", "succeeded")
	child := legacyTask(t, s, "research.fetch", "plan:"+parent.ID+":fetch", "running", parent.ID)
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, n time.Time) error {
		child.LeaseToken = "old-lease"
		child.LeaseExpiresAt = now
		child.Attempts = 1
		_, err := tx.Exec(`UPDATE agent_tasks SET body=? WHERE id=?`, encode(child), child.ID)
		return err
	}))
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	got, err := s.Get(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, "blocked", got.Status)
	require.Equal(t, "outcome_unknown", got.ErrorCode)
	require.True(t, got.RequireApproval)
	require.NoError(t, s.Retry(ctx, child.ID))
	got, err = s.Get(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, "waiting_approval", got.Status)
}

func TestLegacyPolicyReconciliationRollsBackOnPersistenceFailure(t *testing.T) {
	s, _, _ := setup(t)
	legacyCapabilities(s)
	ctx := context.Background()
	parent := legacyTask(t, s, "task.plan", "source:removed:revision:plan", "queued")
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		_, err := tx.Exec(`CREATE TRIGGER reject_migration BEFORE UPDATE ON agent_tasks BEGIN SELECT RAISE(ABORT,'synthetic write failure'); END`)
		return err
	}))
	require.Error(t, s.ReconcileLegacyPolicy(ctx))
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.Error(t, err)
	require.Nil(t, run)
	got, err := s.Get(ctx, parent.ID)
	require.NoError(t, err)
	require.Equal(t, "queued", got.Status)
}

func TestLegacyAndChangedContextKeepUnknownExternalOutcomeVisible(t *testing.T) {
	for _, bound := range []bool{false, true} {
		t.Run(fmt.Sprint(bound), func(t *testing.T) {
			s, now, _ := setup(t)
			legacyCapabilities(s)
			ctx := context.Background()
			parent := legacyTask(t, s, "task.plan", "source:old:revision:plan", "succeeded")
			child := legacyTask(t, s, "research.fetch", "plan:"+parent.ID+":fetch", "running", parent.ID)
			if bound {
				_, err := s.ObserveContext(ctx, "selected", "A", nil)
				require.NoError(t, err)
				child.ContextSource = "selected"
				child.ContextGeneration = 1
				require.NoError(t, s.SuspendContextSource(ctx, "selected"))
			}
			require.NoError(t, s.transact(ctx, func(tx *sql.Tx, n time.Time) error {
				child.LeaseToken = "old-lease"
				child.LeaseExpiresAt = now
				child.Attempts = 1
				_, err := tx.Exec(`UPDATE agent_tasks SET body=? WHERE id=?`, encode(child), child.ID)
				return err
			}))
			run, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.Nil(t, run)
			require.NoError(t, s.ReconcileLegacyPolicy(ctx))
			require.ErrorIs(t, s.Retry(ctx, child.ID), ErrConflict)
			got, err := s.Get(ctx, child.ID)
			require.NoError(t, err)
			require.Equal(t, "blocked", got.Status)
			require.Equal(t, "outcome_unknown", got.ErrorCode)
			require.Equal(t, 1, got.Attempts)
		})
	}
}

func TestSchemaTwoLegacyTasksRemainSafeAfterUpgrade(t *testing.T) {
	s, _, path := setup(t)
	legacyCapabilities(s)
	ctx := context.Background()
	source := legacyTask(t, s, "task.plan", "source:selected:revision:plan", "succeeded")
	stale := legacyTask(t, s, "document.draft", "plan:"+source.ID+":draft", "failed", source.ID)
	manual := legacyTask(t, s, "task.plan", "manual-plan", "succeeded")
	network := legacyTask(t, s, "browser.inspect", "plan:"+manual.ID+":browse", "queued", manual.ID)
	// Recreate the actual schema-2 boundary: no context tables or generation data.
	_, err := s.db.ExecContext(ctx, `DROP TABLE agent_context_items; DROP TABLE agent_context_sources; UPDATE agent_meta SET version=2`)
	require.NoError(t, err)
	opts := s.opts
	for _, name := range []string{"task.plan", "document.draft", "research.fetch", "browser.inspect"} {
		opts.Capabilities = append(opts.Capabilities, s.capabilities[name])
	}
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	defer s.Close()
	require.NoError(t, s.ReconcileLegacyPolicy(ctx))
	require.ErrorIs(t, s.Retry(ctx, stale.ID), ErrConflict)
	got, err := s.Get(ctx, network.ID)
	require.NoError(t, err)
	require.True(t, got.RequireApproval)
	require.Equal(t, "waiting_approval", got.Status)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	var version int
	require.NoError(t, s.db.QueryRow(`SELECT version FROM agent_meta`).Scan(&version))
	require.Equal(t, 3, version)
}
