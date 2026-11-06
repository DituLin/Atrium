package agentcontext

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

type AtriumInput struct {
	SourceID string
	Results  []AtriumToolResult
}
type AtriumToolResult struct {
	Tool       string
	ReceivedAt time.Time
	Structured json.RawMessage
	ErrorCode  string
}
type AtriumOptions struct {
	Now           time.Time
	MaxAge        time.Duration
	MaxFutureSkew time.Duration
	BasePriority  int
}
type AtriumProjection struct {
	Sources []AtriumSourceProjection `json:"sources"`
}
type AtriumCoverage struct {
	Complete    bool   `json:"complete"`
	HasMore     bool   `json:"has_more"`
	IndexStatus string `json:"index_status,omitempty"`
	Reason      string `json:"reason,omitempty"`
}
type AtriumTimestamp struct {
	Pointer  string     `json:"pointer"`
	EntityID string     `json:"entity_id"`
	At       *time.Time `json:"at"`
}
type AtriumSourceProjection struct {
	SourceKey    string         `json:"source_key"`
	Tool         string         `json:"tool"`
	Availability string         `json:"availability"`
	Reason       string         `json:"reason,omitempty"`
	ObservedAt   *time.Time     `json:"observed_at,omitempty"`
	ReceivedAt   *time.Time     `json:"received_at,omitempty"`
	FreshUntil   *time.Time     `json:"fresh_until,omitempty"`
	Coverage     AtriumCoverage `json:"coverage"`
	// Opaque cursors are transport metadata, never source identity or authority.
	NextCursor       string            `json:"next_cursor,omitempty"`
	QueryRef         string            `json:"query_ref,omitempty"`
	Generation       string            `json:"generation,omitempty"`
	Timestamps       []AtriumTimestamp `json:"timestamps,omitempty"`
	Facts            []AtriumFact      `json:"facts"`
	SemanticRevision string            `json:"semantic_revision"`
}
type AtriumFact struct {
	Key      string           `json:"key"`
	Kind     string           `json:"kind"`
	State    string           `json:"state"`
	Text     string           `json:"text"`
	Priority int              `json:"priority"`
	Reasons  []string         `json:"reasons"`
	Evidence []AtriumEvidence `json:"evidence"`
}
type AtriumEvidence struct {
	Tool                string          `json:"tool"`
	Pointer             string          `json:"pointer"`
	Value               json.RawMessage `json:"value"`
	DocumentID          string          `json:"document_id,omitempty"`
	PublicationID       string          `json:"publication_id,omitempty"`
	PublicationRevision int64           `json:"publication_revision,omitempty"`
	ObservationID       string          `json:"observation_id,omitempty"`
	ObservationRevision int64           `json:"observation_revision,omitempty"`
	SegmentID           string          `json:"segment_id,omitempty"`
	Locator             json.RawMessage `json:"locator,omitempty"`
	Confirmed           *bool           `json:"confirmed,omitempty"`
	SourceKind          string          `json:"source_kind,omitempty"`
	AssertionID         string          `json:"assertion_id,omitempty"`
	SourceExtractionID  string          `json:"source_extraction_id,omitempty"`
}

var atriumSourceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,95}$`)
var atriumEntityID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_:-]{0,127}$`)
var atriumSourceDefinitions = []struct{ suffix, tool string }{
	{"home.core", "home_get_status"}, {"home.photos", "home_get_status"}, {"home.nas", "home_get_status"}, {"home.screens", "home_get_status"}, {"family.members", "home_list_family_members"}, {"archives.search", "home_search_archives"},
}

func atriumHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func atriumTime(v time.Time) *time.Time { v = v.UTC(); return &v }
func atriumSafeError(code string) string {
	switch code {
	case "permission_denied", "timeout", "transport_failed", "invalid_response", "response_too_large", "cancelled", "busy", "not_found", "tls_error", "core_unreachable", "mcp_call_failed":
		return code
	}
	return "tool_unavailable"
}

// MapAtrium is a deterministic, I/O-free projection of explicitly selected,
// already-authorized reads. It never grants permission or invents an action.
// Invalid tool schemas produce a scoped invalid status. Resource-bound failures
// return an error and no partial projection. Missing tools remain unavailable.
func MapAtrium(input AtriumInput, opts AtriumOptions) (AtriumProjection, error) {
	if !atriumSourceID.MatchString(input.SourceID) || opts.Now.IsZero() || opts.MaxAge <= 0 || opts.MaxAge > 7*24*time.Hour || opts.MaxFutureSkew < 0 || opts.MaxFutureSkew > 5*time.Minute || opts.BasePriority < 0 || opts.BasePriority > 100 {
		return AtriumProjection{}, ErrInvalidOptions
	}
	if len(input.Results) > 3 {
		return AtriumProjection{}, ErrInvalidInput
	}
	results := map[string]AtriumToolResult{}
	total := 0
	for _, r := range input.Results {
		if r.Tool != "home_get_status" && r.Tool != "home_list_family_members" && r.Tool != "home_search_archives" {
			return AtriumProjection{}, ErrInvalidInput
		}
		if _, ok := results[r.Tool]; ok {
			return AtriumProjection{}, ErrInvalidInput
		}
		if r.ReceivedAt.IsZero() || len(r.ErrorCode) > 128 || (r.ErrorCode != "" && len(r.Structured) > 0) {
			return AtriumProjection{}, ErrInvalidInput
		}
		total += len(r.Structured)
		if len(r.Structured) > 32<<10 || total > MaxInputBytes {
			return AtriumProjection{}, ErrInputTooLarge
		}
		results[r.Tool] = r
	}
	out := AtriumProjection{Sources: make([]AtriumSourceProjection, len(atriumSourceDefinitions))}
	for i, d := range atriumSourceDefinitions {
		out.Sources[i] = AtriumSourceProjection{SourceKey: input.SourceID + ":" + d.suffix, Tool: d.tool, Availability: "unavailable", Reason: "not_requested", Facts: []AtriumFact{}}
	}
	for _, tool := range []string{"home_get_status", "home_list_family_members", "home_search_archives"} {
		r, ok := results[tool]
		if !ok {
			continue
		}
		indexes := []int{}
		for i := range out.Sources {
			if out.Sources[i].Tool == tool {
				indexes = append(indexes, i)
				out.Sources[i].ReceivedAt = atriumTime(r.ReceivedAt)
			}
		}
		mark := func(status, reason string) {
			for _, i := range indexes {
				s := &out.Sources[i]
				s.Availability = status
				s.Reason = reason
				s.Facts = []AtriumFact{}
				s.Timestamps = nil
				s.Coverage = AtriumCoverage{}
				s.NextCursor = ""
				s.QueryRef = ""
				s.Generation = ""
			}
		}
		if r.ErrorCode != "" {
			mark("unavailable", atriumSafeError(r.ErrorCode))
			continue
		}
		env, err := decodeAtriumEnvelope(r.Structured)
		if err != nil {
			if errors.Is(err, ErrItemTooLarge) || errors.Is(err, ErrTooManyItems) {
				return AtriumProjection{}, err
			}
			mark("invalid", "invalid_response")
			continue
		}
		// Persist the same conservative deadline used by the mapper: tolerated
		// future source skew must not extend freshness beyond host receipt expiry.
		freshUntil := env.ObservedAt.Add(opts.MaxAge)
		if receivedDeadline := r.ReceivedAt.Add(opts.MaxAge); receivedDeadline.Before(freshUntil) {
			freshUntil = receivedDeadline
		}
		for _, i := range indexes {
			s := &out.Sources[i]
			s.ObservedAt = atriumTime(env.ObservedAt)
			s.FreshUntil = atriumTime(freshUntil)
		}
		if env.Error != nil {
			mark("unavailable", atriumSafeError(env.Error.Code))
			continue
		}
		if env.Availability != "available" {
			mark("unavailable", "backend_unavailable")
			continue
		}
		if env.ObservedAt.After(opts.Now.Add(opts.MaxFutureSkew)) || r.ReceivedAt.After(opts.Now.Add(opts.MaxFutureSkew)) || env.ObservedAt.After(r.ReceivedAt.Add(opts.MaxFutureSkew)) {
			mark("invalid", "future_observation")
			continue
		}
		if !opts.Now.Before(freshUntil) {
			mark("stale", "observation_expired")
			continue
		}
		for _, i := range indexes {
			out.Sources[i].Availability = "available"
			out.Sources[i].Reason = ""
			out.Sources[i].Coverage.Complete = true
		}
		switch tool {
		case "home_get_status":
			err = mapAtriumHome(env.Data, out.Sources[:4], opts)
		case "home_list_family_members":
			err = mapAtriumMembers(env.Data, &out.Sources[4], opts)
		case "home_search_archives":
			err = mapAtriumArchives(env.Data, &out.Sources[5], opts)
		}
		if err != nil {
			if errors.Is(err, ErrItemTooLarge) || errors.Is(err, ErrTooManyItems) || errors.Is(err, ErrTooManyEvidence) {
				return AtriumProjection{}, err
			}
			mark("invalid", "invalid_response")
		}
	}
	count := 0
	for i := range out.Sources {
		s := &out.Sources[i]
		if len(s.Timestamps) > 600 {
			return AtriumProjection{}, ErrTooManyItems
		}
		metadata := *s
		metadata.Facts = nil
		metadata.SemanticRevision = ""
		encodedMetadata, _ := json.Marshal(metadata)
		if len(encodedMetadata) > 64<<10 {
			return AtriumProjection{}, ErrOutputTooLarge
		}
		count += len(s.Facts)
		if count > MaxItems {
			return AtriumProjection{}, ErrTooManyItems
		}
		sort.Slice(s.Facts, func(i, j int) bool { return s.Facts[i].Key < s.Facts[j].Key })
		semantic := make([]AtriumFact, len(s.Facts))
		copy(semantic, s.Facts)
		for j := range semantic {
			semantic[j].Evidence = append([]AtriumEvidence(nil), semantic[j].Evidence...)
			// Array indexes locate the current raw response, not the identity/meaning of
			// an entity. Keep them in evidence, but do not create semantic churn on reorder.
			for k := range semantic[j].Evidence {
				semantic[j].Evidence[k].Pointer = ""
			}
		}
		s.SemanticRevision = atriumHash(struct {
			Source, Tool, Availability, Reason, Generation string
			Coverage                                       AtriumCoverage
			Facts                                          []AtriumFact
		}{s.SourceKey, s.Tool, s.Availability, s.Reason, s.Generation, s.Coverage, semantic})
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return AtriumProjection{}, ErrInvalidInput
	}
	if len(raw) > MaxOutputBytes {
		return AtriumProjection{}, ErrOutputTooLarge
	}
	return out, nil
}
func atriumFact(s *AtriumSourceProjection, identity, text string, evidence []AtriumEvidence, opts AtriumOptions) error {
	if len(text) > MaxTextBytes {
		return ErrItemTooLarge
	}
	if len(evidence) > MaxEvidence {
		return ErrTooManyEvidence
	}
	if len(evidence) == 0 {
		return ErrInvalidInput
	}
	for i := range evidence {
		evidence[i].Value = atriumCanonical(evidence[i].Value)
		if len(evidence[i].Locator) > 0 {
			evidence[i].Locator = atriumCanonical(evidence[i].Locator)
		}
		e := evidence[i]
		if len(e.Value) > MaxTextBytes {
			return ErrItemTooLarge
		}
	}
	key := atriumHash([]string{s.SourceKey, identity})
	for _, f := range s.Facts {
		if f.Key == key {
			return ErrInvalidInput
		}
	}
	s.Facts = append(s.Facts, AtriumFact{Key: key, Kind: "fact", State: "observed", Text: text, Priority: opts.BasePriority, Reasons: []string{"Explicit authorized tool observation; no inferred task or permission."}, Evidence: evidence})
	if len(s.Facts) > MaxItems {
		return ErrTooManyItems
	}
	return nil
}
func atriumEvidence(tool, pointer string, value any) AtriumEvidence {
	raw, _ := json.Marshal(value)
	return AtriumEvidence{Tool: tool, Pointer: pointer, Value: raw}
}
func atriumLiteral(v any) string   { raw, _ := json.Marshal(v); return string(raw) }
func atriumValidID(v string) bool  { return atriumEntityID.MatchString(v) }
func atriumNonempty(v string) bool { return strings.TrimSpace(v) != "" }

func atriumCanonical(raw json.RawMessage) json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}
