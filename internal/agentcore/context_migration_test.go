package agentcore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Simulate a genuine previous schema-3 database: its source/item tables exist,
// but the additive structured metadata table did not exist in that release.
func TestExistingSchemaThreeGetsStructuredMetadataWithoutHistoryRewrite(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	_, err := s.ObserveContext(ctx, "explicit-old-source", "r", []ContextObservation{contextObservation("old", "action", "open")})
	require.NoError(t, err)
	_, _, err = s.Enqueue(ctx, spec("send", "old-pending"))
	require.NoError(t, err)
	before, err := s.Snapshot(ctx)
	require.NoError(t, err)
	_, err = s.db.Exec(`DROP TABLE agent_context_metadata`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	reopened, err := Open(path, s.opts)
	require.NoError(t, err)
	defer reopened.Close()
	sources, err := reopened.ContextSources(ctx)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Nil(t, sources[0].Metadata)
	require.Equal(t, "explicit", sources[0].Availability)
	after, err := reopened.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	var version int
	require.NoError(t, reopened.db.QueryRow(`SELECT version FROM agent_meta WHERE id=1`).Scan(&version))
	require.Equal(t, 3, version)
	require.NoError(t, reopened.Close())
	again, err := Open(path, s.opts)
	require.NoError(t, err)
	defer again.Close()
	sources, err = again.ContextSources(ctx)
	require.NoError(t, err)
	require.Len(t, sources, 1)
}
