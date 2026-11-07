package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentproject"
)

// InitializeProjects is called before accepting HTTP traffic and also guarded in
// Run for embedded users. No connection survives process restart by assumption.
func (e *Engine) InitializeProjects(ctx context.Context) error {
	e.projectInit.Do(func() {
		specs, err := e.Tools.Config.ProjectScopeSpecs()
		if err != nil {
			e.projectInitErr = err
			return
		}
		if err = e.Store.SyncProjectScopes(ctx, specs); err != nil {
			e.projectInitErr = err
			return
		}
		if err = e.Store.ResetProjectConnections(ctx); err != nil {
			e.projectInitErr = err
			return
		}
		if len(specs) == 0 {
			return
		}
		peer, err := e.Tools.Config.ReadProjectCompanion()
		if err != nil {
			e.projectInitErr = err
			return
		}
		grants, err := e.Store.ProjectGrants(ctx)
		if err != nil {
			e.projectInitErr = err
			return
		}
		for _, grant := range grants {
			if grant.ProjectID == peer.ProjectID {
				_, e.projectInitErr = e.Store.BindProjectCompanion(ctx, peer.ProjectID, peer.CompanionID, grant.Generation)
				if e.projectInitErr == nil && e.ProjectBroker == nil {
					e.ProjectBroker = agentproject.NewBroker()
				}
				return
			}
		}
		e.projectInitErr = errors.New("project_access_unavailable")
	})
	return e.projectInitErr
}

func (e *Engine) projectSnapshot(ctx context.Context, task agentcore.Task) (agentcore.Result, error) {
	var input agentcore.ProjectSnapshotInput
	if agentproject.StrictDecode(task.Input, &input, 4096) != nil || e.ProjectBroker == nil {
		return agentcore.Result{}, errors.New("project_input_invalid")
	}
	var selected *agentproject.Selection
	for _, source := range e.Tools.Config.ProjectSources {
		if source.ID == input.ProjectID {
			selection, err := agentproject.NewSelection(source.Paths)
			if err != nil || selection.Digest != input.SelectionDigest {
				return agentcore.Result{}, errors.New("project_selection_stale")
			}
			selected = &selection
		}
	}
	if selected == nil {
		return agentcore.Result{}, errors.New("project_access_unavailable")
	}
	check := func(ctx context.Context) error {
		return e.Store.ValidateProjectLease(ctx, task.ID, task.RunID, task.LeaseToken)
	}
	response, err := e.ProjectBroker.Do(ctx, agentproject.Binding{TaskID: task.ID, RunID: task.RunID, ProjectID: input.ProjectID, GrantGeneration: input.GrantGeneration}, *selected, check)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return agentcore.Result{}, errors.New("project_deadline_exceeded")
		}
		if errors.Is(err, agentcore.ErrConflict) || errors.Is(err, agentcore.ErrNotFound) {
			return agentcore.Result{}, errors.New("project_request_stale")
		}
		return agentcore.Result{}, err
	}
	if response.Outcome != "succeeded" {
		return agentcore.Result{}, errors.New(response.ErrorCode)
	}
	// A valid response is still checked against the live lease before filesystem
	// writes. Store.Complete supplies the final atomic grant fence after writing.
	if check(ctx) != nil {
		return agentcore.Result{}, errors.New("project_request_stale")
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return agentcore.Result{}, errors.New("project_input_invalid")
	}
	artifact, err := writeArtifact(e.Tools.Config.ArtifactDir, string(raw), "application/json")
	if err != nil {
		return agentcore.Result{}, err
	}
	files := make([]map[string]any, 0, len(response.Files))
	for _, f := range response.Files {
		files = append(files, map[string]any{"path": f.Path, "bytes": f.Bytes, "sha256": f.SHA256})
	}
	metadata, _ := json.Marshal(map[string]any{"schema": 1, "profile": agentproject.Profile, "project_id": input.ProjectID, "grant_generation": input.GrantGeneration, "selection_digest": input.SelectionDigest, "files": files, "coverage_complete": true, "observed_at": response.ObservedAt, "completed_at": response.CompletedAt, "consistency": "bounded_worktree_observation"})
	return agentcore.Result{Summary: fmt.Sprintf("Observed %d selected project files; bounded working-tree observation, not a Git snapshot", len(files)), Artifacts: []agentcore.Artifact{artifact}, Data: metadata}, nil
}
