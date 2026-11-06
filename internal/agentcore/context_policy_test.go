package agentcore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRequireApprovalStrengthensReadCapabilityAndSurvivesRetry(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	request := spec("read", "derived-url")
	request.RequireApproval = true
	task, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	require.Equal(t, "waiting_approval", task.Status)
	require.Equal(t, "sensitive", task.Risk)
	require.Equal(t, 4, task.Level)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	approval := snap.Outbox[0]
	require.Contains(t, string(approval.Payload), `"require_approval":true`)
	run, err := s.Claim(ctx, "network", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	require.NoError(t, s.Close())
	s, err = Open(path, s.opts)
	require.NoError(t, err)
	defer s.Close()
	require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	run, err = s.Claim(ctx, "network", time.Minute)
	require.NoError(t, err)
	require.True(t, run.RequireApproval)
	require.NoError(t, s.Fail(ctx, run.ID, run.LeaseToken, "network_unknown", true))
	got, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "blocked", got.Status)
	require.Equal(t, "outcome_unknown", got.ErrorCode)
	require.NoError(t, s.Retry(ctx, task.ID))
	snap, err = s.Snapshot(ctx)
	require.NoError(t, err)
	fresh := snap.Outbox[len(snap.Outbox)-1]
	require.NotEqual(t, approval.ID, fresh.ID)
	require.NoError(t, s.Decide(ctx, fresh.ID, fresh.Digest, true, "human"))
	run, err = s.Claim(ctx, "network", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run)
	*now = now.Add(2 * time.Minute)
	run, err = s.Claim(ctx, "other", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	got, err = s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "outcome_unknown", got.ErrorCode)
	external, _, err := s.Enqueue(ctx, spec("send", "false-does-not-weaken"))
	require.NoError(t, err)
	require.Equal(t, "waiting_approval", external.Status)
	unavailable := spec("missing", "flag-does-not-grant-availability")
	unavailable.RequireApproval = true
	blocked, _, err := s.Enqueue(ctx, unavailable)
	require.NoError(t, err)
	require.Equal(t, "blocked", blocked.Status)
	require.Empty(t, blocked.ApprovalID)
}
func TestContextBindingInvalidatesPendingAndApprovedBeforeExecution(t *testing.T) {
	for _, approveFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "approved"}[approveFirst], func(t *testing.T) {
			s, _, _ := setup(t)
			ctx := context.Background()
			_, err := s.ObserveContext(ctx, "selected", "A", nil)
			require.NoError(t, err)
			request := spec("send", "source-plan")
			request.ContextSource = "selected"
			request.ContextGeneration = 1
			task, _, err := s.Enqueue(ctx, request)
			require.NoError(t, err)
			snap, err := s.Snapshot(ctx)
			require.NoError(t, err)
			approval := snap.Outbox[0]
			require.Contains(t, string(approval.Payload), `"context_source":"selected"`)
			require.Contains(t, string(approval.Payload), `"context_generation":1`)
			if approveFirst {
				require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
			}
			_, err = s.ObserveContext(ctx, "selected", "B", nil)
			require.NoError(t, err)
			if !approveFirst {
				require.ErrorIs(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"), ErrConflict)
			}
			claimed, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.Nil(t, claimed)
			got, err := s.Get(ctx, task.ID)
			require.NoError(t, err)
			require.Equal(t, "cancelled", got.Status)
			require.Equal(t, "context_changed", got.ErrorCode)
			snap, err = s.Snapshot(ctx)
			require.NoError(t, err)
			require.Equal(t, "cancelled", snap.Outbox[0].Status)
			require.ErrorIs(t, s.Retry(ctx, task.ID), ErrConflict)
			_, _, err = s.Enqueue(ctx, request)
			require.ErrorIs(t, err, ErrConflict)
		})
	}
}
func TestCancelUnstartedAndContextChangePreserveAlreadyRunningWork(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, err := s.ObserveContext(ctx, "source", "A", nil)
	require.NoError(t, err)
	request := spec("read", "running-context")
	request.ContextSource = "source"
	request.ContextGeneration = 1
	task, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.ErrorIs(t, s.CancelUnstarted(ctx, task.ID), ErrConflict)
	_, err = s.ObserveContext(ctx, "source", "B", nil)
	require.NoError(t, err)
	next, err := s.Claim(ctx, "other", time.Minute)
	require.NoError(t, err)
	require.Nil(t, next)
	got, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "running", got.Status)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Approved historical result"}))
	pending, _, err := s.Enqueue(ctx, spec("send", "pending"))
	require.NoError(t, err)
	require.NoError(t, s.CancelUnstarted(ctx, pending.ID))
	got, err = s.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", got.Status)
}
func TestContextBindingRequiresCurrentActiveGeneration(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	request := spec("read", "binding")
	request.ContextGeneration = 1
	_, _, err := s.Enqueue(ctx, request)
	require.ErrorIs(t, err, ErrInvalid)
	request.ContextSource = "unknown"
	_, _, err = s.Enqueue(ctx, request)
	require.ErrorIs(t, err, ErrConflict)
	_, err = s.ObserveContext(ctx, "unknown", "A", nil)
	require.NoError(t, err)
	require.NoError(t, s.RetireContextSources(ctx, nil))
	_, _, err = s.Enqueue(ctx, request)
	require.ErrorIs(t, err, ErrConflict)
	request.ContextGeneration = 0
	_, _, err = s.Enqueue(ctx, request)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestSuspendContextSourceInvalidatesOnlyItsUnstartedWork(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	items := []ContextObservation{contextObservation("open", "action", "open"), contextObservation("done", "action", "completed")}
	_, err := s.ObserveContext(ctx, "one", "r", items)
	require.NoError(t, err)
	_, err = s.ObserveContext(ctx, "two", "r", items)
	require.NoError(t, err)
	request := spec("send", "pending-source")
	request.ContextSource = "one"
	request.ContextGeneration = 1
	task, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	require.NoError(t, s.SuspendContextSource(ctx, "one"))
	*now = now.Add(time.Hour)
	require.NoError(t, s.SuspendContextSource(ctx, "one"))
	require.NoError(t, s.SuspendContextSource(ctx, "unknown"))
	stored, err := s.Context(ctx, "one", 500)
	require.NoError(t, err)
	for _, item := range stored {
		require.False(t, item.Present)
		require.Equal(t, now.Add(-time.Hour), item.UpdatedAt)
		if item.Key == "done" {
			require.Equal(t, "completed", item.State)
		} else {
			require.Equal(t, "not_observed", item.State)
		}
	}
	other, err := s.Context(ctx, "two", 500)
	require.NoError(t, err)
	for _, item := range other {
		require.True(t, item.Present)
	}
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	cancelled, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "context_changed", cancelled.ErrorCode)
	_, err = s.ObserveContext(ctx, "one", "r", items)
	require.NoError(t, err)
	generation, err := s.ContextGeneration(ctx, "one")
	require.NoError(t, err)
	require.Equal(t, int64(2), generation)
}
func TestConcurrentContextAdvanceAndApprovalCannotStartOldTask(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, err := s.ObserveContext(ctx, "selected", "A", nil)
	require.NoError(t, err)
	request := spec("send", "racing-approval")
	request.ContextSource = "selected"
	request.ContextGeneration = 1
	_, _, err = s.Enqueue(ctx, request)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	a := snap.Outbox[0]
	start := make(chan struct{})
	updated := make(chan error, 1)
	decided := make(chan error, 1)
	go func() { <-start; _, err := s.ObserveContext(ctx, "selected", "B", nil); updated <- err }()
	go func() { <-start; decided <- s.Decide(ctx, a.ID, a.Digest, true, "human") }()
	close(start)
	require.NoError(t, <-updated)
	decisionErr := <-decided
	require.True(t, decisionErr == nil || decisionErr == ErrConflict)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
}
func TestCancelUnstartedIsAtomicAgainstClaim(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		request := spec("read", time.Now().String())
		task, _, err := s.Enqueue(ctx, request)
		require.NoError(t, err)
		start := make(chan struct{})
		cancelled := make(chan error, 1)
		claimed := make(chan *Task, 1)
		claimErr := make(chan error, 1)
		go func() { <-start; cancelled <- s.CancelUnstarted(ctx, task.ID) }()
		go func() { <-start; run, err := s.Claim(ctx, "worker", time.Minute); claimed <- run; claimErr <- err }()
		close(start)
		cancelErr := <-cancelled
		run := <-claimed
		require.NoError(t, <-claimErr)
		if run == nil {
			require.NoError(t, cancelErr)
		} else {
			require.ErrorIs(t, cancelErr, ErrConflict)
			require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Historical authorized work"}))
		}
	}
}
