package agentdevelopment

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// scanJSON rejects duplicate keys, null values, excess nesting and trailing data
// before typed decoding. No caller data is included in returned errors.
func scanJSON(raw []byte) error {
	if len(raw) > MaxJSONBytes {
		return ErrLimit
	}
	if !utf8.Valid(raw) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var value func(int) error
	value = func(depth int) error {
		if depth > 12 {
			return ErrInvalid
		}
		token, err := d.Token()
		if err != nil || token == nil {
			return ErrInvalid
		}
		if delimiter, ok := token.(json.Delim); ok {
			switch delimiter {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					key, err := d.Token()
					if err != nil {
						return ErrInvalid
					}
					name, ok := key.(string)
					if !ok || seen[name] {
						return ErrInvalid
					}
					seen[name] = true
					if err := value(depth + 1); err != nil {
						return err
					}
				}
				closing, err := d.Token()
				if err != nil || closing != json.Delim('}') {
					return ErrInvalid
				}
			case '[':
				for d.More() {
					if err := value(depth + 1); err != nil {
						return err
					}
				}
				closing, err := d.Token()
				if err != nil || closing != json.Delim(']') {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		}
		return nil
	}
	if err := value(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalid
	}
	return nil
}
func object(raw []byte, required, optional []string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, ErrInvalid
	}
	allowed := map[string]bool{}
	for _, key := range required {
		allowed[key] = true
		if _, ok := fields[key]; !ok {
			return nil, ErrInvalid
		}
	}
	for _, key := range optional {
		allowed[key] = true
	}
	for key := range fields {
		if !allowed[key] {
			return nil, ErrInvalid
		}
	}
	return fields, nil
}
func DecodeSnapshot(raw []byte) (Snapshot, error) {
	if err := scanJSON(raw); err != nil {
		return Snapshot{}, err
	}
	fields, err := object(raw, []string{"repo_id", "base_commit", "files", "allowed_creates"}, nil)
	if err != nil {
		return Snapshot{}, err
	}
	var files []json.RawMessage
	if json.Unmarshal(fields["files"], &files) != nil {
		return Snapshot{}, ErrInvalid
	}
	if len(files) > MaxFiles {
		return Snapshot{}, ErrLimit
	}
	for _, file := range files {
		if _, err := object(file, []string{"path", "content"}, nil); err != nil {
			return Snapshot{}, err
		}
	}
	var s Snapshot
	if json.Unmarshal(raw, &s) != nil {
		return Snapshot{}, ErrInvalid
	}
	if _, err := ValidateSnapshot(s); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}
func DecodeProposal(raw []byte) (Proposal, error) {
	if err := scanJSON(raw); err != nil {
		return Proposal{}, err
	}
	fields, err := object(raw, []string{"changes"}, nil)
	if err != nil {
		return Proposal{}, err
	}
	var changes []json.RawMessage
	if json.Unmarshal(fields["changes"], &changes) != nil {
		return Proposal{}, ErrInvalid
	}
	if len(changes) == 0 {
		return Proposal{}, ErrNoChange
	}
	if len(changes) > MaxChanges {
		return Proposal{}, ErrLimit
	}
	for _, change := range changes {
		if _, err := object(change, []string{"path", "operation", "content"}, []string{"base_sha256"}); err != nil {
			return Proposal{}, err
		}
	}
	var p Proposal
	if json.Unmarshal(raw, &p) != nil {
		return Proposal{}, ErrInvalid
	}
	seen := newNamespace()
	total := 0
	for _, change := range p.Changes {
		if err := seen.add(change.Path); err != nil {
			return Proposal{}, err
		}
		if err := validateText(change.Content); err != nil {
			return Proposal{}, err
		}
		total += len(change.Content)
		if total > MaxTotalBytes {
			return Proposal{}, ErrLimit
		}
		switch change.Operation {
		case "create":
			if change.BaseSHA256 != "" {
				return Proposal{}, ErrHash
			}
		case "update":
			if !contentHash.MatchString(change.BaseSHA256) {
				return Proposal{}, ErrHash
			}
		default:
			return Proposal{}, ErrInvalid
		}
	}
	return p, nil
}
