package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDigestExtractsTodosAndProducesVerifiedArtifact(t *testing.T) {
	tool := Tools{Config: Config{ArtifactDir: filepath.Join(t.TempDir(), "artifacts")}}
	result, err := tool.Execute(context.Background(), "context.digest", json.RawMessage(`{"title":"Review","text":"# Project\n- [ ] Review backup\n- [x] Completed"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Artifacts) != 1 || VerifyArtifact(tool.Config.ArtifactDir, result.Artifacts[0]) != nil {
		t.Fatalf("invalid result %+v", result)
	}
	var data struct {
		Todos []string `json:"todos"`
	}
	if err = json.Unmarshal(result.Data, &data); err != nil || len(data.Todos) != 1 {
		t.Fatalf("todos: %s %v", result.Data, err)
	}
}
func TestUnknownToolAndUnknownArgumentsRejected(t *testing.T) {
	tool := Tools{Config: Config{ArtifactDir: filepath.Join(t.TempDir(), "artifacts")}}
	if _, err := tool.Execute(context.Background(), "shell", json.RawMessage(`{}`)); err == nil {
		t.Fatal("arbitrary tool accepted")
	}
	if _, err := tool.Execute(context.Background(), "context.digest", json.RawMessage(`{"text":"a","command":"rm"}`)); err == nil {
		t.Fatal("unexpected arguments accepted")
	}
}
func TestSourceRejectsSymlinkAndOversize(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "context.md")
	if err := os.WriteFile(source, []byte("- [ ] inspect"), 0600); err != nil {
		t.Fatal(err)
	}
	text, err := ReadSource(source)
	if err != nil || text == "" {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.md")
	if err = os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadSource(link); err == nil {
		t.Fatal("symlink accepted")
	}
	if err = os.WriteFile(source, make([]byte, 65537), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadSource(source); err == nil {
		t.Fatal("oversize accepted")
	}
}
