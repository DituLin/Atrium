package agentdevelopment

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

// MaxCandidateZIPBytes bounds the entire encoded archive before its directory is
// parsed. Expanded data is separately bounded by MaxFiles/MaxFileBytes/MaxTotalBytes.
const MaxCandidateZIPBytes = 256 * 1024

// ValidateCandidate reconstructs a previously proposed candidate from an exact
// caller-authorized snapshot and the proposal's bound artifacts. It does not
// trust the manifest's hashes or validation labels: Build recomputes them. The
// returned manifest remains static_validated/unverified; this is not execution.
// Callers must separately authenticate the supplied artifacts and snapshot.
func ValidateCandidate(snapshot Snapshot, manifestBytes, patchBytes, zipBytes []byte) (Result, error) {
	if _, err := ValidateSnapshot(snapshot); err != nil {
		return Result{}, err
	}
	if len(patchBytes) > MaxPatchBytes || len(zipBytes) > MaxCandidateZIPBytes {
		return Result{}, ErrLimit
	}
	manifest, err := decodeCandidateManifest(manifestBytes)
	if err != nil {
		return Result{}, err
	}
	files, err := decodeCandidateZIP(zipBytes)
	if err != nil {
		return Result{}, err
	}
	contents := make(map[string]string, len(files))
	for _, file := range files {
		contents[file.Path] = file.Content
	}
	proposal := Proposal{Changes: make([]Change, 0, len(manifest.Changes))}
	for _, change := range manifest.Changes {
		content, ok := contents[change.Path]
		if !ok {
			return Result{}, ErrHash
		}
		proposal.Changes = append(proposal.Changes, Change{Path: change.Path, Operation: change.Operation, BaseSHA256: change.BaseSHA256, Content: content})
	}
	result, err := Build(snapshot, proposal)
	if err != nil {
		return Result{}, err
	}
	if !reflect.DeepEqual(manifest, result.Manifest) || !bytes.Equal(patchBytes, []byte(result.Diff)) || len(files) != len(result.Files) {
		return Result{}, ErrHash
	}
	for _, file := range result.Files {
		content, ok := contents[file.Path]
		if !ok || content != file.Content {
			return Result{}, ErrHash
		}
	}
	return result, nil
}

func decodeCandidateManifest(raw []byte) (Manifest, error) {
	if err := scanJSON(raw); err != nil {
		return Manifest{}, err
	}
	fields, err := object(raw, []string{"schema_version", "repo_id", "base_commit", "snapshot_sha256", "result_tree_sha256", "patch_sha256", "validation", "verification", "files", "changes"}, nil)
	if err != nil {
		return Manifest{}, err
	}
	var files, changes []json.RawMessage
	if json.Unmarshal(fields["files"], &files) != nil || json.Unmarshal(fields["changes"], &changes) != nil {
		return Manifest{}, ErrInvalid
	}
	if len(files) > MaxFiles || len(changes) > MaxChanges {
		return Manifest{}, ErrLimit
	}
	if len(changes) == 0 {
		return Manifest{}, ErrNoChange
	}
	for _, file := range files {
		if _, err := object(file, []string{"path", "sha256", "bytes"}, nil); err != nil {
			return Manifest{}, err
		}
	}
	for _, change := range changes {
		if _, err := object(change, []string{"path", "operation", "result_sha256", "bytes"}, []string{"base_sha256"}); err != nil {
			return Manifest{}, err
		}
	}
	var manifest Manifest
	if json.Unmarshal(raw, &manifest) != nil {
		return Manifest{}, ErrInvalid
	}
	return manifest, nil
}

func decodeCandidateZIP(raw []byte) ([]File, error) {
	if len(raw) > MaxCandidateZIPBytes {
		return nil, ErrLimit
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, ErrInvalid
	}
	if len(archive.File) > MaxFiles {
		return nil, ErrLimit
	}
	namespace := newNamespace()
	files := make([]File, 0, len(archive.File))
	total := 0
	for _, entry := range archive.File {
		if err := namespace.add(entry.Name); err != nil {
			return nil, err
		}
		// Reject symlinks, directories, devices, executable/special permission bits,
		// encrypted members and unsupported compression. Never extract onto disk.
		if entry.Mode()&^0666 != 0 || !entry.Mode().IsRegular() || entry.Flags&1 != 0 || (entry.Method != zip.Store && entry.Method != zip.Deflate) {
			return nil, ErrInvalid
		}
		if entry.UncompressedSize64 > MaxFileBytes {
			return nil, ErrLimit
		}
		total += int(entry.UncompressedSize64)
		if total > MaxTotalBytes {
			return nil, ErrLimit
		}
		stream, err := entry.Open()
		if err != nil {
			return nil, ErrInvalid
		}
		content, readErr := io.ReadAll(io.LimitReader(stream, MaxFileBytes+1))
		closeErr := stream.Close()
		if len(content) > MaxFileBytes {
			return nil, ErrLimit
		}
		if readErr != nil || closeErr != nil || uint64(len(content)) != entry.UncompressedSize64 {
			return nil, ErrInvalid
		}
		if err := validateText(string(content)); err != nil {
			return nil, err
		}
		files = append(files, File{Path: entry.Name, Content: string(content)})
	}
	return files, nil
}

var offlineGoImport = regexp.MustCompile(`^[A-Za-z0-9_]+(?:/[A-Za-z0-9_]+)*$`)

// ValidateGoTestProfile checks the bounded go-stdlib-v1 source fixture. It
// requires at least one baseline *_test.go and preserves every such file byte
// for byte; candidate tests cannot be added. Only ordinary .go files and imports
// without external-domain/local-path/cgo syntax are accepted. It performs no
// dependency resolution: nonexistent dotless imports fail in the host's fixed
// offline toolchain. Package bodies, build selection, test counts and outcomes
// remain unverified until execution; unchanged tests do not prove correctness.
// ValidateCandidate must run first to bind candidate contents to approved scope.
func ValidateGoTestProfile(snapshot Snapshot, candidate []File) error {
	if _, err := ValidateSnapshot(snapshot); err != nil {
		return err
	}
	if _, err := ValidateSnapshot(Snapshot{RepoID: snapshot.RepoID, BaseCommit: snapshot.BaseCommit, Files: candidate}); err != nil {
		return err
	}
	baselineTests := map[string]string{}
	for _, file := range snapshot.Files {
		if err := validateOfflineGoFile(file); err != nil {
			return err
		}
		if strings.HasSuffix(file.Path, "_test.go") {
			baselineTests[file.Path] = file.Content
		}
	}
	if len(baselineTests) == 0 {
		return ErrInvalid
	}
	candidateTests := 0
	for _, file := range candidate {
		if err := validateOfflineGoFile(file); err != nil {
			return err
		}
		if strings.HasSuffix(file.Path, "_test.go") {
			original, ok := baselineTests[file.Path]
			if !ok || original != file.Content {
				return ErrScope
			}
			candidateTests++
		}
	}
	if candidateTests != len(baselineTests) {
		return ErrScope
	}
	return nil
}

func validateOfflineGoFile(file File) error {
	if !strings.HasSuffix(file.Path, ".go") {
		return ErrInvalid
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), file.Path, file.Content, parser.ImportsOnly)
	if err != nil {
		return ErrInvalid
	}
	for _, spec := range parsed.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil || imported == "C" || !offlineGoImport.MatchString(imported) {
			return ErrScope
		}
	}
	return nil
}
