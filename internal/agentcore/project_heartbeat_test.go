package agentcore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProjectHeartbeatRequiresCurrentFreshGrant(t *testing.T) {
	for _, change := range []string{"revoked", "paused", "expired", "startup_reset"} {
		t.Run(change, func(t *testing.T) {
			s, now, _, grant := projectStore(t)
			ctx := context.Background()
			task, _, err := s.Enqueue(ctx, projectSpec(grant, "heartbeat-"+change))
			require.NoError(t, err)
			running, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.NotNil(t, running)
			require.Equal(t, task.ID, running.ID)
			switch change {
			case "revoked", "paused":
				*now = now.Add(time.Second)
				_, err = s.ApplyProjectGrant(ctx, grant.CompanionID, ProjectGrantUpdate{ProjectID: grant.ProjectID, SelectionDigest: grant.SelectionDigest, ExpectedGeneration: grant.Generation, Sequence: grant.Sequence + 1, State: change})
				require.NoError(t, err)
			case "expired":
				*now = *grant.ConnectedUntil // Equality is expired, while the task lease remains live.
			case "startup_reset":
				*now = now.Add(time.Second)
				require.NoError(t, s.ResetProjectConnections(ctx))
			}
			before, err := s.Get(ctx, task.ID)
			require.NoError(t, err)
			require.True(t, before.LeaseExpiresAt.After(*now))
			require.ErrorIs(t, s.Heartbeat(ctx, task.ID, running.LeaseToken, 2*time.Minute), ErrConflict)
			after, err := s.Get(ctx, task.ID)
			require.NoError(t, err)
			require.Equal(t, before, after, "a rejected heartbeat must not extend the lease or mutate task history")
		})
	}
}

func TestProjectHeartbeatFreshGrantExtendsLease(t *testing.T) {
	s, now, _, grant := projectStore(t)
	ctx := context.Background()
	task, _, err := s.Enqueue(ctx, projectSpec(grant, "fresh-heartbeat"))
	require.NoError(t, err)
	running, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, running)
	*now = now.Add(time.Second)
	require.NoError(t, s.Heartbeat(ctx, task.ID, running.LeaseToken, 2*time.Minute))
	after, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, now.Add(2*time.Minute), *after.LeaseExpiresAt)
	require.Equal(t, running.RunID, after.RunID)
}

func TestProjectHeartbeatDoesNotGateUnrelatedTask(t *testing.T) {
	s, now, _, grant := projectStore(t)
	ctx := context.Background()
	task, _, err := s.Enqueue(ctx, spec("read", "ordinary-heartbeat"))
	require.NoError(t, err)
	running, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, running)
	require.Equal(t, task.ID, running.ID)
	*now = *grant.ConnectedUntil
	require.NoError(t, s.Heartbeat(ctx, task.ID, running.LeaseToken, 2*time.Minute))
	after, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, now.Add(2*time.Minute), *after.LeaseExpiresAt)
}
