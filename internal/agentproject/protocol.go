// Package agentproject contains bounded local companion protocol primitives.
// It grants no filesystem access, executes no code and imports no task ledger.
package agentproject

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const Profile = "selected-text-v1"
const MaxResponseBytes = 65536
const MaxFileBytes = 8192
const MaxTotalBytes = 32768
const MaxFiles = 8

var ErrInvalid = errors.New("project_input_invalid")
var ErrStale = errors.New("project_request_stale")
var ErrBusy = errors.New("project_request_busy")
var ErrLimit = errors.New("project_output_limit")

func ValidID(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func ValidDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func Hash(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }

type Selection struct {
	Paths  []string `json:"paths"`
	Digest string   `json:"selection_digest"`
}

func component(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for i, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || i > 0 && (c == '.' || c == '_' || c == '-')) {
			return false
		}
	}
	lower := strings.ToLower(s)
	for _, secret := range []string{"secret", "credential", "password", "token", "id_rsa", "id_ed25519", "id_ecdsa", "private_key", "apikey", "api_key"} {
		if strings.Contains(lower, secret) {
			return false
		}
	}
	for _, suffix := range []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".sqlite", ".sqlite3", ".db", ".mobileprovision"} {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	return true
}
func NewSelection(paths []string) (Selection, error) {
	if len(paths) < 1 || len(paths) > MaxFiles {
		return Selection{}, ErrInvalid
	}
	copyPaths := append([]string(nil), paths...)
	sort.Strings(copyPaths)
	prefixes := map[string]string{}
	for i, path := range copyPaths {
		if len(path) > 256 {
			return Selection{}, ErrInvalid
		}
		parts := strings.Split(path, "/")
		if len(parts) > 8 {
			return Selection{}, ErrInvalid
		}
		prefix := ""
		for _, part := range parts {
			if !component(part) {
				return Selection{}, ErrInvalid
			}
			if prefix != "" {
				prefix += "/"
			}
			prefix += part
			key := strings.ToLower(prefix)
			if old, ok := prefixes[key]; ok && old != prefix {
				return Selection{}, ErrInvalid
			}
			prefixes[key] = prefix
		}
		for _, old := range copyPaths[:i] {
			if old == path || strings.HasPrefix(path, old+"/") || strings.HasPrefix(old, path+"/") {
				return Selection{}, ErrInvalid
			}
		}
	}
	// NSDictionary sorted-key serialization uses the same ASCII keys and paths.
	identity := map[string]any{"schema": 1, "profile": Profile, "paths": copyPaths, "limits": map[string]int{"max_files": MaxFiles, "max_file_bytes": MaxFileBytes, "max_total_bytes": MaxTotalBytes, "max_response_bytes": MaxResponseBytes}}
	raw, _ := json.Marshal(identity)
	return Selection{Paths: copyPaths, Digest: Hash(raw)}, nil
}

// StrictDecode rejects duplicate keys, null, malformed UTF-8, excessive nesting,
// unknown fields and multiple JSON values before decoding the typed contract.
func StrictDecode(raw []byte, target any, limit int) error {
	if len(raw) > limit {
		return ErrLimit
	}
	if len(raw) == 0 || !utf8.Valid(raw) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if scanJSON(d, 0) != nil {
		return ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrInvalid
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}
func scanJSON(d *json.Decoder, depth int) error {
	if depth > 16 {
		return ErrInvalid
	}
	token, err := d.Token()
	if err != nil || token == nil {
		return ErrInvalid
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		keys := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			s, ok := key.(string)
			if err != nil || !ok || keys[s] || s != strings.ToLower(s) {
				return ErrInvalid
			}
			keys[s] = true
			if scanJSON(d, depth+1) != nil {
				return ErrInvalid
			}
		}
		end, err := d.Token()
		if err != nil || end != json.Delim('}') {
			return ErrInvalid
		}
	case '[':
		for d.More() {
			if scanJSON(d, depth+1) != nil {
				return ErrInvalid
			}
		}
		end, err := d.Token()
		if err != nil || end != json.Delim(']') {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

type Binding struct {
	TaskID, RunID, ProjectID string
	GrantGeneration          int64
}
type Request struct {
	Schema          int       `json:"schema"`
	InstanceID      string    `json:"instance_id"`
	RequestID       string    `json:"request_id"`
	TaskID          string    `json:"task_id"`
	RunID           string    `json:"run_id"`
	ProjectID       string    `json:"project_id"`
	GrantGeneration int64     `json:"grant_generation"`
	Operation       string    `json:"operation"`
	SelectionDigest string    `json:"selection_digest"`
	DeadlineAt      time.Time `json:"deadline_at"`
}
type File struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
}
type Response struct {
	Schema           int       `json:"schema"`
	InstanceID       string    `json:"instance_id"`
	RequestID        string    `json:"request_id"`
	TaskID           string    `json:"task_id"`
	RunID            string    `json:"run_id"`
	ProjectID        string    `json:"project_id"`
	GrantGeneration  int64     `json:"grant_generation"`
	SelectionDigest  string    `json:"selection_digest"`
	Profile          string    `json:"profile"`
	ObservedAt       time.Time `json:"observed_at"`
	CompletedAt      time.Time `json:"completed_at"`
	Outcome          string    `json:"outcome"`
	ErrorCode        string    `json:"error_code,omitempty"`
	Files            []File    `json:"files"`
	CoverageComplete bool      `json:"coverage_complete"`
}

func DecodeResponse(raw []byte) (Response, error) {
	var r Response
	if e := StrictDecode(raw, &r, MaxResponseBytes); e != nil {
		return r, e
	}
	// false is a meaningful required value on failed observations, so a zero
	// value alone cannot distinguish an omitted coverage field.
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields["coverage_complete"] == nil {
		return r, ErrInvalid
	}
	return r, nil
}
func ValidErrorCode(s string) bool {
	switch s {
	case "project_invalid_utf8", "project_access_unavailable", "project_selection_stale", "project_scope_mismatch", "project_changed_during_read", "project_input_invalid", "project_output_limit", "project_deadline_exceeded", "project_request_stale", "project_request_cancelled", "project_path_unsafe":
		return true
	}
	return false
}

// minimalJSONUTF8Bytes counts valid encoder output with optional JavaScript
// separator escapes represented as their three-byte UTF-8 value. Skip complete
// escape pairs so a literal backslash followed by "u2028" is never discounted.
// The raw incoming wire is independently limited before decoding.
func minimalJSONUTF8Bytes(raw []byte) int {
	size := len(raw)
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if i+5 < len(raw) && (string(raw[i+1:i+6]) == "u2028" || string(raw[i+1:i+6]) == "u2029") {
			size -= 3
			i += 5
		} else {
			i++
		}
	}
	return size
}

func validateResponse(r Response, q Request, s Selection, started, now time.Time) error {
	if r.Schema != 1 || r.InstanceID != q.InstanceID || r.RequestID != q.RequestID || r.TaskID != q.TaskID || r.RunID != q.RunID || r.ProjectID != q.ProjectID || r.GrantGeneration != q.GrantGeneration || r.SelectionDigest != q.SelectionDigest || r.Profile != Profile {
		return ErrStale
	}
	if !now.Before(q.DeadlineAt) || r.ObservedAt.IsZero() || r.CompletedAt.IsZero() || r.ObservedAt.Before(started.Add(-time.Second)) || r.CompletedAt.Before(r.ObservedAt) || r.CompletedAt.After(now.Add(time.Second)) || r.CompletedAt.After(q.DeadlineAt) {
		return ErrStale
	}
	// This is JSON transport, not an HTML embedding. Match the native encoder's
	// literal <>& output instead of inflating each character to six bytes. The
	// original request bytes remain independently capped by DecodeResponse/HTTP.
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(r); err != nil || minimalJSONUTF8Bytes(bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))) > MaxResponseBytes {
		return ErrLimit
	}
	if r.Files == nil {
		return ErrInvalid
	}
	if r.Outcome == "failed" {
		if !ValidErrorCode(r.ErrorCode) || r.CoverageComplete || len(r.Files) != 0 {
			return ErrInvalid
		}
		return nil
	}
	if r.Outcome != "succeeded" || r.ErrorCode != "" || !r.CoverageComplete || len(r.Files) != len(s.Paths) {
		return ErrInvalid
	}
	total := 0
	seen := map[string]bool{}
	expected := map[string]bool{}
	for _, p := range s.Paths {
		expected[p] = true
	}
	for _, f := range r.Files {
		if !expected[f.Path] || seen[f.Path] || f.Bytes != int64(len(f.Text)) || len(f.Text) > MaxFileBytes || !utf8.ValidString(f.Text) || strings.ContainsRune(f.Text, 0) || !ValidDigest(f.SHA256) || Hash([]byte(f.Text)) != f.SHA256 {
			return ErrInvalid
		}
		total += len(f.Text)
		if total > MaxTotalBytes {
			return ErrLimit
		}
		seen[f.Path] = true
	}
	return nil
}
