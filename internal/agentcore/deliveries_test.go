package agentcore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeliveryQueuePersistsRotatesAndRequiresDurableReview(t *testing.T) {
	s, _, path := setup(t)
	require.NoError(t, s.Close())
	opts := s.opts
	opts.Capabilities = []Capability{{Name: "document.draft", Risk: "local", MaxLevel: 3, Available: true}, {Name: "delivery.review", Risk: "sensitive", MaxLevel: 4, Available: true}}
	s, err := Open(path, opts)
	require.NoError(t, err)
	defer func() { s.Close() }()
	ctx := context.Background()
	ids := []string{}
	for i := 0; i < 3; i++ {
		task, _, err := s.Enqueue(ctx, spec("document.draft", fmt.Sprintf("draft-%d", i)))
		require.NoError(t, err)
		run, err := s.Claim(ctx, "test", time.Minute)
		require.NoError(t, err)
		require.Equal(t, task.ID, run.ID)
		require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Synthetic draft", Artifacts: []Artifact{{Path: "draft.txt", SHA256: strings.Repeat("a", 64), MediaType: "text/plain", Bytes: 1}}}))
		ids = append(ids, task.ID)
	}
	candidates, err := s.DeliveryCandidates(ctx, 1)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, ids[0], candidates[0].ID)
	require.ErrorIs(t, s.AcknowledgeDelivery(ctx, ids[0]), ErrConflict)
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	candidates, err = s.DeliveryCandidates(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, ids[1], candidates[0].ID)
	key := "delivery:" + ids[0] + ":" + strings.Repeat("a", 64)
	_, _, err = s.Enqueue(ctx, spec("delivery.review", key))
	require.NoError(t, err)
	require.NoError(t, s.AcknowledgeDelivery(ctx, ids[0]))
	require.NoError(t, s.AcknowledgeDelivery(ctx, ids[0]))
	candidates, err = s.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Len(t, candidates, 2)
	for _, c := range candidates {
		require.NotEqual(t, ids[0], c.ID)
	}
	// Recreate a version1 database: migration must backfill only unreviewed drafts.
	_, err = s.db.ExecContext(ctx, `DROP TRIGGER agent_draft_completed; DROP TABLE agent_delivery_queue; UPDATE agent_meta SET version=1`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	candidates, err = s.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Len(t, candidates, 2)
	for _, c := range candidates {
		require.NotEqual(t, ids[0], c.ID)
	}
	_, err = s.DeliveryCandidates(ctx, 201)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestDevelopmentDeliveryQueueBackfillsOnceAndSurvivesRestart(t *testing.T) {
	s, _, path := setup(t)
	require.NoError(t, s.Close())
	opts := s.opts
	opts.Capabilities = []Capability{{Name: "development.propose", Risk: "local", MaxLevel: 3, Available: true}, {Name: "delivery.review", Risk: "sensitive", MaxLevel: 4, Available: true}}
	var err error
	s, err = Open(path, opts)
	require.NoError(t, err)
	defer func() { s.Close() }()
	ctx := context.Background()
	// Emulate an existing schema-3 service that completed a proposal before this extension.
	_, err = s.db.Exec(`DROP TRIGGER agent_development_completed`)
	require.NoError(t, err)
	task, _, err := s.Enqueue(ctx, spec("development.propose", "historical-development"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, run)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Synthetic candidate", Artifacts: []Artifact{{Path: "review.txt", SHA256: strings.Repeat("c", 64), MediaType: "text/markdown", Bytes: 4}, {Path: "patch.txt", SHA256: strings.Repeat("d", 64), MediaType: "text/x-diff", Bytes: 8}}}))
	empty, err := s.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Empty(t, empty)
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	candidates, err := s.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, task.ID, candidates[0].ID)
	_, _, err = s.Enqueue(ctx, spec("delivery.review", "delivery:"+task.ID+":"+strings.Repeat("c", 64)))
	require.NoError(t, err)
	require.NoError(t, s.AcknowledgeDelivery(ctx, task.ID))
	require.NoError(t, s.Close())
	s, err = Open(path, opts)
	require.NoError(t, err)
	empty, err = s.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Empty(t, empty)
	// The installed trigger captures future completions without historical scans.
	fresh, _, err := s.Enqueue(ctx, spec("development.propose", "future-development"))
	require.NoError(t, err)
	run, err = s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Equal(t, fresh.ID, run.ID)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Future candidate", Artifacts: candidates[0].Result.Artifacts}))
	candidates, err = s.DeliveryCandidates(ctx, 200)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, fresh.ID, candidates[0].ID)
}
