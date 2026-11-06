package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

func TestPerceptionRuntimeBarrierPersistsUntilSuccessfulRevalidation(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	require.NoError(t, e.Perceive(ctx))
	enqueue := func(key string) agentcore.Task {
		task, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Synthetic work", SourceKey: key, Input: json.RawMessage(`{"text":"synthetic"}`)})
		require.NoError(t, err)
		return task
	}
	started := enqueue("in-flight")
	run, err := e.claim(ctx, "first")
	require.NoError(t, err)
	require.Equal(t, started.ID, run.ID)
	pending := enqueue("unrelated")
	require.NoError(t, os.MkdirAll(e.Tools.Config.ArtifactDir, 0700))
	large := filepath.Join(e.Tools.Config.ArtifactDir, "synthetic-budget")
	e.Tools.Config.MaxStorageMB = 1
	require.NoError(t, os.WriteFile(large, make([]byte, 2<<20), 0600))
	require.ErrorIs(t, e.Perceive(ctx), errPerceptionBarrier)
	require.NoError(t, os.Remove(large))
	// Removing the immediate cause does not replace a complete revalidation.
	blocked, err := e.claim(ctx, "blocked")
	require.NoError(t, err)
	require.Nil(t, blocked)
	got, err := s.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Zero(t, got.Attempts)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, agentcore.Result{Summary: "In-flight result remains valid"}))
	// The metadata observer remains independent while new work is fenced.
	observeCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); e.observe(observeCtx) }()
	require.Eventually(t, func() bool { r, err := s.ObservationReport(ctx); return err == nil && r.SampleCount > 0 }, time.Second, 10*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("observer did not stop")
	}
	require.NoError(t, e.Perceive(ctx))
	resumed, err := e.claim(ctx, "resumed")
	require.NoError(t, err)
	require.NotNil(t, resumed)
	require.Equal(t, pending.ID, resumed.ID)
}

func TestPerceptionClaimCannotRacePartialSourceRevalidation(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	one := filepath.Join(t.TempDir(), "one.md")
	two := filepath.Join(t.TempDir(), "two.md")
	for _, path := range []string{one, two} {
		require.NoError(t, os.WriteFile(path, []byte("- [ ] Synthetic old evidence"), 0600))
	}
	e.Tools.Config.Sources = []Source{{Name: "one", Path: one, Priority: 10}, {Name: "two", Path: two, Priority: 10}}
	require.NoError(t, e.Perceive(ctx))
	task, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Synthetic old approved work", SourceKey: "bound-two", Input: json.RawMessage(`{"text":"synthetic"}`), ContextSource: "two", ContextGeneration: 1, RequireApproval: true, Priority: 100})
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	for _, a := range snap.Outbox {
		if a.TaskID == task.ID {
			require.NoError(t, s.Decide(ctx, a.ID, a.Digest, true, "human"))
		}
	}
	for _, path := range []string{one, two} {
		require.NoError(t, os.WriteFile(path, []byte("- [ ] Synthetic new evidence"), 0600))
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	e.Now = func() time.Time {
		if calls.Add(1) == 2 {
			close(entered)
			<-release
		}
		return time.Now()
	}
	finished := make(chan error, 1)
	go func() { finished <- e.Perceive(ctx) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("perception did not reach second source")
	}
	defer func() { close(release); require.NoError(t, <-finished) }()
	// The first source is changed but the second still has its old valid grant.
	// Worker admission must not observe or execute this partial perception state.
	started := time.Now()
	claimCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	claimed, err := e.claim(claimCtx, "concurrent")
	require.True(t, err == nil || errors.Is(err, context.DeadlineExceeded))
	require.Nil(t, claimed)
	require.Less(t, time.Since(started), 200*time.Millisecond, "claim must not wait for a held perception write lock")
}
