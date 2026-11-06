package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
)

func runtimeFixture(t *testing.T) (*Engine, *agentcore.Store) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{DataDir: dir, ModelDataPolicy: "operator-approved"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	s, err := agentcore.Open(filepath.Join(dir, "agent.db"), agentcore.Options{Capabilities: cfg.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &Engine{Store: s, Tools: &Tools{Config: cfg}}, s
}
func TestPerceptionDedupAndWorkerDelivery(t *testing.T) {
	e, s := runtimeFixture(t)
	source := filepath.Join(t.TempDir(), "context.md")
	if err := os.WriteFile(source, []byte("- [ ] Validate backups"), 0600); err != nil {
		t.Fatal(err)
	}
	e.Tools.Config.Sources = []Source{{Name: "project", Path: source, Priority: 70}}
	if err := e.Perceive(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := e.Perceive(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(context.Background())
	if err != nil || len(snap.Tasks) != 1 {
		t.Fatalf("dedup failed %+v %v", snap, err)
	}
	if ran, err := e.Tick(context.Background(), "test"); err != nil || !ran {
		t.Fatalf("tick %v %v", ran, err)
	}
	snap, err = s.Snapshot(context.Background())
	if err != nil || snap.Tasks[0].Status != "succeeded" || len(snap.Tasks[0].Result.Artifacts) != 1 {
		t.Fatalf("delivery failed %+v %v", snap.Tasks, err)
	}
}
func TestBudgetStopsBeforeClaim(t *testing.T) {
	e, s := runtimeFixture(t)
	e.Tools.Config.MaxTasksPerHour = 1
	s.Close()
	var err error
	s, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities(), MaxRunsPerHour: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	for _, title := range []string{"one", "two"} {
		_, _, err := s.Enqueue(context.Background(), agentcore.TaskSpec{Kind: "context.digest", Title: title, SourceKey: title, Input: json.RawMessage(`{"text":"context"}`)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Tick(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	if ran, err := e.Tick(context.Background(), "test"); err != nil || ran {
		t.Fatalf("budget bypass %v %v", ran, err)
	}
}
func TestRunCancellationReturns(t *testing.T) {
	e, _ := runtimeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown stuck")
	}
}
func TestPlanRejectsPermissionEscalationAndCycles(t *testing.T) {
	for _, p := range [][]PlanStep{
		{{ID: "a", Title: "bad", Kind: "shell", Input: json.RawMessage(`{}`)}},
		{{ID: "a", Title: "bad", Kind: "delivery.review", Input: json.RawMessage(`{}`)}},
		{{ID: "a", Title: "bad", Kind: "context.digest", Input: json.RawMessage(`{}`), Dependencies: []string{"a"}}},
	} {
		if validatePlan(p) == nil {
			t.Fatal("unsafe plan accepted")
		}
	}
}

func TestPlanCreatesGatedDependenciesAndReusesPersistedProposal(t *testing.T) {
	e, s := runtimeFixture(t)
	// A local fixed protocol fixture exercises the process boundary without spending model tokens.
	script := filepath.Join(t.TempDir(), "adapter.sh")
	payload := `{"text":"plan","summary":"two steps","plan":[{"id":"a","title":"Inspect context","kind":"context.digest","input":{"text":"- [ ] Restore test"},"dependencies":[]},{"id":"b","title":"Follow up","kind":"context.digest","input":{"text":"Summary"},"dependencies":["a"]}]}`
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s' '"+payload+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(e.Tools.Config.DataDir, "env.json")
	if err := os.WriteFile(env, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	e.Tools.Config.NodePath = "/bin/sh"
	e.Tools.Config.AdapterPath = script
	e.Tools.Config.ModelEnvFile = env
	e.Tools.Config.ModelPlans = true
	// Reopen with the now-configured trusted capability policy.
	s.Close()
	var err error
	s, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	parent, _, err := s.Enqueue(context.Background(), agentcore.TaskSpec{Kind: "task.plan", Title: "Plan", Input: json.RawMessage(`{"text":"Review synthetic context"}`), SourceKey: "plan-test"})
	if err != nil {
		t.Fatal(err)
	}
	if ran, err := e.Tick(context.Background(), "planner"); err != nil || !ran {
		t.Fatalf("plan %v %v", ran, err)
	}
	snap, err := s.Snapshot(context.Background())
	if err != nil || len(snap.Tasks) != 3 {
		t.Fatalf("plan tasks %v %v", len(snap.Tasks), err)
	}
	if _, err = e.Tick(context.Background(), "worker-a"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Tick(context.Background(), "worker-b"); err != nil {
		t.Fatal(err)
	}
	task, err := s.Get(context.Background(), parent.ID)
	if err != nil || task.Status != "succeeded" {
		t.Fatal("parent failed")
	}
	for _, task := range mustSnapshot(t, s).Tasks {
		if task.Status != "succeeded" {
			t.Fatalf("unfinished %s", task.Status)
		}
	}
}
func mustSnapshot(t *testing.T, s *agentcore.Store) agentcore.Snapshot {
	t.Helper()
	v, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDraftReceivesVerifiedDependencyEvidence(t *testing.T) {
	e, s := runtimeFixture(t)
	dep, _, err := s.Enqueue(context.Background(), agentcore.TaskSpec{Kind: "context.digest", Title: "Evidence", SourceKey: "evidence", Input: json.RawMessage(`{"text":"A grounded fact"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Tick(context.Background(), "worker"); err != nil {
		t.Fatal(err)
	}
	raw, err := e.prepareInput(context.Background(), agentcore.Task{Kind: "document.draft", Input: json.RawMessage(`{"text":"Write a summary"}`), Dependencies: []string{dep.ID}})
	if err != nil {
		t.Fatal(err)
	}
	var input TextInput
	if json.Unmarshal(raw, &input) != nil || !strings.Contains(input.Text, "A grounded fact") {
		t.Fatalf("missing verified evidence %s", raw)
	}
}
