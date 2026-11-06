package agentserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

func publicMonitorFixture(t *testing.T) (*agentcore.Store, http.Handler, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	now := time.Now().UTC()
	store, err := agentcore.Open(filepath.Join(dir, "agent.db"), agentcore.Options{Now: func() time.Time { return now }, Capabilities: []agentcore.Capability{{Name: "public.monitor.fetch", Risk: "read", MaxLevel: 3, Available: true}, {Name: "public.monitor.report", Risk: "local", MaxLevel: 3, Available: true}}})
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	require.NoError(t, store.SyncPublicMonitors(context.Background(), []agentcore.PublicMonitorSpec{{ID: "synthetic-release", Title: "Synthetic <img src=x> release monitor", Sources: []agentcore.PublicMonitorSource{{ID: "release", URL: "https://example.com/releases"}}, IntervalSeconds: 300, Priority: 50}}))
	return store, New(store, testToken, dir), &now
}
func TestPublicMonitorAPIAuthBoundsAndGenerationControl(t *testing.T) {
	store, handler, _ := publicMonitorFixture(t)
	require.Equal(t, 401, request(handler, "GET", "/api/public-monitors", "", "", "").Code)
	response := request(handler, "GET", "/api/public-monitors", "", testToken, "")
	require.Equal(t, 200, response.Code)
	var data struct {
		Monitors []agentcore.PublicMonitor      `json:"monitors"`
		Cycles   []agentcore.PublicMonitorCycle `json:"cycles"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &data))
	require.Len(t, data.Monitors, 1)
	generation := data.Monitors[0].Generation
	path := "/api/public-monitors/synthetic-release/"
	body := fmt.Sprintf(`{"generation":%d}`, generation)
	require.Equal(t, 403, request(handler, "POST", path+"pause", body, testToken, "").Code)
	require.Equal(t, 401, request(handler, "POST", path+"pause", body, "wrong", "http://localhost").Code)
	for _, invalid := range []string{`{}`, `{"generation":null}`, `{"generation":0}`, `{"generation":-1}`, `{"generation":"1"}`, `{"generation":1,"url":"https://other.example"}`} {
		require.Equal(t, 400, request(handler, "POST", path+"pause", invalid, testToken, "http://localhost").Code)
	}
	require.Equal(t, 409, request(handler, "POST", path+"pause", fmt.Sprintf(`{"generation":%d}`, generation+9), testToken, "http://localhost").Code)
	require.Equal(t, 200, request(handler, "POST", path+"pause", body, testToken, "http://localhost").Code)
	monitors, err := store.PublicMonitors(context.Background())
	require.NoError(t, err)
	require.Equal(t, "paused", monitors[0].State)
	require.Greater(t, monitors[0].Generation, generation)
	require.Equal(t, 409, request(handler, "POST", path+"resume", body, testToken, "http://localhost").Code)
	require.Equal(t, 200, request(handler, "POST", path+"resume", fmt.Sprintf(`{"generation":%d}`, monitors[0].Generation), testToken, "http://localhost").Code)
	monitors, err = store.PublicMonitors(context.Background())
	require.NoError(t, err)
	require.Equal(t, "active", monitors[0].State)
	for _, query := range []string{"limit=0", "limit=129", "limit=-1", "limit=bad", "limit=1&limit=2", "url=https://other.example"} {
		require.Equal(t, 400, request(handler, "GET", "/api/public-monitors?"+query, "", testToken, "").Code)
	}
	require.NoError(t, store.SyncPublicMonitors(context.Background(), nil))
	monitors, err = store.PublicMonitors(context.Background())
	require.NoError(t, err)
	require.Equal(t, 409, request(handler, "POST", path+"resume", fmt.Sprintf(`{"generation":%d}`, monitors[0].Generation), testToken, "http://localhost").Code)
}
func TestPublicMonitorAPIBoundedCycleHistoryAndHostOnlyTasks(t *testing.T) {
	store, handler, now := publicMonitorFixture(t)
	ctx := context.Background()
	monitors, err := store.PublicMonitors(ctx)
	require.NoError(t, err)
	first, err := store.BeginPublicMonitorCycle(ctx, monitors[0].ID, monitors[0].Generation)
	require.NoError(t, err)
	require.NoError(t, store.FailPublicMonitorCycle(ctx, first.ID, "source_failed"))
	*now = now.Add(time.Hour)
	second, err := store.BeginPublicMonitorCycle(ctx, monitors[0].ID, monitors[0].Generation)
	require.NoError(t, err)
	var data struct {
		Cycles     []agentcore.PublicMonitorCycle `json:"cycles"`
		NextCursor string                         `json:"next_cursor"`
	}
	response := request(handler, "GET", "/api/public-monitors?monitor_id=synthetic-release&limit=1", "", testToken, "")
	require.Equal(t, 200, response.Code)
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &data))
	require.Len(t, data.Cycles, 1)
	require.Equal(t, second.ID, data.Cycles[0].ID)
	require.Equal(t, second.ID, data.NextCursor)
	response = request(handler, "GET", "/api/public-monitors?monitor_id=synthetic-release&limit=1&before="+data.NextCursor, "", testToken, "")
	require.Equal(t, 200, response.Code)
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &data))
	require.Len(t, data.Cycles, 1)
	require.Equal(t, first.ID, data.Cycles[0].ID)
	for _, kind := range []string{"public.monitor.fetch", "public.monitor.report"} {
		body := fmt.Sprintf(`{"kind":%q,"title":"must be host-owned","source_key":"manual","input":{}}`, kind)
		require.Equal(t, 400, request(handler, "POST", "/api/tasks", body, testToken, "http://localhost").Code)
	}
	snapshot, err := store.Snapshot(ctx)
	require.NoError(t, err)
	require.Empty(t, snapshot.Tasks)
}
