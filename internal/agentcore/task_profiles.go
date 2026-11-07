package agentcore

import "sort"

// TaskProfile describes the host implementation's bounded deliverable. Checks
// are declared checks, not evidence that a particular task passed them. None of
// these profiles claim autonomous end-to-end goal verification (L5).
type TaskProfile struct {
	Kind         string   `json:"kind"`
	Category     string   `json:"category"`
	WorkStage    string   `json:"work_stage"`
	DefaultLevel int      `json:"default_level"`
	Scope        string   `json:"scope"`
	Checks       []string `json:"checks"`
	Gaps         []string `json:"gaps"`
	Version      string   `json:"version"`
}

const taskProfileVersion = "bounded-deliverables-v1"

var taskProfiles = map[string]TaskProfile{
	"project.snapshot": {Category: "repository", WorkStage: "collect", DefaultLevel: 1, Scope: "Observe explicitly selected ordinary UTF-8 project files through a separately authorized read-only native companion", Checks: []string{"current_project_grant", "exact_file_selection", "bounded_complete_observation", "artifact_hashes"}, Gaps: []string{"worktree_atomicity_unverified", "git_commit_not_verified", "project_understanding_unverified", "external_disclosure_not_authorized"}},

	"public.research.plan":       {Category: "research", WorkStage: "analyze", DefaultLevel: 2, Scope: "Produce a bounded public package analysis plan", Checks: []string{"bound_public_evidence", "plan_schema"}, Gaps: []string{"plan_effectiveness_unverified", "goal_completion_unverified"}},
	"public.research.analyze":    {Category: "research", WorkStage: "produce", DefaultLevel: 3, Scope: "Analyze one bound public package source", Checks: []string{"bound_public_evidence", "output_schema"}, Gaps: []string{"content_truth_unverified", "human_acceptance_required"}},
	"public.research.synthesize": {Category: "research", WorkStage: "produce", DefaultLevel: 3, Scope: "Synthesize bounded package evidence and unverified recommendations", Checks: []string{"bound_public_evidence", "output_schema"}, Gaps: []string{"content_truth_unverified", "human_acceptance_required"}},
	"public.research.verify":     {Category: "research", WorkStage: "verify", DefaultLevel: 3, Scope: "Check package field coverage and exact evidence consistency", Checks: []string{"source_hashes", "field_values", "citation_coverage"}, Gaps: []string{"source_truth_unverified", "reasoning_correctness_unverified", "goal_completion_unverified"}},

	"public.monitor.fetch":  {Category: "research", WorkStage: "collect", DefaultLevel: 1, Scope: "Read a fixed operator-configured public source for a bound monitoring cycle", Checks: []string{"current_monitor_generation", "fixed_destination", "complete_bounded_response", "artifact_persisted"}, Gaps: []string{"source_truth_unverified", "cycle_acceptance_not_implied"}},
	"public.monitor.report": {Category: "research", WorkStage: "produce", DefaultLevel: 3, Scope: "Verify complete source evidence and deliver a local content-change report for one monitoring cycle", Checks: []string{"all_source_tasks_succeeded", "complete_response_hashes", "cycle_identity", "local_report"}, Gaps: []string{"source_truth_unverified", "semantic_change_unverified", "ongoing_goal_not_completed"}},
	"context.digest":        {Category: "context", WorkStage: "understand", DefaultLevel: 1, Scope: "Extract explicit items from selected text into a local artifact", Checks: []string{"bounded_input", "explicit_item_extraction", "artifact_persisted"}, Gaps: []string{"semantic_completeness_unverified", "actions_not_executed"}},
	"research.fetch":        {Category: "research", WorkStage: "collect", DefaultLevel: 1, Scope: "Fetch bounded content from an allowed public HTTPS destination", Checks: []string{"destination_policy", "bounded_response", "artifact_persisted"}, Gaps: []string{"source_truth_unverified", "research_coverage_unverified"}},
	"browser.inspect":       {Category: "research", WorkStage: "collect", DefaultLevel: 1, Scope: "Inspect bounded page text in an isolated browser", Checks: []string{"destination_policy", "isolated_rendering", "artifact_persisted"}, Gaps: []string{"source_truth_unverified", "interactive_actions_not_supported"}},
	"document.extract":      {Category: "document", WorkStage: "collect", DefaultLevel: 1, Scope: "Extract text from one operator-registered document", Checks: []string{"registered_source", "bounded_extraction", "artifact_persisted"}, Gaps: []string{"semantic_completeness_unverified", "source_truth_unverified"}},
	"repo.inspect":          {Category: "repository", WorkStage: "collect", DefaultLevel: 1, Scope: "Read repository status using fixed commands", Checks: []string{"fixed_read_commands", "bounded_output", "artifact_persisted"}, Gaps: []string{"code_correctness_unverified", "tests_not_executed"}},
	"atrium.snapshot":       {Category: "context", WorkStage: "collect", DefaultLevel: 1, Scope: "Read selected authorized Atrium context tools", Checks: []string{"fixed_context_tools", "artifact_persisted"}, Gaps: []string{"context_completeness_unverified", "personal_goals_not_completed"}},
	"development.snapshot":  {Category: "development", WorkStage: "collect", DefaultLevel: 1, Scope: "Export operator-selected ordinary files from a verified fixed Git commit", Checks: []string{"registered_scope", "git_object_hashes", "snapshot_manifest", "artifact_persisted"}, Gaps: []string{"code_correctness_unverified", "tests_not_executed"}},
	"task.plan":             {Category: "planning", WorkStage: "analyze", DefaultLevel: 2, Scope: "Produce a bounded plan using registered tools and ordered dependencies", Checks: []string{"plan_schema", "registered_tool_inputs", "dependency_order"}, Gaps: []string{"plan_effectiveness_unverified", "child_execution_not_implied", "goal_completion_unverified"}},
	"document.draft":        {Category: "document", WorkStage: "produce", DefaultLevel: 3, Scope: "Generate and persist a draft for review", Checks: []string{"bounded_model_output", "artifact_persisted"}, Gaps: []string{"content_truth_unverified", "human_acceptance_required", "external_delivery_not_supported"}},
	"development.propose":   {Category: "development", WorkStage: "produce", DefaultLevel: 3, Scope: "Build a statically validated patch and candidate files for review", Checks: []string{"approved_snapshot_binding", "change_schema", "base_hashes", "patch_manifest", "candidate_bundle"}, Gaps: []string{"tests_not_executed", "repository_not_modified", "behavior_correctness_unverified"}},
	"development.test":      {Category: "development", WorkStage: "verify", DefaultLevel: 3, Scope: "Execute a fixed offline Go test command against bound baseline and candidate files in an isolated VM", Checks: []string{"candidate_hashes", "unchanged_test_files", "fixed_test_profile", "isolated_execution", "cleanup_confirmed"}, Gaps: []string{"test_coverage_unverified", "repository_not_modified", "goal_completion_unverified"}},
	"delivery.review":       {Category: "delivery", WorkStage: "human_review", DefaultLevel: 4, Scope: "Confirm bound artifacts and create a local delivery receipt", Checks: []string{"human_approval_binding", "artifact_hashes", "local_receipt"}, Gaps: []string{"content_correctness_unverified", "external_delivery_not_supported", "goal_completion_unverified"}},
}

func knownTaskProfile(kind string) (TaskProfile, bool) {
	p, ok := taskProfiles[kind]
	if !ok {
		return TaskProfile{}, false
	}
	p.Kind = kind
	p.Version = taskProfileVersion
	p.Checks = append([]string{}, p.Checks...)
	p.Gaps = append([]string{}, p.Gaps...)
	return p, true
}

// TaskProfiles returns detached trusted profiles, sorted by kind. Callers cannot
// mutate the host registry through returned slice storage.
func TaskProfiles() []TaskProfile {
	result := make([]TaskProfile, 0, len(taskProfiles))
	for kind := range taskProfiles {
		p, _ := knownTaskProfile(kind)
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Kind < result[j].Kind })
	return result
}

// Derivation happens only for a new row, after canonical spec deduplication.
// Legacy replay and custom host capabilities keep their original semantics.
func deriveTaskScope(spec TaskSpec, c Capability) (string, int, error) {
	if p, known := knownTaskProfile(spec.Kind); known {
		if c.MaxLevel < p.DefaultLevel || (spec.RequestedLevel > 0 && spec.RequestedLevel < p.DefaultLevel) {
			return "", 0, ErrInvalid
		}
		return p.Category, p.DefaultLevel, nil
	}
	level := c.MaxLevel
	if approvalRequired(c) && level > 4 {
		level = 4
	}
	if spec.RequestedLevel > 0 && spec.RequestedLevel < level {
		level = spec.RequestedLevel
	}
	return spec.Category, level, nil
}

func taskScopeSupported(kind string, c Capability) bool {
	p, known := knownTaskProfile(kind)
	return !known || c.MaxLevel >= p.DefaultLevel
}
