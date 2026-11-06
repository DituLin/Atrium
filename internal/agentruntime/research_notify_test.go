package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResearchFailureNotificationCountsOnlyAndDeduplicates(t *testing.T) {
	f := newResearchFixture(t, "malformed")
	f.pump(t)
	require.Equal(t, "needs_review", f.goal(t).State)
	ctx := context.Background()
	var notifications []string
	send := func(_ context.Context, text string) error { notifications = append(notifications, text); return nil }
	require.NoError(t, f.engine.notifyPending(ctx, send))
	require.Len(t, notifications, 1)
	require.Contains(t, notifications[0], "1 research goals")
	require.NotContains(t, notifications[0], "packages")
	require.NotContains(t, notifications[0], "example.org")
	require.NotContains(t, notifications[0], "Compare")
	require.NoError(t, f.engine.notifyPending(ctx, send))
	require.Len(t, notifications, 1)
	marker, err := os.ReadFile(filepath.Join(f.engine.Tools.Config.DataDir, "notification.json"))
	require.NoError(t, err)
	require.NotContains(t, string(marker), "packages")
	f.reopen(t)
	require.NoError(t, f.engine.notifyPending(ctx, send))
	require.Len(t, notifications, 1)
	goal := f.goal(t)
	require.NoError(t, f.engine.Store.PauseResearchGoal(ctx, goal.ID, goal.Generation))
	require.NoError(t, f.engine.notifyPending(ctx, send))
	require.Len(t, notifications, 1)
}
