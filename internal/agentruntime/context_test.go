package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
)

func TestContextTracksCompletionMissingAndRetiredSources(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "context.md")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e.Tools.Config.Sources = []Source{{Name: "selected", Path: path, Priority: 40}}
	e.Now = func() time.Time { return time.Date(2026, 11, 7, 12, 0, 0, 0, time.FixedZone("local", 8*3600)) }
	write("## Goals\n- Publish a synthetic guide\n## Preferences\n- Keep drafts concise\n- [ ] Restore backup due:2026-11-06 priority:high\n- [ ] Call fictional contact\n")
	if err := e.Perceive(ctx); err != nil {
		t.Fatal(err)
	}
	snap := mustSnapshot(t, s)
	if len(snap.Context) != 4 {
		t.Fatalf("want4 context items: %+v", snap.Context)
	}
	if snap.Context[0].Text != "Restore backup" || snap.Context[0].Priority != 90 {
		t.Fatalf("priority %+v", snap.Context[0])
	}
	write("- [x] Restore backup due:2026-11-06 priority:high\n")
	if err := e.Perceive(ctx); err != nil {
		t.Fatal(err)
	}
	snap = mustSnapshot(t, s)
	for _, item := range snap.Context {
		if item.Text == "Restore backup" {
			if item.State != "completed" || !item.Present {
				t.Fatal(item)
			}
		} else if item.State != "not_observed" {
			t.Fatal(item)
		}
	}
	e.Tools.Config.Sources = nil
	if err := e.Perceive(ctx); err != nil {
		t.Fatal(err)
	}
	for _, item := range mustSnapshot(t, s).Context {
		if item.Present {
			t.Fatal("retired source remains current")
		}
	}
}

func TestSourcePlansBindContextPriorityAndRevokeOldConsent(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	s.Close()
	e.Tools.Config.NodePath = "/bin/true"
	e.Tools.Config.AdapterPath = "/unused"
	e.Tools.Config.ModelEnvFile = "/unused"
	e.Tools.Config.ModelPlans = true
	e.Tools.Config.ModelDataPolicy = "approval"
	var err error
	s, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	e.Now = func() time.Time { return time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC) }
	source := Source{Name: "private-explicit", Priority: 40}
	observe := func(text string) {
		t.Helper()
		if err := e.observeSource(ctx, source, text); err != nil {
			t.Fatal(err)
		}
	}
	text := "- [ ] Draft synthetic brief due:2026-11-06 priority:high"
	observe(text)
	if _, err = e.Tick(ctx, "source-worker"); err != nil {
		t.Fatal(err)
	}
	// Claim reconciles dependency-ready consent without invoking the configured model.
	if task, err := s.Claim(ctx, "model-worker", time.Minute); err != nil || task != nil {
		t.Fatalf("model bypass %+v %v", task, err)
	}
	snap := mustSnapshot(t, s)
	var first agentcore.Task
	for _, task := range snap.Tasks {
		if task.Kind == "task.plan" {
			first = task
		}
	}
	if first.Priority != 90 || first.Status != "waiting_approval" {
		t.Fatalf("plan %+v", first)
	}
	var input TextInput
	if json.Unmarshal(first.Input, &input) != nil || len(input.Text) <= len(text) {
		t.Fatal("missing planning evidence")
	}
	observe("- [x] Draft synthetic brief due:2026-11-06 priority:high")
	old, err := s.Get(ctx, first.ID)
	if err != nil || old.Status != "cancelled" {
		t.Fatalf("stale plan remained active %+v %v", old, err)
	}
	observe(text)
	count := 0
	for _, task := range mustSnapshot(t, s).Tasks {
		if task.Kind == "task.plan" {
			count++
			if task.ID != first.ID && task.Status == "cancelled" {
				t.Fatal("reopened item reused cancelled plan")
			}
		}
	}
	if count != 2 {
		t.Fatalf("reopened item needs fresh plan, got%d", count)
	}
	observe(text)
	n := 0
	for _, task := range mustSnapshot(t, s).Tasks {
		if task.Kind == "task.plan" {
			n++
		}
	}
	if n != 2 {
		t.Fatal("duplicate observation generated plan")
	}
}

func TestRemovingSourceRevokesOnlyGeneratedUnstartedPlan(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	// Model capability remains unavailable; the generated plan is blocked rather than executed.
	generated, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "task.plan", Title: "Generated", SourceKey: contextPlanPrefix("removed") + "1:hash", Input: json.RawMessage(`{"text":"Synthetic"}`)})
	if err != nil {
		t.Fatal(err)
	}
	manual, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "task.plan", Title: "Manual", SourceKey: "manual:test", Input: json.RawMessage(`{"text":"Synthetic"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Perceive(ctx); err != nil {
		t.Fatal(err)
	}
	g, _ := s.Get(ctx, generated.ID)
	m, _ := s.Get(ctx, manual.ID)
	if g.Status != "cancelled" || m.Status != "blocked" {
		t.Fatalf("retirement scope generated=%s manual=%s", g.Status, m.Status)
	}
}

func TestDigestUsesEvidenceParserInsteadOfCodeExamples(t *testing.T) {
	e, _ := runtimeFixture(t)
	raw, _ := json.Marshal(TextInput{Text: "```md\n- [ ] Example only\n```\n* [ ] Real action\n- [ ] Contradiction\n- [x] Contradiction\n"})
	result, err := e.Tools.Execute(context.Background(), "context.digest", raw)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Todos []string `json:"todos"`
	}
	if json.Unmarshal(result.Data, &data) != nil || len(data.Todos) != 1 || data.Todos[0] != "- [ ] Real action" {
		t.Fatalf("inferred todo %+v", data.Todos)
	}
}

func TestModelGeneratedWebRequestWaitsForItsOwnApproval(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	s.Close()
	e.Tools.Config.ModelPlans = true
	e.Tools.Config.ResearchHosts = []string{"example.com"}
	e.Tools.Config.NodePath = "/bin/true"
	e.Tools.Config.AdapterPath = "/unused"
	e.Tools.Config.ModelEnvFile = "/unused"
	var err error
	s, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	parent, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "task.plan", Title: "Synthetic plan", SourceKey: "synthetic-network-plan", Input: json.RawMessage(`{"text":"Synthetic research"}`)})
	if err != nil {
		t.Fatal(err)
	}
	proposal := ModelOutput{Summary: "research", Text: "research", Plan: []PlanStep{{ID: "web", Title: "Read candidate", Kind: "research.fetch", Input: json.RawMessage(`{"url":"https://example.com/path?context=synthetic-private-marker"}`)}}}
	body, _ := json.Marshal(proposal)
	dir := filepath.Join(e.Tools.Config.DataDir, "plans")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, parent.ID+".json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	if ran, err := e.Tick(ctx, "planner"); err != nil || !ran {
		t.Fatalf("planner %v %v", ran, err)
	}
	// This Claim must prepare exact-URL consent, not hand a network task to a worker.
	if task, err := s.Claim(ctx, "network", time.Minute); err != nil || task != nil {
		t.Fatalf("unapproved egress %+v %v", task, err)
	}
	snap := mustSnapshot(t, s)
	found := false
	for _, task := range snap.Tasks {
		if task.Kind == "research.fetch" {
			found = true
			if task.Status != "waiting_approval" || !task.RequireApproval || task.Attempts != 0 {
				t.Fatal(task)
			}
		}
	}
	if !found {
		t.Fatal("missing generated web task")
	}
}

func TestUnreadableAndInvalidContextSuspendOldWork(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "context.md")
	source := Source{Name: "selected", Path: path, Priority: 20}
	e.Tools.Config.Sources = []Source{source}
	if err := os.WriteFile(path, []byte("- [ ] Real action"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.Perceive(ctx); err != nil {
		t.Fatal(err)
	}
	gen, err := s.ContextGeneration(ctx, source.Name)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Old context", SourceKey: "old-context-work", Input: json.RawMessage(`{"text":"Synthetic"}`), ContextSource: source.Name, ContextGeneration: gen, Priority: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = e.Perceive(ctx); err == nil {
		t.Fatal("missing read error")
	}
	if _, err = s.Claim(ctx, "test", time.Minute); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, old.ID)
	if got.Status != "cancelled" || got.Attempts != 0 {
		t.Fatal(got)
	}
	for _, item := range mustSnapshot(t, s).Context {
		if item.Present || item.State == "completed" {
			t.Fatal(item)
		}
	}
	if err = e.observeSource(ctx, source, "- [ ] Real action"); err != nil {
		t.Fatal(err)
	}
	restored, _ := s.ContextGeneration(ctx, source.Name)
	if restored <= gen {
		t.Fatal("reactivation reused old generation")
	}
	if err = e.observeSource(ctx, source, "- [ ] Real action due:invalid"); err == nil {
		t.Fatal("invalid annotation accepted")
	}
	for _, item := range mustSnapshot(t, s).Context {
		if item.Present {
			t.Fatal("parse error left source active")
		}
	}
}

func TestStartupRetiresSourcesBeforeWorkersClaim(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	if err := e.observeSource(ctx, Source{Name: "removed", Priority: 10}, "- [ ] Synthetic action"); err != nil {
		t.Fatal(err)
	}
	gen, _ := s.ContextGeneration(ctx, "removed")
	task, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Do not run stale work", SourceKey: "startup-fence", Input: json.RawMessage(`{"text":"Synthetic"}`), ContextSource: "removed", ContextGeneration: gen, Priority: 100})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { e.Run(runCtx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := s.Get(ctx, task.ID)
		if got.Status == "cancelled" {
			if got.Attempts != 0 {
				t.Fatal("stale worker ran")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("startup did not revoke retired source")
}

func TestUnstructuredPlanningRequiresExplicitSourceOption(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	e.Tools.Config.ModelPlans = true
	source := Source{Name: "examples", Priority: 30}
	text := "```md\n- [ ] Example only\n```"
	if err := e.observeSource(ctx, source, text); err != nil {
		t.Fatal(err)
	}
	for _, task := range mustSnapshot(t, s).Tasks {
		if task.Kind == "task.plan" {
			t.Fatal("code example generated a plan")
		}
	}
	source.PlanUnstructured = true
	if err := e.observeSource(ctx, source, text); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, task := range mustSnapshot(t, s).Tasks {
		if task.Kind == "task.plan" {
			n++
		}
	}
	if n != 1 {
		t.Fatal("explicit unstructured planning ignored")
	}
}
