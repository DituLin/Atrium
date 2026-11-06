package agentruntime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArtifactIsImmutableAndVerified(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "artifacts")
	a, err := writeArtifact(dir, "hello world", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if err = VerifyArtifact(dir, a); err != nil {
		t.Fatal(err)
	}
	if a.Bytes != 11 || len(a.SHA256) != 64 {
		t.Fatalf("invalid manifest: %+v", a)
	}
	if err = os.WriteFile(filepath.Join(dir, a.Path), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if VerifyArtifact(dir, a) == nil {
		t.Fatal("tampered artifact accepted")
	}
}
func TestArtifactRejectsTraversalAndSymlinks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "artifacts")
	a, err := writeArtifact(dir, "evidence", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	original := a.Path
	a.Path = "../secret"
	if VerifyArtifact(dir, a) == nil {
		t.Fatal("traversal accepted")
	}
	a.Path = original
	target := filepath.Join(t.TempDir(), "evidence")
	if err = os.WriteFile(target, []byte("evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dir, original)); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(target, filepath.Join(dir, original)); err != nil {
		t.Fatal(err)
	}
	if VerifyArtifact(dir, a) == nil {
		t.Fatal("symlink accepted")
	}
}

func TestReadVerifiedArtifactOwnsValidatedBytes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "artifacts")
	a, err := writeArtifact(dir, "Approved bytes", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	body, err := ReadVerifiedArtifact(dir, a)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, a.Path), []byte("Replaced bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if string(body) != "Approved bytes" {
		t.Fatal("verified bytes changed")
	}
	if _, err = ReadVerifiedArtifact(dir, a); err == nil {
		t.Fatal("unapproved bytes accepted")
	}
}
