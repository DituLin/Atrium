package agentserver

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

func TestObservabilityRunnerProviderIsReadOnlyAndAuthenticated(t *testing.T) {
	store, _, dir := fixture(t)
	calls := 0
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	observed := now.Add(-4 * time.Minute)
	age := int64(240)
	ready := true
	expected := agentcore.RunnerEnvironmentStatus{State: "stale", Reason: "status_stale", CheckedAt: now, RecordedState: "ready", ObservedAt: &observed, AgeSeconds: &age, DockerReady: &ready}
	handler := New(store, testToken, dir, WithRunnerEnvironment(func(ctx context.Context) agentcore.RunnerEnvironmentStatus {
		calls++
		require.NoError(t, ctx.Err())
		return expected
	}))
	require.Equal(t, 401, request(handler, "GET", "/api/observability", "", "", "").Code)
	require.Zero(t, calls)
	response := request(handler, "GET", "/api/observability", "", testToken, "")
	require.Equal(t, 200, response.Code)
	require.Equal(t, 1, calls)
	var body struct {
		Runner agentcore.RunnerEnvironmentStatus `json:"runner_environment"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, expected, body.Runner)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.Equal(t, 404, request(handler, "POST", "/api/observability", "{}", testToken, "http://localhost").Code)
	require.Equal(t, 1, calls)
}
func TestObservabilityRunnerAbsentProviderIsExplicitlyUnconfigured(t *testing.T) {
	_, handler, _ := fixture(t)
	response := request(handler, "GET", "/api/observability", "", testToken, "")
	require.Equal(t, 200, response.Code)
	var body struct {
		Runner agentcore.RunnerEnvironmentStatus `json:"runner_environment"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, "unconfigured", body.Runner.State)
	require.Nil(t, body.Runner.DockerReady)
	require.Nil(t, body.Runner.ObservedAt)
	require.False(t, body.Runner.CheckedAt.IsZero())
}
