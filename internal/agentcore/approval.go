package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"unicode/utf8"
)

// Dependency evidence is bounded for review; ResultSHA256 binds the entire
// immutable result, including every artifact, summary byte and structured value.
// The task ID remains available through Get for a full evidence inspection.
type dependencyEvidence struct {
	TaskID           string     `json:"task_id"`
	Kind             string     `json:"kind"`
	Title            string     `json:"title"`
	ResultSHA256     string     `json:"result_sha256"`
	SummaryExcerpt   string     `json:"summary_excerpt,omitempty"`
	ArtifactsPreview []Artifact `json:"artifacts_preview,omitempty"`
	ArtifactCount    int        `json:"artifact_count"`
	DataSHA256       string     `json:"data_sha256"`
}

func excerpt(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit] + "…"
}
func approvalPayload(ctx context.Context, tx *sql.Tx, t Task, destination string) (json.RawMessage, bool, error) {
	dependencies := make([]dependencyEvidence, 0, len(t.Dependencies))
	for _, id := range t.Dependencies {
		dep, e := get(ctx, tx, id)
		if e != nil {
			return nil, false, e
		}
		if dep.Status != "succeeded" {
			return nil, false, nil
		}
		evidence := dependencyEvidence{TaskID: dep.ID, Kind: dep.Kind, Title: excerpt(dep.Title, 200), ResultSHA256: hash(dep.Result), SummaryExcerpt: excerpt(dep.Result.Summary, 512), ArtifactCount: len(dep.Result.Artifacts), DataSHA256: hash(dep.Result.Data)}
		for i, a := range dep.Result.Artifacts {
			if i == 2 {
				break
			}
			a.Path = excerpt(a.Path, 128)
			a.MediaType = excerpt(a.MediaType, 64)
			evidence.ArtifactsPreview = append(evidence.ArtifactsPreview, a)
		}
		dependencies = append(dependencies, evidence)
	}
	research, researchErr := researchApprovalContext(ctx, tx, t)
	if researchErr != nil {
		return nil, false, researchErr
	}
	payload := struct {
		Research          *researchApproval    `json:"research,omitempty"`
		Kind              string               `json:"kind"`
		Destination       string               `json:"destination,omitempty"`
		Input             json.RawMessage      `json:"input"`
		Dependencies      []dependencyEvidence `json:"dependencies"`
		RequireApproval   bool                 `json:"require_approval,omitempty"`
		ContextSource     string               `json:"context_source,omitempty"`
		ContextGeneration int64                `json:"context_generation,omitempty"`
	}{Research: research, Kind: t.Kind, Destination: destination, Input: t.Input, Dependencies: dependencies, RequireApproval: t.RequireApproval, ContextSource: t.ContextSource, ContextGeneration: t.ContextGeneration}
	raw, e := json.Marshal(payload)
	if e != nil {
		return nil, false, ErrInvalid
	}
	if len(raw) > 256<<10 {
		for i := range payload.Dependencies {
			payload.Dependencies[i].Title = ""
			payload.Dependencies[i].SummaryExcerpt = ""
			payload.Dependencies[i].ArtifactsPreview = nil
		}
		raw, e = json.Marshal(payload)
		if e != nil || len(raw) > 256<<10 {
			return nil, false, ErrInvalid
		}
	}
	return raw, true, nil
}
