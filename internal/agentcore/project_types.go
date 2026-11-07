package agentcore

import "time"

const ProjectProfile = "selected-text-v1"
const ProjectConnectionTTL = 30 * time.Second
const MaxProjectScopes = 1

type ProjectScopeSpec struct {
	ID              string `json:"id"`
	Profile         string `json:"profile"`
	SelectionDigest string `json:"selection_digest"`
}

// ProjectGrant is metadata only. It never contains a directory, bookmark,
// credential or file content. State active does not imply a live connection.
type ProjectGrant struct {
	ProjectID       string     `json:"project_id"`
	Profile         string     `json:"profile"`
	SelectionDigest string     `json:"selection_digest"`
	CompanionID     string     `json:"companion_id,omitempty"`
	State           string     `json:"state"`
	Generation      int64      `json:"generation"`
	Sequence        int64      `json:"sequence"`
	ConnectedUntil  *time.Time `json:"connected_until,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}
type ProjectGrantUpdate struct {
	ProjectID          string `json:"project_id"`
	SelectionDigest    string `json:"selection_digest"`
	State              string `json:"state"`
	Sequence           int64  `json:"sequence"`
	ExpectedGeneration int64  `json:"expected_generation"`
}
type ProjectSnapshotInput struct {
	ProjectID       string `json:"project_id"`
	GrantGeneration int64  `json:"grant_generation"`
	SelectionDigest string `json:"selection_digest"`
}
