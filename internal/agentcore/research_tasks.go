package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

func researchBinding(r ResearchRun, slot string, round int) (ResearchTaskBinding, bool) {
	for _, b := range r.Tasks {
		if b.Slot == slot && b.Round == round {
			return b, true
		}
	}
	return ResearchTaskBinding{}, false
}
func researchSlotKind(slot string) string {
	switch slot {
	case "plan":
		return "public.research.plan"
	case "synthesize":
		return "public.research.synthesize"
	case "verify":
		return "public.research.verify"
	case "delivery":
		return "delivery.review"
	}
	if strings.HasPrefix(slot, "analyze:") {
		return "public.research.analyze"
	}
	return ""
}
func researchSourceKey(runID, slot string, round int) string {
	return fmt.Sprintf("research:%s:%d:%s", runID, round, slot)
}
func researchDependencies(ctx context.Context, tx *sql.Tx, r ResearchRun, slot string, round int) ([]string, error) {
	if round < 0 || round > 2 {
		return nil, ErrInvalid
	}
	ids := []string{}
	add := func(slot string, round int) error {
		b, ok := researchBinding(r, slot, round)
		if !ok {
			return ErrConflict
		}
		ids = append(ids, b.TaskID)
		return nil
	}
	allSources := func() {
		for _, v := range r.Evidence {
			ids = append(ids, v.TaskID)
		}
	}
	switch slot {
	case "plan":
		if round != 0 {
			return nil, ErrInvalid
		}
		allSources()
		c, e := readPublicCycle(ctx, tx, r.MonitorCycleID)
		if e != nil {
			return nil, e
		}
		ids = append(ids, c.ReportTaskID)
	case "synthesize":
		for _, v := range r.Evidence {
			if e := add("analyze:"+v.SourceID, 0); e != nil {
				return nil, e
			}
		}
		allSources()
		if round > 0 {
			if e := add("verify", round-1); e != nil {
				return nil, e
			}
			if e := add("synthesize", round-1); e != nil {
				return nil, e
			}
		}
	case "verify":
		if e := add("synthesize", round); e != nil {
			return nil, e
		}
		allSources()
	case "delivery":
		if e := add("verify", round); e != nil {
			return nil, e
		}
		if e := add("synthesize", round); e != nil {
			return nil, e
		}
	default:
		if !strings.HasPrefix(slot, "analyze:") || round != 0 {
			return nil, ErrInvalid
		}
		found := false
		for _, v := range r.Evidence {
			if slot == "analyze:"+v.SourceID {
				ids = append(ids, v.TaskID)
				found = true
			}
		}
		if !found {
			return nil, ErrInvalid
		}
		if e := add("plan", 0); e != nil {
			return nil, e
		}
	}
	sort.Strings(ids)
	return ids, nil
}
func researchPhaseMatches(r ResearchRun, slot string, round int) bool {
	if round != r.RepairRound {
		return false
	}
	if r.Phase == "analyze" {
		return strings.HasPrefix(slot, "analyze:") && round == 0
	}
	return r.Phase == slot
}
func researchDeliveryInput(ctx context.Context, tx *sql.Tx, r ResearchRun, round int, raw json.RawMessage) error {
	var in struct {
		Artifact  Artifact   `json:"artifact"`
		Artifacts []Artifact `json:"artifacts"`
		Note      string     `json:"note"`
	}
	if publicDecode(raw, &in) != nil || len(in.Note) > 4096 {
		return ErrInvalid
	}
	b, ok := researchBinding(r, "verify", round)
	if !ok {
		return ErrConflict
	}
	t, e := get(ctx, tx, b.TaskID)
	if e != nil {
		return e
	}
	if t.Status != "succeeded" || len(t.Result.Artifacts) != 2 {
		return ErrInvalid
	}
	if _, e = publicSuccessfulRun(ctx, tx, t); e != nil {
		return e
	}
	if !reflect.DeepEqual(in.Artifacts, t.Result.Artifacts) || in.Artifact != t.Result.Artifacts[0] {
		return ErrInvalid
	}
	return nil
}
func (s *Store) EnqueueResearchTask(ctx context.Context, runID, slot string, round int, spec TaskSpec) (out Task, replay bool, e error) {
	e = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, x := researchRun(ctx, tx, runID)
		if x != nil {
			return x
		}
		if x = s.researchCurrent(ctx, tx, r); x != nil {
			return x
		}
		if !researchPhaseMatches(r, slot, round) {
			return ErrConflict
		}
		kind := researchSlotKind(slot)
		if kind == "" || (spec.Kind != "" && spec.Kind != kind) || spec.ContextSource != "" || spec.ContextGeneration != 0 {
			return ErrInvalid
		}
		deps, x := researchDependencies(ctx, tx, r, slot, round)
		if x != nil {
			return x
		}
		if len(spec.Dependencies) > 0 {
			given := append([]string{}, spec.Dependencies...)
			sort.Strings(given)
			if !reflect.DeepEqual(given, deps) {
				return ErrInvalid
			}
		}
		key := researchSourceKey(runID, slot, round)
		if spec.SourceKey != "" && spec.SourceKey != key {
			return ErrInvalid
		}
		input := json.RawMessage(encode(ResearchTaskInput{runID, slot, round}))
		if slot == "delivery" {
			if x = researchDeliveryInput(ctx, tx, r, round, spec.Input); x != nil {
				return x
			}
			input = spec.Input
		} else if len(spec.Input) > 0 {
			var given ResearchTaskInput
			if publicDecode(spec.Input, &given) != nil || !reflect.DeepEqual(given, ResearchTaskInput{runID, slot, round}) {
				return ErrInvalid
			}
		}
		g, x := researchGoal(ctx, tx, r.GoalID)
		if x != nil {
			return x
		}
		spec.Kind = kind
		spec.Input = input
		spec.Dependencies = deps
		spec.SourceKey = key
		spec.Priority = g.Priority
		spec.Category = ""
		spec.RequestedLevel = 0
		out, replay, x = s.enqueueTaskTx(ctx, tx, now, spec, func(t *Task) error {
			if kind != "public.research.verify" && kind != "delivery.review" {
				t.MaxAttempts = 1
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO agent_research_tasks(task_id,run_id,slot,round) VALUES(?,?,?,?)`, t.ID, r.ID, slot, round)
			return err
		})
		if x != nil {
			return x
		}
		if replay {
			b, ok := researchBinding(r, slot, round)
			if !ok || b.TaskID != out.ID {
				return ErrConflict
			}
		}
		if r.State == "pending" {
			r.State = "running"
		}
		if slot == "delivery" {
			r.DeliveryTaskID = out.ID
		}
		return saveResearchRun(ctx, tx, r)
	})
	return
}
func (s *Store) researchTaskCurrent(ctx context.Context, tx *sql.Tx, t Task) error {
	var runID, slot string
	var round int
	e := tx.QueryRowContext(ctx, `SELECT run_id,slot,round FROM agent_research_tasks WHERE task_id=?`, t.ID).Scan(&runID, &slot, &round)
	if errors.Is(e, sql.ErrNoRows) {
		if researchKind(t.Kind) || strings.HasPrefix(t.SourceKey, "research:") {
			return ErrConflict
		}
		return nil
	}
	if e != nil {
		return e
	}
	r, e := researchRun(ctx, tx, runID)
	if e != nil {
		return e
	}
	if e = s.researchCurrent(ctx, tx, r); e != nil {
		return e
	}
	if !researchPhaseMatches(r, slot, round) || t.Kind != researchSlotKind(slot) || t.SourceKey != researchSourceKey(runID, slot, round) {
		return ErrConflict
	}
	deps, e := researchDependencies(ctx, tx, r, slot, round)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(deps, t.Dependencies) {
		return ErrConflict
	}
	if slot == "delivery" {
		return researchDeliveryInput(ctx, tx, r, round, t.Input)
	}
	var input ResearchTaskInput
	if publicDecode(t.Input, &input) != nil || input != (ResearchTaskInput{runID, slot, round}) {
		return ErrConflict
	}
	return nil
}
func (s *Store) ResearchTaskCurrent(ctx context.Context, id string) error {
	return s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		return s.researchTaskCurrent(ctx, tx, t)
	})
}
func (s *Store) failResearchRun(ctx context.Context, tx *sql.Tx, r *ResearchRun, now time.Time, state, code string) error {
	if researchTerminal(r.State) {
		return nil
	}
	if e := s.retireResearchRun(ctx, tx, r, now, state, code); e != nil {
		return e
	}
	g, e := researchGoal(ctx, tx, r.GoalID)
	if e != nil {
		return e
	}
	if g.Generation == r.Generation && g.CurrentRunID == r.ID && g.State == "active" {
		g.State = "needs_review"
		g.UpdatedAt = now
		return saveResearchGoal(ctx, tx, g)
	}
	return nil
}
func (s *Store) FailResearchRun(ctx context.Context, id, code string) error {
	switch code {
	case "artifact_invalid", "model_output_invalid", "plan_invalid", "source_invalid", "execution_failed", "verification_failed", "policy_changed", "scope_changed", "input_limit", "research_invalid", "research_failed":
	default:
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, e := researchRun(ctx, tx, id)
		if e != nil {
			return e
		}
		if researchTerminal(r.State) {
			return nil
		}
		if e = s.researchCurrent(ctx, tx, r); e != nil {
			return e
		}
		return s.failResearchRun(ctx, tx, &r, now, "failed", code)
	})
}
func (s *Store) ReconcileResearchRun(ctx context.Context, id string) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, e := researchRun(ctx, tx, id)
		if e != nil {
			return e
		}
		if researchTerminal(r.State) {
			return nil
		}
		if e = s.researchCurrent(ctx, tx, r); e != nil {
			if errors.Is(e, ErrConflict) {
				return s.failResearchRun(ctx, tx, &r, now, "failed", "scope_changed")
			}
			return e
		}
		for _, b := range r.Tasks {
			t, e := get(ctx, tx, b.TaskID)
			if e != nil {
				return e
			}
			if t.Status == "failed" || t.Status == "cancelled" || outcomeUnknown(t) {
				state := "failed"
				code := "execution_failed"
				if t.ApprovalID != "" {
					a, e := readApproval(ctx, tx, t.ApprovalID)
					if e != nil {
						return e
					}
					if a.Status == "rejected" {
						state = "rejected"
						code = "approval_rejected"
					}
				}
				return s.failResearchRun(ctx, tx, &r, now, state, code)
			}
		}
		slots := []string{r.Phase}
		if r.Phase == "analyze" {
			slots = nil
			for _, v := range r.Evidence {
				slots = append(slots, "analyze:"+v.SourceID)
			}
		}
		if r.Phase == "verify" || r.Phase == "delivery" {
			return nil
		}
		for _, slot := range slots {
			b, ok := researchBinding(r, slot, r.RepairRound)
			if !ok {
				return nil
			}
			t, e := get(ctx, tx, b.TaskID)
			if e != nil {
				return e
			}
			if t.Status != "succeeded" {
				return nil
			}
			if _, e = publicSuccessfulRun(ctx, tx, t); e != nil {
				return e
			}
		}
		switch r.Phase {
		case "plan":
			r.Phase = "analyze"
		case "analyze":
			r.Phase = "synthesize"
		case "synthesize":
			r.Phase = "verify"
		default:
			return ErrInvalid
		}
		r.State = "running"
		return saveResearchRun(ctx, tx, r)
	})
}

var researchIssueCodes = map[string]bool{"binding_mismatch": true, "source_unknown": true, "pointer_invalid": true, "hash_mismatch": true, "value_mismatch": true, "fact_duplicate": true, "field_missing": true, "unknown_field_duplicate": true, "unknown_field_unexpected": true, "unknown_reason_mismatch": true, "unknown_field_missing": true, "citation_not_verified": true}

func (s *Store) AcceptResearchValidation(ctx context.Context, id, taskID string, proof ResearchValidation) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, e := researchRun(ctx, tx, id)
		if e != nil {
			return e
		}
		if e = s.researchCurrent(ctx, tx, r); e != nil {
			return e
		}
		b, ok := researchBinding(r, "verify", proof.Round)
		if !ok || b.TaskID != taskID {
			return ErrInvalid
		}
		t, e := get(ctx, tx, taskID)
		if e != nil {
			return e
		}
		if t.Status != "succeeded" || len(t.Result.Artifacts) != 2 {
			return ErrInvalid
		}
		if _, e = publicSuccessfulRun(ctx, tx, t); e != nil {
			return e
		}
		var actual ResearchValidation
		if publicDecode(t.Result.Data, &actual) != nil || !reflect.DeepEqual(actual, proof) || proof.Schema != 1 || proof.GoalID != r.GoalID || proof.ResearchRunID != r.ID || proof.Issues == nil || len(proof.Issues) > 64 {
			return ErrInvalid
		}
		for _, issue := range proof.Issues {
			if !researchIssueCodes[issue.Code] || len(issue.SourceID) > 48 || len(issue.Pointer) > 128 {
				return ErrInvalid
			}
		}
		if (proof.Verification == "evidence_consistent" && len(proof.Issues) != 0) || (proof.Verification == "evidence_inconsistent" && len(proof.Issues) == 0) || (proof.Verification != "evidence_consistent" && proof.Verification != "evidence_inconsistent") {
			return ErrInvalid
		}
		if r.ValidationTaskID == taskID {
			return nil
		}
		if r.Phase != "verify" || proof.Round != r.RepairRound {
			return ErrConflict
		}
		r.ValidationTaskID = taskID
		if proof.Verification == "evidence_consistent" {
			r.State = "awaiting_review"
			r.Phase = "delivery"
			return saveResearchRun(ctx, tx, r)
		}
		if r.RepairRound >= 2 {
			return s.failResearchRun(ctx, tx, &r, now, "failed", "verification_failed")
		}
		r.RepairRound++
		r.Phase = "synthesize"
		return saveResearchRun(ctx, tx, r)
	})
}
func (s *Store) AcceptResearchDelivery(ctx context.Context, id, taskID string) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, e := researchRun(ctx, tx, id)
		if e != nil {
			return e
		}
		if r.State == "delivered" && r.DeliveryTaskID == taskID {
			return nil
		}
		if e = s.researchCurrent(ctx, tx, r); e != nil {
			return e
		}
		b, ok := researchBinding(r, "delivery", r.RepairRound)
		if !ok || b.TaskID != taskID || r.Phase != "delivery" || r.State != "awaiting_review" {
			return ErrConflict
		}
		t, e := get(ctx, tx, taskID)
		if e != nil {
			return e
		}
		if t.Status != "succeeded" {
			return ErrConflict
		}
		if e = s.researchTaskCurrent(ctx, tx, t); e != nil {
			return e
		}
		if _, e = publicSuccessfulRun(ctx, tx, t); e != nil {
			return e
		}
		if t.ApprovalID == "" {
			return ErrInvalid
		}
		a, e := readApproval(ctx, tx, t.ApprovalID)
		if e != nil {
			return e
		}
		if a.Status != "consumed" {
			return ErrInvalid
		}
		r.State = "delivered"
		r.DeliveryTaskID = taskID
		r.FinishedAt = &now
		if e = saveResearchRun(ctx, tx, r); e != nil {
			return e
		}
		g, e := researchGoal(ctx, tx, r.GoalID)
		if e != nil {
			return e
		}
		g.LastDeliveredRunID = r.ID
		g.UpdatedAt = now
		if e = saveResearchGoal(ctx, tx, g); e != nil {
			return e
		}
		return pruneResearchRuns(ctx, tx)
	})
}

// Research approvals display the literal operator objective and fixed public
// scope, as well as the exact dependency artifact manifests already bound above.
type researchApproval struct {
	Goal            ResearchGoalSpec        `json:"goal"`
	RunID           string                  `json:"research_run_id"`
	Generation      int64                   `json:"generation"`
	EvidenceDigest  string                  `json:"evidence_digest"`
	PolicyDigest    string                  `json:"policy_digest"`
	Sources         []PublicMonitorEvidence `json:"sources"`
	DisclosureScope string                  `json:"disclosure_scope"`
}

func researchApprovalContext(ctx context.Context, tx *sql.Tx, t Task) (*researchApproval, error) {
	var id string
	e := tx.QueryRowContext(ctx, `SELECT run_id FROM agent_research_tasks WHERE task_id=?`, t.ID).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		if researchKind(t.Kind) || strings.HasPrefix(t.SourceKey, "research:") {
			return nil, ErrConflict
		}
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	r, e := researchRun(ctx, tx, id)
	if e != nil {
		return nil, e
	}
	g, e := researchGoal(ctx, tx, r.GoalID)
	if e != nil {
		return nil, e
	}
	if g.Generation != r.Generation || g.Revision != r.Revision {
		return nil, ErrConflict
	}
	return &researchApproval{Goal: g.ResearchGoalSpec, RunID: r.ID, Generation: r.Generation, EvidenceDigest: r.EvidenceDigest, PolicyDigest: r.PolicyDigest, Sources: r.Evidence, DisclosureScope: "Selected public package evidence and explicitly listed direct dependency artifacts only; model interpretations remain unverified. Delivery approval creates only a local receipt."}, nil
}
