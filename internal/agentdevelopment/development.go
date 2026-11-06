// Package agentdevelopment validates text-only changes against a caller-authorized
// in-memory snapshot. It performs no filesystem, process, model or network I/O.
package agentdevelopment

import (
	"errors"
	"sort"
)

const MaxFiles = 8
const MaxChanges = 8
const MaxFileBytes = 8 * 1024
const MaxTotalBytes = 32 * 1024
const MaxPatchBytes = 256 * 1024
const MaxJSONBytes = 512 * 1024

var ErrInvalid = errors.New("development_invalid_input")
var ErrPath = errors.New("development_unsafe_path")
var ErrProtectedPath = errors.New("development_protected_path")
var ErrCollision = errors.New("development_path_collision")
var ErrLimit = errors.New("development_resource_limit")
var ErrScope = errors.New("development_path_out_of_scope")
var ErrHash = errors.New("development_base_hash_mismatch")
var ErrNoChange = errors.New("development_no_change")

type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type Snapshot struct {
	RepoID         string   `json:"repo_id"`
	BaseCommit     string   `json:"base_commit"`
	Files          []File   `json:"files"`
	AllowedCreates []string `json:"allowed_creates"`
}
type Change struct {
	Path       string `json:"path"`
	Operation  string `json:"operation"`
	BaseSHA256 string `json:"base_sha256"`
	Content    string `json:"content"`
}
type Proposal struct {
	Changes []Change `json:"changes"`
}
type FileRecord struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}
type SnapshotManifest struct {
	SchemaVersion  int          `json:"schema_version"`
	RepoID         string       `json:"repo_id"`
	BaseCommit     string       `json:"base_commit"`
	Files          []FileRecord `json:"files"`
	AllowedCreates []string     `json:"allowed_creates"`
	SHA256         string       `json:"sha256"`
}
type ChangeRecord struct {
	Path         string `json:"path"`
	Operation    string `json:"operation"`
	BaseSHA256   string `json:"base_sha256,omitempty"`
	ResultSHA256 string `json:"result_sha256"`
	Bytes        int    `json:"bytes"`
}
type Manifest struct {
	SchemaVersion    int            `json:"schema_version"`
	RepoID           string         `json:"repo_id"`
	BaseCommit       string         `json:"base_commit"`
	SnapshotSHA256   string         `json:"snapshot_sha256"`
	ResultTreeSHA256 string         `json:"result_tree_sha256"`
	PatchSHA256      string         `json:"patch_sha256"`
	Validation       string         `json:"validation"`
	Verification     string         `json:"verification"`
	Files            []FileRecord   `json:"files"`
	Changes          []ChangeRecord `json:"changes"`
}
type Result struct {
	Files    []File   `json:"files"`
	Diff     string   `json:"diff"`
	Manifest Manifest `json:"manifest"`
}

// ValidateSnapshot validates the caller's explicit text scope and returns a
// canonical manifest suitable for binding disclosure authorization. The hash
// covers schema, repository, commit, file contents (via hashes), and create scope;
// it does not establish that the caller actually obtained files from that commit.
func ValidateSnapshot(s Snapshot) (SnapshotManifest, error) {
	if !repoID.MatchString(s.RepoID) || !commitID.MatchString(s.BaseCommit) {
		return SnapshotManifest{}, ErrInvalid
	}
	if len(s.Files) > MaxFiles || len(s.AllowedCreates) > MaxFiles {
		return SnapshotManifest{}, ErrLimit
	}
	namespace := newNamespace()
	records := make([]FileRecord, 0, len(s.Files))
	total := 0
	for _, file := range s.Files {
		if err := namespace.add(file.Path); err != nil {
			return SnapshotManifest{}, err
		}
		if err := validateText(file.Content); err != nil {
			return SnapshotManifest{}, err
		}
		total += len(file.Content)
		if total > MaxTotalBytes {
			return SnapshotManifest{}, ErrLimit
		}
		records = append(records, record(file))
	}
	allowed := append([]string{}, s.AllowedCreates...)
	for _, path := range allowed {
		if err := namespace.add(path); err != nil {
			return SnapshotManifest{}, err
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Path < records[j].Path })
	sort.Strings(allowed)
	manifest := SnapshotManifest{SchemaVersion: 1, RepoID: s.RepoID, BaseCommit: s.BaseCommit, Files: records, AllowedCreates: allowed}
	// SHA256 is empty in the canonical preimage. Keeping that field explicitly
	// empty makes independent verification unambiguous.
	manifest.SHA256 = hashJSON(manifest)
	return manifest, nil
}

// Build validates and applies create/update proposals to a fresh in-memory file
// collection. Its static validation never implies compilation or test success.
func Build(s Snapshot, p Proposal) (Result, error) {
	snapshot, err := ValidateSnapshot(s)
	if err != nil {
		return Result{}, err
	}
	if len(p.Changes) == 0 {
		return Result{}, ErrNoChange
	}
	if len(p.Changes) > MaxChanges {
		return Result{}, ErrLimit
	}
	originals := map[string]File{}
	next := map[string]File{}
	allowed := map[string]bool{}
	for _, file := range s.Files {
		originals[file.Path] = file
		next[file.Path] = file
	}
	for _, path := range snapshot.AllowedCreates {
		allowed[path] = true
	}
	changes := append([]Change{}, p.Changes...)
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	seen := newNamespace()
	proposalBytes := 0
	result := Result{Files: []File{}, Manifest: Manifest{SchemaVersion: 1, RepoID: s.RepoID, BaseCommit: s.BaseCommit, SnapshotSHA256: snapshot.SHA256, Validation: "static_validated", Verification: "unverified", Files: []FileRecord{}, Changes: []ChangeRecord{}}}
	for _, change := range changes {
		if err := seen.add(change.Path); err != nil {
			return Result{}, err
		}
		if err := validateText(change.Content); err != nil {
			return Result{}, err
		}
		proposalBytes += len(change.Content)
		if proposalBytes > MaxTotalBytes {
			return Result{}, ErrLimit
		}
		original, exists := originals[change.Path]
		switch change.Operation {
		case "update":
			if !exists {
				return Result{}, ErrScope
			}
			if !contentHash.MatchString(change.BaseSHA256) || change.BaseSHA256 != hashText(original.Content) {
				return Result{}, ErrHash
			}
			if original.Content == change.Content {
				return Result{}, ErrNoChange
			}
		case "create":
			if exists || !allowed[change.Path] {
				return Result{}, ErrScope
			}
			if change.BaseSHA256 != "" {
				return Result{}, ErrHash
			}
		default:
			return Result{}, ErrInvalid
		}
		next[change.Path] = File{Path: change.Path, Content: change.Content}
		patch := unified(change.Path, original.Content, change.Content, change.Operation == "create")
		if len(result.Diff)+len(patch) > MaxPatchBytes {
			return Result{}, ErrLimit
		}
		result.Diff += patch
		result.Manifest.Changes = append(result.Manifest.Changes, ChangeRecord{Path: change.Path, Operation: change.Operation, BaseSHA256: change.BaseSHA256, ResultSHA256: hashText(change.Content), Bytes: len(change.Content)})
	}
	if len(next) > MaxFiles {
		return Result{}, ErrLimit
	}
	total := 0
	for _, file := range next {
		total += len(file.Content)
		if total > MaxTotalBytes {
			return Result{}, ErrLimit
		}
		result.Files = append(result.Files, file)
	}
	sort.Slice(result.Files, func(i, j int) bool { return result.Files[i].Path < result.Files[j].Path })
	for _, file := range result.Files {
		result.Manifest.Files = append(result.Manifest.Files, record(file))
	}
	result.Manifest.ResultTreeSHA256 = hashJSON(result.Manifest.Files)
	result.Manifest.PatchSHA256 = hashText(result.Diff)
	return result, nil
}
