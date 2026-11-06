package agentcore

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func healthFor(t *testing.T, s *Store, name string) CapabilityHealth {
	t.Helper()
	all, err := s.CapabilityHealth(context.Background())
	require.NoError(t, err)
	for _, h := range all {
		if h.Name == name {
			return h
		}
	}
	t.Fatalf("missing capability %s", name)
	return CapabilityHealth{}
}
func TestCapabilityHealthCapturesBasePolicyAndDoesNotGateQueue(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	unknown := healthFor(t, s, "read")
	require.Equal(t, "unknown", unknown.State)
	require.True(t, unknown.Configured)
	require.Nil(t, unknown.Latest)
	require.False(t, healthFor(t, s, "missing").Configured)
	request := spec("read", "consented-read")
	request.RequireApproval = true
	request.Input = []byte(`{"capability_policy_digest":"caller-cannot-inject-policy"}`)
	task, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	a := snap.Outbox[0]
	require.NoError(t, s.Decide(ctx, a.ID, a.Digest, true, "human"))
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Equal(t, task.ID, run.ID)
	snap, err = s.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, "read", snap.Runs[0].CapabilityName)
	require.Equal(t, hash(s.capabilities["read"]), snap.Runs[0].CapabilityPolicyDigest)
	require.NotEqual(t, a.PolicyDigest, snap.Runs[0].CapabilityPolicyDigest)
	require.Equal(t, "unknown", healthFor(t, s, "read").State)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Synthetic success"}))
	good := healthFor(t, s, "read")
	require.Equal(t, "succeeded", good.State)
	require.Equal(t, run.RunID, good.Latest.RunID)
	require.Equal(t, good.Latest, good.LastSuccess)
	require.Greater(t, good.Latest.Sequence, int64(0))
	require.Equal(t, *now, good.Latest.At)
	_, _, err = s.Enqueue(ctx, spec("read", "failure"))
	require.NoError(t, err)
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Fail(ctx, run.ID, run.LeaseToken, "SECRET_VALUE_must_not_appear", true))
	bad := healthFor(t, s, "read")
	require.Equal(t, "failed", bad.State)
	require.NotNil(t, bad.LastSuccess)
	require.NotNil(t, bad.LastFailure)
	require.NotContains(t, encode(bad), "SECRET_VALUE")
	*now = now.Add(time.Minute)
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run, "failure evidence must not become a circuit breaker")
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Synthetic recovered"}))
	require.Equal(t, "succeeded", healthFor(t, s, "read").State)
}
func TestCapabilityHealthLateOldPolicyCompletionCannotPolluteNewPolicy(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	var oldRuns []*Task
	for _, key := range []string{"old-one", "old-two"} {
		_, _, err := s.Enqueue(ctx, spec("read", key))
		require.NoError(t, err)
		run, err := s.Claim(ctx, "worker", time.Hour)
		require.NoError(t, err)
		oldRuns = append(oldRuns, run)
	}
	oldDigest := hash(s.capabilities["read"])
	opts := s.opts
	opts.Capabilities = append([]Capability{}, opts.Capabilities...)
	opts.Capabilities[0].PolicyRef = "new-source-policy"
	require.NoError(t, s.Close())
	var err error
	s, err = Open(path, opts)
	require.NoError(t, err)
	defer s.Close()
	require.Equal(t, "unknown", healthFor(t, s, "read").State)
	require.NoError(t, s.Complete(ctx, oldRuns[0].ID, oldRuns[0].LeaseToken, Result{Summary: "Old source success"}))
	unknown := healthFor(t, s, "read")
	require.Equal(t, "unknown", unknown.State)
	require.Nil(t, unknown.Latest)
	require.Equal(t, oldDigest, unknown.HistoricalLatest.PolicyDigest)
	_, _, err = s.Enqueue(ctx, spec("read", "current"))
	require.NoError(t, err)
	current, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, current.ID, current.LeaseToken, Result{Summary: "Current success"}))
	before := healthFor(t, s, "read")
	require.Equal(t, "succeeded", before.State)
	require.NoError(t, s.Complete(ctx, oldRuns[1].ID, oldRuns[1].LeaseToken, Result{Summary: "Late old success"}))
	after := healthFor(t, s, "read")
	require.Equal(t, before.Latest, after.Latest)
	require.Equal(t, oldRuns[1].RunID, after.HistoricalLatest.RunID)
	require.Greater(t, after.HistoricalLatest.Sequence, after.Latest.Sequence)
}
func TestCapabilityHealthLegacyHistoryAndNonExecutionsAreUnknown(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("read", "legacy"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Legacy success"}))
	_, err = s.db.Exec(`UPDATE agent_runs SET body=json_remove(body,'$.capability_name','$.capability_policy_digest','$.finished_sequence')`)
	require.NoError(t, err)
	require.Equal(t, "unknown", healthFor(t, s, "read").State)
	task, _, err := s.Enqueue(ctx, spec("send", "rejected"))
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	a := snap.Outbox[0]
	require.NoError(t, s.Decide(ctx, a.ID, a.Digest, false, "human"))
	require.Equal(t, "unknown", healthFor(t, s, "send").State)
	require.ErrorIs(t, s.Complete(ctx, task.ID, "fake", Result{}), ErrConflict)
	_, _, err = s.Enqueue(ctx, spec("read", "lease"))
	require.NoError(t, err)
	run, err = s.Claim(ctx, "worker", time.Second)
	require.NoError(t, err)
	*now = now.Add(2 * time.Second)
	_, err = s.Claim(ctx, "other", time.Second)
	require.NoError(t, err)
	interrupted := healthFor(t, s, "read")
	require.Equal(t, "interrupted", interrupted.State)
	require.Equal(t, "interrupted", interrupted.Latest.Outcome)
	require.ErrorIs(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}), ErrConflict)
	require.Equal(t, interrupted.Latest, healthFor(t, s, "read").Latest)
	// Ordinary cancellation of queued work is never an execution observation.
	pending, _, err := s.Enqueue(ctx, spec("read", "cancel-before-run"))
	require.NoError(t, err)
	require.NoError(t, s.Cancel(ctx, pending.ID))
	require.Equal(t, interrupted.Latest, healthFor(t, s, "read").Latest)
}

func TestCapabilityHealthUsesTerminalOrderAndKeepsInterruptedDistinct(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	var runs []*Task
	for _, key := range []string{"first-claim", "second-claim"} {
		_, _, err := s.Enqueue(ctx, spec("read", key))
		require.NoError(t, err)
		run, err := s.Claim(ctx, "worker", time.Hour)
		require.NoError(t, err)
		runs = append(runs, run)
	}
	require.NoError(t, s.Complete(ctx, runs[1].ID, runs[1].LeaseToken, Result{}))
	earlier := healthFor(t, s, "read").Latest
	*now = now.Add(-time.Minute)
	require.NoError(t, s.Complete(ctx, runs[0].ID, runs[0].LeaseToken, Result{}))
	latest := healthFor(t, s, "read").Latest
	require.Equal(t, runs[0].RunID, latest.RunID)
	require.Greater(t, latest.Sequence, earlier.Sequence)
	require.True(t, latest.At.Before(earlier.At))
	_, _, err := s.Enqueue(ctx, spec("read", "cancel-running"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Cancel(ctx, run.ID))
	health := healthFor(t, s, "read")
	require.Equal(t, "interrupted", health.State)
	require.Equal(t, latest, health.LastSuccess)
	require.Nil(t, health.LastFailure)
}
func TestCapabilityHealthQueriesBeyondSnapshotWindowUsingIndexes(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("read", "retained-evidence"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}))
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		for i := 0; i < 2100; i++ {
			legacy := Run{ID: newID(), TaskID: "legacy-unproven", Status: "succeeded", StartedAt: now, FinishedAt: &now}
			if _, e := tx.Exec(`INSERT INTO agent_runs(id,body) VALUES(?,?)`, legacy.ID, encode(legacy)); e != nil {
				return e
			}
		}
		return nil
	}))
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Len(t, snap.Runs, 2000)
	for _, entry := range snap.Runs {
		require.NotEqual(t, run.RunID, entry.ID)
	}
	health := healthFor(t, s, "read")
	require.Equal(t, run.RunID, health.Latest.RunID)
	for _, test := range []struct {
		query, index string
		args         []any
	}{
		{capabilityObservationSelect + ` AND json_extract(body,'$.capability_policy_digest')=? AND json_extract(body,'$.status')=? ORDER BY json_extract(body,'$.finished_sequence') DESC LIMIT 1`, "agent_runs_capability_policy", []any{"read", health.PolicyDigest, "succeeded"}},
		{capabilityObservationSelect + ` ORDER BY json_extract(body,'$.finished_sequence') DESC LIMIT 1`, "agent_runs_capability_latest", []any{"read"}},
	} {
		rows, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+test.query, test.args...)
		require.NoError(t, err)
		details := ""
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			details += detail
		}
		require.NoError(t, rows.Close())
		require.Contains(t, details, "USING INDEX "+test.index)
		require.NotContains(t, details, "USE TEMP B-TREE")
	}
}
func TestCapabilityHealthTerminalWriteFailureLeavesNoFalseObservation(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("read", "atomic-evidence"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER reject_evidence BEFORE UPDATE ON agent_runs BEGIN SELECT RAISE(ABORT,'synthetic run write failure'); END`)
	require.NoError(t, err)
	require.Error(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}))
	require.Equal(t, "unknown", healthFor(t, s, "read").State)
	task, err := s.Get(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, "running", task.Status)
	_, err = s.db.Exec(`DROP TRIGGER reject_evidence`)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}))
	require.Equal(t, "succeeded", healthFor(t, s, "read").State)
}
func TestCapabilityHealthLegacyRunningAttemptNeverAcquiresInferredPolicy(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("read", "legacy-running"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	_, err = s.db.Exec(`UPDATE agent_runs SET body=json_remove(body,'$.capability_name','$.capability_policy_digest') WHERE id=?`, run.RunID)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}))
	require.Equal(t, "unknown", healthFor(t, s, "read").State)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Empty(t, snap.Runs[0].CapabilityPolicyDigest)
	require.Zero(t, snap.Runs[0].FinishedSequence)
}
