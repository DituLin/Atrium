// Package agentresearch validates bounded public package evidence without I/O,
// models, task permissions or claims about the truth of model recommendations.
package agentresearch

import "errors"

const Profile = "package-metadata-v1"
const VerifierVersion = "package-metadata-evidence-v1"
const MaxSourceBytes = 16 << 10
const MaxModelBytes = 32 << 10
const MaxRenderedBytes = 128 << 10

var ErrInvalid = errors.New("research_protocol_invalid")
var ErrLimit = errors.New("research_protocol_limit")
var ErrSource = errors.New("research_source_invalid")

// Source is host-owned verified public evidence. Content is never serialized by
// this package. Its digest binds the exact original bytes, including whitespace.
type Source struct {
	ID           string
	RequestedURL string
	FinalURL     string
	SHA256       string
	Content      []byte
}
type Binding struct {
	GoalID string `json:"goal_id"`
	RunID  string `json:"research_run_id"`
	Round  int    `json:"round"`
}
type Plan struct {
	Schema int    `json:"schema"`
	Steps  []Step `json:"steps"`
}
type Step struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	SourceID     string   `json:"source_id,omitempty"`
	Focus        string   `json:"focus"`
	Dependencies []string `json:"dependencies"`
}
type Fact struct {
	SourceID       string `json:"source_id"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	Pointer        string `json:"pointer"`
	Value          string `json:"value"`
}
type UnknownField struct {
	SourceID string `json:"source_id"`
	Pointer  string `json:"pointer"`
	Reason   string `json:"reason"`
}
type Citation struct {
	SourceID string `json:"source_id"`
	Pointer  string `json:"pointer"`
}
type Remark struct {
	Text         string     `json:"text"`
	Citations    []Citation `json:"citations"`
	Verification string     `json:"verification"`
}
type Report struct {
	Schema          int            `json:"schema"`
	GoalID          string         `json:"goal_id"`
	RunID           string         `json:"research_run_id"`
	Round           int            `json:"round"`
	Facts           []Fact         `json:"facts"`
	UnknownFields   []UnknownField `json:"unknown_fields"`
	Interpretations []Remark       `json:"interpretations"`
	Recommendations []Remark       `json:"recommendations"`
}
type Issue struct {
	Code     string `json:"code"`
	SourceID string `json:"source_id,omitempty"`
	Pointer  string `json:"pointer,omitempty"`
}
type Validation struct {
	Schema       int     `json:"schema"`
	GoalID       string  `json:"goal_id"`
	RunID        string  `json:"research_run_id"`
	Round        int     `json:"round"`
	Verification string  `json:"verification"`
	Issues       []Issue `json:"issues"`
}
