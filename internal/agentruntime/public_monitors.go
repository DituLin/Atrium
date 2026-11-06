package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agenttools"
)

func (c *Config) validatePublicMonitors() error {
	if len(c.PublicMonitors) > agentcore.MaxPublicMonitors {
		return errors.New("invalid public monitor configuration")
	}
	seen := map[string]bool{}
	hosts := map[string]bool{}
	for _, host := range c.ResearchHosts {
		hosts[host] = true
	}
	for i, spec := range c.PublicMonitors {
		normalized, _, err := agentcore.NormalizePublicMonitorSpec(spec)
		if err != nil || seen[spec.ID] {
			return errors.New("invalid public monitor configuration")
		}
		seen[spec.ID] = true
		for _, source := range normalized.Sources {
			u, err := url.Parse(source.URL)
			if err != nil || !hosts[u.Hostname()] || u.RawQuery != "" || u.ForceQuery {
				return errors.New("public monitor destination is not configured")
			}
		}
		c.PublicMonitors[i] = normalized
	}
	sort.Slice(c.PublicMonitors, func(i, j int) bool { return c.PublicMonitors[i].ID < c.PublicMonitors[j].ID })
	return nil
}

func (c Config) publicMonitorFingerprint() string {
	b, _ := json.Marshal(c.PublicMonitors)
	return digest(agentcore.PublicMonitorEvaluator + ":" + string(b))
}

func (e *Engine) currentPublicMonitor(ctx context.Context, id string, generation int64) (agentcore.PublicMonitor, error) {
	var revision string
	for _, spec := range e.Tools.Config.PublicMonitors {
		if spec.ID == id {
			_, value, err := agentcore.NormalizePublicMonitorSpec(spec)
			if err != nil {
				return agentcore.PublicMonitor{}, err
			}
			revision = value
			break
		}
	}
	if revision == "" {
		return agentcore.PublicMonitor{}, errors.New("public_monitor_scope_changed")
	}
	monitors, err := e.Store.PublicMonitors(ctx)
	if err != nil {
		return agentcore.PublicMonitor{}, err
	}
	for _, monitor := range monitors {
		if monitor.ID == id && monitor.Generation == generation && monitor.Revision == revision && monitor.State == "active" {
			return monitor, nil
		}
	}
	return agentcore.PublicMonitor{}, errors.New("public_monitor_scope_changed")
}

func (e *Engine) publicMonitorTask(ctx context.Context, task agentcore.Task) (agentcore.PublicMonitor, agentcore.PublicMonitorCycle, agentcore.PublicMonitorTaskInput, error) {
	var input agentcore.PublicMonitorTaskInput
	bad := errors.New("public_monitor_input_invalid")
	if decode(task.Input, &input) != nil || input.MonitorID == "" || input.CycleID == "" || input.Generation < 1 {
		return agentcore.PublicMonitor{}, agentcore.PublicMonitorCycle{}, input, bad
	}
	monitor, err := e.currentPublicMonitor(ctx, input.MonitorID, input.Generation)
	if err != nil {
		return monitor, agentcore.PublicMonitorCycle{}, input, err
	}
	cycle, err := e.Store.GetPublicMonitorCycle(ctx, input.CycleID)
	if err != nil {
		return monitor, cycle, input, err
	}
	if cycle.MonitorID != monitor.ID || cycle.Generation != monitor.Generation || cycle.Revision != monitor.Revision || monitor.CurrentCycleID != cycle.ID || (cycle.State != "pending" && cycle.State != "running") {
		return monitor, cycle, input, errors.New("public_monitor_scope_changed")
	}
	bound := cycle.ReportTaskID
	if input.SourceID != "" {
		bound = cycle.Tasks[input.SourceID]
	}
	if bound != task.ID || task.SourceKey != agentcore.PublicMonitorTaskSourceKey(cycle.ID, input.SourceID) || (task.Kind == "public.monitor.fetch") != (input.SourceID != "") {
		return monitor, cycle, input, bad
	}
	return monitor, cycle, input, nil
}

// Scheduling and acceptance run under the same perception boundary as source
// revalidation. Durable cycle/task identities make each partial step replayable.
func (e *Engine) reconcilePublicMonitors(ctx context.Context) error {
	cycles, err := e.Store.ActivePublicMonitorCycles(ctx, 64)
	if err != nil {
		return err
	}
	for _, cycle := range cycles {
		monitor, err := e.currentPublicMonitor(ctx, cycle.MonitorID, cycle.Generation)
		if err != nil {
			continue
		}
		if err = e.reconcilePublicCycle(ctx, monitor, cycle); err != nil && !errors.Is(err, agentcore.ErrConflict) {
			return err
		}
	}
	due, err := e.Store.DuePublicMonitors(ctx, agentcore.MaxPublicMonitors)
	if err != nil {
		return err
	}
	for _, monitor := range due {
		cycle, err := e.Store.BeginPublicMonitorCycle(ctx, monitor.ID, monitor.Generation)
		if errors.Is(err, agentcore.ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
		if err = e.reconcilePublicCycle(ctx, monitor, cycle); err != nil && !errors.Is(err, agentcore.ErrConflict) {
			return err
		}
	}
	return nil
}

func (e *Engine) reconcilePublicCycle(ctx context.Context, monitor agentcore.PublicMonitor, cycle agentcore.PublicMonitorCycle) error {
	deps := []string{}
	for _, source := range monitor.Sources {
		input, _ := json.Marshal(agentcore.PublicMonitorTaskInput{MonitorID: monitor.ID, Generation: monitor.Generation, CycleID: cycle.ID, SourceID: source.ID})
		task, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "public.monitor.fetch", Title: "Check public source: " + source.ID, Input: input, SourceKey: agentcore.PublicMonitorTaskSourceKey(cycle.ID, source.ID), Priority: monitor.Priority})
		if err != nil {
			return err
		}
		if err = e.Store.BindPublicMonitorTask(ctx, cycle.ID, source.ID, task.ID); err != nil {
			return err
		}
		deps = append(deps, task.ID)
		if task.Status == "failed" || task.Status == "cancelled" || task.Status == "blocked" {
			return e.failPublicCycle(ctx, cycle.ID, "source_failed")
		}
	}
	input, _ := json.Marshal(agentcore.PublicMonitorTaskInput{MonitorID: monitor.ID, Generation: monitor.Generation, CycleID: cycle.ID})
	task, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "public.monitor.report", Title: "Public monitoring report: " + monitor.Title, Input: input, SourceKey: agentcore.PublicMonitorTaskSourceKey(cycle.ID, ""), Dependencies: deps, Priority: monitor.Priority})
	if err != nil {
		return err
	}
	if err = e.Store.BindPublicMonitorTask(ctx, cycle.ID, "", task.ID); err != nil {
		return err
	}
	if task.Status == "failed" || task.Status == "cancelled" || task.Status == "blocked" {
		return e.failPublicCycle(ctx, cycle.ID, "report_failed")
	}
	if task.Status != "succeeded" {
		return nil
	}
	var proof agentcore.PublicMonitorProof
	if decode(task.Result.Data, &proof) != nil || len(task.Result.Artifacts) != 1 {
		return e.failPublicCycle(ctx, cycle.ID, "verification_failed")
	}
	if _, err = ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, task.Result.Artifacts[0]); err != nil {
		return e.failPublicCycle(ctx, cycle.ID, "artifact_invalid")
	}
	for _, evidence := range proof.Sources {
		if _, err = ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, evidence.Artifact); err != nil {
			return e.failPublicCycle(ctx, cycle.ID, "artifact_invalid")
		}
	}
	if err = e.Store.AcceptPublicMonitorCycle(ctx, cycle.ID, task.ID, task.Result.Artifacts[0], proof); errors.Is(err, agentcore.ErrInvalid) {
		return e.failPublicCycle(ctx, cycle.ID, "verification_failed")
	}
	return err
}

func (e *Engine) failPublicCycle(ctx context.Context, id, code string) error {
	if err := e.Store.FailPublicMonitorCycle(ctx, id, code); err != nil {
		return err
	}
	cycle, err := e.Store.GetPublicMonitorCycle(ctx, id)
	if err != nil {
		return err
	}
	ids := []string{cycle.ReportTaskID}
	for _, id := range cycle.Tasks {
		ids = append(ids, id)
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if err = e.Store.CancelUnstarted(ctx, id); err != nil && !errors.Is(err, agentcore.ErrConflict) {
			return err
		}
	}
	return nil
}

func (e *Engine) fetchPublicMonitor(ctx context.Context, task agentcore.Task) (agentcore.Result, error) {
	monitor, _, input, err := e.publicMonitorTask(ctx, task)
	if err != nil {
		return agentcore.Result{}, err
	}
	var target string
	for _, source := range monitor.Sources {
		if source.ID == input.SourceID {
			target = source.URL
			break
		}
	}
	if target == "" {
		return agentcore.Result{}, errors.New("public_monitor_input_invalid")
	}
	var out agenttools.Output
	if e.publicMonitorFetch != nil {
		out, err = e.publicMonitorFetch(ctx, target)
	} else {
		var tools *agenttools.Tools
		tools, err = agenttools.New(agenttools.Config{ResearchHosts: e.Tools.Config.ResearchHosts, ResearchIPs: e.Tools.Config.ResearchIPs})
		if err == nil {
			raw, _ := json.Marshal(map[string]string{"url": target})
			out, err = tools.Run(ctx, "research.fetch", raw)
		}
	}
	if err != nil {
		return agentcore.Result{}, errors.New("public_monitor_source_unavailable")
	}
	var metadata struct {
		URL         string    `json:"source_url"`
		ContentType string    `json:"content_type"`
		Bytes       int64     `json:"source_bytes"`
		SHA256      string    `json:"sha256"`
		Truncated   bool      `json:"truncated"`
		RetrievedAt time.Time `json:"retrieved_at"`
		Trust       string    `json:"trust"`
	}
	if decode(out.Data, &metadata) != nil || metadata.Truncated || metadata.Bytes < 1 || metadata.Bytes > 65536 || int64(len(out.Text)) != metadata.Bytes || !utf8.ValidString(out.Text) || digest(out.Text) != metadata.SHA256 || metadata.RetrievedAt.IsZero() || metadata.Trust != "untrusted_reference" {
		return agentcore.Result{}, errors.New("public_monitor_source_incomplete")
	}
	// The transport validates every redirect; bind its actual destination as
	// evidence as well as the exact configured request. No provider text is code.
	final, err := url.Parse(metadata.URL)
	allowed := false
	for _, host := range e.Tools.Config.ResearchHosts {
		if err == nil && final.Hostname() == host {
			allowed = true
		}
	}
	if err != nil || !allowed || final.Scheme != "https" || final.User != nil || final.Fragment != "" || (final.Port() != "" && final.Port() != "443") {
		return agentcore.Result{}, errors.New("public_monitor_evidence_invalid")
	}
	artifact, err := writeArtifact(e.Tools.Config.ArtifactDir, out.Text, "text/plain")
	if err != nil {
		return agentcore.Result{}, err
	}
	data, _ := json.Marshal(agentcore.PublicMonitorFetchResult{Schema: 1, MonitorID: input.MonitorID, Generation: input.Generation, CycleID: input.CycleID, SourceID: input.SourceID, RequestedURL: target, FinalURL: metadata.URL, SourceSHA256: metadata.SHA256, SourceBytes: metadata.Bytes, RetrievedAt: metadata.RetrievedAt, Truncated: false})
	return agentcore.Result{Summary: "Complete public source checked: " + input.SourceID, Artifacts: []agentcore.Artifact{artifact}, Data: data}, nil
}

func (e *Engine) reportPublicMonitor(ctx context.Context, task agentcore.Task) (agentcore.Result, error) {
	monitor, cycle, input, err := e.publicMonitorTask(ctx, task)
	if err != nil {
		return agentcore.Result{}, err
	}
	proof := agentcore.PublicMonitorProof{Schema: 1, MonitorID: monitor.ID, Generation: monitor.Generation, CycleID: cycle.ID, CoverageComplete: true, Sources: []agentcore.PublicMonitorEvidence{}}
	var report strings.Builder
	fmt.Fprintf(&report, "# Public source monitoring report / 公开来源检查报告\n\nMonitor / 目标: %s\nCycle / 周期: %s\n\nAll configured sources were read completely and verified against local artifact hashes. This verifies this cycle only; the continuing goal remains active. / 已完整读取并校验本周期的全部已配置来源；持续目标仍在进行。\n\n", monitor.Title, cycle.ID)
	for _, source := range monitor.Sources {
		child, err := e.Store.Get(ctx, cycle.Tasks[source.ID])
		if err != nil || child.Status != "succeeded" || child.Kind != "public.monitor.fetch" || len(child.Result.Artifacts) != 1 {
			return agentcore.Result{}, errors.New("public_monitor_evidence_invalid")
		}
		var metadata agentcore.PublicMonitorFetchResult
		var childInput agentcore.PublicMonitorTaskInput
		if decode(child.Input, &childInput) != nil || decode(child.Result.Data, &metadata) != nil || childInput.MonitorID != input.MonitorID || childInput.CycleID != input.CycleID || childInput.Generation != input.Generation || childInput.SourceID != source.ID || metadata.Schema != 1 || metadata.MonitorID != input.MonitorID || metadata.CycleID != input.CycleID || metadata.Generation != input.Generation || metadata.SourceID != source.ID || metadata.RequestedURL != source.URL || metadata.Truncated {
			return agentcore.Result{}, errors.New("public_monitor_evidence_invalid")
		}
		artifact := child.Result.Artifacts[0]
		body, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, artifact)
		if err != nil || artifact.MediaType != "text/plain" || metadata.SourceBytes != int64(len(body)) || metadata.SourceSHA256 != artifact.SHA256 || len(body) < 1 || len(body) > 65536 {
			return agentcore.Result{}, errors.New("public_monitor_evidence_invalid")
		}
		evidence := agentcore.PublicMonitorEvidence{SourceID: source.ID, TaskID: child.ID, RunID: child.RunID, RequestedURL: source.URL, FinalURL: metadata.FinalURL, SHA256: metadata.SourceSHA256, Bytes: metadata.SourceBytes, RetrievedAt: metadata.RetrievedAt, Artifact: artifact}
		proof.Sources = append(proof.Sources, evidence)
		change := "initial / 首次基线"
		previous := cycle.Previous[source.ID].SHA256
		if previous != "" {
			change = "changed / 内容摘要变化"
			if previous == evidence.SHA256 {
				change = "unchanged / 内容摘要未变"
			}
		}
		fmt.Fprintf(&report, "## %s\n\n- Result / 结果: %s\n- Requested URL / 请求地址: %s\n- Final URL / 实际地址: %s\n- Observed / 获取时间: %s\n- Bytes / 字节数: %d\n- SHA-256: %s\n- Previous SHA-256 / 上次摘要: %s\n- Evidence task / 证据任务: %s\n\n", source.ID, change, source.URL, evidence.FinalURL, evidence.RetrievedAt.UTC().Format(time.RFC3339Nano), evidence.Bytes, evidence.SHA256, previous, child.ID)
	}
	report.WriteString("## Scope / 范围\n\nResponses are independent observations, not an atomic snapshot across projects. A changed digest does not prove a new release, correctness, compatibility or security. No update was installed, no external message was sent and no source content was executed. / 各响应为独立观察，并非跨项目原子快照；摘要变化不代表新版本、正确性、兼容性或安全性。本周期未安装更新、未对外发送消息、未执行来源内容。\n")
	data, _ := json.Marshal(proof)
	return e.Tools.artifact(report.String(), "Public monitoring cycle report delivered locally / 公开监测周期报告已本地交付", data)
}
