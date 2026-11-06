package agentcore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func contextObservation(key, kind, state string) ContextObservation {
	return ContextObservation{Key: key, Kind: kind, Text: "Synthetic " + key, State: state, Evidence: []ContextEvidence{{Line: 1, Text: "Explicit synthetic input"}}, Priority: 50, Reasons: []string{"configured base priority"}}
}
func TestContextTransitionsKeepExplicitCompletionAndProvenance(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("send", "unrelated-sensitive"))
	require.NoError(t, err)
	before, err := s.Snapshot(ctx)
	require.NoError(t, err)
	action := contextObservation("backup", "action", "open")
	fact := contextObservation("format", "preference", "observed")
	changed, err := s.ObserveContext(ctx, "notes", "r1", []ContextObservation{action, fact})
	require.NoError(t, err)
	require.True(t, changed)
	items, err := s.Context(ctx, "notes", 500)
	require.NoError(t, err)
	require.Len(t, items, 2)
	id := items[0].ID
	first := items[0].FirstSeen
	changed, err = s.ObserveContext(ctx, "notes", "r1", []ContextObservation{action, fact})
	require.NoError(t, err)
	require.False(t, changed)
	_, err = s.ObserveContext(ctx, "notes", "r1", []ContextObservation{fact})
	require.ErrorIs(t, err, ErrConflict)
	*now = now.Add(time.Hour)
	action.State = "completed"
	_, err = s.ObserveContext(ctx, "notes", "r2", []ContextObservation{action})
	require.NoError(t, err)
	items, err = s.Context(ctx, "notes", 500)
	require.NoError(t, err)
	byKey := map[string]ContextItem{}
	for _, item := range items {
		byKey[item.Key] = item
	}
	require.Equal(t, id, byKey["backup"].ID)
	require.Equal(t, first, byKey["backup"].FirstSeen)
	require.Equal(t, *now, byKey["backup"].LastSeen)
	require.Equal(t, "not_observed", byKey["format"].State)
	require.False(t, byKey["format"].Present)
	last := *now
	*now = now.Add(time.Hour)
	_, err = s.ObserveContext(ctx, "notes", "r3", nil)
	require.NoError(t, err)
	items, err = s.Context(ctx, "notes", 500)
	require.NoError(t, err)
	for _, item := range items {
		if item.Key == "backup" {
			require.Equal(t, "completed", item.State)
			require.False(t, item.Present)
			require.Equal(t, last, item.LastSeen)
			require.Equal(t, "r2", item.Revision)
		}
	}
	require.NoError(t, s.Close())
	reopened, err := Open(path, s.opts)
	require.NoError(t, err)
	defer reopened.Close()
	action.State = "open"
	_, err = reopened.ObserveContext(ctx, "notes", "r4", []ContextObservation{action})
	require.NoError(t, err)
	items, err = reopened.Context(ctx, "notes", 500)
	require.NoError(t, err)
	require.Equal(t, id, items[0].ID)
	require.True(t, items[0].Present)
	require.Equal(t, first, items[0].FirstSeen)
	after, err := reopened.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before.Tasks, after.Tasks)
	require.Equal(t, before.Outbox, after.Outbox)
}
func TestRetiredContextSourceCanReturnWithoutCompletingItsTasks(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	item := contextObservation("action", "action", "open")
	_, err := s.ObserveContext(ctx, "retired", "same", []ContextObservation{item})
	require.NoError(t, err)
	require.NoError(t, s.RetireContextSources(ctx, []string{"other"}))
	items, err := s.Context(ctx, "retired", 1)
	require.NoError(t, err)
	require.Equal(t, "not_observed", items[0].State)
	changed, err := s.ObserveContext(ctx, "retired", "same", []ContextObservation{item})
	require.NoError(t, err)
	require.True(t, changed)
	items, err = s.Context(ctx, "retired", 1)
	require.NoError(t, err)
	require.Equal(t, "open", items[0].State)
	require.True(t, items[0].Present)
}
func TestContextBoundsAndSnapshotTruncation(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	for source := 0; source < 3; source++ {
		items := []ContextObservation{}
		for i := 0; i < 200; i++ {
			item := contextObservation(fmt.Sprint(i), "action", "open")
			item.Priority = i % 101
			items = append(items, item)
		}
		_, err := s.ObserveContext(ctx, fmt.Sprint(source), "r", items)
		require.NoError(t, err)
	}
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Len(t, snap.Context, 500)
	require.Equal(t, 600, snap.ContextCount)
	require.True(t, snap.ContextTruncated)
	for i := 1; i < len(snap.Context); i++ {
		require.GreaterOrEqual(t, snap.Context[i-1].Priority, snap.Context[i].Priority)
	}
	_, err = s.Context(ctx, "", 501)
	require.ErrorIs(t, err, ErrInvalid)
	invalid := contextObservation("bad", "fact", "completed")
	_, err = s.ObserveContext(ctx, "bad", "r", []ContextObservation{invalid})
	require.ErrorIs(t, err, ErrInvalid)
	item := contextObservation("duplicate", "goal", "open")
	_, err = s.ObserveContext(ctx, "bad", "r", []ContextObservation{item, item})
	require.ErrorIs(t, err, ErrInvalid)
	item.DueDate = "2026-02-30"
	_, err = s.ObserveContext(ctx, "bad", "r", []ContextObservation{item})
	require.ErrorIs(t, err, ErrInvalid)
	item.DueDate = ""
	item.Text = strings.Repeat("x", 4097)
	_, err = s.ObserveContext(ctx, "bad", "r", []ContextObservation{item})
	require.ErrorIs(t, err, ErrInvalid)
}
func TestContextMigrationPreservesExistingTasks(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	task, _, err := s.Enqueue(ctx, spec("read", "legacy"))
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `DROP TABLE agent_context_items; DROP TABLE agent_context_sources; UPDATE agent_meta SET version=2`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	next, err := Open(path, s.opts)
	require.NoError(t, err)
	defer next.Close()
	got, err := next.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, task, got)
	_, err = next.ObserveContext(ctx, "notes", "r", []ContextObservation{contextObservation("goal", "goal", "open")})
	require.NoError(t, err)
	var version int
	require.NoError(t, next.db.QueryRow(`SELECT version FROM agent_meta`).Scan(&version))
	require.Equal(t, 3, version)
}

func TestContextGenerationTracksRevisionsIncludingEmptyAndReappearance(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	_, err := s.ContextGeneration(ctx, "notes")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.ObserveContext(ctx, "notes", "A", nil)
	require.NoError(t, err)
	gen, err := s.ContextGeneration(ctx, "notes")
	require.NoError(t, err)
	require.Equal(t, int64(1), gen)
	_, err = s.ObserveContext(ctx, "notes", "B", nil)
	require.NoError(t, err)
	_, err = s.ObserveContext(ctx, "notes", "A", nil)
	require.NoError(t, err)
	gen, err = s.ContextGeneration(ctx, "notes")
	require.NoError(t, err)
	require.Equal(t, int64(3), gen)
	_, err = s.ObserveContext(ctx, "notes", "A", nil)
	require.NoError(t, err)
	require.NoError(t, s.RetireContextSources(ctx, nil))
	_, err = s.ObserveContext(ctx, "notes", "A", nil)
	require.NoError(t, err)
	gen, err = s.ContextGeneration(ctx, "notes")
	require.NoError(t, err)
	require.Equal(t, int64(4), gen)
	require.NoError(t, s.Close())
	next, err := Open(path, s.opts)
	require.NoError(t, err)
	defer next.Close()
	gen, err = next.ContextGeneration(ctx, "notes")
	require.NoError(t, err)
	require.Equal(t, int64(4), gen)
	item := contextObservation("action", "action", "open")
	_, err = next.ObserveContext(ctx, "notes", "C", []ContextObservation{item})
	require.NoError(t, err)
	*now = now.Add(time.Hour)
	changed, err := next.ObserveContext(ctx, "notes", "C", []ContextObservation{item})
	require.NoError(t, err)
	require.False(t, changed)
	stored, err := next.Context(ctx, "notes", 1)
	require.NoError(t, err)
	require.Equal(t, *now, stored[0].LastSeen)
	require.Equal(t, now.Add(-time.Hour), stored[0].UpdatedAt)
}
func TestZeroTaskPriorityRemainsLowest(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	lowest := spec("read", "lowest")
	lowest.Priority = 0
	task, _, err := s.Enqueue(ctx, lowest)
	require.NoError(t, err)
	require.Equal(t, 0, task.Priority)
	higher := spec("read", "higher")
	higher.Priority = 1
	high, _, err := s.Enqueue(ctx, higher)
	require.NoError(t, err)
	claimed, err := s.Claim(ctx, "test", time.Minute)
	require.NoError(t, err)
	require.Equal(t, high.ID, claimed.ID)
}

func TestContextRevisionConflictIsAtomicUnderConcurrentObservers(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	start := make(chan struct{})
	errors := make(chan error, 2)
	for _, key := range []string{"a", "b"} {
		go func(key string) {
			<-start
			_, err := s.ObserveContext(ctx, "concurrent", "same-revision", []ContextObservation{contextObservation(key, "action", "open")})
			errors <- err
		}(key)
	}
	close(start)
	first, second := <-errors, <-errors
	require.True(t, (first == nil && second == ErrConflict) || (second == nil && first == ErrConflict))
	items, err := s.Context(ctx, "concurrent", 500)
	require.NoError(t, err)
	require.Len(t, items, 1)
	generation, err := s.ContextGeneration(ctx, "concurrent")
	require.NoError(t, err)
	require.Equal(t, int64(1), generation)
}
func TestContextRejectsOversizedBatchWithoutChangingPreviousRevision(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	item := contextObservation("original", "goal", "observed")
	_, err := s.ObserveContext(ctx, "source", "one", []ContextObservation{item})
	require.NoError(t, err)
	large := []ContextObservation{}
	for i := 0; i < 100; i++ {
		next := contextObservation(fmt.Sprint(i), "action", "open")
		next.Text = strings.Repeat("x", 4000)
		next.Evidence[0].Text = strings.Repeat("y", 4000)
		large = append(large, next)
	}
	_, err = s.ObserveContext(ctx, "source", "large", large)
	require.ErrorIs(t, err, ErrInvalid)
	items, err := s.Context(ctx, "source", 500)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "one", items[0].Revision)
	generation, err := s.ContextGeneration(ctx, "source")
	require.NoError(t, err)
	require.Equal(t, int64(1), generation)
}
func TestContextActiveSourceLimitReleasesRetiredSlots(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	for i := 0; i < 64; i++ {
		_, err := s.ObserveContext(ctx, fmt.Sprint(i), "r", nil)
		require.NoError(t, err)
	}
	_, err := s.ObserveContext(ctx, "overflow", "r", nil)
	require.ErrorIs(t, err, ErrConflict)
	require.NoError(t, s.RetireContextSources(ctx, nil))
	_, err = s.ObserveContext(ctx, "overflow", "r", nil)
	require.NoError(t, err)
}
