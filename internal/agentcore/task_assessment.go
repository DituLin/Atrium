package agentcore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"
)

// AssessmentReason is a fixed host code, never a copied task/model error. Owner
// identifies who can address it; dependency reasons refer to the dependency's
// own assessment rather than claiming every dependency needs human approval.
type AssessmentReason struct {
	Code      string `json:"code"`
	Owner     string `json:"owner"`
	RelatedID string `json:"related_id,omitempty"`
}

// TaskAssessment is a point-in-time explanation, not a scheduling reservation,
// approval, or statement of achieved business outcomes. Level describes the
// implementation's bounded deliverable; Advance separately describes progress.
type TaskAssessment struct {
	TaskID           string             `json:"task_id"`
	TaskVersion      int64              `json:"task_version"`
	TaskStatus       string             `json:"task_status"`
	AsOf             time.Time          `json:"as_of"`
	ProfileVersion   string             `json:"profile_version"`
	Category         string             `json:"category"`
	WorkStage        string             `json:"work_stage"`
	Level            int                `json:"level"`
	Scope            string             `json:"scope"`
	Advance          string             `json:"advance"`
	Reasons          []AssessmentReason `json:"reasons"`
	Configured       bool               `json:"configured"`
	PolicyDigest     string             `json:"policy_digest"`
	VerificationGaps []string           `json:"verification_gaps"`
	Evidence         *CapabilityHealth  `json:"evidence,omitempty"`
}

// AssessTasks uses one transaction and the durable dependency/approval rows,
// never the truncated dashboard snapshot. It deliberately makes no mutations,
// network calls, artifact reads, approval refreshes, or permission changes.
func (s *Store) AssessTasks(ctx context.Context, ids []string) (result []TaskAssessment, err error) {
	result = []TaskAssessment{}
	if len(ids) > 200 {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || len(id) > 128 || seen[id] {
			return nil, ErrInvalid
		}
		seen[id] = true
	}
	if len(ids) == 0 {
		return result, nil
	}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		runnerBusy, err := runnerActive(ctx, tx)
		if err != nil {
			return err
		}
		budgetExhausted := false
		if s.opts.MaxRunsPerHour > 0 {
			var count int
			if e := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_runs WHERE julianday(json_extract(body,'$.started_at')) >= julianday(?)`, now.Add(-time.Hour).Format(time.RFC3339Nano)).Scan(&count); e != nil {
				return e
			}
			budgetExhausted = count >= s.opts.MaxRunsPerHour
		}
		evidence := map[string]*CapabilityHealth{}
		for _, id := range ids {
			t, e := get(ctx, tx, id)
			if e != nil {
				return e
			}
			base, registered := s.capabilities[t.Kind]
			if registered && evidence[t.Kind] == nil {
				health, e := assessmentCapabilityHealth(ctx, tx, base)
				if e != nil {
					return e
				}
				evidence[t.Kind] = health
			}
			a, e := s.assessTask(ctx, tx, t, base, registered, evidence[t.Kind], budgetExhausted, runnerBusy, now)
			if e != nil {
				return e
			}
			result = append(result, a)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Reuse the indexed historical projections without starting a nested Store
// transaction. At most five LIMIT-1 reads per distinct registered kind in a batch.
func assessmentCapabilityHealth(ctx context.Context, tx *sql.Tx, c Capability) (*CapabilityHealth, error) {
	h := &CapabilityHealth{Name: c.Name, Configured: c.Available, PolicyDigest: hash(c), State: "unknown"}
	for _, status := range []string{"succeeded", "failed", "cancelled", "lease_expired"} {
		observation, err := readCapabilityObservation(ctx, tx, c.Name, h.PolicyDigest, status)
		if err != nil {
			return nil, err
		}
		if observation == nil {
			continue
		}
		if status == "succeeded" {
			h.LastSuccess = observation
		}
		if status == "failed" {
			h.LastFailure = observation
		}
		if h.Latest == nil || observation.Sequence > h.Latest.Sequence {
			h.Latest = observation
			h.State = observation.Outcome
		}
	}
	latest, err := readCapabilityObservation(ctx, tx, c.Name, "", "")
	if err != nil {
		return nil, err
	}
	if latest != nil && latest.PolicyDigest != h.PolicyDigest {
		h.HistoricalLatest = latest
	}
	return h, nil
}

func (s *Store) assessTask(ctx context.Context, tx *sql.Tx, t Task, base Capability, registered bool, health *CapabilityHealth, budgetExhausted bool, runnerBusy bool, now time.Time) (TaskAssessment, error) {
	p, known := knownTaskProfile(t.Kind)
	if !known {
		p = TaskProfile{Category: t.Category, WorkStage: "unclassified", DefaultLevel: t.Level, Scope: "Custom host capability; deliverable and verification contract not classified", Version: "custom-unclassified-v1", Gaps: []string{"custom_verification_unknown"}}
	}
	a := TaskAssessment{TaskID: t.ID, TaskVersion: t.Version, TaskStatus: t.Status, AsOf: now, ProfileVersion: p.Version, Category: p.Category, WorkStage: p.WorkStage, Level: p.DefaultLevel, Scope: p.Scope, Advance: "ready", Reasons: []AssessmentReason{}, Configured: registered && base.Available, VerificationGaps: append([]string{}, p.Gaps...), Evidence: health}
	if registered {
		a.PolicyDigest = hash(base)
	}
	reason := func(code, owner, id string) {
		a.Reasons = append(a.Reasons, AssessmentReason{Code: code, Owner: owner, RelatedID: id})
	}
	priority := 0
	block := func(advance string, rank int, code, owner, id string) {
		reason(code, owner, id)
		if rank > priority {
			priority = rank
			a.Advance = advance
		}
	}
	c := effectiveCapability(base, taskRequiresApproval(t))
	current, err := contextCurrent(ctx, tx, t.ContextSource, t.ContextGeneration, now)
	if err != nil {
		return a, err
	}
	// Historic or in-flight outcomes stay historic/in-flight even if their source
	// is no longer current; freshness does not rewrite a result or abort an action.
	if !current {
		reason("context_not_current", "human", "")
	}
	switch t.Status {
	case "succeeded":
		a.Advance = "finished"
		reason("execution_succeeded", "system", "")
		return a, nil
	case "failed", "cancelled":
		a.Advance = "stopped"
		if t.ErrorCode == "context_changed" || t.ErrorCode == "context_replan_required" {
			reason("context_replan_required", "human", "")
		}
		if t.Status == "failed" {
			reason("task_failed", "human", "")
		} else {
			reason("task_cancelled", "human", "")
		}
		return a, nil
	case "running":
		if t.LeaseExpiresAt != nil && !now.Before(*t.LeaseExpiresAt) {
			reason("lease_expired", "system", "")
			if approvalRequired(c) || t.Risk == "sensitive" || t.Risk == "external" {
				a.Advance = "needs_outcome_review"
				reason("outcome_unknown", "human", "")
			} else if t.Attempts >= t.MaxAttempts {
				a.Advance = "stopped"
				reason("attempts_exhausted", "human", "")
			} else {
				a.Advance = "waiting_retry"
				reason("lease_recovery_pending", "system", "")
			}
		} else {
			a.Advance = "running"
			reason("lease_active", "system", "")
		}
		return a, nil
	}
	if outcomeUnknown(t) {
		a.Advance = "needs_outcome_review"
		reason("outcome_unknown", "human", "")
		return a, nil
	}
	if t.Status != "queued" && t.Status != "retry_wait" && t.Status != "waiting_approval" && t.Status != "blocked" {
		a.Advance = "stopped"
		reason("unrecognized_task_state", "human", "")
		return a, nil
	}
	legacy, err := legacyContextUnbound(ctx, tx, t)
	if err != nil {
		return a, err
	}
	if legacy {
		block("needs_replan", 90, "context_replan_required", "human", "")
	}
	if !current {
		a.Advance = "needs_replan"
		priority = 90
	}

	if t.Kind == "project.snapshot" {
		currentProject, fresh, projectErr := projectTaskGrant(ctx, tx, t, now)
		if projectErr != nil {
			return a, projectErr
		}
		if !currentProject {
			block("needs_selection", 90, "project_scope_changed", "human", "")
		} else if !fresh {
			block("waiting_companion", 65, "project_companion_unavailable", "wait", "")
		}
		busy, projectErr := projectObservationBusy(ctx, tx, t)
		if projectErr != nil {
			return a, projectErr
		}
		if busy {
			block("waiting_companion", 50, "project_observation_active", "wait", "")
		}
	}
	if !registered {
		block("needs_configuration", 80, "capability_unregistered", "human", "")
	} else if !c.Available {
		block("needs_configuration", 80, "capability_unavailable", "human", "")
	}
	if registered && !taskScopeSupported(t.Kind, c) {
		block("needs_configuration", 80, "capability_scope_unsupported", "human", "")
	}
	depsReady := true
	for _, id := range t.Dependencies {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT json_extract(body,'$.status') FROM agent_tasks WHERE id=?`, id).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			depsReady = false
			block("waiting_dependencies", 60, "dependency_missing", "human", id)
			continue
		}
		if err != nil {
			return a, err
		}
		if status == "succeeded" {
			continue
		}
		depsReady = false
		code := "dependency_pending"
		if status == "failed" || status == "cancelled" || status == "blocked" {
			code = "dependency_blocked"
		}
		block("waiting_dependencies", 60, code, "wait", id)
	}
	if t.Attempts >= t.MaxAttempts {
		block("stopped", 85, "attempts_exhausted", "human", "")
	}
	if t.Status == "blocked" && t.ErrorCode != "dependency_failed" && !(t.Kind == "project.snapshot" && t.ErrorCode == "project_companion_unavailable") {
		block("needs_configuration", 75, "manual_retry_required", "human", "")
	}
	if approvalRequired(c) {
		if !depsReady {
			reason("approval_after_dependencies", "wait", "")
		} else {
			code, err := assessApproval(ctx, tx, t, c, now)
			if err != nil {
				return a, err
			}
			if code != "" {
				block("needs_approval", 70, code, "human", t.ApprovalID)
			}
		}
	}
	// Claim intentionally never promotes an existing waiting_approval row merely
	// because policy was relaxed. It still needs an explicit state transition.
	if t.Status == "waiting_approval" && a.Advance == "ready" {
		block("needs_approval", 70, "approval_state_requires_retry", "human", t.ApprovalID)
	}
	if t.AvailableAt.After(now) {
		block("waiting_retry", 40, "retry_backoff", "wait", "")
	}
	if budgetExhausted {
		block("waiting_budget", 30, "hourly_run_budget", "wait", "")
	}
	if runnerBusy {
		block("waiting_runner", 50, "runner_job_active", "wait", "")
	}
	if a.Advance == "ready" {
		reason("eligible_for_claim", "system", "")
		reason("runtime_preflight_not_evaluated", "system", "")
	}
	return a, nil
}

func assessApproval(ctx context.Context, tx *sql.Tx, t Task, c Capability, now time.Time) (string, error) {
	if t.ApprovalID == "" {
		return "approval_missing", nil
	}
	a, err := readApproval(ctx, tx, t.ApprovalID)
	if errors.Is(err, ErrNotFound) {
		return "approval_missing", nil
	}
	if err != nil {
		return "", err
	}
	if a.PolicyDigest != hash(c) {
		return "approval_policy_changed", nil
	}
	if !now.Before(a.ExpiresAt) {
		return "approval_expired", nil
	}
	payload, ready, err := approvalPayload(ctx, tx, t, c.Destination)
	if err != nil {
		return "", err
	}
	if !ready || !bytes.Equal(payload, a.Payload) {
		return "approval_evidence_changed", nil
	}
	switch a.Status {
	case "approved":
		return "", nil
	case "pending":
		return "approval_pending", nil
	default:
		return "approval_not_granted", nil
	}
}
