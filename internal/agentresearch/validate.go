package agentresearch

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
)

// NormalizeSources accepts one or two public package JSON objects. Missing or
// non-string required name/version fields are invalid evidence, not a model
// repair request. Optional license/engines.node remain explicitly unknown when
// absent or non-string. Unknown package properties are not promoted to facts.
func NormalizeSources(sources []Source) ([]Source, error) {
	if len(sources) < 1 || len(sources) > 2 {
		return nil, ErrSource
	}
	out := make([]Source, len(sources))
	ids := map[string]bool{}
	total := 0
	for i, s := range sources {
		total += len(s.Content)
		if total > MaxSourceBytes {
			return nil, ErrSource
		}
		if !identifier.MatchString(s.ID) || ids[s.ID] || !shaPattern.MatchString(s.SHA256) || !sourceURL(s.RequestedURL) || !sourceURL(s.FinalURL) {
			return nil, ErrSource
		}
		ids[s.ID] = true
		hash := sha256.Sum256(s.Content)
		if hex.EncodeToString(hash[:]) != s.SHA256 {
			return nil, ErrSource
		}
		parsed, e := inspectJSON(s.Content, MaxSourceBytes, true)
		if e != nil {
			return nil, ErrSource
		}
		object, ok := parsed.(map[string]any)
		if !ok {
			return nil, ErrSource
		}
		for _, p := range pointers {
			v, reason := sourceField(object, p)
			if (p == "/name" || p == "/version") && reason != "" {
				return nil, ErrSource
			}
			if reason == "" && !textOK(v, 2048, true) {
				return nil, ErrSource
			}
		}
		s.Content = append([]byte(nil), s.Content...)
		out[i] = s
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func sourceURL(raw string) bool {
	if !textOK(raw, 4096, false) || strings.ContainsAny(raw, " \r\n\t") {
		return false
	}
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.Opaque == "" && (u.Port() == "" || u.Port() == "443")
}
func sourceField(object map[string]any, pointer string) (string, string) {
	var current any = object
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		m, ok := current.(map[string]any)
		if !ok {
			return "", "not_string"
		}
		v, ok := m[part]
		if !ok {
			return "", "missing"
		}
		current = v
	}
	s, ok := current.(string)
	if !ok {
		return "", "not_string"
	}
	return s, ""
}

// Validate checks literal evidence, not interpretations or recommendation truth.
// Structural/schema failures are fatal errors. Evidence mismatches are safe,
// bounded issues suitable for an explicitly limited synthesis repair round.
func Validate(binding Binding, sources []Source, report Report) (Validation, error) {
	v := Validation{Schema: 1, GoalID: binding.GoalID, RunID: binding.RunID, Round: binding.Round, Verification: "evidence_inconsistent", Issues: []Issue{}}
	if !validBinding(binding) {
		return v, ErrInvalid
	}
	if e := reportShape(report); e != nil {
		return v, e
	}
	normalized, e := NormalizeSources(sources)
	if e != nil {
		return v, e
	}
	type value struct{ text, reason, hash string }
	expected := map[Citation]value{}
	known := map[string]bool{}
	for _, s := range normalized {
		parsed, _ := inspectJSON(s.Content, MaxSourceBytes, true)
		object := parsed.(map[string]any)
		known[s.ID] = true
		for _, p := range pointers {
			text, reason := sourceField(object, p)
			expected[Citation{s.ID, p}] = value{text, reason, s.SHA256}
		}
	}
	issues := map[Issue]bool{}
	add := func(code, source, pointer string) {
		if !allowedPointer(pointer) {
			pointer = ""
		}
		issues[Issue{code, source, pointer}] = true
	}
	if report.GoalID != binding.GoalID || report.RunID != binding.RunID || report.Round != binding.Round {
		add("binding_mismatch", "", "")
	}
	counts := map[Citation]int{}
	verified := map[Citation]bool{}
	for _, f := range report.Facts {
		key := Citation{f.SourceID, f.Pointer}
		counts[key]++
		if counts[key] > 1 {
			add("fact_duplicate", f.SourceID, f.Pointer)
			verified[key] = false
		}
		if !known[f.SourceID] {
			add("source_unknown", f.SourceID, f.Pointer)
			continue
		}
		want, ok := expected[key]
		if !ok {
			add("pointer_invalid", f.SourceID, f.Pointer)
			continue
		}
		good := true
		if want.hash != f.ArtifactSHA256 {
			add("hash_mismatch", f.SourceID, f.Pointer)
			good = false
		}
		if want.reason != "" || want.text != f.Value {
			add("value_mismatch", f.SourceID, f.Pointer)
			good = false
		}
		verified[key] = good && counts[key] == 1
	}
	unknowns := map[Citation]int{}
	for _, u := range report.UnknownFields {
		key := Citation{u.SourceID, u.Pointer}
		unknowns[key]++
		if unknowns[key] > 1 {
			add("unknown_field_duplicate", u.SourceID, u.Pointer)
		}
		if !known[u.SourceID] {
			add("source_unknown", u.SourceID, u.Pointer)
			continue
		}
		want, ok := expected[key]
		if !ok {
			add("pointer_invalid", u.SourceID, u.Pointer)
			continue
		}
		if want.reason == "" {
			add("unknown_field_unexpected", u.SourceID, u.Pointer)
		} else if want.reason != u.Reason {
			add("unknown_reason_mismatch", u.SourceID, u.Pointer)
		}
	}
	for key, want := range expected {
		if want.reason == "" && counts[key] == 0 {
			add("field_missing", key.SourceID, key.Pointer)
		}
		if want.reason != "" && unknowns[key] == 0 {
			add("unknown_field_missing", key.SourceID, key.Pointer)
		}
	}
	for _, group := range [][]Remark{report.Interpretations, report.Recommendations} {
		for _, r := range group {
			for _, c := range r.Citations {
				if !verified[c] {
					add("citation_not_verified", c.SourceID, c.Pointer)
				}
			}
		}
	}
	if len(issues) > 64 {
		return v, ErrLimit
	}
	for issue := range issues {
		v.Issues = append(v.Issues, issue)
	}
	sort.Slice(v.Issues, func(i, j int) bool {
		a, b := v.Issues[i], v.Issues[j]
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		return a.Pointer < b.Pointer
	})
	if len(v.Issues) == 0 {
		v.Verification = "evidence_consistent"
	}
	return v, nil
}
