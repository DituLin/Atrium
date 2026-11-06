package agentresearch

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
var runIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var pointers = []string{"/name", "/version", "/license", "/engines/node"}

func textOK(v string, limit int, empty bool) bool {
	return len(v) <= limit && utf8.ValidString(v) && !strings.ContainsRune(v, 0) && (empty || strings.TrimSpace(v) != "")
}
func allowedPointer(v string) bool {
	for _, p := range pointers {
		if p == v {
			return true
		}
	}
	return false
}

// inspectJSON bounds nesting and tokens and rejects duplicate object keys. The
// standard decoder replaces unpaired JSON surrogates, so reject those first.
func inspectJSON(raw []byte, limit int, allowNull bool) (any, error) {
	if len(raw) > limit {
		return nil, ErrLimit
	}
	if !utf8.Valid(raw) || !validSurrogates(raw) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	nodes := 0
	var walk func(int) (any, error)
	walk = func(depth int) (any, error) {
		nodes++
		if depth > 16 || nodes > 8192 {
			return nil, ErrLimit
		}
		token, e := d.Token()
		if e != nil {
			return nil, ErrInvalid
		}
		switch v := token.(type) {
		case nil:
			if !allowNull {
				return nil, ErrInvalid
			}
			return nil, nil
		case string:
			if strings.ContainsRune(v, 0) {
				return nil, ErrInvalid
			}
			return v, nil
		case json.Delim:
			switch v {
			case '{':
				m := map[string]any{}
				for d.More() {
					key, e := d.Token()
					if e != nil {
						return nil, ErrInvalid
					}
					k, ok := key.(string)
					if !ok || strings.ContainsRune(k, 0) {
						return nil, ErrInvalid
					}
					if _, ok = m[k]; ok {
						return nil, ErrInvalid
					}
					value, e := walk(depth + 1)
					if e != nil {
						return nil, e
					}
					m[k] = value
				}
				end, e := d.Token()
				if e != nil || end != json.Delim('}') {
					return nil, ErrInvalid
				}
				return m, nil
			case '[':
				a := []any{}
				for d.More() {
					value, e := walk(depth + 1)
					if e != nil {
						return nil, e
					}
					a = append(a, value)
				}
				end, e := d.Token()
				if e != nil || end != json.Delim(']') {
					return nil, ErrInvalid
				}
				return a, nil
			default:
				return nil, ErrInvalid
			}
		default:
			return v, nil
		}
	}
	v, e := walk(0)
	if e != nil {
		return nil, e
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, ErrInvalid
	}
	return v, nil
}
func validSurrogates(raw []byte) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return false
		}
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		n, e := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if e != nil {
			return false
		}
		i += 4
		if n >= 0xdc00 && n <= 0xdfff {
			return false
		}
		if n >= 0xd800 && n <= 0xdbff {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			low, e := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if e != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return !inString
}
func decodeExact(raw []byte, v any) error {
	original, e := inspectJSON(raw, MaxModelBytes, false)
	if e != nil {
		return e
	}
	if _, ok := original.(map[string]any); !ok {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return ErrInvalid
	}
	canonical, e := json.Marshal(v)
	if e != nil {
		return ErrInvalid
	}
	typed, e := inspectJSON(canonical, MaxModelBytes, false)
	if e != nil {
		return e
	}
	// Includes explicit zero/false and empty arrays: omitted required fields must
	// not quietly become Go zero values. Optional fields remain genuinely absent.
	if !reflect.DeepEqual(original, typed) {
		return ErrInvalid
	}
	return nil
}
func DecodePlan(raw []byte, sourceIDs []string) (Plan, error) {
	var p Plan
	if e := decodeExact(raw, &p); e != nil {
		return p, e
	}
	if p.Schema != 1 || len(sourceIDs) < 1 || len(sourceIDs) > 2 || len(p.Steps) != len(sourceIDs)+1 {
		return p, ErrInvalid
	}
	sources := map[string]bool{}
	for _, s := range sourceIDs {
		if !identifier.MatchString(s) || sources[s] {
			return p, ErrInvalid
		}
		sources[s] = true
	}
	ids := map[string]bool{}
	analyzed := map[string]bool{}
	analyzeIDs := map[string]bool{}
	for i, s := range p.Steps {
		if !identifier.MatchString(s.ID) || ids[s.ID] || !textOK(s.Focus, 400, false) {
			return p, ErrInvalid
		}
		ids[s.ID] = true
		if i < len(p.Steps)-1 {
			if s.Kind != "analyze" || !sources[s.SourceID] || analyzed[s.SourceID] || len(s.Dependencies) != 0 {
				return p, ErrInvalid
			}
			analyzed[s.SourceID] = true
			analyzeIDs[s.ID] = true
		} else {
			if s.Kind != "synthesize" || s.SourceID != "" || len(s.Dependencies) != len(sourceIDs) {
				return p, ErrInvalid
			}
			seen := map[string]bool{}
			for _, dep := range s.Dependencies {
				if !analyzeIDs[dep] || seen[dep] {
					return p, ErrInvalid
				}
				seen[dep] = true
			}
		}
	}
	return p, nil
}
func DecodeReport(raw []byte) (Report, error) {
	var r Report
	if e := decodeExact(raw, &r); e != nil {
		return r, e
	}
	return r, reportShape(r)
}
func validBinding(b Binding) bool {
	return identifier.MatchString(b.GoalID) && runIdentifier.MatchString(b.RunID) && b.Round >= 0 && b.Round <= 2
}
func reportShape(r Report) error {
	if r.Schema != 1 || !validBinding(Binding{r.GoalID, r.RunID, r.Round}) || r.Facts == nil || r.UnknownFields == nil || r.Interpretations == nil || r.Recommendations == nil {
		return ErrInvalid
	}
	if len(r.Facts) > 8 || len(r.UnknownFields) > 8 || len(r.Interpretations) > 8 || len(r.Recommendations) > 8 {
		return ErrLimit
	}
	for _, f := range r.Facts {
		if !identifier.MatchString(f.SourceID) || !shaPattern.MatchString(f.ArtifactSHA256) || !textOK(f.Pointer, 128, false) || !textOK(f.Value, 2048, true) {
			return ErrInvalid
		}
	}
	for _, f := range r.UnknownFields {
		if !identifier.MatchString(f.SourceID) || !textOK(f.Pointer, 128, false) || (f.Reason != "missing" && f.Reason != "not_string") {
			return ErrInvalid
		}
	}
	for _, group := range [][]Remark{r.Interpretations, r.Recommendations} {
		for _, r := range group {
			if !textOK(r.Text, 2048, false) || r.Verification != "unverified" || len(r.Citations) < 1 || len(r.Citations) > 8 {
				return ErrInvalid
			}
			seen := map[Citation]bool{}
			for _, c := range r.Citations {
				if !identifier.MatchString(c.SourceID) || !textOK(c.Pointer, 128, false) || seen[c] {
					return ErrInvalid
				}
				seen[c] = true
			}
		}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return ErrInvalid
	}
	if len(raw) > MaxModelBytes {
		return ErrLimit
	}
	return nil
}
