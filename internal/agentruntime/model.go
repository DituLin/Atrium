package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/agentcore"
)

type PlanStep struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Kind         string          `json:"kind"`
	Input        json.RawMessage `json:"input"`
	Dependencies []string        `json:"dependencies"`
}
type ModelOutput struct {
	Summary  string          `json:"summary"`
	Text     string          `json:"text"`
	Plan     []PlanStep      `json:"plan,omitempty"`
	Usage    json.RawMessage `json:"usage,omitempty"`
	Provider string          `json:"provider,omitempty"`
	Model    string          `json:"model,omitempty"`
}

var modelEnvAllow = map[string]bool{"ATRIUM_AGENT_PROVIDER": true, "ATRIUM_AGENT_MODEL": true, "ATRIUM_AGENT_API_KEY": true, "ATRIUM_AGENT_BASE_URL": true, "ATRIUM_AGENT_TIMEOUT_MS": true, "ATRIUM_AGENT_MAX_TOKENS": true, "SUPERAGENT_API_KEY": true, "ATRIUM_AGENT_SAFETY": true, "OPENAI_API_KEY": true, "ANTHROPIC_API_KEY": true, "GEMINI_API_KEY": true, "OPENROUTER_API_KEY": true, "DEEPSEEK_API_KEY": true, "ATRIUM_AGENT_CODEX_PATH": true, "ATRIUM_AGENT_CODEX_HOME": true}

func modelEnv(path string) ([]string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 16384 {
		return nil, errors.New("model_environment_requires_private_file")
	}
	text, err := ReadSource(path)
	if err != nil {
		return nil, errors.New("model_environment_unavailable")
	}
	b := []byte(text)
	values := map[string]string{}
	if decode(b, &values) != nil {
		return nil, errors.New("invalid_model_environment")
	}
	env := []string{"PATH=/usr/bin:/bin:/opt/homebrew/bin", "LANG=en_US.UTF-8"}
	for k, v := range values {
		if !modelEnvAllow[k] || strings.ContainsRune(v, 0) {
			return nil, errors.New("model_environment_key_not_allowed")
		}
		env = append(env, k+"="+v)
	}
	return env, nil
}
func (t *Tools) model(ctx context.Context, mode, prompt string) (ModelOutput, error) {
	sources := []string{}
	for id := range t.Config.DocumentSources {
		sources = append(sources, id)
	}
	sort.Strings(sources)
	return t.modelWithContext(ctx, mode, prompt, map[string]any{"capabilities": t.Config.Capabilities(), "task_profiles": agentcore.TaskProfiles(), "document_sources": sources, "development_sources": t.Config.developmentIDs(), "research_hosts": t.Config.ResearchHosts})
}

const publicResearchContextVersion = "public-research-context-v1"

// Only explicit public evidence supplied by the bound research task enters this
// request. Do not append the daemon's private document/project registry labels.
func (t *Tools) modelPublicResearch(ctx context.Context, prompt string) (ModelOutput, error) {
	if prompt == "" || len(prompt) > 32768 || !utf8.ValidString(prompt) {
		return ModelOutput{}, errors.New("public_research_prompt_invalid")
	}
	return t.modelWithContext(ctx, "draft", prompt, map[string]any{"profile": "package-metadata-v1", "schema": 1})
}

func (t *Tools) modelWithContext(ctx context.Context, mode, prompt string, modelContext map[string]any) (ModelOutput, error) {
	var out ModelOutput
	if t.Config.ModelFingerprint != "" {
		fingerprint, err := t.Config.modelFingerprint()
		if err != nil || fingerprint != t.Config.ModelFingerprint {
			return out, errors.New("model_policy_changed_restart_required")
		}
	}
	if t.Config.NodePath == "" || t.Config.AdapterPath == "" {
		return out, errors.New("model_adapter_unconfigured")
	}
	env, err := modelEnv(t.Config.ModelEnvFile)
	if err != nil {
		return out, err
	}
	request, _ := json.Marshal(map[string]any{"mode": mode, "prompt": prompt, "context": modelContext})
	raw, err := runBounded(ctx, t.Config.NodePath, []string{t.Config.AdapterPath}, t.Config.DataDir, env, request)
	if err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Text) > maxArtifactBytes || len(out.Summary) > 1000 || (mode == "draft" && strings.TrimSpace(out.Text) == "") {
		return out, errors.New("model_result_invalid")
	}
	if mode == "plan" {
		if err = validatePlan(out.Plan); err != nil {
			return out, err
		}
	}
	return out, nil
}
func validatePlan(plan []PlanStep) error {
	if len(plan) == 0 || len(plan) > 8 {
		return errors.New("invalid_plan_size")
	}
	seen := map[string]bool{}
	steps := map[string]PlanStep{}
	for _, step := range plan {
		if step.ID == "" || len(step.ID) > 64 || seen[step.ID] || step.Title == "" || len(step.Title) > 200 || len(step.Input) > 65536 || !json.Valid(step.Input) {
			return errors.New("invalid_plan_step")
		}
		switch step.Kind {
		case "development.snapshot", "development.propose", "context.digest", "document.draft", "repo.inspect", "atrium.snapshot", "research.fetch", "document.extract", "browser.inspect":
		default:
			return errors.New("plan_tool_not_allowed")
		}
		for _, dep := range step.Dependencies {
			if !seen[dep] {
				return errors.New("plan_requires_topological_order")
			}
		}
		if step.Kind == "development.snapshot" || step.Kind == "development.propose" {
			input, err := developmentRequest(step.Input, step.Kind == "development.propose")
			if err != nil {
				return err
			}
			if step.Kind == "development.propose" {
				if len(step.Dependencies) != 1 {
					return errors.New("development_snapshot_dependency_required")
				}
				parent := steps[step.Dependencies[0]]
				selected, err := developmentRequest(parent.Input, false)
				if parent.Kind != "development.snapshot" || err != nil || selected.RepositoryID != input.RepositoryID {
					return errors.New("development_snapshot_mismatch")
				}
			}
		}
		seen[step.ID] = true
		steps[step.ID] = step
	}
	return nil
}

// Bind consent to the configured model destination, adapter entry point and supplied inventory.
func (c Config) modelFingerprint() (string, error) {
	return c.modelFingerprintForDraftVersion(draftEvidenceVersion)
}

// The production caller always supplies the host constant; the version is not
// configurable through operator configuration or model input.
func (c Config) modelFingerprintForDraftVersion(evidenceVersion int) (string, error) {
	env, err := modelEnv(c.ModelEnvFile)
	if err != nil {
		return "", err
	}
	sort.Strings(env)
	adapter, err := os.ReadFile(c.AdapterPath)
	if err != nil || len(adapter) > 1<<20 {
		return "", errors.New("adapter_unreadable")
	}
	sources := []string{}
	for id := range c.DocumentSources {
		sources = append(sources, id)
	}
	sort.Strings(sources)
	modules := map[string]string{}
	paths, _ := filepath.Glob(filepath.Join(filepath.Dir(c.AdapterPath), "*.mjs"))
	paths = append(paths, filepath.Join(filepath.Dir(c.AdapterPath), "package-lock.json"))
	if len(paths) > 64 {
		return "", errors.New("adapter module limit")
	}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return "", errors.New("invalid adapter module")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		modules[filepath.Base(path)] = digest(string(data))
	}
	raw, _ := json.Marshal(map[string]any{"draft_evidence_version": evidenceVersion, "task_profiles": agentcore.TaskProfiles(), "modules": modules, "environment": env, "adapter": digest(string(adapter)), "adapter_path": c.AdapterPath, "node_path": c.NodePath, "sources": sources, "hosts": c.ResearchHosts, "ips": c.ResearchIPs, "model_plans": c.ModelPlans, "data_policy": c.ModelDataPolicy, "development_sources": c.DevelopmentSources})
	return digest(string(raw)), nil
}

func (c Config) modelDestination() (string, error) {
	env, err := modelEnv(c.ModelEnvFile)
	if err != nil {
		return "", err
	}
	values := map[string]string{}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	provider := values["ATRIUM_AGENT_PROVIDER"]
	if values["ATRIUM_AGENT_CODEX_PATH"] != "" {
		provider = "codex"
	}
	label := provider + " / " + values["ATRIUM_AGENT_MODEL"]
	if endpoint := values["ATRIUM_AGENT_BASE_URL"]; endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" {
			return "", errors.New("invalid endpoint")
		}
		label += " / " + u.Hostname()
	}
	if values["ATRIUM_AGENT_SAFETY"] == "guard" {
		label += " + Superagent safety guard (prompt and output)"
	}
	if len(label) > 500 {
		return "", errors.New("destination too long")
	}
	return label, nil
}
