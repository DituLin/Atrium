package agentcore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPendingPolicyDriftRefreshesBeforeRunBudgetAfterRestart(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	s.opts.MaxRunsPerHour = 1
	read, _, err := s.Enqueue(ctx, spec("read", "use-budget"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Equal(t, read.ID, run.ID)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Synthetic budget use"}))
	pending, _, err := s.Enqueue(ctx, spec("send", "policy-upgrade"))
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	old := snap.Outbox[0]
	opts := s.opts
	opts.Capabilities = append([]Capability{}, opts.Capabilities...)
	opts.Capabilities[1].PolicyRef = "new-adapter-provider-fingerprint"
	opts.Capabilities[1].Destination = "Synthetic new provider / new model"
	opts.Capabilities[1].MaxLevel = 3
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	defer s.Close()
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	got, err := s.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, "waiting_approval", got.Status)
	require.Zero(t, got.Attempts)
	require.NotEqual(t, old.ID, got.ApprovalID, "pending policy drift must refresh even when the run budget is exhausted")
	snap, err = s.Snapshot(ctx)
	require.NoError(t, err)
	require.Len(t, snap.Outbox, 2)
	var fresh Approval
	for _, a := range snap.Outbox {
		if a.ID == old.ID {
			require.Equal(t, "superseded", a.Status)
		} else {
			fresh = a
		}
	}
	require.Equal(t, "pending", fresh.Status)
	require.NotEqual(t, old.Digest, fresh.Digest)
	require.NotEqual(t, old.PolicyDigest, fresh.PolicyDigest)
	require.Contains(t, string(fresh.Payload), "Synthetic new provider / new model")
	require.ErrorIs(t, s.Decide(ctx, old.ID, old.Digest, true, "human"), ErrConflict)
	version := got.Version
	for i := 0; i < 3; i++ {
		run, err = s.Claim(ctx, "worker", time.Minute)
		require.NoError(t, err)
		require.Nil(t, run)
	}
	got, err = s.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, version, got.Version)
	snap, err = s.Snapshot(ctx)
	require.NoError(t, err)
	require.Len(t, snap.Outbox, 2)
	require.Len(t, snap.Runs, 1)
	require.NoError(t, s.Decide(ctx, fresh.ID, fresh.Digest, true, "human"))
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	*now = now.Add(61 * time.Minute)
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, pending.ID, run.ID)
	require.Equal(t, 1, run.Attempts)
	require.Equal(t, 3, run.Level)
}

func TestPendingPolicyRefreshNeverReopensOtherStatesOrRelaxedPolicy(t *testing.T) {
	for _, scenario := range []string{"rejected", "cancelled", "unknown", "unavailable", "relaxed", "same-policy-expired"} {
		t.Run(scenario, func(t *testing.T) {
			s, now, path := setup(t)
			ctx := context.Background()
			task, _, err := s.Enqueue(ctx, spec("send", "pending"))
			require.NoError(t, err)
			snap, err := s.Snapshot(ctx)
			require.NoError(t, err)
			a := snap.Outbox[0]
			switch scenario {
			case "rejected":
				require.NoError(t, s.Decide(ctx, a.ID, a.Digest, false, "human"))
			case "cancelled":
				require.NoError(t, s.Cancel(ctx, task.ID))
			case "unknown":
				require.NoError(t, s.Decide(ctx, a.ID, a.Digest, true, "human"))
				run, err := s.Claim(ctx, "worker", time.Minute)
				require.NoError(t, err)
				require.NoError(t, s.Fail(ctx, run.ID, run.LeaseToken, "unknown", true))
			case "same-policy-expired":
				*now = now.Add(48 * time.Hour)
			}
			before, err := s.Get(ctx, task.ID)
			require.NoError(t, err)
			opts := s.opts
			opts.Capabilities = append([]Capability{}, opts.Capabilities...)
			if scenario != "same-policy-expired" {
				opts.Capabilities[1].PolicyRef = "changed"
			}
			if scenario == "unavailable" {
				opts.Capabilities[1].Available = false
			}
			if scenario == "relaxed" {
				opts.Capabilities[1].Risk = "read"
			}
			require.NoError(t, s.Close())
			s, err = Open(path, opts)
			require.NoError(t, err)
			defer s.Close()
			run, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.Nil(t, run)
			after, err := s.Get(ctx, task.ID)
			require.NoError(t, err)
			require.Equal(t, before.Status, after.Status)
			require.Equal(t, before.ApprovalID, after.ApprovalID)
			require.Equal(t, before.ErrorCode, after.ErrorCode)
			require.Equal(t, before.Version, after.Version)
			snap, err = s.Snapshot(ctx)
			require.NoError(t, err)
			require.Len(t, snap.Outbox, 1)
		})
	}
}
