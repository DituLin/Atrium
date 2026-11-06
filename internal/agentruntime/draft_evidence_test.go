package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

func draftEvidenceFixture(t *testing.T) (*Engine, *agentcore.Store) {
	t.Helper()
	e, s := runtimeFixture(t)
	require.NoError(t, s.Close())
	caps := e.Tools.Config.Capabilities()
	for i := range caps {
		if caps[i].Name == "research.fetch" || caps[i].Name == "browser.inspect" {
			caps[i].Available = true
		}
	}
	var err error
	s, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: caps})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	e.Store = s
	return e, s
}
func completedDraftEvidence(t *testing.T, e *Engine, s *agentcore.Store, kind string, artifacts []agentcore.Artifact, data json.RawMessage) agentcore.Task {
	t.Helper()
	ctx := context.Background()
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	dep, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: kind, Title: "Synthetic source", SourceKey: fmt.Sprintf("evidence-%d", len(snap.Tasks)), Input: json.RawMessage(`{}`)})
	require.NoError(t, err)
	run, err := s.Claim(ctx, "fixture", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, dep.ID, run.ID)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, agentcore.Result{Summary: "Synthetic source summary", Artifacts: artifacts, Data: data}))
	dep, err = s.Get(ctx, dep.ID)
	require.NoError(t, err)
	return dep
}
func TestDraftEvidenceFairUTF8CoverageAndMetadata(t *testing.T) {
	e, s := draftEvidenceFixture(t)
	a, err := writeArtifact(e.Tools.Config.ArtifactDir, strings.Repeat("甲", 18000), "text/plain")
	require.NoError(t, err)
	b, err := writeArtifact(e.Tools.Config.ArtifactDir, strings.Repeat("乙", 18000), "text/plain; charset=utf-8")
	require.NoError(t, err)
	first := completedDraftEvidence(t, e, s, "research.fetch", []agentcore.Artifact{a}, json.RawMessage(`{"source_url":"https://example.org/synthetic","retrieved_at":"2026-11-07T00:00:00Z","truncated":false,"secret":"DO_NOT_COPY","nested":{"token":"DO_NOT_COPY"}}`))
	second := completedDraftEvidence(t, e, s, "context.digest", []agentcore.Artifact{b}, json.RawMessage(`{"secret":"DO_NOT_COPY"}`))
	prepared, err := e.prepareDraftInput(context.Background(), agentcore.Task{Kind: "document.draft", Input: json.RawMessage(`{"text":"Compare both sources"}`), Dependencies: []string{first.ID, second.ID}})
	require.NoError(t, err)
	var input TextInput
	require.NoError(t, json.Unmarshal(prepared.Input, &input))
	require.LessOrEqual(t, len(input.Text), 32768)
	require.True(t, utf8.ValidString(input.Text))
	require.NotContains(t, input.Text, "�")
	require.NotContains(t, input.Text, "DO_NOT_COPY")
	require.Contains(t, input.Text, "https://example.org/synthetic")
	require.Contains(t, input.Text, first.ID)
	require.Contains(t, input.Text, a.SHA256)
	require.Equal(t, "truncated", prepared.Evidence.Dependencies[0].Artifacts[0].Status)
	require.Equal(t, "truncated", prepared.Evidence.Dependencies[1].Artifacts[0].Status)
	require.Greater(t, prepared.Evidence.Dependencies[0].Artifacts[0].IncludedBytes, 10000)
	require.Greater(t, prepared.Evidence.Dependencies[1].Artifacts[0].IncludedBytes, 10000)
	require.Equal(t, digest(input.Text), prepared.Evidence.PromptSHA256)
}
func TestDraftEvidenceBinaryExcludedButVerified(t *testing.T) {
	e, s := draftEvidenceFixture(t)
	a, err := writeArtifact(e.Tools.Config.ArtifactDir, "ZIP_PRIVATE_SYNTHETIC_CANARY\x00\xff", "application/zip")
	require.NoError(t, err)
	dep := completedDraftEvidence(t, e, s, "context.digest", []agentcore.Artifact{a}, nil)
	task := agentcore.Task{Kind: "document.draft", Input: json.RawMessage(`{"text":"Review source inventory"}`), Dependencies: []string{dep.ID}}
	p, err := e.prepareDraftInput(context.Background(), task)
	require.NoError(t, err)
	require.NotContains(t, string(p.Input), "ZIP_PRIVATE_SYNTHETIC_CANARY")
	require.Equal(t, "nontext", p.Evidence.Dependencies[0].Artifacts[0].Status)
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, a.Path), []byte("tampered"), 0600))
	_, err = e.prepareDraftInput(context.Background(), task)
	require.ErrorContains(t, err, "artifact_integrity_failure")
}
func TestDraftEvidenceVerifiesBudgetOmittedArtifacts(t *testing.T) {
	e, s := draftEvidenceFixture(t)
	a, err := writeArtifact(e.Tools.Config.ArtifactDir, "Synthetic evidence", "text/plain")
	require.NoError(t, err)
	dep := completedDraftEvidence(t, e, s, "context.digest", []agentcore.Artifact{a}, nil)
	input, _ := json.Marshal(TextInput{Text: strings.Repeat("x", 32768)})
	task := agentcore.Task{Kind: "document.draft", Input: input, Dependencies: []string{dep.ID}}
	_, err = e.prepareDraftInput(context.Background(), task)
	require.ErrorContains(t, err, "draft_evidence_limit")
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, a.Path), []byte("tampered"), 0600))
	_, err = e.prepareDraftInput(context.Background(), task)
	require.ErrorContains(t, err, "artifact_integrity_failure")
}
func TestDraftEvidenceNoDependencyRetainsFullInputBudget(t *testing.T) {
	e, _ := draftEvidenceFixture(t)
	raw, _ := json.Marshal(TextInput{Text: strings.Repeat("x", 32768)})
	p, err := e.prepareDraftInput(context.Background(), agentcore.Task{Kind: "document.draft", Input: raw})
	require.NoError(t, err)
	var input TextInput
	require.NoError(t, json.Unmarshal(p.Input, &input))
	require.Len(t, input.Text, 32768)
}

func TestDraftEvidenceExplicitOmittedStatusAtBudgetBoundary(t *testing.T) {
	e, s := draftEvidenceFixture(t)
	a, err := writeArtifact(e.Tools.Config.ArtifactDir, "甲甲甲", "text/plain")
	require.NoError(t, err)
	dep := completedDraftEvidence(t, e, s, "context.digest", []agentcore.Artifact{a}, nil)
	makeTask := func(n int) agentcore.Task {
		raw, _ := json.Marshal(TextInput{Text: strings.Repeat("x", n)})
		return agentcore.Task{Kind: "document.draft", Input: raw, Dependencies: []string{dep.ID}}
	}
	low, high := 1, 32768
	for low < high {
		mid := (low + high + 1) / 2
		_, err := e.prepareDraftInput(context.Background(), makeTask(mid))
		if err == nil {
			low = mid
		} else {
			require.ErrorContains(t, err, "draft_evidence_limit")
			high = mid - 1
		}
	}
	prepared, err := e.prepareDraftInput(context.Background(), makeTask(low))
	require.NoError(t, err)
	item := prepared.Evidence.Dependencies[0].Artifacts[0]
	require.Equal(t, "omitted", item.Status)
	require.Zero(t, item.IncludedBytes)
	require.False(t, prepared.Evidence.AllArtifactsIncluded)
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, a.Path), []byte("tampered"), 0600))
	_, err = e.prepareDraftInput(context.Background(), makeTask(low))
	require.ErrorContains(t, err, "artifact_integrity_failure")
}

func TestDraftEvidenceEngineConsentAndPersistentCoverage(t *testing.T) {
	for _, tamper := range []bool{false, true} {
		t.Run(fmt.Sprintf("tamper_%t", tamper), func(t *testing.T) {
			e, s := runtimeFixture(t)
			require.NoError(t, s.Close())
			ctx := context.Background()
			capture := filepath.Join(e.Tools.Config.DataDir, "captured-request.json")
			script := filepath.Join(e.Tools.Config.DataDir, "adapter.sh")
			require.NoError(t, os.WriteFile(script, []byte("cat > '"+capture+"'\nprintf '%s' '{\"text\":\"Synthetic summary\",\"summary\":\"Done\",\"usage\":{\"input_tokens\":7}}'\n"), 0700))
			env := filepath.Join(e.Tools.Config.DataDir, "model.json")
			require.NoError(t, os.WriteFile(env, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture"}`), 0600))
			e.Tools.Config.NodePath = "/bin/sh"
			e.Tools.Config.AdapterPath = script
			e.Tools.Config.ModelEnvFile = env
			e.Tools.Config.ModelDataPolicy = "approval"
			e.Tools.Config.ResearchHosts = []string{"example.org"}
			require.NoError(t, e.Tools.Config.Validate())
			var err error
			s, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
			require.NoError(t, err)
			defer s.Close()
			e.Store = s
			a, err := writeArtifact(e.Tools.Config.ArtifactDir, "SYNTHETIC_VERIFIED_FINDING", "text/plain")
			require.NoError(t, err)
			binary, err := writeArtifact(e.Tools.Config.ArtifactDir, "BINARY_CANARY\x00", "application/zip")
			require.NoError(t, err)
			dep := completedDraftEvidence(t, e, s, "research.fetch", []agentcore.Artifact{a, binary}, json.RawMessage(`{"source_url":"https://example.org/evidence","secret":"PRIVATE_METADATA_CANARY","truncated":true}`))
			task, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "document.draft", Title: "Synthetic review", SourceKey: "draft", Input: json.RawMessage(`{"text":"Summarize the evidence"}`), Dependencies: []string{dep.ID}})
			require.NoError(t, err)
			ran, err := e.Tick(ctx, "worker")
			require.NoError(t, err)
			require.False(t, ran)
			_, err = os.Stat(capture)
			require.True(t, os.IsNotExist(err))
			snap, err := s.Snapshot(ctx)
			require.NoError(t, err)
			require.Len(t, snap.Outbox, 1)
			approval := snap.Outbox[0]
			require.Contains(t, string(approval.Payload), a.SHA256)
			require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "synthetic-reviewer"))
			if tamper {
				require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, binary.Path), []byte("changed"), 0600))
			}
			ran, err = e.Tick(ctx, "worker")
			require.NoError(t, err)
			require.True(t, ran)
			completed, err := s.Get(ctx, task.ID)
			require.NoError(t, err)
			if tamper {
				require.Equal(t, "blocked", completed.Status)
				require.Equal(t, "outcome_unknown", completed.ErrorCode) // Existing conservative sensitive-task failure policy.
				_, err = os.Stat(capture)
				require.True(t, os.IsNotExist(err))
				return
			}
			require.Equal(t, "succeeded", completed.Status)
			captured, err := os.ReadFile(capture)
			require.NoError(t, err)
			var request struct {
				Prompt string `json:"prompt"`
			}
			require.NoError(t, json.Unmarshal(captured, &request))
			require.Contains(t, request.Prompt, "SYNTHETIC_VERIFIED_FINDING")
			require.Contains(t, request.Prompt, "https://example.org/evidence")
			require.Contains(t, request.Prompt, dep.ID)
			require.NotContains(t, request.Prompt, "PRIVATE_METADATA_CANARY")
			require.NotContains(t, request.Prompt, "BINARY_CANARY")
			var data struct {
				Usage struct {
					InputTokens int `json:"input_tokens"`
				} `json:"usage"`
				Evidence DraftEvidenceManifest `json:"evidence_manifest"`
			}
			require.NoError(t, json.Unmarshal(completed.Result.Data, &data))
			require.Equal(t, 7, data.Usage.InputTokens)
			require.Equal(t, digest(request.Prompt), data.Evidence.PromptSHA256)
			require.Equal(t, "included", data.Evidence.Dependencies[0].Artifacts[0].Status)
			require.Equal(t, "nontext", data.Evidence.Dependencies[0].Artifacts[1].Status)
			require.Equal(t, true, data.Evidence.Dependencies[0].Provenance["truncated"])
			require.NoError(t, s.Close())
			reopened, err := agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities()})
			require.NoError(t, err)
			defer reopened.Close()
			persisted, err := reopened.Get(ctx, task.ID)
			require.NoError(t, err)
			require.JSONEq(t, string(completed.Result.Data), string(persisted.Result.Data))
		})
	}
}

func TestDraftEvidenceRejectsArtifactCountAndCancelledContext(t *testing.T) {
	e, s := draftEvidenceFixture(t)
	a, err := writeArtifact(e.Tools.Config.ArtifactDir, "synthetic", "text/plain")
	require.NoError(t, err)
	ids := []string{}
	for i := 0; i < 3; i++ {
		artifacts := make([]agentcore.Artifact, 64)
		for j := range artifacts {
			artifacts[j] = a
		}
		dep := completedDraftEvidence(t, e, s, "context.digest", artifacts, nil)
		ids = append(ids, dep.ID)
	}
	task := agentcore.Task{Kind: "document.draft", Input: json.RawMessage(`{"text":"Summarize"}`), Dependencies: ids}
	_, err = e.prepareDraftInput(context.Background(), task)
	require.ErrorContains(t, err, "draft_evidence_limit")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = e.prepareDraftInput(ctx, task)
	require.ErrorIs(t, err, context.Canceled)
}

func TestDraftEvidencePolicyVersionRefreshesPendingConsent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	adapter := filepath.Join(dir, "adapter.sh")
	require.NoError(t, os.WriteFile(adapter, []byte("exit 0\n"), 0600))
	env := filepath.Join(dir, "env.json")
	require.NoError(t, os.WriteFile(env, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture"}`), 0600))
	config := Config{AdapterPath: adapter, ModelEnvFile: env}
	oldDigest, err := config.modelFingerprintForDraftVersion(draftEvidenceVersion - 1)
	require.NoError(t, err)
	currentDigest, err := config.modelFingerprint()
	require.NoError(t, err)
	require.NotEqual(t, oldDigest, currentDigest)
	capability := agentcore.Capability{Name: "document.draft", Risk: "sensitive", MaxLevel: 3, Available: true, PolicyRef: oldDigest}
	path := filepath.Join(dir, "agent.db")
	s, err := agentcore.Open(path, agentcore.Options{Capabilities: []agentcore.Capability{capability}})
	require.NoError(t, err)
	ctx := context.Background()
	task, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "document.draft", Title: "Synthetic pending draft", SourceKey: "draft", Input: json.RawMessage(`{"text":"Synthetic"}`)})
	require.NoError(t, err)
	before, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Len(t, before.Outbox, 1)
	oldApproval := before.Outbox[0]
	require.NoError(t, s.Close())
	capability.PolicyRef = currentDigest
	s, err = agentcore.Open(path, agentcore.Options{Capabilities: []agentcore.Capability{capability}})
	require.NoError(t, err)
	defer s.Close()
	claimed, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, claimed)
	after, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Len(t, after.Outbox, 2)
	pending := 0
	for _, approval := range after.Outbox {
		if approval.ID == oldApproval.ID {
			require.Equal(t, "superseded", approval.Status)
		}
		if approval.Status == "pending" {
			pending++
			require.NotEqual(t, oldApproval.ID, approval.ID)
		}
	}
	require.Equal(t, 1, pending)
	require.ErrorIs(t, s.Decide(ctx, oldApproval.ID, oldApproval.Digest, true, "synthetic-reviewer"), agentcore.ErrConflict)
	current, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Zero(t, current.Attempts)
}
