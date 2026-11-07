package agentruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func projectConfigFixture(t *testing.T) Config {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d, "peer.json")
	b, _ := json.Marshal(ProjectCompanionCredentials{CompanionID: "local-reader", ProjectID: "synthetic", Token: strings.Repeat("a", 64)})
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return Config{ProjectListen: "127.0.0.1:8791", DataDir: d, ProjectSources: []ProjectSource{{ID: "synthetic", Paths: []string{"README.md", "src/main.go"}}}, ProjectCompanionFile: p}
}
func TestProjectConfigurationScopeAndCredentials(t *testing.T) {
	c := projectConfigFixture(t)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	specs, err := c.ProjectScopeSpecs()
	if err != nil || len(specs) != 1 || specs[0].SelectionDigest != "c4ff11d0a7acb9075e28af9102c323b6c50f26cbf109287f2b89fda427942126" {
		t.Fatalf("scope mismatch: %v", err)
	}
	for _, cap := range c.Capabilities() {
		if cap.Name == "project.snapshot" && (!cap.Available || cap.MaxLevel != 1 || cap.Risk != "read" || cap.PolicyRef == "") {
			t.Fatal("invalid capability")
		}
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), strings.Repeat("a", 64)) {
		t.Fatal("credentials serialized into config")
	}
	for _, variant := range []string{"public", "symlink", "wrong-project", "duplicate-key", "multi-project", "no-file", "traversal", "secret", "malformed-token", "too-long-id"} {
		t.Run(variant, func(t *testing.T) {
			c := projectConfigFixture(t)
			p := c.ProjectCompanionFile
			switch variant {
			case "public":
				os.Chmod(p, 0644)
			case "symlink":
				os.Rename(p, p+".real")
				os.Symlink(p+".real", p)
			case "wrong-project":
				c.ProjectSources[0].ID = "different"
			case "duplicate-key":
				os.WriteFile(p, []byte(`{"companion_id":"a","companion_id":"b","project_id":"synthetic","token":"`+strings.Repeat("a", 64)+`"}`), 0600)
			case "multi-project":
				c.ProjectSources = append(c.ProjectSources, ProjectSource{ID: "second", Paths: []string{"README.md"}})
			case "no-file":
				c.ProjectCompanionFile = ""
			case "traversal":
				c.ProjectSources[0].Paths = []string{"../README.md"}
			case "secret":
				c.ProjectSources[0].Paths = []string{".env"}
			case "too-long-id":
				c.ProjectSources[0].ID = strings.Repeat("a", 49)
			case "malformed-token":
				os.WriteFile(p, []byte(`{"companion_id":"a","project_id":"synthetic","token":"wrong"}`), 0600)
			}
			if c.Validate() == nil {
				t.Fatal("unsafe project config accepted")
			}
		})
	}
}
func TestProjectNotAvailableToModelPlanner(t *testing.T) {
	if err := validatePlan([]PlanStep{{ID: "read", Title: "Read project", Kind: "project.snapshot", Input: json.RawMessage(`{}`)}}); err == nil {
		t.Fatal("native project read exposed to model planner")
	}
}
