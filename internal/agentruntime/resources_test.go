package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestStateBudgetCountsArtifactsAndRejectsOversize(t *testing.T) {
	e, _ := runtimeFixture(t)
	e.Tools.Config.MaxStorageMB = 1
	if err := e.checkStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.Tools.Config.ArtifactDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, "large.txt"), make([]byte, 2<<20), 0600); err != nil {
		t.Fatal(err)
	}
	if e.checkStorage(context.Background()) == nil {
		t.Fatal("storage budget exceeded but allowed")
	}
}
