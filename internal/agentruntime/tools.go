package agentruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/agentcontext"
	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agenttools"
	"github.com/DituLin/Atrium/internal/homemcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Tools struct{ Config Config }
type TextInput struct {
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

func (t *Tools) Execute(ctx context.Context, kind string, raw json.RawMessage) (agentcore.Result, error) {
	switch kind {
	case "development.snapshot":
		return t.developmentSnapshot(ctx, raw)
	case "development.propose":
		return t.developmentPropose(ctx, raw)
	case "research.fetch", "document.extract":
		tool, err := agenttools.New(agenttools.Config{Sources: t.Config.DocumentSources, ResearchHosts: t.Config.ResearchHosts, ResearchIPs: t.Config.ResearchIPs, NativeParserPath: t.Config.NativeParserPath})
		if err != nil {
			return agentcore.Result{}, errors.New("capability_config_invalid")
		}
		out, err := tool.Run(ctx, kind, raw)
		if err != nil {
			return agentcore.Result{}, err
		}
		return t.artifact(out.Text, out.Summary, out.Data)
	case "browser.inspect":
		if t.Config.NodePath == "" || t.Config.BrowserAdapterPath == "" {
			return agentcore.Result{}, errors.New("browser_unconfigured")
		}
		hosts, _ := json.Marshal(t.Config.ResearchHosts)
		ips, _ := json.Marshal(t.Config.ResearchIPs)
		out, err := runBounded(ctx, t.Config.NodePath, []string{t.Config.BrowserAdapterPath}, t.Config.DataDir, []string{"PATH=/usr/bin:/bin:/opt/homebrew/bin", "ATRIUM_BROWSER_HOSTS=" + string(hosts), "ATRIUM_BROWSER_CHANNEL=" + t.Config.BrowserChannel, "ATRIUM_BROWSER_IPS=" + string(ips)}, raw)
		if err != nil {
			return agentcore.Result{}, err
		}
		var result struct {
			Text    string          `json:"text"`
			Summary string          `json:"summary"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal(out, &result) != nil || result.Text == "" {
			return agentcore.Result{}, errors.New("browser_result_invalid")
		}
		return t.artifact(result.Text, result.Summary, result.Data)
	case "context.digest":
		var in TextInput
		if decode(raw, &in) != nil || len(in.Text) == 0 || len(in.Text) > 65536 {
			return agentcore.Result{}, errors.New("invalid_digest_input")
		}
		items, err := agentcontext.Extract(in.Text, agentcontext.Options{SourceID: "task-context", BasePriority: 50, Now: time.Now()})
		if err != nil {
			return agentcore.Result{}, errors.New("invalid_digest_context")
		}
		todos := []string{}
		for _, item := range items {
			if item.Kind == "action" && item.State == "open" {
				todos = append(todos, "- [ ] "+item.Text)
			}
		}
		data, _ := json.Marshal(map[string]any{"todos": todos, "context": items, "source_sha256": digest(in.Text), "characters": len([]rune(in.Text))})
		content := "# " + in.Title + "\n\n## Open items\n\n" + strings.Join(todos, "\n") + "\n\n## Source context\n\n" + in.Text
		return t.artifact(content, "Context reviewed; open items extracted", data)
	case "repo.inspect":
		var in struct{}
		if decode(raw, &in) != nil || t.Config.Workspace == "" {
			return agentcore.Result{}, errors.New("invalid_repo_input")
		}
		// Fixed read-only commands. No caller-controlled arguments or environment.
		out, err := runBounded(ctx, "git", []string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "status", "--short", "--branch"}, t.Config.Workspace, []string{"PATH=/usr/bin:/bin:/opt/homebrew/bin", "GIT_OPTIONAL_LOCKS=0"}, nil)
		if err != nil {
			return agentcore.Result{}, err
		}
		return t.artifact("# Repository status\n\n```text\n"+string(out)+"\n```\n", "Repository status inspected", nil)
	case "document.draft":
		var in TextInput
		if decode(raw, &in) != nil || len(in.Text) == 0 || len(in.Text) > 32768 {
			return agentcore.Result{}, errors.New("invalid_draft_input")
		}
		out, err := t.model(ctx, "draft", in.Text)
		if err != nil {
			return agentcore.Result{}, err
		}
		return t.artifact(out.Text, out.Summary, out.Usage)
	case "delivery.review":
		var in struct {
			Artifact  agentcore.Artifact   `json:"artifact"`
			Artifacts []agentcore.Artifact `json:"artifacts,omitempty"`
			Note      string               `json:"note"`
		}
		if decode(raw, &in) != nil || len(in.Artifacts) > 64 || len(in.Note) > 4096 {
			return agentcore.Result{}, errors.New("invalid_delivery")
		}
		artifacts := in.Artifacts
		if len(artifacts) == 0 {
			artifacts = []agentcore.Artifact{in.Artifact}
		} else if in.Artifact.Path != "" && in.Artifact != artifacts[0] {
			return agentcore.Result{}, errors.New("invalid_delivery")
		}
		seen := map[string]bool{}
		receipt := "# Approved local delivery\n\n" + in.Note + "\n"
		for _, a := range artifacts {
			if seen[a.Path] || VerifyArtifact(t.Config.ArtifactDir, a) != nil {
				return agentcore.Result{}, errors.New("invalid_delivery")
			}
			seen[a.Path] = true
			receipt += "\nArtifact SHA-256: " + a.SHA256 + " (" + a.MediaType + ")\n"
		}
		// A local receipt only: no code application, execution, message or publishing.
		return t.artifact(receipt, "Approved artifacts delivered to local task center", nil)
	case "atrium.snapshot":
		var in struct{}
		if decode(raw, &in) != nil {
			return agentcore.Result{}, errors.New("invalid_snapshot_input")
		}
		out, err := t.AtriumSnapshot(ctx)
		if err != nil {
			return agentcore.Result{}, err
		}
		return t.artifact("# Atrium context\n\n```json\n"+string(out)+"\n```\n", "Authorized Atrium context refreshed", out)
	default:
		return agentcore.Result{}, errors.New("unsupported_tool")
	}
}
func (t *Tools) artifact(content, summary string, data json.RawMessage) (agentcore.Result, error) {
	a, err := writeArtifact(t.Config.ArtifactDir, content, "text/markdown")
	if err != nil {
		return agentcore.Result{}, err
	}
	if len(summary) > 1000 {
		summary = summary[:1000]
	}
	return agentcore.Result{Summary: summary, Artifacts: []agentcore.Artifact{a}, Data: data}, nil
}
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// ReadSource only reads explicitly configured, bounded regular files.
func ReadSource(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return "", errors.New("invalid_context_source")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("context_source_unavailable")
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) {
		return "", errors.New("context_source_changed")
	}
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(b) > 65536 {
		return "", errors.New("context_source_too_large")
	}
	return string(b), nil
}

type limitBuffer struct {
	data     []byte
	limit    int
	overflow bool
}

func (b *limitBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - len(b.data)
	if len(p) > remaining {
		b.overflow = true
		p = p[:remaining]
	}
	b.data = append(b.data, p...)
	return n, nil
}
func runBounded(ctx context.Context, command string, args []string, dir string, env []string, input []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(string(input))
	cmd.WaitDelay = 2 * time.Second
	out := &limitBuffer{limit: maxArtifactBytes}
	stderr := &limitBuffer{limit: 4096}
	cmd.Stdout = out
	cmd.Stderr = stderr
	configureProcess(cmd)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("tool_timeout_or_cancelled")
		}
		var problem struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(stderr.data, &problem) == nil {
			switch problem.Error.Code {
			case "invalid_request", "invalid_config", "model_unavailable", "model_failed", "invalid_result", "safety_unavailable", "safety_blocked", "timeout", "internal_error":
				return nil, errors.New("adapter_" + problem.Error.Code)
			}
		}
		return nil, errors.New("tool_process_failed")
	}
	if out.overflow || stderr.overflow {
		return nil, errors.New("tool_output_limit")
	}
	return out.data, nil
}

func (t *Tools) AtriumSnapshot(ctx context.Context) (json.RawMessage, error) {
	input, err := t.readAtrium(ctx)
	if err != nil {
		return nil, err
	}
	projection, err := agentcontext.MapAtrium(input, agentcontext.AtriumOptions{Now: time.Now().UTC(), MaxAge: atriumContextMaxAge, MaxFutureSkew: 30 * time.Second, BasePriority: 30})
	if err != nil {
		return nil, errors.New("mcp_result_invalid")
	}
	return json.Marshal(projection)
}
func (t *Tools) readAtrium(ctx context.Context) (agentcontext.AtriumInput, error) {
	input := agentcontext.AtriumInput{SourceID: "atrium"}
	cfg, err := homemcp.LoadConfig(t.Config.MCPConfig)
	if err != nil {
		return input, errors.New("mcp_config_unavailable")
	}
	server, err := homemcp.NewServer(cfg)
	if err != nil {
		return input, errors.New("mcp_server_unavailable")
	}
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, a, nil)
	if err != nil {
		return input, errors.New("mcp_connect_failed")
	}
	defer ss.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "atrium-agent", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		return input, errors.New("mcp_connect_failed")
	}
	defer client.Close()
	total := 0
	for _, name := range []string{"home_get_status", "home_list_family_members", "home_search_archives"} {
		args := map[string]any{}
		if name == "home_search_archives" {
			args["limit"] = 10
		}
		result, callErr := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		observation := agentcontext.AtriumToolResult{Tool: name, ReceivedAt: time.Now().UTC()}
		if callErr != nil || result == nil {
			observation.ErrorCode = "tool_unavailable"
		} else {
			raw, marshalErr := json.Marshal(result.StructuredContent)
			if marshalErr != nil || len(raw) > 32768 || string(raw) == "null" {
				observation.ErrorCode = "invalid_response"
			} else {
				observation.Structured = raw
				total += len(raw)
			}
		}
		if total > 65536 {
			return input, errors.New("mcp_result_limit")
		}
		input.Results = append(input.Results, observation)
	}
	return input, nil
}

func sourceSpec(s Source, content string) agentcore.TaskSpec {
	input, _ := json.Marshal(TextInput{Title: s.Name, Text: content})
	return agentcore.TaskSpec{Kind: "context.digest", Title: "Review " + s.Name, Input: input, SourceKey: fmt.Sprintf("source-v2:%s:%s", s.Name, digest(fmt.Sprintf("%d:%s", s.Priority, content))), Priority: s.Priority, Category: "context"}
}
