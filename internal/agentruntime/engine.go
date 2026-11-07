package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentproject"
	"github.com/DituLin/Atrium/internal/agenttools"
)

// Engine orchestrates fixed capabilities; it never grants permissions from model output.
type Engine struct {
	ProjectBroker  *agentproject.Broker
	projectInit    sync.Once
	projectInitErr error
	// Perception publishes a coherent admission boundary across its individual
	// source transactions. Running work retains its original approved evidence.
	perceptionMu       sync.RWMutex
	perceptionBlocked  bool
	Store              *agentcore.Store
	Tools              *Tools
	Logger             *slog.Logger
	Now                func() time.Time
	publicMonitorFetch func(context.Context, string) (agenttools.Output, error)
}

func (e *Engine) log(code string) {
	if e.Logger != nil {
		e.Logger.Warn("agent_event", "code", code)
	}
}
func (e *Engine) Run(ctx context.Context) {
	if err := e.InitializeProjects(ctx); err != nil {
		e.log("project_initialization_failed")
		return
	}
	observationCtx, stopObserving := context.WithCancel(ctx)
	observationsDone := make(chan struct{})
	go func() { defer close(observationsDone); e.observe(observationCtx) }()
	defer func() { stopObserving(); <-observationsDone }()

	// Revalidate configured evidence and revoke retired sources before any worker
	// can claim a task left approved by the previous process.
	for {
		err := e.recoverRunnerJobs(ctx, true)
		if err != nil {
			err = errors.Join(errPerceptionBarrier, err)
		} else {
			err = e.Perceive(ctx)
		}
		if err == nil {
			break
		}
		e.log("initial_perception_failed")
		if !errors.Is(err, errPerceptionBarrier) {
			break
		} // individual unreadable sources have been suspended
		timer := time.NewTimer(time.Duration(e.Tools.Config.PollSeconds) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	if ctx.Err() != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Duration(e.Tools.Config.PollSeconds) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := e.Perceive(ctx); err != nil {
					e.log("perception_failed")
				}
			}
		}
	}()
	for i := 0; i < e.Tools.Config.Workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				ran, err := e.Tick(ctx, fmt.Sprintf("worker-%d", worker))
				if err != nil {
					e.log("worker_transition_failed")
				}
				if ran {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}(i)
	}
	wg.Wait()
}
func (e *Engine) Perceive(ctx context.Context) (returnErr error) {
	e.perceptionMu.Lock()
	defer func() {
		e.perceptionBlocked = errors.Is(returnErr, errPerceptionBarrier)
		e.perceptionMu.Unlock()
	}()
	if err := e.Store.ReconcileLegacyPolicy(ctx); err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	if err := e.checkStorage(ctx); err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	if err := e.recoverRunnerJobs(ctx, false); err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	specs, err := e.Tools.Config.ProjectScopeSpecs()
	if err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	if err = e.Store.SyncProjectScopes(ctx, specs); err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	if err := e.Store.SyncPublicMonitors(ctx, e.Tools.Config.PublicMonitors); err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	if err := e.Store.SyncResearchGoals(ctx, e.Tools.Config.PublicResearchGoals); err != nil {
		return errors.Join(errPerceptionBarrier, err)
	}
	var errs []error
	// Scheduling can hit queue capacity; existing workers must remain able to
	// drain it. Only scope synchronization above is an admission barrier.
	if err := e.reconcilePublicMonitors(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := e.reconcileResearchGoals(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := e.ReconcileDeliveries(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := e.Notify(ctx); err != nil {
		e.log("notification_failed")
	}
	activeSources := make([]string, 0, len(e.Tools.Config.Sources)+1)
	for _, source := range e.Tools.Config.Sources {
		activeSources = append(activeSources, source.Name)
	}
	if e.Tools.Config.PerceiveAtrium && e.Tools.Config.MCPConfig != "" {
		activeSources = append(activeSources, atriumContextSources...)
	}
	if err := e.retirePlans(ctx, activeSources); err != nil {
		errs = append(errs, errors.Join(errPerceptionBarrier, err))
	}
	if err := e.Store.RetireContextSources(ctx, activeSources); err != nil {
		errs = append(errs, errors.Join(errPerceptionBarrier, err))
	}
	for _, source := range e.Tools.Config.Sources {
		content, err := ReadSource(source.Path)
		if err != nil {
			errs = append(errs, e.suspendSource(ctx, source.Name, err))
			continue
		}
		if err = e.observeSource(ctx, source, content); err != nil {
			errs = append(errs, err)
		}
	}
	if e.Tools.Config.PerceiveAtrium && e.Tools.Config.MCPConfig != "" {
		// Poll the authorized read-only source, but enqueue only changed observations.
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		input, err := e.Tools.readAtrium(readCtx)
		cancel()
		if err != nil {
			errs = append(errs, e.suspendAtrium(ctx, err))
		} else {
			err = e.observeAtrium(ctx, input)
			if err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
func (e *Engine) claim(ctx context.Context, worker string) (*agentcore.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A worker must not wait indefinitely behind a blocked filesystem/MCP
	// observation, or claim against a partially revalidated source collection.
	if !e.perceptionMu.TryRLock() {
		return nil, nil
	}
	defer e.perceptionMu.RUnlock()
	if e.perceptionBlocked {
		return nil, nil
	}
	return e.Store.Claim(ctx, worker, 30*time.Second)
}
func (e *Engine) Tick(ctx context.Context, worker string) (bool, error) {
	task, err := e.claim(ctx, worker)
	if err != nil || task == nil {
		return false, err
	}
	runCtx, cancel := context.WithTimeout(ctx, e.Tools.Config.timeout())
	defer cancel()
	done := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if e.Store.Heartbeat(runCtx, task.ID, task.LeaseToken, 30*time.Second) != nil {
					cancel()
					return
				}
			}
		}
	}()
	var result agentcore.Result
	err = e.checkStorage(runCtx)
	if err != nil { /* Preserve the resource error; no tool or model starts. */
	} else if task.Kind == "project.snapshot" {
		result, err = e.projectSnapshot(runCtx, *task)
	} else if strings.HasPrefix(task.Kind, "public.research.") {
		result, err = e.executeResearch(runCtx, *task)
	} else if task.Kind == "task.plan" {
		result, err = e.plan(runCtx, *task)
	} else if task.Kind == "document.draft" {
		var prepared preparedDraft
		prepared, err = e.prepareDraftInput(runCtx, *task)
		if err == nil {
			result, err = e.Tools.Execute(runCtx, task.Kind, prepared.Input)
		}
		if err == nil {
			err = attachDraftEvidence(&result, prepared.Evidence)
		}
	} else if task.Kind == "development.test" {
		result, err = e.developmentTest(runCtx, *task)
	} else if task.Kind == "public.monitor.fetch" {
		result, err = e.fetchPublicMonitor(runCtx, *task)
	} else if task.Kind == "public.monitor.report" {
		result, err = e.reportPublicMonitor(runCtx, *task)
	} else {
		var input json.RawMessage
		input, err = e.prepareInput(runCtx, *task)
		if err == nil {
			result, err = e.Tools.Execute(runCtx, task.Kind, input)
		}
	}
	close(done)
	<-heartbeatDone
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finishCancel()
	if err == nil {
		for _, a := range result.Artifacts {
			if err = VerifyArtifact(e.Tools.Config.ArtifactDir, a); err != nil {
				break
			}
		}
	}
	if err != nil {
		code := safeToolCode(err)
		if runCtx.Err() != nil {
			code = "tool_timeout_or_cancelled"
		}
		return true, e.Store.Fail(finishCtx, task.ID, task.LeaseToken, code, retryableToolError(err))
	}
	return true, e.Store.Complete(finishCtx, task.ID, task.LeaseToken, result)
}
func (e *Engine) plan(ctx context.Context, task agentcore.Task) (agentcore.Result, error) {
	var input TextInput
	if decode(task.Input, &input) != nil || input.Text == "" || len(input.Text) > 32768 {
		return agentcore.Result{}, errors.New("invalid_plan_input")
	}
	// Persist the proposal before creating children. Recovery reuses the exact plan.
	dir := filepath.Join(e.Tools.Config.DataDir, "plans")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return agentcore.Result{}, err
	}
	path := filepath.Join(dir, task.ID+".json")
	var output ModelOutput
	storedText, readErr := ReadSource(path)
	stored := []byte(storedText)
	if readErr == nil {
		if len(stored) > 131072 || json.Unmarshal(stored, &output) != nil || validatePlan(output.Plan) != nil {
			return agentcore.Result{}, errors.New("stored_plan_invalid")
		}
	} else if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
		return agentcore.Result{}, errors.New("plan_unreadable")
	} else {
		var err error
		output, err = e.Tools.model(ctx, "plan", input.Text)
		if err != nil {
			return agentcore.Result{}, err
		}
		raw, _ := json.Marshal(output)
		if len(raw) > 65536 {
			return agentcore.Result{}, errors.New("plan_too_large")
		}
		if err = atomicPrivateFile(path, raw); err != nil {
			return agentcore.Result{}, err
		}
	}
	ids := map[string]string{}
	for _, step := range output.Plan {
		deps := []string{task.ID}
		for _, dep := range step.Dependencies {
			deps = append(deps, ids[dep])
		}
		child, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: step.Kind, Title: step.Title, Input: step.Input, Dependencies: deps, SourceKey: "plan:" + task.ID + ":" + step.ID, Priority: task.Priority, Category: "planned", ContextSource: task.ContextSource, ContextGeneration: task.ContextGeneration, RequireApproval: step.Kind == "research.fetch" || step.Kind == "browser.inspect"})
		if err != nil {
			return agentcore.Result{}, err
		}
		ids[step.ID] = child.ID
	}
	data, _ := json.Marshal(map[string]any{"children": ids, "usage": output.Usage})
	raw, _ := json.MarshalIndent(output.Plan, "", "  ")
	return e.Tools.artifact("# Task plan\n\n```json\n"+string(raw)+"\n```\n", fmt.Sprintf("Planned %d dependent tasks", len(ids)), data)
}

func retryableToolError(err error) bool {
	if strings.HasPrefix(err.Error(), "project_") {
		return err.Error() == "project_changed_during_read" || err.Error() == "project_deadline_exceeded"
	}
	if strings.HasPrefix(err.Error(), "public_research_") {
		return false
	}
	if strings.HasPrefix(err.Error(), "draft_evidence_") {
		return false
	}
	if strings.HasPrefix(err.Error(), "public_monitor_") {
		return err.Error() == "public_monitor_source_unavailable"
	}
	if strings.HasPrefix(err.Error(), "development_") {
		return false
	}
	switch err.Error() {
	case "invalid_digest_context", "storage_budget_exceeded", "unsafe_state_symlink", "invalid_digest_input", "invalid_repo_input", "invalid_draft_input", "invalid_plan_input", "invalid_delivery", "invalid_snapshot_input", "unsupported_tool", "model_adapter_unconfigured", "model_environment_requires_private_file", "model_environment_unavailable", "invalid_model_environment", "model_environment_key_not_allowed", "model_result_invalid", "invalid_plan_size", "invalid_plan_step", "plan_tool_not_allowed", "plan_requires_topological_order", "adapter_model_unavailable", "adapter_invalid_config", "adapter_safety_unavailable", "model_policy_changed_restart_required", "adapter_invalid_request", "adapter_invalid_result", "invalid tool input", "tool access denied", "unsupported or invalid document":
		return false
	}
	return true
}

func (e *Engine) prepareInput(ctx context.Context, task agentcore.Task) (json.RawMessage, error) {
	if task.Kind == "development.propose" {
		return e.prepareDevelopmentInput(ctx, task)
	}
	if task.Kind == "document.draft" {
		prepared, err := e.prepareDraftInput(ctx, task)
		return prepared.Input, err
	}
	return task.Input, nil
}

func safeToolCode(err error) string {
	if agentproject.ValidErrorCode(err.Error()) || errors.Is(err, agentproject.ErrBusy) {
		return err.Error()
	}
	switch err.Error() {
	case "public_research_artifact_invalid", "public_research_binding_invalid", "public_research_dependency_invalid", "public_research_evidence_invalid", "public_research_input_invalid", "public_research_input_limit", "public_research_prompt_invalid", "public_research_result_invalid", "public_research_scope_changed", "public_research_state_invalid":
		return err.Error()
	}
	switch err.Error() {
	case "draft_evidence_limit", "draft_evidence_invalid":
		return err.Error()
	}
	switch err.Error() {
	case "public_monitor_scope_changed", "public_monitor_input_invalid", "public_monitor_source_unavailable", "public_monitor_source_incomplete", "public_monitor_evidence_invalid":
		return err.Error()
	}
	switch err.Error() {
	case "development_runner_execution_interrupted", "development_runner_cleanup_unconfirmed", "development_runner_recovery_unconfigured", "development_runner_policy_changed", "development_runner_response_invalid", "development_test_profile_unavailable", "development_test_input_invalid":
		return err.Error()
	}
	if strings.HasPrefix(err.Error(), "development_") {
		return "development_validation_failed"
	}
	switch code := err.Error(); code {
	case "invalid_digest_context", "storage_budget_exceeded", "unsafe_state_symlink", "invalid_digest_input", "invalid_repo_input", "invalid_draft_input", "invalid_plan_input", "invalid_delivery", "invalid_snapshot_input", "unsupported_tool", "model_adapter_unconfigured", "model_environment_requires_private_file", "model_environment_unavailable", "invalid_model_environment", "model_environment_key_not_allowed", "model_result_invalid", "invalid_plan_size", "invalid_plan_step", "plan_tool_not_allowed", "plan_requires_topological_order", "adapter_model_unavailable", "adapter_model_failed", "adapter_invalid_config", "adapter_safety_unavailable", "adapter_safety_blocked", "adapter_timeout", "adapter_invalid_request", "adapter_invalid_result", "model_policy_changed_restart_required", "tool_timeout_or_cancelled", "tool_output_limit", "tool_process_failed", "mcp_status_failed", "mcp_config_unavailable", "mcp_server_unavailable", "mcp_connect_failed", "mcp_result_invalid", "artifact_integrity_failure", "browser_unconfigured", "browser_result_invalid":
		return code
	case "invalid tool input":
		return "invalid_tool_input"
	case "tool access denied":
		return "tool_access_denied"
	case "tool unavailable":
		return "tool_unavailable"
	case "tool resource limit exceeded":
		return "tool_resource_limit"
	case "unsupported or invalid document":
		return "document_invalid"
	}
	return "tool_failed"
}
