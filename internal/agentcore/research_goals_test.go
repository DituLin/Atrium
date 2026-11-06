package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"sync"
	"testing"
	"time"
)

func TestResearchHostOnlyAdmission(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	s.capabilities["public.research.plan"] = Capability{Name: "public.research.plan", Risk: "read", MaxLevel: 2, Available: true}
	_, _, err := s.Enqueue(ctx, spec("public.research.plan", "injected"))
	require.ErrorIs(t, err, ErrInvalid)
	_, _, err = s.Enqueue(ctx, spec("read", "research:forged:0:plan"))
	require.ErrorIs(t, err, ErrInvalid)
}

func researchFixtureCore(t *testing.T, sensitive bool) (*Store, *time.Time, string, ResearchGoal, PublicMonitorCycle) {
	t.Helper()
	s, now, path := monitorStore(t)
	for _, kind := range []string{"public.research.plan", "public.research.analyze", "public.research.synthesize", "public.research.verify", "delivery.review"} {
		risk := "read"
		level := 3
		if kind == "public.research.plan" {
			level = 2
		}
		if sensitive && kind != "public.research.verify" {
			risk = "sensitive"
		}
		if kind == "delivery.review" {
			risk = "sensitive"
			level = 4
		}
		c := Capability{Name: kind, Risk: risk, MaxLevel: level, Available: true, PolicyRef: "synthetic-v1"}
		s.capabilities[kind] = c
		s.opts.Capabilities = append(s.opts.Capabilities, c)
	}
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, s)
	c, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	id, a, p := monitorCompleteCycle(t, s, c, "v1")
	require.NoError(t, s.AcceptPublicMonitorCycle(ctx, c.ID, id, a, p))
	c, err = s.GetPublicMonitorCycle(ctx, c.ID)
	require.NoError(t, err)
	g := ResearchGoalSpec{ID: "synthetic_research", Title: "Synthetic research", MonitorID: m.ID, Objective: "Compare public package metadata only", Profile: ResearchProfile, Priority: 60}
	require.NoError(t, s.SyncResearchGoals(ctx, []ResearchGoalSpec{g}))
	goals, err := s.ResearchGoals(ctx)
	require.NoError(t, err)
	return s, now, path, goals[0], c
}
func beginResearchCore(t *testing.T, s *Store, g ResearchGoal, c PublicMonitorCycle) ResearchRun {
	t.Helper()
	r, e := s.BeginResearchRun(context.Background(), g.ID, g.Generation, c.ID)
	require.NoError(t, e)
	require.NotEmpty(t, r.ID)
	return r
}
func enqueueResearchCore(t *testing.T, s *Store, r ResearchRun, slot string, round int) Task {
	t.Helper()
	task, replay, e := s.EnqueueResearchTask(context.Background(), r.ID, slot, round, TaskSpec{Title: "Synthetic " + slot})
	require.NoError(t, e)
	require.False(t, replay)
	return task
}
func approveResearchCore(t *testing.T, s *Store, task Task) {
	t.Helper()
	task, e := s.Get(context.Background(), task.ID)
	require.NoError(t, e)
	if task.Status == "waiting_approval" {
		snap, e := s.Snapshot(context.Background())
		require.NoError(t, e)
		for _, a := range snap.Outbox {
			if a.ID == task.ApprovalID {
				require.NoError(t, s.Decide(context.Background(), a.ID, a.Digest, true, "synthetic"))
				return
			}
		}
		t.Fatal("missing approval")
	}
}
func finishResearchCore(t *testing.T, s *Store, task Task, result Result) {
	t.Helper()
	approveResearchCore(t, s, task)
	active, e := s.Claim(context.Background(), "synthetic-research", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, active)
	require.Equal(t, task.ID, active.ID)
	require.NoError(t, s.Complete(context.Background(), active.ID, active.LeaseToken, result))
}
func TestResearchLifecycleAtomicBindingPauseAndRestart(t *testing.T) {
	s, _, path, g, c := researchFixtureCore(t, true)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	task := enqueueResearchCore(t, s, r, "plan", 0)
	require.Equal(t, 1, task.MaxAttempts)
	require.Len(t, task.Dependencies, 3)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	require.Len(t, snap.Outbox, 1)
	a := snap.Outbox[0]
	var payload map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(a.Payload, &payload))
	require.Contains(t, string(payload["research"]), g.Objective, "approval must display exact objective and source scope")
	replay, yes, e := s.EnqueueResearchTask(ctx, r.ID, "plan", 0, TaskSpec{Title: "Synthetic plan"})
	require.NoError(t, e)
	require.True(t, yes)
	require.Equal(t, task.ID, replay.ID)
	require.NoError(t, s.PauseResearchGoal(ctx, g.ID, g.Generation))
	require.ErrorIs(t, s.Decide(ctx, a.ID, a.Digest, true, "synthetic"), ErrConflict)
	active, e := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, e)
	require.Nil(t, active)
	require.ErrorIs(t, s.Retry(ctx, task.ID), ErrConflict)
	require.NoError(t, s.Close())
	s2, e := Open(path, s.opts)
	require.NoError(t, e)
	defer s2.Close()
	goals, e := s2.ResearchGoals(ctx)
	require.NoError(t, e)
	require.Equal(t, "paused", goals[0].State)
	require.NoError(t, s2.SyncResearchGoals(ctx, []ResearchGoalSpec{g.ResearchGoalSpec}))
	goals, e = s2.ResearchGoals(ctx)
	require.NoError(t, e)
	require.Equal(t, "paused", goals[0].State)
	require.NoError(t, s2.ResumeResearchGoal(ctx, g.ID, goals[0].Generation))
	goals, e = s2.ResearchGoals(ctx)
	require.NoError(t, e)
	next := beginResearchCore(t, s2, goals[0], c)
	require.NotEqual(t, r.ID, next.ID)
}
func TestResearchLateCompletionAndPolicyFence(t *testing.T) {
	for _, change := range []string{"pause", "policy", "monitor"} {
		t.Run(change, func(t *testing.T) {
			s, _, _, g, c := researchFixtureCore(t, false)
			ctx := context.Background()
			r := beginResearchCore(t, s, g, c)
			task := enqueueResearchCore(t, s, r, "plan", 0)
			active, e := s.Claim(ctx, "w", time.Minute)
			require.NoError(t, e)
			require.NotNil(t, active)
			switch change {
			case "pause":
				require.NoError(t, s.PauseResearchGoal(ctx, g.ID, g.Generation))
			case "policy":
				v := s.capabilities["public.research.synthesize"]
				v.PolicyRef = "new"
				s.capabilities[v.Name] = v
			case "monitor":
				m := onlyMonitor(t, s)
				require.NoError(t, s.PausePublicMonitor(ctx, m.ID, m.Generation))
			}
			require.ErrorIs(t, s.Complete(ctx, task.ID, active.LeaseToken, Result{Summary: "late"}), ErrConflict)
			require.Error(t, s.ResearchTaskCurrent(ctx, task.ID))
			saved, e := s.Get(ctx, task.ID)
			require.NoError(t, e)
			require.NotEqual(t, "succeeded", saved.Status)
		})
	}
}
func TestResearchEnqueueRollbackAndForgedDependencies(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, false)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	_, _, e := s.EnqueueResearchTask(ctx, r.ID, "plan", 0, TaskSpec{Title: "forged", Dependencies: []string{"arbitrary"}})
	require.ErrorIs(t, e, ErrInvalid)
	_, e = s.db.Exec(`CREATE TRIGGER research_fail_binding BEFORE INSERT ON agent_research_tasks BEGIN SELECT RAISE(ABORT,'synthetic rollback');END`)
	require.NoError(t, e)
	_, _, e = s.EnqueueResearchTask(ctx, r.ID, "plan", 0, TaskSpec{Title: "rollback"})
	require.Error(t, e)
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_tasks WHERE source_key LIKE 'research:%'`).Scan(&count))
	require.Zero(t, count)
}
func TestResearchDeliveryRequiresSuccessfulRunAndConsumedApproval(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, false)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	plan := enqueueResearchCore(t, s, r, "plan", 0)
	finishResearchCore(t, s, plan, Result{Summary: "plan"})
	require.NoError(t, s.ReconcileResearchRun(ctx, r.ID))
	r, _ = s.GetResearchRun(ctx, r.ID)
	for _, ev := range r.Evidence {
		task := enqueueResearchCore(t, s, r, "analyze:"+ev.SourceID, 0)
		finishResearchCore(t, s, task, Result{Summary: "analysis"})
	}
	require.NoError(t, s.ReconcileResearchRun(ctx, r.ID))
	r, _ = s.GetResearchRun(ctx, r.ID)
	syn := enqueueResearchCore(t, s, r, "synthesize", 0)
	require.Len(t, syn.Dependencies, 4)
	finishResearchCore(t, s, syn, Result{Summary: "synthesis"})
	require.NoError(t, s.ReconcileResearchRun(ctx, r.ID))
	r, _ = s.GetResearchRun(ctx, r.ID)
	verify := enqueueResearchCore(t, s, r, "verify", 0)
	proof := ResearchValidation{Schema: 1, GoalID: g.ID, ResearchRunID: r.ID, Round: 0, Verification: "evidence_consistent", Issues: []ResearchIssue{}}
	raw := json.RawMessage(encode(proof))
	arts := []Artifact{monitorArtifact(string(raw), "application/json"), monitorArtifact("Synthetic verified fields", "text/markdown")}
	finishResearchCore(t, s, verify, Result{Summary: "Evidence consistent", Data: raw, Artifacts: arts})

	// Caller assertions cannot substitute for the recorded successful attempt.
	var originalRun string
	require.NoError(t, s.db.QueryRow(`SELECT body FROM agent_runs WHERE id=(SELECT json_extract(body,'$.run_id') FROM agent_tasks WHERE id=?)`, verify.ID).Scan(&originalRun))
	var attempt Run
	require.NoError(t, json.Unmarshal([]byte(originalRun), &attempt))
	attempt.Status = "failed"
	_, e := s.db.Exec(`UPDATE agent_runs SET body=? WHERE id=?`, encode(attempt), attempt.ID)
	require.NoError(t, e)
	require.ErrorIs(t, s.AcceptResearchValidation(ctx, r.ID, verify.ID, proof), ErrInvalid)
	_, e = s.db.Exec(`UPDATE agent_runs SET body=? WHERE id=?`, originalRun, attempt.ID)
	require.NoError(t, e)
	forged := proof
	forged.GoalID = "other_goal"
	require.ErrorIs(t, s.AcceptResearchValidation(ctx, r.ID, verify.ID, forged), ErrInvalid)
	require.NoError(t, s.AcceptResearchValidation(ctx, r.ID, verify.ID, proof))
	input := json.RawMessage(encode(map[string]any{"artifact": arts[0], "artifacts": arts, "note": "Synthetic local review"}))
	delivery, _, e := s.EnqueueResearchTask(ctx, r.ID, "delivery", 0, TaskSpec{Title: "Review", Input: input})
	require.NoError(t, e)
	require.Error(t, s.AcceptResearchDelivery(ctx, r.ID, delivery.ID))
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	var deliveryApproval Approval
	for _, approval := range snap.Outbox {
		if approval.ID == delivery.ApprovalID {
			deliveryApproval = approval
		}
	}
	finishResearchCore(t, s, delivery, Result{Summary: "Local delivery receipt", Data: json.RawMessage(`{"delivered":true}`)})
	require.NoError(t, s.AcceptResearchDelivery(ctx, r.ID, delivery.ID))
	r, e = s.GetResearchRun(ctx, r.ID)
	require.NoError(t, e)
	require.Equal(t, "delivered", r.State)
	require.ErrorIs(t, s.Decide(ctx, deliveryApproval.ID, deliveryApproval.Digest, true, "old delivery replay"), ErrConflict)
	deliveredTask, e := s.Get(ctx, delivery.ID)
	require.NoError(t, e)
	require.Equal(t, "succeeded", deliveredTask.Status)
	goals, e := s.ResearchGoals(ctx)
	require.NoError(t, e)
	require.Equal(t, "active", goals[0].State)
	require.Equal(t, r.ID, goals[0].LastDeliveredRunID)
}

func nextResearchCycle(t *testing.T, s *Store, now *time.Time, tag string) PublicMonitorCycle {
	t.Helper()
	ctx := context.Background()
	*now = now.Add(301 * time.Second)
	m := onlyMonitor(t, s)
	c, e := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, e)
	id, a, p := monitorCompleteCycle(t, s, c, tag)
	require.NoError(t, s.AcceptPublicMonitorCycle(ctx, c.ID, id, a, p))
	c, e = s.GetPublicMonitorCycle(ctx, c.ID)
	require.NoError(t, e)
	return c
}
func TestResearchUnchangedEvidenceCursorAndABA(t *testing.T) {
	s, now, _, g, c := researchFixtureCore(t, true)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	task := enqueueResearchCore(t, s, r, "plan", 0)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	oldApproval := snap.Outbox[0]
	same := nextResearchCycle(t, s, now, "v1")
	again := beginResearchCore(t, s, g, same)
	require.Equal(t, r.ID, again.ID)
	require.NoError(t, s.ResearchTaskCurrent(ctx, task.ID))
	goals, e := s.ResearchGoals(ctx)
	require.NoError(t, e)
	require.Equal(t, same.ID, goals[0].LastConsideredCycleID)
	changed := nextResearchCycle(t, s, now, "v2")
	require.ErrorIs(t, s.ResearchTaskCurrent(ctx, task.ID), ErrConflict)
	require.ErrorIs(t, s.Decide(ctx, oldApproval.ID, oldApproval.Digest, true, "synthetic"), ErrConflict)
	next := beginResearchCore(t, s, g, changed)
	require.NotEqual(t, r.ID, next.ID)
	back := nextResearchCycle(t, s, now, "v1")
	third := beginResearchCore(t, s, g, back)
	require.NotEqual(t, r.ID, third.ID)
	require.NotEqual(t, next.ID, third.ID)
	require.Equal(t, r.EvidenceDigest, third.EvidenceDigest)
	old, e := s.GetResearchRun(ctx, r.ID)
	require.NoError(t, e)
	require.Equal(t, "superseded", old.State)
}
func TestResearchConcurrentAtomicEnqueueAndPauseDecision(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, true)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	var wg sync.WaitGroup
	ids := make(chan string, 12)
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, _, e := s.EnqueueResearchTask(ctx, r.ID, "plan", 0, TaskSpec{Title: "Synthetic shared plan"})
			ids <- task.ID
			errs <- e
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}
	id := ""
	for got := range ids {
		if id == "" {
			id = got
		}
		require.Equal(t, id, got)
	}
	saved, e := s.GetResearchRun(ctx, r.ID)
	require.NoError(t, e)
	require.Len(t, saved.Tasks, 1)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	require.Len(t, snap.Outbox, 1)
	a := snap.Outbox[0]
	wg.Add(2)
	go func() { defer wg.Done(); _ = s.Decide(ctx, a.ID, a.Digest, true, "synthetic") }()
	go func() { defer wg.Done(); require.NoError(t, s.PauseResearchGoal(ctx, g.ID, g.Generation)) }()
	wg.Wait()
	task, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, task)
	savedTask, e := s.Get(ctx, id)
	require.NoError(t, e)
	require.Zero(t, savedTask.Attempts)
}
func TestResearchMigrationOldSchemaThreeAndPreservedHistory(t *testing.T) {
	s, _, path := monitorStore(t)
	ctx := context.Background()
	original, _, e := s.Enqueue(ctx, spec("read", "legacy-research-migration"))
	require.NoError(t, e)
	for _, name := range []string{"agent_research_tasks", "agent_research_runs", "agent_research_goals"} {
		_, e = s.db.Exec("DROP TABLE " + name)
		require.NoError(t, e)
	}
	require.NoError(t, s.Close())
	s2, e := Open(path, s.opts)
	require.NoError(t, e)
	defer s2.Close()
	goals, e := s2.ResearchGoals(ctx)
	require.NoError(t, e)
	require.Empty(t, goals)
	task, e := s2.Get(ctx, original.ID)
	require.NoError(t, e)
	require.Equal(t, original, task)
	claimed, e := s2.Claim(ctx, "legacy", time.Minute)
	require.NoError(t, e)
	require.Equal(t, original.ID, claimed.ID)
	var version int
	require.NoError(t, s2.db.QueryRow(`SELECT version FROM agent_meta`).Scan(&version))
	require.Equal(t, 3, version)
}
func TestResearchRetentionProtectsMonitorEvidenceAndTaskHistory(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, false)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	task := enqueueResearchCore(t, s, r, "plan", 0)
	require.NoError(t, s.Cancel(ctx, task.ID))
	require.NoError(t, s.ReconcileResearchRun(ctx, r.ID))
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		goal, e := researchGoal(ctx, tx, g.ID)
		if e != nil {
			return e
		}
		goal.CurrentRunID = ""
		if e = saveResearchGoal(ctx, tx, goal); e != nil {
			return e
		}
		for i := 0; i < 40; i++ {
			copy := r
			copy.ID = newID()
			copy.State = "failed"
			copy.FinishedAt = &now
			if e = saveResearchRun(ctx, tx, copy); e != nil {
				return e
			}
		}

		// Move the monitor cursor away: the old cycle is now protected solely
		// by retained research evidence, not by LastAcceptedCycleID.
		latest := c
		latest.ID = newID()
		if e = savePublicCycle(ctx, tx, latest); e != nil {
			return e
		}
		monitor, e := readPublicMonitor(ctx, tx, c.MonitorID)
		if e != nil {
			return e
		}
		monitor.LastAcceptedCycleID = latest.ID
		if e = savePublicMonitor(ctx, tx, monitor); e != nil {
			return e
		}
		for i := 0; i < 140; i++ {
			copy := c
			copy.ID = newID()
			copy.State = "failed"
			if e = savePublicCycle(ctx, tx, copy); e != nil {
				return e
			}
		}
		if e = pruneResearchRuns(ctx, tx); e != nil {
			return e
		}
		return prunePublicCycles(ctx, tx)
	}))
	runs, e := s.ResearchRuns(ctx, g.ID, "", 64)
	require.NoError(t, e)
	require.Equal(t, 32, len(runs))
	_, e = s.GetResearchRun(ctx, r.ID)
	require.ErrorIs(t, e, ErrNotFound)
	_, e = s.Get(ctx, task.ID)
	require.NoError(t, e)
	require.ErrorIs(t, s.Retry(ctx, task.ID), ErrConflict)
	_, e = s.GetPublicMonitorCycle(ctx, c.ID)
	require.NoError(t, e)
	var bad int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_research_runs r LEFT JOIN agent_public_monitor_cycles c ON c.id=r.monitor_cycle_id WHERE c.id IS NULL`).Scan(&bad))
	require.Zero(t, bad)
}
func TestResearchPersistentGoalCapacityAndPagination(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, false)
	ctx := context.Background()
	specs := []ResearchGoalSpec{}
	for i := 0; i < MaxResearchGoals; i++ {
		v := g.ResearchGoalSpec
		v.ID = fmt.Sprintf("goal_%02d", i)
		specs = append(specs, v)
	}
	require.ErrorIs(t, s.SyncResearchGoals(ctx, specs), ErrInvalid, "persistent IDs include retired original")
	require.NoError(t, s.SyncResearchGoals(ctx, specs[:MaxResearchGoals-1]))
	require.NoError(t, s.SyncResearchGoals(ctx, nil))
	v := g.ResearchGoalSpec
	v.ID = "one_more"
	require.ErrorIs(t, s.SyncResearchGoals(ctx, []ResearchGoalSpec{v}), ErrInvalid)
	_, e := s.ResearchRuns(ctx, "", "", 65)
	require.ErrorIs(t, e, ErrInvalid)
	_, e = s.ResearchRuns(ctx, "", "missing", 1)
	require.ErrorIs(t, e, ErrNotFound)
	_ = c
}
func TestResearchOldConsumedDecisionCannotRewriteCompletedHistory(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, true)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	task := enqueueResearchCore(t, s, r, "plan", 0)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	a := snap.Outbox[0]
	finishResearchCore(t, s, task, Result{Summary: "Bound plan"})
	require.NoError(t, s.ReconcileResearchRun(ctx, r.ID))
	require.ErrorIs(t, s.Decide(ctx, a.ID, a.Digest, true, "synthetic replay"), ErrConflict)
	saved, e := s.Get(ctx, task.ID)
	require.NoError(t, e)
	require.Equal(t, "succeeded", saved.Status)
	require.NoError(t, s.ReconcileResearchRun(ctx, r.ID))
	run, e := s.GetResearchRun(ctx, r.ID)
	require.NoError(t, e)
	require.Equal(t, "running", run.State)
	require.Equal(t, "analyze", run.Phase)
}
func TestResearchRetentionCountsProtectedOldDeliveryWithinLimit(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, false)
	ctx := context.Background()
	r := beginResearchCore(t, s, g, c)
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		goal, e := researchGoal(ctx, tx, g.ID)
		if e != nil {
			return e
		}
		goal.CurrentRunID = ""
		goal.LastDeliveredRunID = r.ID
		if e = saveResearchGoal(ctx, tx, goal); e != nil {
			return e
		}
		r.State = "delivered"
		r.FinishedAt = &now
		if e = saveResearchRun(ctx, tx, r); e != nil {
			return e
		}
		for i := 0; i < 40; i++ {
			copy := r
			copy.ID = newID()
			copy.State = "failed"
			if e = saveResearchRun(ctx, tx, copy); e != nil {
				return e
			}
		}
		return pruneResearchRuns(ctx, tx)
	}))
	runs, e := s.ResearchRuns(ctx, g.ID, "", 64)
	require.NoError(t, e)
	require.Equal(t, 32, len(runs))
	_, e = s.GetResearchRun(ctx, r.ID)
	require.NoError(t, e)
}
func TestResearchGlobalRetentionAndPageCursor(t *testing.T) {
	s, _, _, g, c := researchFixtureCore(t, false)
	ctx := context.Background()
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		for i := 0; i < 10; i++ {
			goal := g
			goal.ID = fmt.Sprintf("history_%02d", i)
			goal.CurrentRunID = ""
			goal.LastDeliveredRunID = ""
			if e := saveResearchGoal(ctx, tx, goal); e != nil {
				return e
			}
			for j := 0; j < 32; j++ {
				r := ResearchRun{ID: newID(), GoalID: goal.ID, MonitorCycleID: c.ID, State: "failed", CreatedAt: now, FinishedAt: &now}
				if e := saveResearchRun(ctx, tx, r); e != nil {
					return e
				}
			}
		}
		return pruneResearchRuns(ctx, tx)
	}))
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_research_runs`).Scan(&count))
	require.Equal(t, 256, count)
	seen := map[string]bool{}
	cursor := ""
	for {
		page, e := s.ResearchRuns(ctx, "", cursor, 64)
		require.NoError(t, e)
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			require.False(t, seen[r.ID])
			seen[r.ID] = true
		}
		cursor = page[len(page)-1].ID
	}
	require.Len(t, seen, 256)
	_, e := s.ResearchRuns(ctx, "wrong_goal", cursor, 1)
	require.ErrorIs(t, e, ErrInvalid)
}
