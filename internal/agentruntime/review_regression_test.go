package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/DituLin/Atrium/internal/agentcore"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReviewHistoricalDraftStillGetsDelivery(t *testing.T) {
	e, s := runtimeFixture(t)
	s.Close()
	e.Tools.Config.NodePath = "/bin/true"
	e.Tools.Config.AdapterPath = "/unused"
	e.Tools.Config.ModelEnvFile = "/unused"
	var err error
	s, err = agentcore.Open(e.Tools.Config.DataDir+"/agent.db", agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	ctx := context.Background()
	draft, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "document.draft", Title: "Draft", SourceKey: "draft", Input: json.RawMessage(`{"text":"draft"}`)})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.Claim(ctx, "test", time.Minute)
	if err != nil || task == nil {
		t.Fatal(err)
	}
	result, err := e.Tools.artifact("A verified draft", "Draft ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Complete(ctx, task.ID, task.LeaseToken, result); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		_, _, err = s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "later", SourceKey: fmt.Sprintf("later-%d", i), Input: json.RawMessage(`{"text":"later"}`)})
		if err != nil {
			t.Fatal(err)
		}
		task, err = s.Claim(ctx, "test", time.Minute)
		if err != nil || task == nil {
			t.Fatal(err)
		}
		if err = s.Complete(ctx, task.ID, task.LeaseToken, agentcore.Result{Summary: "Done"}); err != nil {
			t.Fatal(err)
		}
	}
	if err = e.ReconcileDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range snap.Tasks {
		if task.Kind == "delivery.review" && len(task.Dependencies) == 1 && task.Dependencies[0] == draft.ID {
			return
		}
	}
	t.Fatal("historical completed draft permanently missed by delivery reconciliation")
}

func TestReviewModelNeverStartsBeforeDependencyConsent(t *testing.T) {
	e, s := runtimeFixture(t)
	s.Close()
	ctx := context.Background()
	marker := filepath.Join(e.Tools.Config.DataDir, "invoked")
	script := filepath.Join(e.Tools.Config.DataDir, "adapter.sh")
	if err := os.WriteFile(script, []byte("cat >/dev/null\ntouch '"+marker+"'\nprintf '%s' '{\"text\":\"Synthetic approved draft\",\"summary\":\"Done\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(e.Tools.Config.DataDir, "env.json")
	if err := os.WriteFile(env, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	e.Tools.Config.ModelDataPolicy = "approval"
	e.Tools.Config.NodePath = "/bin/sh"
	e.Tools.Config.AdapterPath = script
	e.Tools.Config.ModelEnvFile = env
	if err := e.Tools.Config.Validate(); err != nil {
		t.Fatal(err)
	}
	var err error
	s, err = agentcore.Open(e.Tools.Config.DataDir+"/agent.db", agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	dep, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Synthetic evidence", SourceKey: "evidence", Input: json.RawMessage(`{"text":"synthetic data"}`)})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.Enqueue(ctx, agentcore.TaskSpec{Kind: "document.draft", Title: "Draft", SourceKey: "draft", Dependencies: []string{dep.ID}, Input: json.RawMessage(`{"text":"write synthetic draft"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Tick(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if ran, err := e.Tick(ctx, "test"); err != nil || ran {
		t.Fatalf("unexpected execution %v %v", ran, err)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("model started before consent")
	}
	snap, err := s.Snapshot(ctx)
	if err != nil || len(snap.Outbox) != 1 {
		t.Fatal(err)
	}
	a := snap.Outbox[0]
	if err = s.Decide(ctx, a.ID, a.Digest, true, "reviewer"); err != nil {
		t.Fatal(err)
	}
	if ran, err := e.Tick(ctx, "test"); err != nil || !ran {
		t.Fatalf("approved execution %v %v", ran, err)
	}
	if _, err = os.Stat(marker); err != nil {
		t.Fatal("approved model not invoked", err)
	}
}

func TestReviewDependencyReadsOnlyVerifiedBytes(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	dep, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Evidence", SourceKey: "evidence", Input: json.RawMessage(`{"text":"synthetic"}`)})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.Claim(ctx, "test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	result, err := e.Tools.artifact(strings.Repeat("Approved ", 3000), "Synthetic", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Complete(ctx, run.ID, run.LeaseToken, result); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.Tools.Config.ArtifactDir, result.Artifacts[0].Path)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, data := range [][]byte{[]byte("UNAPPROVED SYNTHETIC BYTES"), original} {
				tmp := path + ".swap"
				if os.WriteFile(tmp, data, 0600) == nil {
					_ = os.Rename(tmp, path)
				}
			}
		}
	}()
	defer func() { close(stop); wg.Wait() }()
	for i := 0; i < 3000; i++ {
		raw, err := e.prepareInput(ctx, agentcore.Task{Kind: "document.draft", Input: json.RawMessage(`{"text":"write draft"}`), Dependencies: []string{dep.ID}})
		if err == nil && strings.Contains(string(raw), "UNAPPROVED SYNTHETIC BYTES") {
			t.Fatal("dependency bytes consumed after verification differ from approved manifest")
		}
	}
}

func TestReviewDestinationIncludesSafetyRecipient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env.json")
	if err := os.WriteFile(path, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture","ATRIUM_AGENT_SAFETY":"guard","SUPERAGENT_API_KEY":"synthetic-placeholder"}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := Config{ModelEnvFile: path}
	destination, err := c.modelDestination()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(destination, "Superagent") {
		t.Fatal("approval omitted the safety guard data recipient")
	}
}
