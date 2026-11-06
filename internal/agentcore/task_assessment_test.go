package agentcore

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func assessOne(t *testing.T, s *Store, id string) TaskAssessment {
	t.Helper()
	all, err := s.AssessTasks(context.Background(), []string{id})
	require.NoError(t, err)
	require.Len(t, all, 1)
	return all[0]
}
func reasonCodes(a TaskAssessment) []string {
	codes := []string{}
	for _, r := range a.Reasons {
		codes = append(codes, r.Code)
	}
	return codes
}

func TestTaskAssessmentDependencyApprovalExpiryAndNoWrites(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	parent, _, err := s.Enqueue(ctx, spec("read", "evidence"))
	require.NoError(t, err)
	childSpec := spec("send", "dependent")
	childSpec.Dependencies = []string{parent.ID}
	child, _, err := s.Enqueue(ctx, childSpec)
	require.NoError(t, err)
	before, err := s.Snapshot(ctx)
	require.NoError(t, err)
	a := assessOne(t, s, child.ID)
	require.Equal(t, "waiting_dependencies", a.Advance)
	require.Contains(t, reasonCodes(a), "dependency_pending")
	require.Contains(t, reasonCodes(a), "approval_after_dependencies")
	after, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "synthetic evidence"}))
	// Durable dependency lookup must work independently of snapshot history.
	a = assessOne(t, s, child.ID)
	require.Equal(t, "needs_approval", a.Advance)
	require.Contains(t, reasonCodes(a), "approval_missing")
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	approval := snap.Outbox[0]
	require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	a = assessOne(t, s, child.ID)
	require.Equal(t, "ready", a.Advance)
	*now = now.Add(25 * time.Hour)
	a = assessOne(t, s, child.ID)
	require.Equal(t, "needs_approval", a.Advance)
	require.Contains(t, reasonCodes(a), "approval_expired")
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
}

func TestTaskAssessmentBudgetRetryAndConfigurationAreDistinct(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	retry, _, err := s.Enqueue(ctx, spec("read", "retry"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Fail(ctx, run.ID, run.LeaseToken, "SECRET_failure_detail", true))
	a := assessOne(t, s, retry.ID)
	require.Equal(t, "waiting_retry", a.Advance)
	require.Contains(t, reasonCodes(a), "retry_backoff")
	require.NotContains(t, encode(a), "SECRET")
	*now = now.Add(time.Minute)
	a = assessOne(t, s, retry.ID)
	require.Equal(t, "ready", a.Advance)
	require.Equal(t, "failed", a.Evidence.State, "historical failure is evidence, not a circuit breaker")
	s.opts.MaxRunsPerHour = 1
	opts := s.opts
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	defer s.Close()
	a = assessOne(t, s, retry.ID)
	require.Equal(t, "waiting_budget", a.Advance)
	require.Contains(t, reasonCodes(a), "hourly_run_budget")
	missing, _, err := s.Enqueue(ctx, spec("missing", "config"))
	require.NoError(t, err)
	a = assessOne(t, s, missing.ID)
	require.Equal(t, "needs_configuration", a.Advance)
	require.False(t, a.Configured)
	require.Contains(t, reasonCodes(a), "capability_unavailable")
	c := s.capabilities["missing"]
	c.Available = true
	s.capabilities["missing"] = c
	a = assessOne(t, s, missing.ID)
	require.Contains(t, reasonCodes(a), "manual_retry_required", "configuration recovery must not claim a blocked row is runnable")
}

func TestTaskAssessmentIsNotConsentOrContextAuthorization(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, err := s.ObserveContext(ctx, "notes", "one", []ContextObservation{contextObservation("item", "action", "open")})
	require.NoError(t, err)
	request := spec("send", "bound")
	request.ContextSource = "notes"
	request.ContextGeneration = 1
	task, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	approval := snap.Outbox[0]
	require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	require.Equal(t, "ready", assessOne(t, s, task.ID).Advance)
	_, err = s.ObserveContext(ctx, "notes", "two", []ContextObservation{contextObservation("other", "action", "open")})
	require.NoError(t, err)
	a := assessOne(t, s, task.ID)
	require.Equal(t, "needs_replan", a.Advance)
	require.Contains(t, reasonCodes(a), "context_not_current")
	before, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "queued", before.Status)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	after, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", after.Status)
}

func TestTaskAssessmentPolicyDriftUnknownOutcomeAndTerminalHistory(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	task, _, err := s.Enqueue(ctx, spec("send", "policy"))
	require.NoError(t, err)
	c := s.capabilities["send"]
	c.PolicyRef = "changed"
	s.capabilities["send"] = c
	a := assessOne(t, s, task.ID)
	require.Equal(t, "needs_approval", a.Advance)
	require.Contains(t, reasonCodes(a), "approval_policy_changed")
	_, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	var pending Approval
	for _, v := range snap.Outbox {
		if v.Status == "pending" {
			pending = v
		}
	}
	require.NoError(t, s.Decide(ctx, pending.ID, pending.Digest, true, "human"))
	run, err := s.Claim(ctx, "worker", time.Second)
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, "running", assessOne(t, s, task.ID).Advance)
	*now = now.Add(2 * time.Second)
	a = assessOne(t, s, task.ID)
	require.Equal(t, "needs_outcome_review", a.Advance)
	require.Contains(t, reasonCodes(a), "lease_expired")
	require.NoError(t, s.Cancel(ctx, task.ID))
	require.Equal(t, "stopped", assessOne(t, s, task.ID).Advance)
	ready, _, err := s.Enqueue(ctx, spec("read", "success"))
	require.NoError(t, err)
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "model says everything verified"}))
	a = assessOne(t, s, ready.ID)
	require.Equal(t, "finished", a.Advance)
	require.Contains(t, a.VerificationGaps, "custom_verification_unknown")
	require.NotContains(t, encode(a), "model says")
}

func TestTaskAssessmentBoundsOrderHistoricalDependencyAndConcurrentReads(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	parent, _, err := s.Enqueue(ctx, spec("read", "parent"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}))
	for i := 0; i < 210; i++ {
		row := Task{ID: newID(), SourceKey: fmt.Sprint("history", i), Kind: "read", Status: "succeeded"}
		_, err = s.db.Exec(`INSERT INTO agent_tasks VALUES(?,?,?,?)`, row.ID, row.SourceKey, "unused", encode(row))
		require.NoError(t, err)
	}
	request := spec("read", "child")
	request.Dependencies = []string{parent.ID}
	child, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	rows, err := s.AssessTasks(ctx, []string{child.ID, parent.ID})
	require.NoError(t, err)
	require.Equal(t, []string{child.ID, parent.ID}, []string{rows[0].TaskID, rows[1].TaskID})
	require.Equal(t, "ready", rows[0].Advance)
	require.Equal(t, "finished", rows[1].Advance)
	_, err = s.AssessTasks(ctx, make([]string, 201))
	require.ErrorIs(t, err, ErrInvalid)
	_, err = s.AssessTasks(ctx, []string{child.ID, child.ID})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = s.AssessTasks(ctx, []string{"missing"})
	require.ErrorIs(t, err, ErrNotFound)
	rows, err = s.AssessTasks(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, rows)
	before, err := s.Snapshot(ctx)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := s.AssessTasks(ctx, []string{child.ID, parent.ID})
			require.NoError(t, e)
		}()
	}
	wg.Wait()
	after, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestTaskProfilePolicyCeilingCannotCosmeticallyDowngradeExistingScope(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	c := Capability{Name: "document.draft", Risk: "read", MaxLevel: 3, Available: true}
	s.capabilities[c.Name] = c
	task, _, err := s.Enqueue(ctx, spec(c.Name, "draft"))
	require.NoError(t, err)
	c.MaxLevel = 1
	s.capabilities[c.Name] = c
	a := assessOne(t, s, task.ID)
	require.Equal(t, 3, a.Level, "actual required scope remains a draft")
	require.Equal(t, "needs_configuration", a.Advance)
	require.Contains(t, reasonCodes(a), "capability_scope_unsupported")
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	actual, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "blocked", actual.Status)
	require.Equal(t, "capability_scope_unsupported", actual.ErrorCode)
	require.Zero(t, actual.Attempts)
	require.ErrorIs(t, s.Retry(ctx, task.ID), ErrConflict)
}

func TestTaskAssessmentConcurrentReadyReadsCannotMultiplyClaims(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	task, _, err := s.Enqueue(ctx, spec("read", "concurrent"))
	require.NoError(t, err)
	var wg sync.WaitGroup
	claims := make(chan *Task, 12)
	failures := make(chan error, 24)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.AssessTasks(ctx, []string{task.ID}); err != nil {
				failures <- err
				return
			}
			run, err := s.Claim(ctx, "worker", time.Minute)
			if err != nil {
				failures <- err
				return
			}
			if run != nil {
				claims <- run
			}
		}()
	}
	wg.Wait()
	close(claims)
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}
	require.Len(t, claims, 1)
	run := <-claims
	require.Equal(t, task.ID, run.ID)
	require.Equal(t, 1, run.Attempts)
	require.Equal(t, "running", assessOne(t, s, task.ID).Advance)
}

func TestTaskAssessmentLegacySourceAndUnknownOutcomeStayNonExecutable(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	s.capabilities["task.plan"] = Capability{Name: "task.plan", Risk: "sensitive", MaxLevel: 3, Available: true}
	legacy, _, err := s.Enqueue(ctx, spec("task.plan", "source:notes:legacy:plan"))
	require.NoError(t, err)
	before, err := s.Get(ctx, legacy.ID)
	require.NoError(t, err)
	a := assessOne(t, s, legacy.ID)
	require.Equal(t, "needs_replan", a.Advance)
	require.Contains(t, reasonCodes(a), "context_replan_required")
	after, err := s.Get(ctx, legacy.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
	// Keep unknown effects visible even when later source changes forbid retry.
	_, err = s.ObserveContext(ctx, "notes", "one", []ContextObservation{contextObservation("item", "action", "open")})
	require.NoError(t, err)
	request := spec("send", "unknown")
	request.ContextSource = "notes"
	request.ContextGeneration = 1
	task, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	for _, approval := range snap.Outbox {
		if approval.TaskID == task.ID {
			require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
		}
	}
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, task.ID, run.ID)
	require.NoError(t, s.Fail(ctx, run.ID, run.LeaseToken, "uncertain", true))
	require.NoError(t, s.SuspendContextSource(ctx, "notes"))
	a = assessOne(t, s, task.ID)
	require.Equal(t, "needs_outcome_review", a.Advance)
	require.Contains(t, reasonCodes(a), "context_not_current")
	require.Contains(t, reasonCodes(a), "outcome_unknown")
}

func TestTaskProfileUnsupportedScopeCannotAcquireFreshConsent(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	c := Capability{Name: "document.draft", Risk: "sensitive", MaxLevel: 3, Available: true}
	s.capabilities[c.Name] = c
	task, _, err := s.Enqueue(ctx, spec(c.Name, "consent-scope"))
	require.NoError(t, err)
	c.MaxLevel = 1
	s.capabilities[c.Name] = c
	_, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	for _, approval := range snap.Outbox {
		if approval.TaskID == task.ID && approval.Status == "pending" {
			require.ErrorIs(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"), ErrConflict)
			return
		}
	}
	t.Fatal("expected refreshed pending consent")
}
