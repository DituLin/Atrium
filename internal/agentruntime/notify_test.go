package agentruntime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DituLin/Atrium/internal/agentcore"
)

func TestDeliveryReconciliationIsIdempotent(t *testing.T) {
	e, s := runtimeFixture(t)
	// Use a configured capability without spending model tokens; verify the control-plane reconciliation.
	s.Close()
	var err error
	e.Tools.Config.NodePath = "/bin/true"
	e.Tools.Config.AdapterPath = "/unused"
	e.Tools.Config.ModelEnvFile = "/unused"
	s, err = agentcore.Open(e.Tools.Config.DataDir+"/agent.db", agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e.Store = s
	_, _, err = s.Enqueue(context.Background(), agentcore.TaskSpec{Kind: "document.draft", Title: "Draft", SourceKey: "draft", Input: json.RawMessage(`{"text":"draft"}`)})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.Claim(context.Background(), "test", 30000000000)
	if err != nil {
		t.Fatal(err)
	}
	result, err := e.Tools.artifact("A verified draft", "Draft ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Complete(context.Background(), task.ID, task.LeaseToken, result); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = e.ReconcileDeliveries(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := mustSnapshot(t, s)
	if len(snapshot.Outbox) != 1 {
		t.Fatalf("expected one approval, got %d", len(snapshot.Outbox))
	}
	if pendingDigest(snapshot) == "" {
		t.Fatal("notification missing")
	}
}
func TestStableContextIgnoresObservationClocks(t *testing.T) {
	a := map[string]any{"query_ref": "random1", "next_cursor": "cursor1", "observed_at": "first", "data": map[string]any{"title": "same", "last_check_at": "first"}}
	b := map[string]any{"query_ref": "random2", "next_cursor": "cursor2", "observed_at": "second", "data": map[string]any{"title": "same", "last_check_at": "second"}}
	x, _ := json.Marshal(stableContext(a))
	y, _ := json.Marshal(stableContext(b))
	if string(x) != string(y) {
		t.Fatalf("volatile identity %s %s", x, y)
	}
}
