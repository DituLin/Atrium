package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublicResearchModelExcludesPrivateInventory(t *testing.T) {
	e, s := runtimeFixture(t)
	defer s.Close()
	capture := filepath.Join(e.Tools.Config.DataDir, "public-request.json")
	adapter := filepath.Join(e.Tools.Config.DataDir, "public-adapter.sh")
	require.NoError(t, os.WriteFile(adapter, []byte("cat > '"+capture+"'\nprintf '%s' '{\"text\":\"public result\",\"summary\":\"public\"}'\n"), 0700))
	env := filepath.Join(e.Tools.Config.DataDir, "public-model.json")
	require.NoError(t, os.WriteFile(env, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture"}`), 0600))
	e.Tools.Config.NodePath = "/bin/sh"
	e.Tools.Config.AdapterPath = adapter
	e.Tools.Config.ModelEnvFile = env
	e.Tools.Config.DocumentSources = map[string]string{"PRIVATE_DOCUMENT_ID": "/private/fixture"}
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"PRIVATE_PROJECT_ID": {}}
	e.Tools.Config.ResearchHosts = []string{"PRIVATE_REGISTRY_HOST"}
	output, err := e.Tools.modelPublicResearch(context.Background(), "PUBLIC_EVIDENCE_ONLY")
	require.NoError(t, err)
	require.Equal(t, "public result", output.Text)
	raw, err := os.ReadFile(capture)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "PRIVATE_")
	var request struct {
		Mode    string         `json:"mode"`
		Prompt  string         `json:"prompt"`
		Context map[string]any `json:"context"`
	}
	require.NoError(t, json.Unmarshal(raw, &request))
	require.Equal(t, "draft", request.Mode)
	require.Equal(t, "PUBLIC_EVIDENCE_ONLY", request.Prompt)
	require.Equal(t, map[string]any{"profile": "package-metadata-v1", "schema": float64(1)}, request.Context)
	require.NoError(t, os.Remove(capture))
	_, err = e.Tools.modelPublicResearch(context.Background(), strings.Repeat("x", 32769))
	require.ErrorContains(t, err, "research_prompt_invalid")
	_, statErr := os.Stat(capture)
	require.True(t, os.IsNotExist(statErr))
	_, err = e.Tools.modelPublicResearch(context.Background(), string([]byte{0xff}))
	require.ErrorContains(t, err, "research_prompt_invalid")
}
