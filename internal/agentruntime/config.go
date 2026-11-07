package agentruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agenttools"
)

type Source struct {
	Name             string `json:"name"`
	Path             string `json:"path"`
	Priority         int    `json:"priority"`
	PlanUnstructured bool   `json:"plan_unstructured,omitempty"`
}
type Config struct {
	ProjectListen        string                        `json:"project_listen,omitempty"`
	ProjectSources       []ProjectSource               `json:"project_sources,omitempty"`
	ProjectCompanionFile string                        `json:"project_companion_file,omitempty"`
	ProjectPolicy        string                        `json:"-"`
	PublicResearchGoals  []agentcore.ResearchGoalSpec  `json:"public_research_goals,omitempty"`
	PublicMonitors       []agentcore.PublicMonitorSpec `json:"public_monitors,omitempty"`
	RunnerRoot           string                        `json:"runner_root,omitempty"`
	RunnerPythonPath     string                        `json:"runner_python_path,omitempty"`
	RunnerAdapterPath    string                        `json:"runner_adapter_path,omitempty"`
	RunnerFingerprint    string                        `json:"-"`
	DevelopmentSources   map[string]DevelopmentSource  `json:"development_sources"`
	DocumentSources      map[string]string             `json:"document_sources"`
	ResearchIPs          map[string][]string           `json:"research_ips"`
	ResearchHosts        []string                      `json:"research_hosts"`
	NativeParserPath     string                        `json:"native_parser_path"`
	BrowserChannel       string                        `json:"browser_channel"`
	BrowserAdapterPath   string                        `json:"browser_adapter_path"`
	DataDir              string                        `json:"data_dir"`
	Listen               string                        `json:"listen"`
	ArtifactDir          string                        `json:"-"`
	Workspace            string                        `json:"workspace"`
	Sources              []Source                      `json:"sources"`
	Workers              int                           `json:"workers"`
	PollSeconds          int                           `json:"poll_seconds"`
	TaskTimeoutSeconds   int                           `json:"task_timeout_seconds"`
	MaxStorageMB         int                           `json:"max_storage_mb"`
	MaxTasksPerHour      int                           `json:"max_tasks_per_hour"`
	NodePath             string                        `json:"node_path"`
	AdapterPath          string                        `json:"adapter_path"`
	ModelEnvFile         string                        `json:"model_env_file"`
	MCPConfig            string                        `json:"mcp_config"`
	PerceiveAtrium       bool                          `json:"perceive_atrium"`
	DesktopNotifications bool                          `json:"desktop_notifications"`
	ModelDestination     string                        `json:"-"`
	ModelFingerprint     string                        `json:"-"`
	ModelDataPolicy      string                        `json:"model_data_policy"`
	ModelPlans           bool                          `json:"model_plans"`
}

func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, errors.New("cannot read agent configuration")
	}
	if len(b) > 65536 || decode(b, &c) != nil {
		return c, errors.New("invalid agent configuration")
	}
	return c, c.Validate()
}
func (c *Config) Validate() error {
	if !filepath.IsAbs(c.DataDir) {
		return errors.New("data_dir must be absolute")
	}
	if c.ModelDataPolicy == "" {
		c.ModelDataPolicy = "approval"
	}
	if c.ModelDataPolicy != "approval" && c.ModelDataPolicy != "operator-approved" {
		return errors.New("invalid model_data_policy")
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8790"
	}
	if c.Workers == 0 {
		c.Workers = 2
	}
	if c.Workers < 1 || c.Workers > 8 {
		return errors.New("workers must be 1..8")
	}
	if c.PollSeconds == 0 {
		c.PollSeconds = 60
	}
	if c.PollSeconds < 5 || c.PollSeconds > 86400 {
		return errors.New("poll_seconds must be 5..86400")
	}
	if c.TaskTimeoutSeconds == 0 {
		c.TaskTimeoutSeconds = 120
	}
	if c.TaskTimeoutSeconds < 5 || c.TaskTimeoutSeconds > 600 {
		return errors.New("task_timeout_seconds must be 5..600")
	}
	if c.MaxStorageMB == 0 {
		c.MaxStorageMB = 1024
	}
	if c.MaxStorageMB < 1 || c.MaxStorageMB > 1048576 {
		return errors.New("max_storage_mb must be 1..1048576")
	}
	if c.MaxTasksPerHour == 0 {
		c.MaxTasksPerHour = 24
	}
	if c.MaxTasksPerHour < 1 || c.MaxTasksPerHour > 1000 {
		return errors.New("max_tasks_per_hour must be 1..1000")
	}
	if c.BrowserChannel != "" && c.BrowserChannel != "chrome" {
		return errors.New("browser_channel must be empty or chrome")
	}
	if len(c.Sources) > 32 {
		return errors.New("too many sources")
	}
	names := map[string]bool{}
	for _, s := range c.Sources {
		if (strings.HasPrefix(s.Name, "atrium:") || (s.Name == "atrium" && c.PerceiveAtrium && c.MCPConfig != "")) || s.Name == "" || len(s.Name) > 100 || s.Priority < 0 || s.Priority > 100 || names[s.Name] || !filepath.IsAbs(s.Path) {
			return errors.New("invalid context source")
		}
		names[s.Name] = true
	}
	for _, p := range []string{c.Workspace, c.NodePath, c.AdapterPath, c.ModelEnvFile, c.MCPConfig, c.NativeParserPath, c.BrowserAdapterPath} {
		if p != "" && !filepath.IsAbs(p) {
			return errors.New("runtime paths must be absolute")
		}
	}
	if _, err := agenttools.New(agenttools.Config{Sources: c.DocumentSources, ResearchHosts: c.ResearchHosts, ResearchIPs: c.ResearchIPs, NativeParserPath: c.NativeParserPath}); err != nil {
		return errors.New("invalid document or research configuration")
	}
	if err := c.validateProjects(); err != nil {
		return err
	}
	if err := c.validatePublicMonitors(); err != nil {
		return err
	}
	if err := c.validateResearchGoals(); err != nil {
		return err
	}
	if err := c.validateDevelopmentSources(); err != nil {
		return err
	}
	if err := c.validateRunner(); err != nil {
		return err
	}
	c.ArtifactDir = filepath.Join(c.DataDir, "artifacts")
	if c.ModelEnvFile != "" && c.AdapterPath != "" {
		fingerprint, err := c.modelFingerprint()
		if err != nil {
			return errors.New("model configuration cannot be validated")
		}
		c.ModelFingerprint = fingerprint
		c.ModelDestination, err = c.modelDestination()
		if err != nil {
			return errors.New("invalid model destination")
		}
	}
	return nil
}
func decode(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func (c Config) timeout() time.Duration { return time.Duration(c.TaskTimeoutSeconds) * time.Second }
func (c Config) Capabilities() []agentcore.Capability {
	modelRisk := "sensitive"
	if c.ModelDataPolicy == "operator-approved" {
		modelRisk = "local"
	}
	model := c.NodePath != "" && c.AdapterPath != "" && c.ModelEnvFile != ""
	networkSettings, _ := json.Marshal(struct {
		Hosts                                 []string
		IPs                                   map[string][]string
		BrowserPath, BrowserChannel, NodePath string
	}{c.ResearchHosts, c.ResearchIPs, c.BrowserAdapterPath, c.BrowserChannel, c.NodePath})
	networkPolicy := digest(string(networkSettings))
	documentSettings, _ := json.Marshal(struct {
		Sources map[string]string
		Parser  string
	}{c.DocumentSources, c.NativeParserPath})
	networkDestination := "HTTPS hosts, including redirects: " + strings.Join(c.ResearchHosts, ", ")
	return []agentcore.Capability{
		{Name: "project.snapshot", PolicyRef: c.ProjectPolicy, Risk: "read", MaxLevel: 1, Available: len(c.ProjectSources) == 1 && c.ProjectPolicy != ""},
		{Name: "public.research.plan", PolicyRef: c.researchGoalFingerprint(), Destination: c.ModelDestination, Risk: modelRisk, MaxLevel: 2, Available: model && len(c.PublicResearchGoals) > 0},
		{Name: "public.research.analyze", PolicyRef: c.researchGoalFingerprint(), Destination: c.ModelDestination, Risk: modelRisk, MaxLevel: 3, Available: model && len(c.PublicResearchGoals) > 0},
		{Name: "public.research.synthesize", PolicyRef: c.researchGoalFingerprint(), Destination: c.ModelDestination, Risk: modelRisk, MaxLevel: 3, Available: model && len(c.PublicResearchGoals) > 0},
		{Name: "public.research.verify", PolicyRef: c.researchGoalFingerprint(), Risk: "local", MaxLevel: 3, Available: len(c.PublicResearchGoals) > 0},
		{Name: "public.monitor.fetch", PolicyRef: digest(networkPolicy + ":" + c.publicMonitorFingerprint()), Destination: networkDestination, Risk: "read", MaxLevel: 1, Available: len(c.PublicMonitors) > 0},
		{Name: "public.monitor.report", PolicyRef: c.publicMonitorFingerprint(), Risk: "local", MaxLevel: 3, Available: len(c.PublicMonitors) > 0},
		{Name: "development.test", PolicyRef: digest(c.RunnerFingerprint + ":" + c.developmentFingerprint()), Risk: "local", MaxLevel: 3, Available: c.runnerConfigured()},
		{Name: "development.snapshot", PolicyRef: c.developmentFingerprint(), Risk: "read", MaxLevel: 1, Available: len(c.DevelopmentSources) > 0},
		{Name: "development.propose", PolicyRef: digest(c.ModelFingerprint + ":" + c.developmentFingerprint()), Destination: c.ModelDestination, Risk: modelRisk, MaxLevel: 3, Available: model && len(c.DevelopmentSources) > 0},
		{Name: "research.fetch", PolicyRef: networkPolicy, Destination: networkDestination, Risk: "read", MaxLevel: 1, Available: len(c.ResearchHosts) > 0},
		{Name: "document.extract", PolicyRef: digest(string(documentSettings)), Risk: "read", MaxLevel: 1, Available: len(c.DocumentSources) > 0},
		{Name: "browser.inspect", PolicyRef: networkPolicy, Destination: networkDestination, Risk: "read", MaxLevel: 1, Available: c.NodePath != "" && c.BrowserAdapterPath != "" && len(c.ResearchHosts) > 0},
		{Name: "context.digest", Risk: "local", MaxLevel: 1, Available: true},
		{Name: "repo.inspect", PolicyRef: digest(c.Workspace), Risk: "read", MaxLevel: 1, Available: c.Workspace != ""},
		{Name: "document.draft", PolicyRef: c.ModelFingerprint, Destination: c.ModelDestination, Risk: modelRisk, MaxLevel: 3, Available: model},
		{Name: "task.plan", PolicyRef: c.ModelFingerprint, Destination: c.ModelDestination, Risk: modelRisk, MaxLevel: 2, Available: model && c.ModelPlans},
		{Name: "delivery.review", Risk: "sensitive", MaxLevel: 4, Available: true},
		{Name: "atrium.snapshot", PolicyRef: digest(c.MCPConfig), Risk: "read", MaxLevel: 1, Available: c.MCPConfig != ""},
	}
}
