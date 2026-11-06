package agentserver

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

func TestResearchGoalAPIAuthBoundsAndGeneration(t *testing.T) {
	store, handler, _ := publicMonitorFixture(t)
	ctx := context.Background()
	require.NoError(t, store.SyncResearchGoals(ctx, []agentcore.ResearchGoalSpec{{ID: "synthetic-research", Title: "Synthetic research", Objective: "Compare public package metadata", MonitorID: "synthetic-release", Profile: "package-metadata-v1", Priority: 50}}))
	path := "/api/research-goals"
	require.Equal(t, 401, request(handler, "GET", path, "", "", "").Code)
	r := request(handler, "GET", path, "", testToken, "")
	require.Equal(t, 200, r.Code)
	var result struct {
		Goals []agentcore.ResearchGoal `json:"goals"`
		Runs  []agentcore.ResearchRun  `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &result))
	require.Len(t, result.Goals, 1)
	require.Empty(t, result.Runs)
	generation := result.Goals[0].Generation
	control := path + "/synthetic-research/"
	body := fmt.Sprintf(`{"generation":%d}`, generation)
	require.Equal(t, 403, request(handler, "POST", control+"pause", body, testToken, "").Code)
	for _, invalid := range []string{`{}`, `{"generation":null}`, `{"generation":0}`, `{"generation":-1}`, `{"generation":1,"objective":"changed"}`} {
		require.Equal(t, 400, request(handler, "POST", control+"pause", invalid, testToken, "http://localhost").Code)
	}
	require.Equal(t, 409, request(handler, "POST", control+"pause", fmt.Sprintf(`{"generation":%d}`, generation+10), testToken, "http://localhost").Code)
	require.Equal(t, 200, request(handler, "POST", control+"pause", body, testToken, "http://localhost").Code)
	require.Equal(t, 409, request(handler, "POST", control+"resume", body, testToken, "http://localhost").Code)
	goals, err := store.ResearchGoals(ctx)
	require.NoError(t, err)
	require.Equal(t, "paused", goals[0].State)
	require.Equal(t, 200, request(handler, "POST", control+"resume", fmt.Sprintf(`{"generation":%d}`, goals[0].Generation), testToken, "http://localhost").Code)
	for _, q := range []string{"limit=0", "limit=65", "limit=-1", "limit=bad", "limit=1&limit=2", "url=https://example.org", "goal_id=a&goal_id=b"} {
		require.Equal(t, 400, request(handler, "GET", path+"?"+q, "", testToken, "").Code)
	}
	for _, kind := range []string{"public.research.plan", "public.research.analyze", "public.research.synthesize", "public.research.verify"} {
		body := fmt.Sprintf(`{"kind":%q,"title":"Manual forbidden","source_key":"manual","input":{}}`, kind)
		require.Equal(t, 400, request(handler, "POST", "/api/tasks", body, testToken, "http://localhost").Code)
	}
}
