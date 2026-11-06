package agentruntime

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestReadCapabilityEvidenceChangesWithConfiguredTarget(t *testing.T) {
	base := Config{DocumentSources: map[string]string{"guide": "/synthetic/one.md"}, NativeParserPath: "/synthetic/parser", Workspace: "/synthetic/repo-one", MCPConfig: "/synthetic/mcp-one.json", NodePath: "/synthetic/node-one", BrowserAdapterPath: "/synthetic/browser.mjs", ResearchHosts: []string{"example.org"}}
	ref := func(c Config, kind string) string {
		for _, cap := range c.Capabilities() {
			if cap.Name == kind {
				return cap.PolicyRef
			}
		}
		t.Fatal("missing capability")
		return ""
	}
	for _, tc := range []struct {
		name, kind string
		change     func(*Config)
	}{
		{"document-source", "document.extract", func(c *Config) { c.DocumentSources = map[string]string{"guide": "/synthetic/two.md"} }},
		{"native-parser", "document.extract", func(c *Config) { c.NativeParserPath = "/synthetic/parser-two" }},
		{"repository", "repo.inspect", func(c *Config) { c.Workspace = "/synthetic/repo-two" }},
		{"mcp-configuration", "atrium.snapshot", func(c *Config) { c.MCPConfig = "/synthetic/mcp-two.json" }},
		{"browser-runtime", "browser.inspect", func(c *Config) { c.NodePath = "/synthetic/node-two" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := base
			tc.change(&changed)
			require.NotEqual(t, ref(base, tc.kind), ref(changed, tc.kind))
			require.Equal(t, ref(base, tc.kind), ref(base, tc.kind))
		})
	}
}
