// Package agentcore provides a private, durable, host-policy-controlled task ledger.
package agentcore

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrConflict = errors.New("agent state conflict")
	ErrInvalid  = errors.New("invalid agent request")
	ErrNotFound = errors.New("agent item not found")
)

type Capability struct {
	PolicyRef   string `json:"policy_ref,omitempty"`
	Destination string `json:"destination,omitempty"`
	Name        string `json:"name"`
	Risk        string `json:"risk"`
	MaxLevel    int    `json:"max_level"`
	Available   bool   `json:"available"`
}
type Options struct {
	MaxRunsPerHour int
	Capabilities   []Capability
	Now            func() time.Time
	ApprovalTTL    time.Duration
}
type TaskSpec struct {
	RequireApproval   bool   `json:"require_approval,omitempty"`
	ContextSource     string `json:"context_source,omitempty"`
	ContextGeneration int64  `json:"context_generation,omitempty"`

	Priority       int             `json:"priority"`
	Category       string          `json:"category,omitempty"`
	Kind           string          `json:"kind"`
	Title          string          `json:"title"`
	Input          json.RawMessage `json:"input"`
	Dependencies   []string        `json:"dependencies"`
	SourceKey      string          `json:"source_key"`
	RequestedLevel int             `json:"requested_level,omitempty"`
}
type Artifact struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	Bytes     int64  `json:"bytes"`
}
type Result struct {
	Summary   string          `json:"summary"`
	Artifacts []Artifact      `json:"artifacts,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}
type Task struct {
	RequireApproval   bool   `json:"require_approval,omitempty"`
	ContextSource     string `json:"context_source,omitempty"`
	ContextGeneration int64  `json:"context_generation,omitempty"`

	RunID          string          `json:"run_id,omitempty"`
	Priority       int             `json:"priority"`
	Category       string          `json:"category,omitempty"`
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	Title          string          `json:"title"`
	Input          json.RawMessage `json:"input"`
	SourceKey      string          `json:"source_key"`
	Dependencies   []string        `json:"dependencies"`
	Level          int             `json:"level"`
	Risk           string          `json:"risk"`
	Status         string          `json:"status"`
	Attempts       int             `json:"attempts"`
	MaxAttempts    int             `json:"max_attempts"`
	LeaseToken     string          `json:"lease_token,omitempty"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	AvailableAt    time.Time       `json:"available_at"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Result         Result          `json:"result"`
	ErrorCode      string          `json:"error_code,omitempty"`
	Worker         string          `json:"worker,omitempty"`
	Version        int64           `json:"version"`
	ApprovalID     string          `json:"approval_id,omitempty"`
}
type InboxItem struct {
	ID        string    `json:"id"`
	SourceKey string    `json:"source_key"`
	TaskID    string    `json:"task_id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
}
type Approval struct {
	ID           string          `json:"id"`
	TaskID       string          `json:"task_id"`
	Digest       string          `json:"digest"`
	Status       string          `json:"status"`
	Title        string          `json:"title"`
	Payload      json.RawMessage `json:"payload"`
	TaskVersion  int64           `json:"task_version"`
	PolicyDigest string          `json:"policy_digest"`
	ExpiresAt    time.Time       `json:"expires_at"`
	CreatedAt    time.Time       `json:"created_at"`
	DecidedAt    *time.Time      `json:"decided_at,omitempty"`
	Actor        string          `json:"actor,omitempty"`
}
type Event struct {
	ID      string    `json:"id"`
	TaskID  string    `json:"task_id"`
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Version int64     `json:"version"`
	Detail  string    `json:"detail,omitempty"`
}

// Run retains each attempt's terminal result without exposing its lease token.
type Run struct {
	RunnerJobID            string     `json:"runner_job_id,omitempty"`
	CapabilityName         string     `json:"capability_name,omitempty"`
	CapabilityPolicyDigest string     `json:"capability_policy_digest,omitempty"`
	FinishedSequence       int64      `json:"finished_sequence,omitempty"`
	ID                     string     `json:"id"`
	TaskID                 string     `json:"task_id"`
	Worker                 string     `json:"worker"`
	Attempt                int        `json:"attempt"`
	Status                 string     `json:"status"`
	StartedAt              time.Time  `json:"started_at"`
	FinishedAt             *time.Time `json:"finished_at,omitempty"`
	Result                 Result     `json:"result"`
	ErrorCode              string     `json:"error_code,omitempty"`
}
type Snapshot struct {
	Context          []ContextItem `json:"context"`
	ContextCount     int           `json:"context_count"`
	ContextTruncated bool          `json:"context_truncated"`
	Runs             []Run         `json:"runs"`
	Tasks            []Task        `json:"tasks"`
	Inbox            []InboxItem   `json:"inbox"`
	Outbox           []Approval    `json:"outbox"`
	Events           []Event       `json:"events"`
	Capabilities     []Capability  `json:"capabilities"`
}
