package agentruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

// Persist an actual pre-generation approved source plan through the public API,
// then change only its old source key as it existed in schema 2.
func legacyApprovedPlan(t *testing.T, e *Engine) (agentcore.Task, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	task, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "task.plan", Title: "Synthetic legacy plan", SourceKey: "manual-for-old-fixture", Input: json.RawMessage(`{"text":"Synthetic source context"}`)})
	require.NoError(t, err)
	snap := mustSnapshot(t, e.Store)
	a := snap.Outbox[0]
	require.NoError(t, e.Store.Decide(ctx, a.ID, a.Digest, true, "synthetic-human"))
	task, err = e.Store.Get(ctx, task.ID)
	require.NoError(t, err)
	task.SourceKey = "source:legacy:old-content-hash:plan"
	db, err := sql.Open("sqlite", filepath.Join(e.Tools.Config.DataDir, "agent.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	body, err := json.Marshal(task)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE agent_tasks SET source_key=?,body=? WHERE id=?`, task.SourceKey, string(body), task.ID)
	require.NoError(t, err)
	return task, db
}
func legacyRuntime(t *testing.T) *Engine {
	t.Helper()
	e, s := runtimeFixture(t)
	require.NoError(t, s.Close())
	e.Tools.Config.ModelPlans = true
	e.Tools.Config.ModelDataPolicy = "approval"
	e.Tools.Config.NodePath = "/bin/true"
	e.Tools.Config.AdapterPath = "/unused"
	e.Tools.Config.ModelEnvFile = "/unused"
	var err error
	e.Store, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	require.NoError(t, err)
	t.Cleanup(func() { e.Store.Close() })
	return e
}
func TestUnreadableOrInvalidSourceRevokesLegacyApprovedPlan(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		t.Run(map[bool]string{false: "unreadable", true: "parse-invalid"}[invalid], func(t *testing.T) {
			e := legacyRuntime(t)
			ctx := context.Background()
			task, _ := legacyApprovedPlan(t, e)
			path := filepath.Join(t.TempDir(), "selected.md")
			if invalid {
				require.NoError(t, os.WriteFile(path, []byte("- [ ] Synthetic due:2026-99-99\n"), 0600))
			}
			e.Tools.Config.Sources = []Source{{Name: "legacy", Path: path, Priority: 50}}
			require.Error(t, e.Perceive(ctx))
			got, err := e.Store.Get(ctx, task.ID)
			require.NoError(t, err)
			require.Equal(t, "cancelled", got.Status)
			require.Equal(t, "context_replan_required", got.ErrorCode)
			run, err := e.Store.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			require.Nil(t, run)
			require.ErrorIs(t, e.Store.Retry(ctx, task.ID), agentcore.ErrConflict)
		})
	}
}
func TestLegacyMigrationFailureIsStartupBarrier(t *testing.T) {
	e := legacyRuntime(t)
	ctx := context.Background()
	_, db := legacyApprovedPlan(t, e)
	_, err := db.Exec(`CREATE TRIGGER reject_migration BEFORE UPDATE ON agent_tasks BEGIN SELECT RAISE(ABORT,'synthetic write failure'); END`)
	require.NoError(t, err)
	err = e.Perceive(ctx)
	require.True(t, errors.Is(err, errPerceptionBarrier), "migration error must stop initial workers: %v", err)
	runCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	e.Run(runCtx)
	require.Empty(t, mustSnapshot(t, e.Store).Runs)
}
