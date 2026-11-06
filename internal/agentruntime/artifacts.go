package agentruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/DituLin/Atrium/internal/agentcore"
)

const maxArtifactBytes = 2 << 20

func writeArtifact(dir, content, mediaType string) (agentcore.Artifact, error) {
	a := agentcore.Artifact{MediaType: mediaType, Bytes: int64(len(content))}
	if len(content) == 0 || len(content) > maxArtifactBytes {
		return a, errors.New("artifact_size_invalid")
	}
	sum := sha256.Sum256([]byte(content))
	a.SHA256 = hex.EncodeToString(sum[:])
	a.Path = a.SHA256 + ".txt"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return a, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return a, errors.New("artifact_directory_not_private")
	}
	if err = atomicPrivateFile(filepath.Join(dir, a.Path), []byte(content)); err != nil && !errors.Is(err, os.ErrExist) {
		return a, err
	}
	return a, VerifyArtifact(dir, a)
}

// VerifyArtifact checks content, size and non-symlink path before accepting delivery.
func VerifyArtifact(dir string, a agentcore.Artifact) error {
	_, err := ReadVerifiedArtifact(dir, a)
	return err
}

// ReadVerifiedArtifact returns precisely the bounded bytes whose digest was checked.
// Callers must consume this buffer instead of reopening a path after verification.
func ReadVerifiedArtifact(dir string, a agentcore.Artifact) ([]byte, error) {
	if len(a.SHA256) != 64 || a.Path != a.SHA256+".txt" || strings.ContainsAny(a.Path, "/\\") || a.Bytes < 1 || a.Bytes > maxArtifactBytes {
		return nil, errors.New("invalid_artifact_manifest")
	}
	f, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.New("artifact_root_unavailable")
	}
	defer f.Close()
	info, err := f.Lstat(a.Path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("artifact_not_private_regular_file")
	}
	in, err := f.OpenFile(a.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("artifact_unreadable")
	}
	defer in.Close()
	after, err := in.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(info, after) {
		return nil, errors.New("artifact_changed")
	}
	body, err := io.ReadAll(io.LimitReader(in, maxArtifactBytes+1))
	sum := sha256.Sum256(body)
	if err != nil || int64(len(body)) != a.Bytes || hex.EncodeToString(sum[:]) != a.SHA256 {
		return nil, errors.New("artifact_integrity_failure")
	}
	return body, nil
}

// Publish a fully flushed file without replacing any concurrent writer's result.
func atomicPrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = os.Link(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
