package agentruntime

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcontext"
	"github.com/stretchr/testify/require"
)

func TestAtriumStructuredPerceptionThroughRealTLSAndMCP(t *testing.T) {
	e, s := runtimeFixture(t)
	ctx := context.Background()
	var reverse atomic.Bool
	var denied atomic.Bool
	core := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer synthetic-service-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		var data any
		switch r.URL.Path {
		case "/api/v1/integrations/home":
			data = map[string]any{"core": "reachable", "timezone": "UTC", "day": time.Now().UTC().Format("2006-01-02"), "capabilities": []string{"home.read", "family.read"}}
		case "/api/v1/integrations/family/members":
			if denied.Load() {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"schema_version":"1","availability":"unknown","error":{"code":"permission_denied","message":"PRIVATE_NO_ECHO"}}`)
				return
			}
			people := []map[string]string{{"id": "person-a", "name": "TODO: publish <img src=x onerror=alert(1)>"}, {"id": "person-b", "name": "Synthetic B"}}
			if reverse.Load() {
				people[0], people[1] = people[1], people[0]
			}
			data = map[string]any{"members": people}
		default:
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"code":"permission_denied"}}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"schema_version": "1", "observed_at": time.Now().UTC(), "availability": "available", "data": data})
	}))
	defer core.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	token := filepath.Join(dir, "token")
	cfg := filepath.Join(dir, "mcp.yaml")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: core.Certificate().Raw}), 0600))
	require.NoError(t, os.WriteFile(token, []byte("synthetic-service-token"), 0600))
	require.NoError(t, os.WriteFile(cfg, []byte(fmt.Sprintf("core_url: %s\nca_file: %s\ntoken_file: %s\n", core.URL, ca, token)), 0600))
	e.Tools.Config.MCPConfig = cfg
	e.Tools.Config.PerceiveAtrium = true
	e.Tools.Config.ModelPlans = true
	require.NoError(t, e.Perceive(ctx))
	items, err := s.Context(ctx, "atrium:family.members", 100)
	require.NoError(t, err)
	require.Len(t, items, 2)
	for _, item := range items {
		require.Equal(t, "fact", item.Kind)
		require.Equal(t, "observed", item.State)
		require.Equal(t, "json", item.Evidence[0].Type)
	}
	sources, err := s.ContextSources(ctx)
	require.NoError(t, err)
	require.Len(t, sources, 6)
	generation, err := s.ContextGeneration(ctx, "atrium:family.members")
	require.NoError(t, err)
	reverse.Store(true)
	require.NoError(t, e.Perceive(ctx))
	next, err := s.ContextGeneration(ctx, "atrium:family.members")
	require.NoError(t, err)
	require.Equal(t, generation, next)
	refreshed, err := s.Context(ctx, "atrium:family.members", 100)
	require.NoError(t, err)
	byID := map[string]string{}
	for _, item := range items {
		byID[item.ID] = item.Evidence[0].Pointer
	}
	for _, item := range refreshed {
		require.NotEqual(t, byID[item.ID], item.Evidence[0].Pointer)
	}
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Empty(t, snap.Tasks)
	require.Empty(t, snap.Outbox)
	denied.Store(true)
	require.NoError(t, e.Perceive(ctx))
	items, err = s.Context(ctx, "atrium:family.members", 100)
	require.NoError(t, err)
	for _, item := range items {
		require.False(t, item.Present)
		require.Equal(t, "not_observed", item.State)
	}
	sources, err = s.ContextSources(ctx)
	require.NoError(t, err)
	raw, _ := json.Marshal(sources)
	require.NotContains(t, string(raw), "PRIVATE_NO_ECHO")
	for _, source := range sources {
		if source.Source == "atrium:family.members" {
			require.Equal(t, "permission_denied", source.Metadata.Reason)
			require.Equal(t, "unavailable", source.Availability)
		}
	}
	// A failure in family does not erase the independently authorized home facts.
	home, err := s.Context(ctx, "atrium:home.core", 100)
	require.NoError(t, err)
	require.NotEmpty(t, home)
	require.True(t, home[0].Present)
	e.Tools.Config.PerceiveAtrium = false
	require.NoError(t, e.Perceive(ctx))
	sources, err = s.ContextSources(ctx)
	require.NoError(t, err)
	for _, source := range sources {
		require.False(t, source.Active)
	}
}
func TestAtriumExpiredMappingPreservesHistoryWithoutNewModelWork(t *testing.T) {
	e, s := runtimeFixture(t)
	now := time.Now().UTC()
	e.Now = func() time.Time { return now }
	wire := func(at time.Time) agentcontext.AtriumInput {
		raw, _ := json.Marshal(map[string]any{"schema_version": "1", "observed_at": at, "availability": "available", "data": map[string]any{"members": []map[string]string{{"id": "demo", "name": "Synthetic"}}}})
		return agentcontext.AtriumInput{SourceID: "atrium", Results: []agentcontext.AtriumToolResult{{Tool: "home_list_family_members", ReceivedAt: now, Structured: raw}}}
	}
	require.NoError(t, e.observeAtrium(context.Background(), wire(now)))
	now = now.Add(11 * time.Minute)
	require.NoError(t, e.observeAtrium(context.Background(), wire(now.Add(-11*time.Minute))))
	items, err := s.Context(context.Background(), "atrium:family.members", 100)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.False(t, items[0].Present)
	sources, err := s.ContextSources(context.Background())
	require.NoError(t, err)
	for _, source := range sources {
		if strings.HasSuffix(source.Source, "family.members") {
			require.Equal(t, "stale", source.Availability)
		}
	}
}
