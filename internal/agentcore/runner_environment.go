package agentcore

import "time"

// RunnerEnvironmentStatus is a bounded, read-only projection of the VM service's
// last status file. It is not a live probe, execution authorization, verified
// controller identity or overall health claim. Optional fields are absent when
// the file could not be safely validated; stale fields remain historical evidence.
type RunnerEnvironmentStatus struct {
	State             string     `json:"state"`
	Reason            string     `json:"reason"`
	CheckedAt         time.Time  `json:"checked_at"`
	RecordedState     string     `json:"recorded_state,omitempty"`
	ObservedAt        *time.Time `json:"observed_at,omitempty"`
	NextAttemptAt     *time.Time `json:"next_attempt_at,omitempty"`
	AgeSeconds        *int64     `json:"age_seconds,omitempty"`
	VMState           string     `json:"vm_state,omitempty"`
	DockerReady       *bool      `json:"docker_ready,omitempty"`
	ImageReady        *bool      `json:"image_ready,omitempty"`
	IsolationVerified *bool      `json:"isolation_verified,omitempty"`
	AttemptCountHour  *int       `json:"attempt_count_hour,omitempty"`
	ControllerVersion string     `json:"controller_version,omitempty"`
}
