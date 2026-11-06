package agentcore

import "time"

const MaxResearchGoals = 16
const ResearchVerifier = "package-metadata-evidence-v1"
const ResearchProfile = "package-metadata-v1"

type ResearchGoalSpec struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	MonitorID string `json:"monitor_id"`
	Objective string `json:"objective"`
	Profile   string `json:"profile"`
	Priority  int    `json:"priority"`
}
type ResearchGoal struct {
	ResearchGoalSpec
	Generation                   int64     `json:"generation"`
	Revision                     string    `json:"revision"`
	State                        string    `json:"state"`
	CurrentRunID                 string    `json:"current_run_id,omitempty"`
	LastDeliveredRunID           string    `json:"last_delivered_run_id,omitempty"`
	LastConsideredCycleID        string    `json:"last_considered_cycle_id,omitempty"`
	LastConsideredEvidenceDigest string    `json:"last_considered_evidence_digest,omitempty"`
	CreatedAt                    time.Time `json:"created_at"`
	UpdatedAt                    time.Time `json:"updated_at"`
}
type ResearchTaskBinding struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Slot   string `json:"slot"`
	Round  int    `json:"round"`
}
type ResearchRun struct {
	ID                string                  `json:"id"`
	GoalID            string                  `json:"goal_id"`
	Generation        int64                   `json:"generation"`
	Revision          string                  `json:"revision"`
	MonitorID         string                  `json:"monitor_id"`
	MonitorGeneration int64                   `json:"monitor_generation"`
	MonitorRevision   string                  `json:"monitor_revision"`
	MonitorCycleID    string                  `json:"monitor_cycle_id"`
	EvidenceDigest    string                  `json:"evidence_digest"`
	PolicyDigest      string                  `json:"policy_digest"`
	Evidence          []PublicMonitorEvidence `json:"evidence"`
	RepairRound       int                     `json:"repair_round"`
	State             string                  `json:"state"`
	Phase             string                  `json:"phase"`
	ValidationTaskID  string                  `json:"validation_task_id,omitempty"`
	DeliveryTaskID    string                  `json:"delivery_task_id,omitempty"`
	ErrorCode         string                  `json:"error_code,omitempty"`
	CreatedAt         time.Time               `json:"created_at"`
	FinishedAt        *time.Time              `json:"finished_at,omitempty"`
	Tasks             []ResearchTaskBinding   `json:"tasks"`
}
type ResearchTaskInput struct {
	ResearchRunID string `json:"research_run_id"`
	Slot          string `json:"slot"`
	Round         int    `json:"round"`
}
type ResearchIssue struct {
	Code     string `json:"code"`
	SourceID string `json:"source_id,omitempty"`
	Pointer  string `json:"pointer,omitempty"`
}
type ResearchValidation struct {
	Schema        int             `json:"schema"`
	GoalID        string          `json:"goal_id"`
	ResearchRunID string          `json:"research_run_id"`
	Round         int             `json:"round"`
	Verification  string          `json:"verification"`
	Issues        []ResearchIssue `json:"issues"`
}
