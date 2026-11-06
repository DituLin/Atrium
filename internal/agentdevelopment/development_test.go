package agentdevelopment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func snapshot() Snapshot {
	return Snapshot{RepoID: "synthetic-repo", BaseCommit: strings.Repeat("a", 40), Files: []File{{"src/main.go", "package main\n\nfunc answer() int { return 41 }\n"}, {"README.md", "Synthetic project\n"}}, AllowedCreates: []string{"src/answer_test.go", "empty.txt"}}
}
func proposal() Proposal {
	return Proposal{[]Change{{Path: "src/main.go", Operation: "update", BaseSHA256: digest(snapshot().Files[0].Content), Content: "package main\n\nfunc answer() int { return 42 }\n"}, {Path: "src/answer_test.go", Operation: "create", Content: "package main\n// Synthetic placeholder, not executed.\n"}}}
}
func TestBuildProducesNewFilesManifestAndLeavesInputsUnchanged(t *testing.T) {
	s, p := snapshot(), proposal()
	beforeS, _ := json.Marshal(s)
	beforeP, _ := json.Marshal(p)
	result, err := Build(s, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 3 || result.Manifest.Validation != "static_validated" || result.Manifest.Verification != "unverified" {
		t.Fatalf("unexpected result files=%d manifest=%#v", len(result.Files), result.Manifest)
	}
	afterS, _ := json.Marshal(s)
	afterP, _ := json.Marshal(p)
	if string(beforeS) != string(afterS) || string(beforeP) != string(afterP) {
		t.Fatal("mutated input")
	}
	if result.Manifest.PatchSHA256 != digest(result.Diff) || len(result.Manifest.Changes) != 2 {
		t.Fatal("manifest missing exact patch")
	}
	for _, f := range result.Files {
		if f.Path == "README.md" && f.Content != "Synthetic project\n" {
			t.Fatal("changed untouched file")
		}
	}
	validated, err := ValidateSnapshot(s)
	if err != nil || validated.SHA256 != result.Manifest.SnapshotSHA256 {
		t.Fatal("snapshot authorization hash differs", err)
	}
	result.Files[0].Content = "mutable result"
	if !reflect.DeepEqual(s, snapshot()) {
		t.Fatal("result aliases snapshot")
	}
}
func TestDeterministicHashesBindScopeAndCommit(t *testing.T) {
	s, p := snapshot(), proposal()
	a, err := Build(s, p)
	if err != nil {
		t.Fatal(err)
	}
	s.Files[0], s.Files[1] = s.Files[1], s.Files[0]
	s.AllowedCreates[0], s.AllowedCreates[1] = s.AllowedCreates[1], s.AllowedCreates[0]
	p.Changes[0], p.Changes[1] = p.Changes[1], p.Changes[0]
	b, err := Build(s, p)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("ordering changes output", err)
	}
	s.BaseCommit = strings.Repeat("b", 40)
	c, err := Build(s, p)
	if err != nil || a.Manifest.SnapshotSHA256 == c.Manifest.SnapshotSHA256 {
		t.Fatal("commit missing", err)
	}
	s = snapshot()
	s.AllowedCreates = append(s.AllowedCreates, "extra.txt")
	c, err = Build(s, proposal())
	if err != nil || a.Manifest.SnapshotSHA256 == c.Manifest.SnapshotSHA256 {
		t.Fatal("scope missing", err)
	}
}
func TestUnifiedDiffActuallyAppliesToSyntheticRepository(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git required only for patch interoperability test")
	}
	cases := []struct {
		name, old, new string
		create         bool
	}{{"ordinary", "one\ntwo\n", "one\nthree\n", false}, {"unterminated", "one\ntwo", "one\nthree", false}, {"gain-newline", "one", "one\n", false}, {"lose-newline", "one\n", "one", false}, {"empty-old", "", "new\n", false}, {"empty-new", "old\n", "", false}, {"crlf", "one\r\ntwo\r\n", "one\r\nthree\r\n", false}, {"unicode", "原文\n", "新文\n", false}, {"create", "", "created\n", true}, {"create-empty", "", "", true}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Snapshot{RepoID: "synthetic", BaseCommit: strings.Repeat("a", 40), Files: []File{}, AllowedCreates: []string{}}
			change := Change{Path: "sample.txt", Operation: "update", BaseSHA256: digest(tc.old), Content: tc.new}
			if tc.create {
				s.AllowedCreates = []string{"sample.txt"}
				change.Operation = "create"
				change.BaseSHA256 = ""
			} else {
				s.Files = []File{{"sample.txt", tc.old}}
			}
			result, err := Build(s, Proposal{[]Change{change}})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			home := t.TempDir()
			run := func(input string, args ...string) {
				t.Helper()
				cmd := exec.Command(git, args...)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "XDG_CONFIG_HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0"}
				cmd.Stdin = strings.NewReader(input)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s\nPatch:%s", args, err, out, result.Diff)
				}
			}
			run("", "init", "--quiet")
			for _, file := range s.Files {
				path := filepath.Join(dir, file.Path)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(file.Content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			run(result.Diff, "apply", "--check", "--whitespace=nowarn", "-")
			run(result.Diff, "apply", "--whitespace=nowarn", "-")
			got, err := os.ReadFile(filepath.Join(dir, "sample.txt"))
			if err != nil || string(got) != tc.new {
				t.Fatal("applied content differs", err)
			}
			if !tc.create {
				info, err := os.Stat(filepath.Join(dir, "sample.txt"))
				if err != nil || info.Mode().Perm() != 0644 {
					t.Fatal("changed file permissions", err)
				}
			}
		})
	}
}
func TestRejectAdversarialPathsAndProtectedFiles(t *testing.T) {
	paths := []string{"../escape", "/absolute", "a/../b", "a//b", "./a", "a/./b", "a\\b", "a\nname", "a name", "a/.git/config", ".git/config", ".env", "config/.env.local", ".github/workflows/test.yml", ".gitlab-ci.yml", "deploy/release.go", "package.json", "go.sum", "pnpm-lock.yaml", "id_rsa", "secret.pem", "AGENTS.md", "CON.txt", "a./b"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			s := snapshot()
			s.AllowedCreates = []string{path}
			result, err := Build(s, Proposal{[]Change{{Path: path, Operation: "create", Content: "x"}}})
			if err == nil || !reflect.DeepEqual(result, Result{}) {
				t.Fatalf("accepted %q", path)
			}
		})
	}
}
func TestRejectScopeHashDuplicatesAndNonText(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Snapshot, *Proposal)
	}{
		{"outside", func(s *Snapshot, p *Proposal) { p.Changes[0].Path = "other.go" }},
		{"wrong-hash", func(s *Snapshot, p *Proposal) { p.Changes[0].BaseSHA256 = strings.Repeat("0", 64) }},
		{"duplicate-change", func(s *Snapshot, p *Proposal) { p.Changes = append(p.Changes, p.Changes[0]) }},
		{"duplicate-source", func(s *Snapshot, p *Proposal) { s.Files = append(s.Files, s.Files[0]) }},
		{"case-collision", func(s *Snapshot, p *Proposal) { s.Files = append(s.Files, File{"README.MD", "different"}) }},
		{"prefix-collision", func(s *Snapshot, p *Proposal) { s.AllowedCreates = append(s.AllowedCreates, "src") }},
		{"allowlist-existing", func(s *Snapshot, p *Proposal) { s.AllowedCreates = append(s.AllowedCreates, "src/main.go") }},
		{"allowlist-duplicate", func(s *Snapshot, p *Proposal) { s.AllowedCreates = append(s.AllowedCreates, "empty.txt") }},
		{"create-existing", func(s *Snapshot, p *Proposal) { p.Changes[0].Operation = "create"; p.Changes[0].BaseSHA256 = "" }},
		{"create-basehash", func(s *Snapshot, p *Proposal) { p.Changes[1].BaseSHA256 = strings.Repeat("0", 64) }},
		{"delete", func(s *Snapshot, p *Proposal) { p.Changes[0].Operation = "delete" }},
		{"symlink", func(s *Snapshot, p *Proposal) { p.Changes[0].Operation = "symlink" }},
		{"rename", func(s *Snapshot, p *Proposal) { p.Changes[0].Operation = "rename" }},
		{"binary", func(s *Snapshot, p *Proposal) { p.Changes[0].Content = "\x00binary" }},
		{"invalid-utf8", func(s *Snapshot, p *Proposal) { p.Changes[0].Content = string([]byte{255}) }},
		{"noncommit", func(s *Snapshot, p *Proposal) { s.BaseCommit = "main" }},
		{"unchanged", func(s *Snapshot, p *Proposal) {
			p.Changes = []Change{{Path: s.Files[0].Path, Operation: "update", BaseSHA256: digest(s.Files[0].Content), Content: s.Files[0].Content}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, p := snapshot(), proposal()
			tc.mutate(&s, &p)
			result, err := Build(s, p)
			if err == nil || !reflect.DeepEqual(result, Result{}) {
				t.Fatal("accepted invalid request")
			}
		})
	}
}
func TestResourceBounds(t *testing.T) {
	s, p := snapshot(), proposal()
	p.Changes[0].Content = strings.Repeat("a", MaxFileBytes+1)
	if _, err := Build(s, p); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	s = snapshot()
	s.Files = nil
	for i := 0; i < MaxFiles+1; i++ {
		s.Files = append(s.Files, File{fmt.Sprintf("file-%d.txt", i), "x"})
	}
	if _, err := Build(s, proposal()); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	s = snapshot()
	s.Files = nil
	for i := 0; i < 5; i++ {
		s.Files = append(s.Files, File{fmt.Sprintf("file-%d.txt", i), strings.Repeat("a", MaxFileBytes)})
	}
	if _, err := Build(s, proposal()); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	s = snapshot()
	p = proposal()
	p.Changes = make([]Change, MaxChanges+1)
	if _, err := Build(s, p); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}
func TestStrictDecodingRejectsPermissionOrSymlinkSemantics(t *testing.T) {
	bad := []string{`{"changes":[{"path":"x","operation":"create","content":"x","mode":493}]}`, `{"changes":[{"path":"x","operation":"create","content":"x","symlink":"/secret"}]}`, `{"changes":[],"changes":[]}`, `{"changes":[]} {}`, `{"changes":null}`, `{"changes":[],"tests_passed":true}`}
	for _, raw := range bad {
		if _, err := DecodeProposal([]byte(raw)); err == nil {
			t.Fatal("accepted forbidden fields/structure")
		}
	}
	if _, err := DecodeSnapshot([]byte(`{"repo_id":"x","base_commit":"abc","files":[{"path":"x","content":"link","type":"symlink"}],"allowed_creates":[]}`)); err == nil {
		t.Fatal("accepted symlink metadata")
	}
	raw, _ := json.Marshal(proposal())
	p, err := DecodeProposal(raw)
	if err != nil || !reflect.DeepEqual(p, proposal()) {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(snapshot())
	s, err := DecodeSnapshot(raw)
	if err != nil || !reflect.DeepEqual(s, snapshot()) {
		t.Fatal(err)
	}
}

func TestSnapshotPreauthorizationAndEmptySemantics(t *testing.T) {
	s := snapshot()
	manifest, err := ValidateSnapshot(s)
	if err != nil {
		t.Fatal(err)
	}
	original := manifest.SHA256
	manifest.SHA256 = ""
	raw, _ := json.Marshal(manifest)
	if digest(string(raw)) != original {
		t.Fatal("snapshot preimage is not reproducible")
	}
	s.Files[1].Content = "Different allowed source content\n"
	changed, err := ValidateSnapshot(s)
	if err != nil || changed.SHA256 == original {
		t.Fatal("source content not bound", err)
	}
	s = snapshot()
	s.Files[0].Path = ".git/config"
	if _, err := ValidateSnapshot(s); !errors.Is(err, ErrProtectedPath) {
		t.Fatal(err)
	}
	s = snapshot()
	s.RepoID = "../../outside"
	if _, err := ValidateSnapshot(s); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	s = Snapshot{RepoID: "empty", BaseCommit: strings.Repeat("b", 64)}
	a, err := ValidateSnapshot(s)
	if err != nil || len(a.Files) != 0 || len(a.AllowedCreates) != 0 {
		t.Fatal(a, err)
	}
	s.Files = []File{}
	s.AllowedCreates = []string{}
	b, err := ValidateSnapshot(s)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("nil differs from empty", err)
	}
	if _, err := Build(s, Proposal{}); !errors.Is(err, ErrNoChange) {
		t.Fatal(err)
	}
}
func TestFinalResultCountAndTotalSizeBounds(t *testing.T) {
	s := Snapshot{RepoID: "bounds", BaseCommit: strings.Repeat("a", 40), AllowedCreates: []string{"new.txt"}}
	for i := 0; i < MaxFiles; i++ {
		s.Files = append(s.Files, File{fmt.Sprintf("file-%d.txt", i), "x"})
	}
	if _, err := Build(s, Proposal{[]Change{{Path: "new.txt", Operation: "create", Content: "x"}}}); !errors.Is(err, ErrLimit) {
		t.Fatal("result count", err)
	}
	s.Files = nil
	for i := 0; i < 4; i++ {
		s.Files = append(s.Files, File{fmt.Sprintf("file-%d.txt", i), strings.Repeat("x", MaxFileBytes)})
	}
	if _, err := Build(s, Proposal{[]Change{{Path: "new.txt", Operation: "create", Content: "x"}}}); !errors.Is(err, ErrLimit) {
		t.Fatal("result total", err)
	}
	s.AllowedCreates = nil
	change := Change{Path: "file-0.txt", Operation: "update", BaseSHA256: digest(s.Files[0].Content), Content: strings.Repeat("y", MaxFileBytes)}
	result, err := Build(s, Proposal{[]Change{change}})
	if err != nil || len(result.Files) != 4 {
		t.Fatal("exact boundary", err)
	}
	if _, err := DecodeProposal([]byte(strings.Repeat(" ", MaxJSONBytes+1))); !errors.Is(err, ErrLimit) {
		t.Fatal("JSON size", err)
	}
}
func TestStrictJSONRequiresTextFieldsAndExactNames(t *testing.T) {
	bad := []string{`{"changes":[{"path":"x.txt","operation":"create"}]}`, `{"changes":[{"path":"x.txt","operation":"create","content":null}]}`, `{"Changes":[]}`, `{"changes":[{"path":"x.txt","path":"y.txt","operation":"create","content":"x"}]}`, `{"changes":[{"path":"x.txt","operation":"create","content":"x","executable":true}]}`}
	for _, raw := range bad {
		if _, err := DecodeProposal([]byte(raw)); err == nil {
			t.Fatal("accepted invalid shape")
		}
	}
	if _, err := DecodeSnapshot([]byte(`{"repo_id":"empty","base_commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","files":null,"allowed_creates":[]}`)); err == nil {
		t.Fatal("accepted null collection")
	}
	p, err := DecodeProposal([]byte(`{"changes":[{"path":"empty.txt","operation":"create","content":""}]}`))
	if err != nil || p.Changes[0].Content != "" {
		t.Fatal(err)
	}
}
func TestCrossDirectoryCaseAndPrefixCollisions(t *testing.T) {
	for _, path := range []string{"Src/new.txt", "src/main.go/nested.txt", "readme.md/new.txt"} {
		s := snapshot()
		s.AllowedCreates = []string{path}
		if _, err := ValidateSnapshot(s); !errors.Is(err, ErrCollision) {
			t.Fatal(path, err)
		}
	}
}
