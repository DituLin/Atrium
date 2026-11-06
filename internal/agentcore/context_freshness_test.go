package agentcore

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func freshMetadata(now time.Time) ContextSourceMetadata {
	return ContextSourceMetadata{Tool: "home_get_status", Availability: "available", ObservedAt: now, ReceivedAt: now, FreshUntil: now.Add(time.Minute), CoverageComplete: true}
}
func TestStructuredContextExpiryFencesConsentAndReappearance(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	meta := freshMetadata(*now)
	item := contextObservation("core", "fact", "observed")
	item.Evidence = []ContextEvidence{{Type: "json", Tool: "home_get_status", Pointer: "/data/core/availability", Value: json.RawMessage(`"available"`)}}
	changed, err := s.ObserveStructuredContext(ctx, "atrium:home.core", "r", []ContextObservation{item}, meta)
	require.NoError(t, err)
	require.True(t, changed)
	req := spec("send", "pending-expiry")
	req.ContextSource = "atrium:home.core"
	req.ContextGeneration = 1
	task, _, err := s.Enqueue(ctx, req)
	require.NoError(t, err)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	approval := snap.Outbox[0]
	*now = now.Add(30 * time.Second)
	meta.ObservedAt = *now
	meta.ReceivedAt = *now
	meta.FreshUntil = now.Add(time.Minute)
	changed, err = s.ObserveStructuredContext(ctx, req.ContextSource, "r", []ContextObservation{item}, meta)
	require.NoError(t, err)
	require.False(t, changed)
	gen, err := s.ContextGeneration(ctx, req.ContextSource)
	require.NoError(t, err)
	require.EqualValues(t, 1, gen)
	*now = meta.FreshUntil
	require.ErrorIs(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"), ErrConflict)
	_, _, err = s.Enqueue(ctx, specWithContext("read", "expired-new", req.ContextSource, 1))
	require.ErrorIs(t, err, ErrConflict)
	require.ErrorIs(t, s.Retry(ctx, task.ID), ErrConflict)
	statuses, err := s.ContextSources(ctx)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	require.Equal(t, "stale", statuses[0].Availability)
	meta = freshMetadata(*now)
	changed, err = s.ObserveStructuredContext(ctx, req.ContextSource, "r", []ContextObservation{item}, meta)
	require.NoError(t, err)
	require.True(t, changed)
	gen, err = s.ContextGeneration(ctx, req.ContextSource)
	require.NoError(t, err)
	require.EqualValues(t, 2, gen)
	require.ErrorIs(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"), ErrConflict)
}
func specWithContext(kind, key, source string, generation int64) TaskSpec {
	r := spec(kind, key)
	r.ContextSource = source
	r.ContextGeneration = generation
	return r
}
func TestStructuredContextClaimRechecksFreshnessAndLegacyNoTTL(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	_, err := s.ObserveStructuredContext(ctx, "atrium:home.core", "r", nil, freshMetadata(*now))
	require.NoError(t, err)
	task, _, err := s.Enqueue(ctx, specWithContext("read", "expires", "atrium:home.core", 1))
	require.NoError(t, err)
	_, err = s.ObserveContext(ctx, "explicit", "r", nil)
	require.NoError(t, err)
	legacy, _, err := s.Enqueue(ctx, specWithContext("read", "indefinite", "explicit", 1))
	require.NoError(t, err)
	*now = now.Add(24 * time.Hour)
	claimed, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, legacy.ID, claimed.ID)
	got, err := s.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", got.Status)
}
func TestStructuredEvidenceRejectsAmbiguousOrMalformedProvenance(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	item := contextObservation("fact", "fact", "observed")
	for _, e := range []ContextEvidence{
		{Type: "json", Line: 1, Text: "fake line", Tool: "home_get_status", Pointer: "/data", Value: json.RawMessage(`true`)},
		{Type: "json", Tool: "home_get_status", Pointer: "data", Value: json.RawMessage(`true`)},
		{Type: "json", Tool: "home_get_status", Pointer: "/bad~2", Value: json.RawMessage(`true`)},
		{Type: "json", Tool: "home_get_status", Pointer: "/data", Value: json.RawMessage(`{`)},
		{Type: "unknown", Line: 1, Text: "value"},
	} {
		item.Evidence = []ContextEvidence{e}
		_, err := s.ObserveStructuredContext(ctx, "atrium:home.core", "r", []ContextObservation{item}, freshMetadata(*now))
		require.ErrorIs(t, err, ErrInvalid)
	}
	item.Evidence = []ContextEvidence{{Type: "json", Tool: "home_get_status", Pointer: "/data/a~1b/~0x", Value: json.RawMessage(`null`)}}
	_, err := s.ObserveStructuredContext(ctx, "atrium:home.core", "r", []ContextObservation{item}, freshMetadata(*now))
	require.NoError(t, err)
	bad := freshMetadata(*now)
	bad.FreshUntil = bad.ObservedAt
	_, err = s.ObserveStructuredContext(ctx, "invalid", "r", nil, bad)
	require.ErrorIs(t, err, ErrInvalid)
	statuses, err := s.ContextSources(ctx)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
}

func TestStructuredRefreshKeepsMeaningAndUpdatesLiteralLocation(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	item := contextObservation("same", "fact", "observed")
	item.Evidence = []ContextEvidence{{Type: "json", Tool: "home_get_status", Pointer: "/data/items/0/evidence/0", Value: json.RawMessage(`{"revision":9007199254740993,"id":"synthetic"}`)}}
	_, err := s.ObserveStructuredContext(ctx, "atrium:archives.search", "same", []ContextObservation{item}, freshMetadata(*now))
	require.NoError(t, err)
	item.Evidence[0].Pointer = "/data/items/1/evidence/0"
	item.Evidence[0].Value = json.RawMessage(`{"id":"synthetic", "revision":9007199254740993}`)
	changed, err := s.ObserveStructuredContext(ctx, "atrium:archives.search", "same", []ContextObservation{item}, freshMetadata(*now))
	require.NoError(t, err)
	require.False(t, changed)
	items, err := s.Context(ctx, "atrium:archives.search", 1)
	require.NoError(t, err)
	require.Equal(t, item.Evidence[0].Pointer, items[0].Evidence[0].Pointer)
	require.JSONEq(t, string(item.Evidence[0].Value), string(items[0].Evidence[0].Value))
	require.Contains(t, string(items[0].Evidence[0].Value), "9007199254740993")
	item.Evidence[0].Value = json.RawMessage(`{"id":"synthetic","revision":9007199254740992}`)
	_, err = s.ObserveStructuredContext(ctx, "atrium:archives.search", "same", []ContextObservation{item}, freshMetadata(*now))
	require.ErrorIs(t, err, ErrConflict)
}
