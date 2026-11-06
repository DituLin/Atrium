package agentdevelopment

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"
)

func verificationFixture(t *testing.T) (Snapshot, Result, []byte, []byte) {
	t.Helper()
	s := Snapshot{RepoID: "synthetic", BaseCommit: strings.Repeat("a", 40), Files: []File{{Path: "answer.go", Content: "package fixture\nfunc Answer() int { return 41 }\n"}, {Path: "answer_test.go", Content: "package fixture\nimport \"testing\"\nfunc TestAnswer(t *testing.T) { if Answer()!=42 { t.Fatal(\"answer\") } }\n"}}, AllowedCreates: []string{"extra.go", "extra_test.go"}}
	r, err := Build(s, Proposal{Changes: []Change{{Path: "answer.go", Operation: "update", BaseSHA256: digest(s.Files[0].Content), Content: "package fixture\nfunc Answer() int { return 42 }\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := json.MarshalIndent(r.Manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return s, r, m, verificationZIP(t, r.Files, nil)
}
func verificationZIP(t *testing.T, files []File, customize func(int, *zip.FileHeader)) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i, f := range files {
		h := &zip.FileHeader{Name: f.Path, Method: zip.Deflate}
		h.SetMode(0600)
		if customize != nil {
			customize(i, h)
		}
		out, e := w.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if !h.Mode().IsDir() {
			if _, e = out.Write([]byte(f.Content)); e != nil {
				t.Fatal(e)
			}
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestValidateCandidateRebuildsExactBoundArtifactsWithoutMutation(t *testing.T) {
	s, r, m, z := verificationFixture(t)
	before, _ := json.Marshal(s)
	got, err := ValidateCandidate(s, m, []byte(r.Diff), z)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r, got) {
		t.Fatal("reconstruction differs")
	}
	after, _ := json.Marshal(s)
	if !bytes.Equal(before, after) {
		t.Fatal("snapshot mutated")
	}
	if got.Manifest.Verification != "unverified" {
		t.Fatal("static result promoted to tested")
	}
	// ZIP order is not tree identity; canonical host output is returned.
	reversed := []File{r.Files[1], r.Files[0]}
	if _, err = ValidateCandidate(s, m, []byte(r.Diff), verificationZIP(t, reversed, nil)); err != nil {
		t.Fatal(err)
	}
}
func TestValidateCandidateRejectsArtifactTampering(t *testing.T) {
	cases := []string{"diff", "tree hash", "snapshot hash", "result hash", "status", "missing field", "unknown field", "duplicate field", "unknown nested field", "delete operation", "unlisted file", "missing file", "unchanged file content", "changed file content", "duplicate path", "case alias", "traversal", "symlink", "directory", "executable", "crc", "oversized entry", "oversized archive", "oversized manifest", "oversized patch"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			s, r, m, z := verificationFixture(t)
			patch := []byte(r.Diff)
			var fields map[string]any
			if err := json.Unmarshal(m, &fields); err != nil {
				t.Fatal(err)
			}
			files := append([]File(nil), r.Files...)
			changedManifest := false
			switch name {
			case "diff":
				patch = append(patch, 'x')
			case "tree hash":
				fields["result_tree_sha256"] = strings.Repeat("0", 64)
				changedManifest = true
			case "snapshot hash":
				fields["snapshot_sha256"] = strings.Repeat("0", 64)
				changedManifest = true
			case "result hash":
				fields["changes"].([]any)[0].(map[string]any)["result_sha256"] = strings.Repeat("0", 64)
				changedManifest = true
			case "status":
				fields["verification"] = "tests_passed"
				changedManifest = true
			case "missing field":
				delete(fields, "files")
				changedManifest = true
			case "unknown field":
				fields["execute"] = "command"
				changedManifest = true
			case "duplicate field":
				m = append([]byte(`{"schema_version":1,`), bytes.TrimSpace(m)[1:]...)
			case "unknown nested field":
				fields["files"].([]any)[0].(map[string]any)["mode"] = "0777"
				changedManifest = true
			case "delete operation":
				fields["changes"].([]any)[0].(map[string]any)["operation"] = "delete"
				changedManifest = true
			case "unlisted file":
				files = append(files, File{Path: "extra.go", Content: "package fixture\n"})
				z = verificationZIP(t, files, nil)
			case "missing file":
				z = verificationZIP(t, files[:1], nil)
			case "unchanged file content":
				files[1].Content = "package fixture\n"
				z = verificationZIP(t, files, nil)
			case "changed file content":
				files[0].Content += "// altered\n"
				z = verificationZIP(t, files, nil)
			case "duplicate path":
				z = verificationZIP(t, append(files, files[0]), nil)
			case "case alias":
				files = append(files, File{Path: "Answer.go", Content: "package fixture\n"})
				z = verificationZIP(t, files, nil)
			case "traversal":
				files[0].Path = "../answer.go"
				z = verificationZIP(t, files, nil)
			case "symlink":
				z = verificationZIP(t, files, func(i int, h *zip.FileHeader) {
					if i == 0 {
						h.SetMode(fs.ModeSymlink | 0600)
					}
				})
			case "directory":
				z = verificationZIP(t, files, func(i int, h *zip.FileHeader) {
					if i == 0 {
						h.Name = "folder/"
						h.SetMode(fs.ModeDir | 0700)
					}
				})
			case "executable":
				z = verificationZIP(t, files, func(i int, h *zip.FileHeader) {
					if i == 0 {
						h.SetMode(0700)
					}
				})
			case "crc":
				for i := 0; i+20 < len(z); i++ {
					if bytes.Equal(z[i:i+4], []byte{'P', 'K', 1, 2}) {
						z[i+16] ^= 1
						break
					}
				}
			case "oversized entry":
				files[0].Content = strings.Repeat("x", MaxFileBytes+1)
				z = verificationZIP(t, files, nil)
			case "oversized archive":
				z = bytes.Repeat([]byte{'x'}, MaxCandidateZIPBytes+1)
			case "oversized manifest":
				m = bytes.Repeat([]byte{'x'}, MaxJSONBytes+1)
			case "oversized patch":
				patch = bytes.Repeat([]byte{'x'}, MaxPatchBytes+1)
			}
			if changedManifest {
				m, _ = json.Marshal(fields)
			}
			if _, err := ValidateCandidate(s, m, patch, z); err == nil {
				t.Fatal("accepted tampered artifacts")
			}
		})
	}
}
func TestValidateCandidateBindsCreateScopeAndPreservesTextBytes(t *testing.T) {
	s := Snapshot{RepoID: "synthetic", BaseCommit: strings.Repeat("a", 40), Files: []File{{Path: "a.go", Content: "old\r\nlast"}}, AllowedCreates: []string{"empty.go"}}
	r, e := Build(s, Proposal{Changes: []Change{{Path: "a.go", Operation: "update", BaseSHA256: digest(s.Files[0].Content), Content: "new\r\nlast"}, {Path: "empty.go", Operation: "create", Content: ""}}})
	if e != nil {
		t.Fatal(e)
	}
	m, _ := json.Marshal(r.Manifest)
	z := verificationZIP(t, r.Files, nil)
	got, e := ValidateCandidate(s, m, []byte(r.Diff), z)
	if e != nil || !reflect.DeepEqual(got, r) {
		t.Fatal("byte-preserving reconstruction failed", e)
	}
	s.AllowedCreates = nil
	if _, e = ValidateCandidate(s, m, []byte(r.Diff), z); e == nil {
		t.Fatal("create scope mismatch accepted")
	}
}
func TestValidateGoTestProfileRequiresUnchangedBaselineTestsAndOnlyGoFiles(t *testing.T) {
	s, r, _, _ := verificationFixture(t)
	if e := ValidateGoTestProfile(s, r.Files); e != nil {
		t.Fatal(e)
	}
	cases := []string{"changed test", "missing test", "added test", "no baseline test", "non-go baseline", "non-go candidate", "external import", "local import", "absolute import", "cgo", "invalid import syntax", "duplicate file", "oversized candidate"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			s, r, _, _ := verificationFixture(t)
			c := append([]File(nil), r.Files...)
			switch name {
			case "changed test":
				c[1].Content = "package fixture\n"
			case "missing test":
				c = c[:1]
			case "added test":
				c = append(c, File{Path: "extra_test.go", Content: "package fixture\n"})
			case "no baseline test":
				s.Files = s.Files[:1]
				c = c[:1]
			case "non-go baseline":
				s.Files = append(s.Files, File{Path: "notes.md", Content: "synthetic"})
			case "non-go candidate":
				c = append(c, File{Path: "notes.md", Content: "synthetic"})
			case "external import":
				c[0].Content = "package fixture\nimport _ \"example.com/dependency\"\n"
			case "local import":
				c[0].Content = "package fixture\nimport _ \"./local\"\n"
			case "absolute import":
				c[0].Content = "package fixture\nimport _ \"/private/local\"\n"
			case "cgo":
				c[0].Content = "package fixture\nimport \"C\"\n"
			case "invalid import syntax":
				c[0].Content = "package fixture\nimport (\n"
			case "duplicate file":
				c = append(c, c[0])
			case "oversized candidate":
				c[0].Content = strings.Repeat("x", MaxFileBytes+1)
			}
			if e := ValidateGoTestProfile(s, c); e == nil {
				t.Fatal("accepted invalid test profile")
			}
		})
	}
}

func TestValidateCandidateExpandedZIPBudgets(t *testing.T) {
	s, r, m, _ := verificationFixture(t)
	for _, count := range []int{5, MaxFiles + 1} {
		files := make([]File, count)
		for i := range files {
			files[i] = File{Path: string(rune('a'+i)) + ".go", Content: strings.Repeat("x", MaxFileBytes)}
		}
		if _, err := ValidateCandidate(s, m, []byte(r.Diff), verificationZIP(t, files, nil)); err != ErrLimit {
			t.Fatalf("count %d should hit expanded byte/member bound: %v", count, err)
		}
	}
}

func TestGoProfileDoesNotPretendToResolveImportsOrCompileBodies(t *testing.T) {
	s, r, _, _ := verificationFixture(t)
	for _, content := range []string{
		"package fixture\nimport _ \"net/http/httptest\"\n",
		"package fixture\nimport _ \"missingdotlesspackage\"\n",
		"package fixture\nfunc unfinished(\n",
	} {
		candidate := append([]File(nil), r.Files...)
		candidate[0].Content = content
		if err := ValidateGoTestProfile(s, candidate); err != nil {
			t.Fatal("ImportsOnly profile should leave resolution/body compilation to isolated host", err)
		}
	}
}
