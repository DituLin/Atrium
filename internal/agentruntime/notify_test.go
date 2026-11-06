package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/stretchr/testify/require"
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

func monitorNeedsReview(t *testing.T, f *monitorFixture) agentcore.PublicMonitor {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.engine.Store.SyncPublicMonitors(ctx, f.engine.Tools.Config.PublicMonitors))
	for i := 0; i < 3; i++ {
		m := f.monitor(t)
		cycle, err := f.engine.Store.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
		require.NoError(t, err)
		require.NoError(t, f.engine.Store.FailPublicMonitorCycle(ctx, cycle.ID, "source_failed"))
		f.now = f.now.Add(time.Hour)
	}
	return f.monitor(t)
}
func TestMonitorReviewNotificationWithoutOutboxAndNoPrivateContent(t *testing.T) {
	f := newMonitorFixture(t)
	f.engine.Tools.Config.PublicMonitors[0].Title = "PRIVATE_TITLE_DO_NOT_NOTIFY"
	monitorNeedsReview(t, f)
	snap, err := f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	require.Empty(t, snap.Outbox)
	var scripts []string
	send := func(_ context.Context, script string) error { scripts = append(scripts, script); return nil }
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Len(t, scripts, 1, "a monitor requiring review must notify even without an approval")
	require.Contains(t, scripts[0], "1 public monitors")
	require.NotContains(t, scripts[0], "PRIVATE_TITLE")
	require.NotContains(t, scripts[0], "example.org")
	require.NotContains(t, scripts[0], "ecosystem")
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Len(t, scripts, 1)
	raw, err := os.ReadFile(filepath.Join(f.engine.Tools.Config.DataDir, "notification.json"))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "PRIVATE_TITLE")
	require.NotContains(t, string(raw), "example.org")
	require.NotContains(t, string(raw), "ecosystem")
}
func TestMonitorReviewNotificationPauseResumeAndNewGeneration(t *testing.T) {
	f := newMonitorFixture(t)
	m := monitorNeedsReview(t, f)
	calls := 0
	send := func(context.Context, string) error { calls++; return nil }
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 1, calls)
	require.NoError(t, f.engine.Store.PausePublicMonitor(context.Background(), m.ID, m.Generation))
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 1, calls, "pause clears review without a notification")
	m = f.monitor(t)
	require.NoError(t, f.engine.Store.ResumePublicMonitor(context.Background(), m.ID, m.Generation))
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 1, calls)
	m = monitorNeedsReview(t, f)
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 2, calls, "new review generation must notify")
	require.NoError(t, f.engine.Store.SyncPublicMonitors(context.Background(), nil))
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 2, calls, "retired monitors no longer require review")
}
func TestMonitorReviewNotificationFailureRetriesAndLegacyDigest(t *testing.T) {
	f := newMonitorFixture(t)
	monitorNeedsReview(t, f)
	calls := 0
	send := func(context.Context, string) error {
		calls++
		if calls == 1 {
			return errors.New("synthetic delivery failure")
		}
		return nil
	}
	require.Error(t, f.engine.notifyPending(context.Background(), send))
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 2, calls)
	// Legacy approval-only markers remain valid and unchanged when monitors are absent.
	snap := agentcore.Snapshot{Outbox: []agentcore.Approval{{ID: "approval", Digest: "payload", Status: "pending"}}}
	require.Equal(t, digest("approval:payload"), pendingDigest(snap))
}
func TestMonitorRemovalDoesNotRenotifyPreviouslyDeliveredOutbox(t *testing.T) {
	f := newMonitorFixture(t)
	_, _, err := f.engine.Store.Enqueue(context.Background(), agentcore.TaskSpec{Kind: "delivery.review", Title: "Synthetic approval", SourceKey: "notification-review", Input: json.RawMessage(`{}`)})
	require.NoError(t, err)
	snap, err := f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	legacy := pendingDigest(snap)
	require.NotEmpty(t, legacy)
	path := filepath.Join(f.engine.Tools.Config.DataDir, "notification.json")
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0600))
	calls := 0
	send := func(context.Context, string) error { calls++; return nil }
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Zero(t, calls)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, legacy, strings.TrimSpace(string(raw)))
	m := monitorNeedsReview(t, f)
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 1, calls)
	require.NoError(t, f.engine.Store.PausePublicMonitor(context.Background(), m.ID, m.Generation))
	require.NoError(t, f.engine.notifyPending(context.Background(), send))
	require.Equal(t, 1, calls, "removing a monitor review must not repeat the unchanged approval notice")
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, legacy, strings.TrimSpace(string(raw)))
}
