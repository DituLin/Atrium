package agentruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentdevelopment"
)

const runnerProfile = "go-stdlib-v1"

type runnerPhase struct {
	ExitCode     int    `json:"exit_code"`
	OOMKilled    bool   `json:"oom_killed"`
	OutputB64    string `json:"output_b64"`
	OutputSHA256 string `json:"output_sha256"`
	OutputBytes  int    `json:"output_bytes"`
	Termination  string `json:"termination"`
}
type runnerResponse struct {
	Schema           int          `json:"schema"`
	JobID            string       `json:"job_id"`
	RequestSHA256    string       `json:"request_sha256"`
	CleanupConfirmed bool         `json:"cleanup_confirmed"`
	Outcome          string       `json:"outcome"`
	Baseline         *runnerPhase `json:"baseline"`
	Candidate        *runnerPhase `json:"candidate"`
}
type runnerJobIdentity struct {
	JobID         string    `json:"job_id"`
	OwnerID       string    `json:"owner_id"`
	RequestSHA256 string    `json:"request_sha256"`
	ProfileDigest string    `json:"profile_digest"`
	ImageDigest   string    `json:"image_digest"`
	DeadlineAt    time.Time `json:"deadline_at"`
}
type runnerRequest struct {
	Schema      int               `json:"schema"`
	Operation   string            `json:"operation"`
	Job         runnerJobIdentity `json:"job"`
	PayloadJSON string            `json:"payload_json,omitempty"`
}
type runnerPayload struct {
	Profile   string                  `json:"profile"`
	Baseline  []agentdevelopment.File `json:"baseline"`
	Candidate []agentdevelopment.File `json:"candidate"`
}

func (c Config) runnerConfigured() bool {
	if c.RunnerRoot == "" || c.RunnerAdapterPath == "" || c.RunnerPythonPath == "" {
		return false
	}
	for _, s := range c.DevelopmentSources {
		if s.TestProfile == runnerProfile {
			return true
		}
	}
	return false
}
func (c *Config) validateRunner() error {
	count := 0
	for _, p := range []string{c.RunnerRoot, c.RunnerPythonPath, c.RunnerAdapterPath} {
		if p != "" {
			count++
			if !filepath.IsAbs(p) || filepath.Clean(p) != p {
				return errors.New("development_runner_invalid_config")
			}
		}
	}
	if count != 0 && count != 3 {
		return errors.New("development_runner_invalid_config")
	}
	for _, s := range c.DevelopmentSources {
		if s.TestProfile != "" && count != 3 {
			return errors.New("development_runner_unconfigured")
		}
	}
	if count == 0 {
		return nil
	}
	fingerprint, _, err := c.runnerFingerprint()
	if err != nil {
		return err
	}
	c.RunnerFingerprint = fingerprint
	return nil
}
func (c Config) runnerFingerprint() (string, string, error) {
	files := map[string]string{}
	for _, p := range []string{c.RunnerAdapterPath, filepath.Join(filepath.Dir(c.RunnerAdapterPath), "runner.py"), filepath.Join(filepath.Dir(c.RunnerAdapterPath), "runner-lock.json")} {
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 512*1024 {
			return "", "", errors.New("development_runner_config_unavailable")
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", "", errors.New("development_runner_config_unavailable")
		}
		files[p] = digest(string(b))
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(c.RunnerAdapterPath), "runner-lock.json"))
	if err != nil {
		return "", "", err
	}
	var lock struct {
		GoImage struct {
			Reference string `json:"reference"`
		} `json:"go_image"`
	}
	if json.Unmarshal(raw, &lock) != nil {
		return "", "", errors.New("development_runner_config_invalid")
	}
	_, image, ok := strings.Cut(lock.GoImage.Reference, "@sha256:")
	if _, err := hex.DecodeString(image); !ok || len(image) != 64 || err != nil || strings.ToLower(image) != image {
		return "", "", errors.New("development_runner_image_invalid")
	}
	value, _ := json.Marshal(map[string]any{"root": c.RunnerRoot, "python": c.RunnerPythonPath, "files": files, "profile": runnerProfile})
	return digest(string(value)), image, nil
}
func runnerVerification(r runnerResponse) string {
	if !r.CleanupConfirmed || r.Outcome != "completed" || r.Candidate == nil || r.Candidate.Termination != "" || r.Candidate.OOMKilled {
		return "unverified"
	}
	if r.Candidate.ExitCode == 0 {
		return "command_passed"
	}
	return "command_failed"
}
func runnerIdentity(job agentcore.RunnerJob) runnerJobIdentity {
	return runnerJobIdentity{JobID: job.JobID, OwnerID: job.OwnerID, RequestSHA256: job.RequestSHA256, ProfileDigest: job.ProfileDigest, ImageDigest: job.ImageDigest, DeadlineAt: job.DeadlineAt}
}
func (e *Engine) callRunner(ctx context.Context, job agentcore.RunnerJob, operation, payload string) (runnerResponse, []byte, error) {
	var result runnerResponse
	cfg := e.Tools.Config
	fingerprint, _, err := cfg.runnerFingerprint()
	if err != nil || fingerprint != cfg.RunnerFingerprint || job.ProfileDigest != fingerprint {
		return result, nil, errors.New("development_runner_policy_changed")
	}
	req, _ := json.Marshal(runnerRequest{Schema: 1, Operation: operation, Job: runnerIdentity(job), PayloadJSON: payload})
	raw, err := runBounded(ctx, cfg.RunnerPythonPath, []string{"-B", cfg.RunnerAdapterPath, "--root", cfg.RunnerRoot}, cfg.DataDir, []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1"}, req)
	if err != nil {
		return result, nil, err
	}
	if !validRunnerResponseJSON(raw) || decode(raw, &result) != nil || result.Schema != 1 || result.JobID != job.JobID || result.RequestSHA256 != job.RequestSHA256 {
		return result, nil, errors.New("development_runner_response_invalid")
	}
	switch result.Outcome {
	case "completed", "timeout", "output_limit", "infrastructure_error", "cancelled", "recovered":
	default:
		return result, nil, errors.New("development_runner_response_invalid")
	}
	for _, phase := range []*runnerPhase{result.Baseline, result.Candidate} {
		if phase == nil {
			continue
		}
		output, err := base64.StdEncoding.Strict().DecodeString(phase.OutputB64)
		if err != nil || len(output) > 65536 || len(output) != phase.OutputBytes || digest(string(output)) != phase.OutputSHA256 || phase.ExitCode < -1 || phase.ExitCode > 255 {
			return result, nil, errors.New("development_runner_response_invalid")
		}
		switch phase.Termination {
		case "", "timeout", "output_limit", "cancelled", "infrastructure_error":
		default:
			return result, nil, errors.New("development_runner_response_invalid")
		}
	}
	if result.Outcome == "completed" && (result.Baseline == nil || result.Candidate == nil) {
		return result, nil, errors.New("development_runner_response_invalid")
	}
	return result, raw, nil
}

// Recovery has no source input and never reruns a container. Unconfirmed cleanup
// keeps the durable reservation active, which fences every new ledger claim.
func (e *Engine) recoverRunnerJobs(ctx context.Context, all bool) error {
	jobs, err := e.Store.RunnerJobs(ctx, 100)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		// Capture time before reading the owner. A lease that was already expired
		// at that boundary cannot be renewed by Heartbeat; a formerly live
		// snapshot must not become eligible merely while this read is delayed.
		now := time.Now()
		if !all && now.Before(job.DeadlineAt) {
			owner, ownerErr := e.Store.Get(ctx, job.TaskID)
			if ownerErr != nil || owner.ID != job.TaskID || owner.Kind != "development.test" || owner.RunID != job.RunID {
				return errors.New("development_runner_cleanup_unconfirmed")
			}
			eligible := owner.Status == "failed" || owner.Status == "cancelled" || owner.Status == "succeeded"
			if owner.Status == "running" && owner.LeaseExpiresAt != nil && !now.Before(*owner.LeaseExpiresAt) {
				eligible = true
			}
			if !eligible {
				continue
			}
		}
		if e.Tools.Config.RunnerRoot == "" {
			return errors.New("development_runner_recovery_unconfigured")
		}
		recoveryCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		result, raw, err := e.callRunner(recoveryCtx, job, "recover", "")
		cancel()
		if err != nil || !result.CleanupConfirmed {
			return errors.New("development_runner_cleanup_unconfirmed")
		}
		if err = e.Store.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "recovered", digest(string(raw))); err != nil {
			return err
		}
	}
	return nil
}
func (e *Engine) developmentTest(ctx context.Context, task agentcore.Task) (agentcore.Result, error) {
	var in struct {
		RepositoryID string `json:"repository_id"`
		ProfileID    string `json:"profile_id"`
	}
	if decode(task.Input, &in) != nil || in.ProfileID != runnerProfile {
		return agentcore.Result{}, errors.New("development_test_input_invalid")
	}
	source, ok := e.Tools.Config.DevelopmentSources[in.RepositoryID]
	if !ok || source.TestProfile != runnerProfile {
		return agentcore.Result{}, errors.New("development_test_profile_unavailable")
	}
	var proposal *agentcore.Task
	for _, id := range task.Dependencies {
		dep, err := e.Store.Get(ctx, id)
		if err != nil || dep.Status != "succeeded" {
			return agentcore.Result{}, errors.New("development_test_dependency_invalid")
		}
		if dep.Kind == "task.plan" {
			continue
		}
		if dep.Kind != "development.propose" || proposal != nil {
			return agentcore.Result{}, errors.New("development_test_dependency_invalid")
		}
		proposal = &dep
	}
	if proposal == nil {
		return agentcore.Result{}, errors.New("development_test_dependency_invalid")
	}
	selected, err := developmentRequest(proposal.Input, true)
	if err != nil || selected.RepositoryID != in.RepositoryID {
		return agentcore.Result{}, errors.New("development_test_source_mismatch")
	}
	prepared, err := e.prepareDevelopmentInput(ctx, *proposal)
	if err != nil {
		return agentcore.Result{}, err
	}
	var bound developmentPrepared
	if decode(prepared, &bound) != nil {
		return agentcore.Result{}, errors.New("development_test_snapshot_invalid")
	}
	data := map[string][]byte{}
	if len(proposal.Result.Artifacts) != 4 {
		return agentcore.Result{}, errors.New("development_test_artifacts_invalid")
	}
	for _, a := range proposal.Result.Artifacts {
		if _, ok := data[a.MediaType]; ok {
			return agentcore.Result{}, errors.New("development_test_artifacts_invalid")
		}
		raw, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, a)
		if err != nil {
			return agentcore.Result{}, err
		}
		data[a.MediaType] = raw
	}
	candidate, err := agentdevelopment.ValidateCandidate(bound.Snapshot, data["application/json"], data["text/x-diff"], data["application/zip"])
	if err != nil {
		return agentcore.Result{}, err
	}
	if err = agentdevelopment.ValidateGoTestProfile(bound.Snapshot, candidate.Files); err != nil {
		return agentcore.Result{}, err
	}
	payload, _ := json.Marshal(runnerPayload{Profile: runnerProfile, Baseline: bound.Snapshot.Files, Candidate: candidate.Files})
	fingerprint, image, err := e.Tools.Config.runnerFingerprint()
	if err != nil || fingerprint != e.Tools.Config.RunnerFingerprint {
		return agentcore.Result{}, errors.New("development_runner_policy_changed")
	}
	job, err := e.Store.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, agentcore.RunnerJobSpec{RequestSHA256: digest(string(payload)), ProfileDigest: fingerprint, ImageDigest: image, TimeoutSeconds: e.Tools.Config.TaskTimeoutSeconds})
	if err != nil {
		return agentcore.Result{}, err
	}
	response, raw, runErr := e.callRunner(ctx, job, "run", string(payload))
	finishCtx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if runErr != nil || !response.CleanupConfirmed {
		recovered, recoveryRaw, recoverErr := e.callRunner(finishCtx, job, "recover", "")
		if recoverErr == nil && recovered.CleanupConfirmed {
			if err = e.Store.FinishRunnerJob(finishCtx, job.JobID, job.RequestSHA256, "recovered", digest(string(recoveryRaw))); err != nil {
				return agentcore.Result{}, err
			}
		}
		return agentcore.Result{}, errors.New("development_runner_execution_interrupted")
	}
	if err = e.Store.FinishRunnerJob(finishCtx, job.JobID, job.RequestSHA256, response.Outcome, digest(string(raw))); err != nil {
		return agentcore.Result{}, err
	}
	report, _ := json.MarshalIndent(map[string]any{"schema": 1, "verification": runnerVerification(response), "profile": runnerProfile, "job": runnerIdentity(job), "proposal_task_id": proposal.ID, "proposal_artifacts": proposal.Result.Artifacts, "manifest": candidate.Manifest, "execution": response, "limits": "Offline scoped Go command; unchanged tests; command exit status does not establish coverage or whole-project correctness; original repository unchanged"}, "", "  ")
	a, err := writeArtifact(e.Tools.Config.ArtifactDir, string(report), "application/json")
	if err != nil {
		return agentcore.Result{}, err
	}
	summary := fmt.Sprintf("Isolated scoped test report: %s; baseline/candidate evidence and cleanup recorded; original repository unchanged", runnerVerification(response))
	resultData, _ := json.Marshal(map[string]any{"verification": runnerVerification(response), "job_id": job.JobID, "proposal_task_id": proposal.ID, "profile": runnerProfile})
	return agentcore.Result{Summary: summary, Artifacts: []agentcore.Artifact{a}, Data: resultData}, nil
}

// All execution evidence must be explicit. Missing exit_code must never default
// to success, and duplicate JSON keys cannot select different evidence values.
func validRunnerResponseJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	tokens := 0
	var value func(int) bool
	value = func(depth int) bool {
		tokens++
		if depth > 8 || tokens > 256 {
			return false
		}
		token, err := d.Token()
		if err != nil {
			return false
		}
		delimiter, ok := token.(json.Delim)
		if !ok {
			return true
		}
		if delimiter == '{' {
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] {
					return false
				}
				seen[name] = true
				if !value(depth + 1) {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim('}')
		}
		if delimiter == '[' {
			for d.More() {
				if !value(depth + 1) {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim(']')
		}
		return false
	}
	if !value(0) {
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for _, name := range []string{"schema", "job_id", "request_sha256", "cleanup_confirmed", "outcome", "baseline", "candidate"} {
		v, ok := fields[name]
		if !ok || (name != "baseline" && name != "candidate" && string(v) == "null") {
			return false
		}
	}
	for _, name := range []string{"baseline", "candidate"} {
		if string(fields[name]) == "null" {
			continue
		}
		var phase map[string]json.RawMessage
		if json.Unmarshal(fields[name], &phase) != nil {
			return false
		}
		for _, key := range []string{"exit_code", "oom_killed", "output_b64", "output_sha256", "output_bytes", "termination"} {
			v, ok := phase[key]
			if !ok || string(v) == "null" {
				return false
			}
		}
	}
	return true
}
