package agentruntime

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentproject"
)

func projectEngineFixture(t *testing.T) (*Engine, agentcore.ProjectGrant) {
	t.Helper()
	c := projectConfigFixture(t)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	s, err := agentcore.Open(filepath.Join(c.DataDir, "agent.db"), agentcore.Options{Capabilities: c.Capabilities()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e := &Engine{Store: s, Tools: &Tools{Config: c}}
	ctx := context.Background()
	if err = e.InitializeProjects(ctx); err != nil {
		t.Fatal(err)
	}
	grants, err := s.ProjectGrants(ctx)
	if err != nil || len(grants) != 1 {
		t.Fatal("missing grant", err)
	}
	peer, _ := c.ReadProjectCompanion()
	g, err := s.ApplyProjectGrant(ctx, peer.CompanionID, agentcore.ProjectGrantUpdate{ProjectID: grants[0].ProjectID, SelectionDigest: grants[0].SelectionDigest, State: "active", Sequence: 1, ExpectedGeneration: grants[0].Generation})
	if err != nil {
		t.Fatal(err)
	}
	return e, g
}
func enqueueProject(t *testing.T, e *Engine, g agentcore.ProjectGrant) agentcore.Task {
	t.Helper()
	raw, _ := json.Marshal(agentcore.ProjectSnapshotInput{ProjectID: g.ProjectID, GrantGeneration: g.Generation, SelectionDigest: g.SelectionDigest})
	task, _, err := e.Store.Enqueue(context.Background(), agentcore.TaskSpec{Kind: "project.snapshot", Title: "Synthetic selected-file observation", Input: raw, SourceKey: "synthetic-project-observation"})
	if err != nil {
		t.Fatal(err)
	}
	return task
}
func waitProjectRequest(t *testing.T, e *Engine, g agentcore.ProjectGrant) agentproject.Request {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q, err := e.ProjectBroker.Poll(context.Background(), g.ProjectID, g.Generation, g.SelectionDigest)
		if err != nil {
			t.Fatal(err)
		}
		if q != nil {
			return *q
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("project worker did not publish request")
	return agentproject.Request{}
}
func projectReply(q agentproject.Request) agentproject.Response {
	now := time.Now().UTC()
	r := agentproject.Response{Schema: 1, InstanceID: q.InstanceID, RequestID: q.RequestID, TaskID: q.TaskID, RunID: q.RunID, ProjectID: q.ProjectID, GrantGeneration: q.GrantGeneration, SelectionDigest: q.SelectionDigest, Profile: agentproject.Profile, ObservedAt: now, CompletedAt: now, Outcome: "succeeded", CoverageComplete: true}
	for _, p := range []string{"README.md", "src/main.go"} {
		body := "Synthetic fixture: " + p + "\n"
		r.Files = append(r.Files, agentproject.File{Path: p, Bytes: int64(len(body)), SHA256: agentproject.Hash([]byte(body)), Text: body})
	}
	return r
}
func TestProjectSnapshotEngineProducesVerifiedLocalArtifact(t *testing.T) {
	e, g := projectEngineFixture(t)
	task := enqueueProject(t, e, g)
	done := make(chan error, 1)
	go func() { _, err := e.Tick(context.Background(), "project-test"); done <- err }()
	q := waitProjectRequest(t, e, g)
	reply := projectReply(q)
	if err := e.ProjectBroker.Submit(context.Background(), reply); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not finish")
	}
	actual, err := e.Store.Get(context.Background(), task.ID)
	if err != nil || actual.Status != "succeeded" || actual.Attempts != 1 || len(actual.Result.Artifacts) != 1 {
		t.Fatalf("unexpected final status %s %v", actual.Status, err)
	}
	raw, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, actual.Result.Artifacts[0])
	if err != nil {
		t.Fatal(err)
	}
	var received agentproject.Response
	if agentproject.StrictDecode(raw, &received, agentproject.MaxResponseBytes) != nil || received.RequestID != q.RequestID || len(received.Files) != 2 || !received.CoverageComplete {
		t.Fatal("artifact did not preserve verified response")
	}
	if e.Tools.Config.AdapterPath != "" {
		t.Fatal("fixture unexpectedly uses a model")
	}
	if err = e.ProjectBroker.Submit(context.Background(), reply); err == nil {
		t.Fatal("duplicate response accepted")
	}
}
func TestProjectCancellationRejectsLateResponse(t *testing.T) {
	e, g := projectEngineFixture(t)
	task := enqueueProject(t, e, g)
	done := make(chan error, 1)
	go func() { _, err := e.Tick(context.Background(), "project-test"); done <- err }()
	q := waitProjectRequest(t, e, g)
	if err := e.Store.Cancel(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.ProjectBroker.Submit(context.Background(), projectReply(q)); err == nil {
		t.Fatal("cancelled lease accepted")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled worker did not finish")
	}
	actual, err := e.Store.Get(context.Background(), task.ID)
	if err != nil || actual.Status != "cancelled" || len(actual.Result.Artifacts) != 0 {
		t.Fatalf("cancelled task revived: %s %v", actual.Status, err)
	}
}
func TestProjectRestartRequiresFreshNativeConnection(t *testing.T) {
	e, g := projectEngineFixture(t)
	task := enqueueProject(t, e, g)
	second := &Engine{Store: e.Store, Tools: e.Tools}
	if err := second.InitializeProjects(context.Background()); err != nil {
		t.Fatal(err)
	}
	if second.ProjectBroker.InstanceID() == e.ProjectBroker.InstanceID() {
		t.Fatal("broker restart identity reused")
	}
	if ran, err := second.Tick(context.Background(), "project-test"); ran || err != nil {
		t.Fatalf("stale connection consumed work %v %v", ran, err)
	}
	actual, err := e.Store.Get(context.Background(), task.ID)
	if err != nil || actual.Attempts != 0 {
		t.Fatal("restart consumed an attempt", err)
	}
}
