package agentruntime

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"github.com/DituLin/Atrium/internal/agentcore"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentdevelopment"
	"github.com/stretchr/testify/require"
)

func syntheticDevelopmentRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Synthetic", "GIT_AUTHOR_EMAIL=synthetic@example.invalid", "GIT_COMMITTER_NAME=Synthetic", "GIT_COMMITTER_EMAIL=synthetic@example.invalid"}
		out, err := cmd.Output()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "greeting.go"), []byte("package greeting\n\nconst Message = \"before\"\n"), 0600))
	git("add", "src/greeting.go")
	git("commit", "-qm", "Synthetic fixture")
	return dir, git("rev-parse", "HEAD")
}
func TestDevelopmentSnapshotUsesOnlyRegisteredCommit(t *testing.T) {
	e, _ := runtimeFixture(t)
	repo, commit := syntheticDevelopmentRepo(t)
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"src/greeting.go"}, AllowedCreates: []string{"src/new.go"}}}
	require.NoError(t, e.Tools.Config.Validate())
	require.NoError(t, os.WriteFile(filepath.Join(repo, "src", "greeting.go"), []byte("UNCOMMITTED PRIVATE CONTENT"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("UNTRACKED PRIVATE CONTENT"), 0600))
	// A malicious local config must not be read, let alone execute a command.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("INVALID LOCAL CONFIG\n"), 0600))
	result, err := e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic"}`))
	require.NoError(t, err)
	require.Len(t, result.Artifacts, 1)
	raw, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, result.Artifacts[0])
	require.NoError(t, err)
	snapshot, err := agentdevelopment.DecodeSnapshot(raw)
	require.NoError(t, err)
	require.Equal(t, commit, snapshot.BaseCommit)
	require.Contains(t, snapshot.Files[0].Content, "before")
	require.NotContains(t, string(raw), "PRIVATE CONTENT")
	_, err = e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic","path":"/private"}`))
	require.Error(t, err)
}
func TestDevelopmentSnapshotRejectsUnauthorizedModesAndCreateCollisions(t *testing.T) {
	e, _ := runtimeFixture(t)
	repo, commit := syntheticDevelopmentRepo(t)
	for _, source := range []DevelopmentSource{
		{Path: repo, Commit: "HEAD", Files: []string{"src/greeting.go"}},
		{Path: repo, Commit: commit, Files: []string{"../secret"}},
		{Path: repo, Commit: commit, Files: []string{"src/greeting.go"}, AllowedCreates: []string{"src/greeting.go"}},
	} {
		e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": source}
		require.Error(t, e.Tools.Config.Validate())
	}
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, AllowedCreates: []string{"src/greeting.go"}}}
	require.NoError(t, e.Tools.Config.Validate())
	_, err := e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic"}`))
	require.Error(t, err)
}

func syntheticDevelopmentModel(t *testing.T, e *Engine, proposal string) string {
	t.Helper()
	capture := filepath.Join(e.Tools.Config.DataDir, "captured-model-request.json")
	adapter := filepath.Join(e.Tools.Config.DataDir, "synthetic-adapter.sh")
	env := filepath.Join(e.Tools.Config.DataDir, "model.json")
	payload, err := json.Marshal(ModelOutput{Text: proposal, Summary: "Synthetic model fixture"})
	require.NoError(t, err)
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	require.NoError(t, os.WriteFile(adapter, []byte("cat > "+quote(capture)+"\nprintf '%s' "+quote(string(payload))+"\n"), 0600))
	require.NoError(t, os.WriteFile(env, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture"}`), 0600))
	e.Tools.Config.NodePath = "/bin/sh"
	e.Tools.Config.AdapterPath = adapter
	e.Tools.Config.ModelEnvFile = env
	e.Tools.Config.ModelDataPolicy = "approval"
	require.NoError(t, e.Tools.Config.Validate())
	return capture
}
func reopenDevelopmentStore(t *testing.T, e *Engine) {
	t.Helper()
	require.NoError(t, e.Store.Close())
	var err error
	e.Store, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
	require.NoError(t, err)
	t.Cleanup(func() { e.Store.Close() })
}
func enqueueDevelopmentTask(t *testing.T, e *Engine, kind, key string, input string, deps ...string) agentcore.Task {
	t.Helper()
	task, _, err := e.Store.Enqueue(context.Background(), agentcore.TaskSpec{Kind: kind, Title: "Synthetic " + kind, SourceKey: key, Input: json.RawMessage(input), Dependencies: deps})
	require.NoError(t, err)
	return task
}
func TestDevelopmentProposalRequiresConsentAndDeliversAllArtifacts(t *testing.T) {
	e, _ := runtimeFixture(t)
	ctx := context.Background()
	repo, commit := syntheticDevelopmentRepo(t)
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"src/greeting.go"}, AllowedCreates: []string{"src/new.go"}}}
	before := "package greeting\n\nconst Message = \"before\"\n"
	after := "package greeting\n\nconst Message = \"after\"\n"
	proposal, _ := json.Marshal(agentdevelopment.Proposal{Changes: []agentdevelopment.Change{{Path: "src/greeting.go", Operation: "update", BaseSHA256: digest(before), Content: after}}})
	capture := syntheticDevelopmentModel(t, e, string(proposal))
	reopenDevelopmentStore(t, e)
	snapshot := enqueueDevelopmentTask(t, e, "development.snapshot", "snapshot", `{"repository_id":"synthetic"}`)
	task := enqueueDevelopmentTask(t, e, "development.propose", "proposal", `{"repository_id":"synthetic","goal":"Change the synthetic greeting"}`, snapshot.ID)
	require.Empty(t, mustSnapshot(t, e.Store).Outbox)
	ran, err := e.Tick(ctx, "snapshot-worker")
	require.NoError(t, err)
	require.True(t, ran)
	ran, err = e.Tick(ctx, "propose-worker")
	require.NoError(t, err)
	require.False(t, ran)
	_, err = os.Stat(capture)
	require.ErrorIs(t, err, os.ErrNotExist)
	snap := mustSnapshot(t, e.Store)
	require.Len(t, snap.Outbox, 1)
	approval := snap.Outbox[0]
	require.Contains(t, string(approval.Payload), "result_sha256")
	require.NoError(t, e.Store.Decide(ctx, approval.ID, approval.Digest, true, "synthetic-human"))
	ran, err = e.Tick(ctx, "propose-worker")
	require.NoError(t, err)
	require.True(t, ran)
	got, err := e.Store.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", got.Status, got.ErrorCode)
	require.Len(t, got.Result.Artifacts, 4)
	raw, err := os.ReadFile(capture)
	require.NoError(t, err)
	require.Contains(t, string(raw), digest(before))
	require.NotContains(t, string(raw), repo)
	require.Contains(t, string(raw), "development_sources")
	var manifest agentdevelopment.Manifest
	require.NoError(t, json.Unmarshal(got.Result.Data, &manifest))
	require.Equal(t, "static_validated", manifest.Validation)
	require.Equal(t, "unverified", manifest.Verification)
	patch, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, got.Result.Artifacts[1])
	require.NoError(t, err)
	require.Equal(t, manifest.PatchSHA256, digest(string(patch)))
	archive, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, got.Result.Artifacts[3])
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	require.Len(t, zr.File, 1)
	require.Equal(t, "src/greeting.go", zr.File[0].Name)
	require.Equal(t, os.FileMode(0600), zr.File[0].Mode().Perm())
	in, err := zr.File[0].Open()
	require.NoError(t, err)
	candidate, err := io.ReadAll(in)
	require.NoError(t, err)
	require.NoError(t, in.Close())
	require.Equal(t, after, string(candidate))
	original, err := os.ReadFile(filepath.Join(repo, "src", "greeting.go"))
	require.NoError(t, err)
	require.Equal(t, before, string(original))
	// A corrupt non-primary artifact must keep the durable delivery pending.
	zipPath := filepath.Join(e.Tools.Config.ArtifactDir, got.Result.Artifacts[3].Path)
	require.NoError(t, os.WriteFile(zipPath, []byte("corrupt candidate ZIP"), 0600))
	require.NoError(t, e.ReconcileDeliveries(ctx))
	for _, candidate := range mustSnapshot(t, e.Store).Tasks {
		require.NotEqual(t, "delivery.review", candidate.Kind)
	}
	pending, err := e.Store.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, os.WriteFile(zipPath, archive, 0600))
	require.NoError(t, e.ReconcileDeliveries(ctx))
	snap = mustSnapshot(t, e.Store)
	var review *agentcore.Task
	for _, candidate := range snap.Tasks {
		if candidate.Kind == "delivery.review" {
			c := candidate
			review = &c
		}
	}
	require.NotNil(t, review, "a successful development proposal must enter durable delivery review")
	require.Equal(t, "waiting_approval", review.Status)
	var delivery struct {
		Artifact  agentcore.Artifact   `json:"artifact"`
		Artifacts []agentcore.Artifact `json:"artifacts"`
		Note      string               `json:"note"`
	}
	require.NoError(t, json.Unmarshal(review.Input, &delivery))
	require.Len(t, delivery.Artifacts, 4)
	for _, a := range snap.Outbox {
		if a.TaskID == review.ID {
			for _, artifact := range got.Result.Artifacts {
				require.Contains(t, string(a.Payload), artifact.SHA256)
			}
			require.NoError(t, e.Store.Decide(ctx, a.ID, a.Digest, true, "synthetic-human"))
		}
	}
	// Even after approval, the receipt cannot pass if any artifact changed.
	patchPath := filepath.Join(e.Tools.Config.ArtifactDir, got.Result.Artifacts[1].Path)
	require.NoError(t, os.WriteFile(patchPath, []byte("corrupt patch"), 0600))
	ran, err = e.Tick(ctx, "delivery-worker")
	require.NoError(t, err)
	require.True(t, ran)
	failed, err := e.Store.Get(ctx, review.ID)
	require.NoError(t, err)
	require.Equal(t, "blocked", failed.Status)
	require.NoError(t, os.WriteFile(patchPath, patch, 0600))
	require.NoError(t, e.Store.Retry(ctx, review.ID))
	for _, a := range mustSnapshot(t, e.Store).Outbox {
		if a.TaskID == review.ID && a.Status == "pending" {
			require.NoError(t, e.Store.Decide(ctx, a.ID, a.Digest, true, "synthetic-human"))
		}
	}
	ran, err = e.Tick(ctx, "delivery-worker")
	require.NoError(t, err)
	require.True(t, ran)
	delivered, err := e.Store.Get(ctx, review.ID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", delivered.Status)
	require.NoError(t, e.ReconcileDeliveries(ctx))
	remaining, err := e.Store.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Empty(t, remaining)
}

func TestDevelopmentSnapshotRejectsSymlinksExecutableBlobsAndAlternates(t *testing.T) {
	for _, mode := range []string{"executable", "symlink", "create-under-symlink", "alternates", "gitfile", "objects-symlink"} {
		t.Run(mode, func(t *testing.T) {
			e, _ := runtimeFixture(t)
			repo, commit := syntheticDevelopmentRepo(t)
			source := DevelopmentSource{Path: repo, Commit: commit, Files: []string{"src/greeting.go"}}
			git := func(args ...string) string {
				cmd := exec.Command("/usr/bin/git", args...)
				cmd.Dir = repo
				cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Synthetic", "GIT_AUTHOR_EMAIL=s@example.invalid", "GIT_COMMITTER_NAME=Synthetic", "GIT_COMMITTER_EMAIL=s@example.invalid"}
				out, err := cmd.Output()
				require.NoError(t, err, string(out))
				return strings.TrimSpace(string(out))
			}
			switch mode {
			case "executable":
				require.NoError(t, os.Chmod(filepath.Join(repo, "src", "greeting.go"), 0700))
				git("update-index", "--chmod=+x", "src/greeting.go")
				git("commit", "-qm", "Synthetic executable")
				source.Commit = git("rev-parse", "HEAD")
			case "symlink", "create-under-symlink":
				require.NoError(t, os.Symlink("/synthetic-outside", filepath.Join(repo, "link")))
				git("add", "link")
				git("commit", "-qm", "Synthetic link")
				source.Commit = git("rev-parse", "HEAD")
				if mode == "symlink" {
					source.Files = []string{"link"}
				} else {
					source.AllowedCreates = []string{"link/new.go"}
				}
			case "alternates":
				require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "objects", "info", "alternates"), []byte("/synthetic-outside"), 0600))
			case "gitfile":
				require.NoError(t, os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, "git-stored")))
				require.NoError(t, os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: git-stored"), 0600))
			case "objects-symlink":
				require.NoError(t, os.Rename(filepath.Join(repo, ".git", "objects"), filepath.Join(repo, "objects-stored")))
				require.NoError(t, os.Symlink(filepath.Join(repo, "objects-stored"), filepath.Join(repo, ".git", "objects")))
			}
			e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": source}
			require.NoError(t, e.Tools.Config.Validate())
			_, err := e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic"}`))
			require.Error(t, err)
		})
	}
}

func TestDevelopmentPreparedInputRejectsInjectionWrongDependenciesAndTampering(t *testing.T) {
	e, _ := runtimeFixture(t)
	ctx := context.Background()
	repo, commit := syntheticDevelopmentRepo(t)
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"src/greeting.go"}}}
	reopenDevelopmentStore(t, e)
	snapshot := enqueueDevelopmentTask(t, e, "development.snapshot", "snapshot", `{"repository_id":"synthetic"}`)
	_, err := e.Tick(ctx, "worker")
	require.NoError(t, err)
	base := agentcore.Task{Kind: "development.propose", Input: json.RawMessage(`{"repository_id":"synthetic","goal":"Synthetic change"}`), Dependencies: []string{snapshot.ID}}
	prepared, err := e.prepareInput(ctx, base)
	require.NoError(t, err)
	require.Contains(t, string(prepared), "before")
	for _, input := range []string{`{"repository_id":"synthetic","goal":"Synthetic","snapshot":{}}`, `{"repository_id":"different","goal":"Synthetic"}`, `{"repository_id":"synthetic","goal":"Synthetic","path":"/etc/passwd"}`} {
		bad := base
		bad.Input = json.RawMessage(input)
		_, err = e.prepareInput(ctx, bad)
		require.Error(t, err)
	}
	noDep := base
	noDep.Dependencies = nil
	_, err = e.prepareInput(ctx, noDep)
	require.Error(t, err)
	duplicate := base
	duplicate.Dependencies = []string{snapshot.ID, snapshot.ID}
	_, err = e.prepareInput(ctx, duplicate)
	require.Error(t, err)
	original := e.Tools.Config.DevelopmentSources["synthetic"]
	changed := original
	changed.Commit = strings.Repeat("0", 40)
	e.Tools.Config.DevelopmentSources["synthetic"] = changed
	_, err = e.prepareInput(ctx, base)
	require.Error(t, err)
	e.Tools.Config.DevelopmentSources["synthetic"] = original
	got, err := e.Store.Get(ctx, snapshot.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, got.Result.Artifacts[0].Path), []byte("tampered source"), 0600))
	_, err = e.prepareInput(ctx, base)
	require.ErrorContains(t, err, "artifact_integrity_failure")
}

func TestDevelopmentPlanRejectsMissingOrMismatchedSnapshot(t *testing.T) {
	snapshot := PlanStep{ID: "snapshot", Title: "Snapshot", Kind: "development.snapshot", Input: json.RawMessage(`{"repository_id":"synthetic"}`)}
	propose := PlanStep{ID: "propose", Title: "Propose", Kind: "development.propose", Input: json.RawMessage(`{"repository_id":"synthetic","goal":"Synthetic fix"}`), Dependencies: []string{"snapshot"}}
	require.NoError(t, validatePlan([]PlanStep{snapshot, propose}))
	bad := propose
	bad.Dependencies = nil
	require.Error(t, validatePlan([]PlanStep{snapshot, bad}))
	bad = propose
	bad.Input = json.RawMessage(`{"repository_id":"other","goal":"Synthetic fix"}`)
	require.Error(t, validatePlan([]PlanStep{snapshot, bad}))
}

func TestDevelopmentRejectsUnselectedCaseAliases(t *testing.T) {
	for _, path := range []string{"SRC/greeting.go", "src/GREETING.go", "SRC/new.go"} {
		t.Run(path, func(t *testing.T) {
			e, _ := runtimeFixture(t)
			repo, commit := syntheticDevelopmentRepo(t)
			e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, AllowedCreates: []string{path}}}
			require.NoError(t, e.Tools.Config.Validate())
			_, err := e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic"}`))
			require.ErrorContains(t, err, "development_tree_alias")
		})
	}
}
func TestDevelopmentVerifiesCommitTreeAndBlobObjectIDs(t *testing.T) {
	for _, kind := range []string{"commit", "tree", "blob"} {
		t.Run(kind, func(t *testing.T) {
			e, _ := runtimeFixture(t)
			repo, commit := syntheticDevelopmentRepo(t)
			git := func(args ...string) []byte {
				cmd := exec.Command("/usr/bin/git", args...)
				cmd.Dir = repo
				cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
				raw, err := cmd.Output()
				require.NoError(t, err)
				return raw
			}
			ref := commit
			if kind == "tree" {
				ref = commit + "^{tree}"
			}
			if kind == "blob" {
				ref = commit + ":src/greeting.go"
			}
			id := strings.TrimSpace(string(git("rev-parse", ref)))
			content := append(git("cat-file", kind, id), []byte("SYNTHETIC_CORRUPTION")...)
			var compressed bytes.Buffer
			zw := zlib.NewWriter(&compressed)
			_, err := zw.Write(append([]byte(fmt.Sprintf("%s %d\x00", kind, len(content))), content...))
			require.NoError(t, err)
			require.NoError(t, zw.Close())
			objectPath := filepath.Join(repo, ".git", "objects", id[:2], id[2:])
			require.NoError(t, os.Chmod(objectPath, 0600))
			require.NoError(t, os.WriteFile(objectPath, compressed.Bytes(), 0600))
			e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"src/greeting.go"}}}
			require.NoError(t, e.Tools.Config.Validate())
			_, err = e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic"}`))
			require.ErrorContains(t, err, "development_object_integrity_failure")
		})
	}
}
func TestDevelopmentRejectsMalformedModelChangesAndOversizedDisclosure(t *testing.T) {
	for _, proposal := range []string{`{"changes":[],"commands":["echo forbidden"]}`, `{"changes":[],"changes":[]}`, "```json\n{}\n```", `{"changes":[{"path":"src/greeting.go","operation":"update","base_sha256":"` + strings.Repeat("0", 64) + `","content":"changed"}]}`} {
		t.Run(fmt.Sprint(len(proposal)), func(t *testing.T) {
			e, _ := runtimeFixture(t)
			repo, commit := syntheticDevelopmentRepo(t)
			e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"src/greeting.go"}}}
			capture := syntheticDevelopmentModel(t, e, proposal)
			prepared := developmentPrepared{RepositoryID: "synthetic", Goal: "Synthetic fix", Snapshot: agentdevelopment.Snapshot{RepoID: "synthetic", BaseCommit: commit, Files: []agentdevelopment.File{{Path: "src/greeting.go", Content: "before"}}, AllowedCreates: []string{}}}
			raw, _ := json.Marshal(prepared)
			_, err := e.Tools.developmentPropose(context.Background(), raw)
			require.Error(t, err)
			_, err = os.Stat(capture)
			require.NoError(t, err)
			files, _ := os.ReadDir(e.Tools.Config.ArtifactDir)
			require.Empty(t, files)
		})
	}
	e, _ := runtimeFixture(t)
	files := []agentdevelopment.File{}
	paths := []string{}
	for i := 0; i < 4; i++ {
		path := fmt.Sprintf("file%d.go", i)
		paths = append(paths, path)
		files = append(files, agentdevelopment.File{Path: path, Content: strings.Repeat("a", 8192)})
	}
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: t.TempDir(), Commit: strings.Repeat("a", 40), Files: paths}}
	capture := syntheticDevelopmentModel(t, e, `{"changes":[]}`)
	raw, _ := json.Marshal(developmentPrepared{RepositoryID: "synthetic", Goal: "Synthetic", Snapshot: agentdevelopment.Snapshot{RepoID: "synthetic", BaseCommit: strings.Repeat("a", 40), Files: files, AllowedCreates: []string{}}})
	_, err := e.Tools.developmentPropose(context.Background(), raw)
	require.ErrorIs(t, err, agentdevelopment.ErrLimit)
	_, err = os.Stat(capture)
	require.ErrorIs(t, err, os.ErrNotExist)
}
func TestDevelopmentSourceConfigChangesInvalidateExistingConsent(t *testing.T) {
	e, _ := runtimeFixture(t)
	repo, commit := syntheticDevelopmentRepo(t)
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"src/greeting.go"}}}
	capture := syntheticDevelopmentModel(t, e, `{"changes":[]}`)
	reopenDevelopmentStore(t, e)
	ctx := context.Background()
	snapshot := enqueueDevelopmentTask(t, e, "development.snapshot", "snapshot", `{"repository_id":"synthetic"}`)
	_, err := e.Tick(ctx, "worker")
	require.NoError(t, err)
	propose := enqueueDevelopmentTask(t, e, "development.propose", "propose", `{"repository_id":"synthetic","goal":"Synthetic"}`, snapshot.ID)
	outbox := mustSnapshot(t, e.Store).Outbox
	require.Len(t, outbox, 1)
	old := outbox[0]
	require.NoError(t, e.Store.Decide(ctx, old.ID, old.Digest, true, "synthetic-human"))
	source := e.Tools.Config.DevelopmentSources["synthetic"]
	source.AllowedCreates = []string{"new.go"}
	e.Tools.Config.DevelopmentSources["synthetic"] = source
	// In-place config mutation also invalidates model startup before disclosure.
	_, err = e.Tools.model(ctx, "draft", "Synthetic")
	require.ErrorContains(t, err, "model_policy_changed_restart_required")
	require.NoError(t, e.Tools.Config.Validate())
	reopenDevelopmentStore(t, e)
	run, err := e.Store.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, run)
	got, err := e.Store.Get(ctx, propose.ID)
	require.NoError(t, err)
	require.Equal(t, "waiting_approval", got.Status)
	require.NotEqual(t, old.ID, got.ApprovalID)
	_, err = os.Stat(capture)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestDevelopmentSnapshotSupportsSHA256GitObjects(t *testing.T) {
	e, _ := runtimeFixture(t)
	repo := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Synthetic", "GIT_AUTHOR_EMAIL=s@example.invalid", "GIT_COMMITTER_NAME=Synthetic", "GIT_COMMITTER_EMAIL=s@example.invalid"}
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	git("init", "--object-format=sha256", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "sample.go"), []byte("package sample\n"), 0600))
	git("add", "sample.go")
	git("commit", "-qm", "Synthetic SHA256 fixture")
	commit := git("rev-parse", "HEAD")
	require.Len(t, commit, 64)
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: repo, Commit: commit, Files: []string{"sample.go"}}}
	require.NoError(t, e.Tools.Config.Validate())
	result, err := e.Tools.Execute(context.Background(), "development.snapshot", json.RawMessage(`{"repository_id":"synthetic"}`))
	require.NoError(t, err)
	raw, err := ReadVerifiedArtifact(e.Tools.Config.ArtifactDir, result.Artifacts[0])
	require.NoError(t, err)
	snapshot, err := agentdevelopment.DecodeSnapshot(raw)
	require.NoError(t, err)
	require.Equal(t, commit, snapshot.BaseCommit)
}
