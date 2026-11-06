package agentcore

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskProfilesDeriveNewScopeWithoutTrustingCallerLabels(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	for _, item := range []struct {
		kind, category string
		level          int
	}{
		{"context.digest", "context", 1}, {"research.fetch", "research", 1}, {"document.extract", "document", 1},
		{"browser.inspect", "research", 1}, {"repo.inspect", "repository", 1}, {"atrium.snapshot", "context", 1},
		{"development.snapshot", "development", 1}, {"task.plan", "planning", 2}, {"document.draft", "document", 3},
		{"development.propose", "development", 3}, {"delivery.review", "delivery", 4},
	} {
		t.Run(item.kind, func(t *testing.T) {
			s.capabilities[item.kind] = Capability{Name: item.kind, Risk: "read", MaxLevel: 5, Available: true}
			in := spec(item.kind, item.kind)
			in.Category = "caller-says-published"
			in.RequestedLevel = 5
			task, replay, err := s.Enqueue(ctx, in)
			require.NoError(t, err)
			require.False(t, replay)
			require.Equal(t, item.category, task.Category)
			require.Equal(t, item.level, task.Level)
			again, replay, err := s.Enqueue(ctx, in)
			require.NoError(t, err)
			require.True(t, replay)
			require.Equal(t, task, again)
		})
	}
}

func TestTaskProfileLowRequestedLevelRejectsNewButPreservesLegacyReplay(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	s.capabilities["document.draft"] = Capability{Name: "document.draft", Risk: "sensitive", MaxLevel: 3, Available: true}
	in := spec("document.draft", "legacy")
	in.Category = "historical-category"
	in.RequestedLevel = 1
	// Seed an old row whose digest and low display level predate profiles.
	in.Dependencies = []string{}
	var object map[string]any
	require.NoError(t, json.Unmarshal(in.Input, &object))
	in.Input = []byte(encode(object))
	old := Task{ID: newID(), Kind: in.Kind, SourceKey: in.SourceKey, Title: in.Title, Input: in.Input, Dependencies: []string{}, Category: in.Category, Level: 1, Status: "succeeded", Version: 7}
	_, err := s.db.Exec(`INSERT INTO agent_tasks VALUES(?,?,?,?)`, old.ID, old.SourceKey, hash(in), encode(old))
	require.NoError(t, err)
	got, replay, err := s.Enqueue(ctx, in)
	require.NoError(t, err)
	require.True(t, replay)
	require.Equal(t, old, got)
	in.SourceKey = "new-request"
	_, _, err = s.Enqueue(ctx, in)
	require.ErrorIs(t, err, ErrInvalid)
	// Unknown custom capabilities retain their existing labels/level semantics.
	custom := spec("read", "custom")
	custom.Category = "custom-label"
	custom.RequestedLevel = 2
	task, _, err := s.Enqueue(ctx, custom)
	require.NoError(t, err)
	require.Equal(t, "custom-label", task.Category)
	require.Equal(t, 2, task.Level)
}

func TestTaskProfilesAreDetachedAndKnownKindsNeverDefaultL5(t *testing.T) {
	profiles := TaskProfiles()
	require.Len(t, profiles, 12)
	for _, profile := range profiles {
		require.Less(t, profile.DefaultLevel, 5)
		require.NotEmpty(t, profile.Scope)
		require.NotEmpty(t, profile.Gaps)
		require.NotEmpty(t, profile.Version)
	}
	before := TaskProfiles()
	profiles[0].Category = "tampered"
	profiles[0].Checks[0] = "tampered"
	profiles[0].Gaps[0] = "tampered"
	require.Equal(t, before, TaskProfiles())
}

func TestTaskProfileScopeChangeDoesNotRewriteApprovedLegacyTask(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	s.capabilities["document.draft"] = Capability{Name: "document.draft", Risk: "sensitive", MaxLevel: 3, Available: true}
	task, _, err := s.Enqueue(ctx, spec("document.draft", "approved"))
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	approval := snap.Outbox[0]
	require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	// Historical classification remains untouched; an assessment is not a write.
	_, err = s.db.Exec(`UPDATE agent_tasks SET body=json_set(body,'$.category','legacy-category','$.level',5) WHERE id=?`, task.ID)
	require.NoError(t, err)
	before, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	assessment, err := s.AssessTasks(ctx, []string{task.ID})
	require.NoError(t, err)
	require.Equal(t, 3, assessment[0].Level)
	require.Equal(t, "document", assessment[0].Category)
	after, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
	claimed, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Equal(t, task.ID, claimed.ID, "classification must not revoke or invent consent")
}
