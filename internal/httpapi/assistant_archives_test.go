package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestAssistantArchiveMemberScope(t *testing.T) {
	h := newArchiveHTTP(t, true, "archive.read")
	ctx := context.Background()
	now := time.Now()
	for _, id := range []string{"child_a", "child_b"} {
		require.NoError(t, h.db.FamilyRecords().PutMember(ctx, domain.FamilyMember{ID: id, Name: "Test child"}, now))
		rec, _, err := h.db.FamilyRecords().Record(ctx, "test", id, domain.FamilyRecordInput{
			MemberID: id, Category: "health", OccurredAt: now, Title: "Synthetic checkup " + id,
		}, now)
		require.NoError(t, err)
		require.NoError(t, h.db.ProjectLegacyArchive(ctx, rec.ID))
	}
	issue := func(permission, member string) string {
		_, token, err := auth.NewIntegrationService(h.db, nil).Issue(ctx, "test", domain.IntegrationPolicy{
			Permissions: []string{permission}, HouseholdIDs: []string{h.home}, MemberIDs: []string{member},
		}, now.Add(time.Hour))
		require.NoError(t, err)
		return token
	}
	token := issue("archive.member.search", "child_a")
	const prefix = "/api/v1/integrations/assistant-archives/"
	get := func(path, token string) (int, map[string]any, string) {
		return h.request(t, http.MethodGet, prefix+path, "", nil, token)
	}
	status, out, raw := get("search?member_id=child_a&query=Synthetic", token)
	require.Equal(t, http.StatusOK, status, raw)
	items := out["data"].(map[string]any)["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.Equal(t, "Synthetic checkup child_a", item["title"])
	require.Nil(t, item["evidence"])
	id := item["document_id"].(string)
	status, _, _ = get("documents/"+id+"/evidence?member_id=child_a", token)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = get("search?member_id=child_b&query=Synthetic", token)
	require.Equal(t, http.StatusNotFound, status)
	status, _, _ = get("documents/"+id+"/evidence?member_id=child_b", issue("archive.member.evidence", "child_b"))
	require.Equal(t, http.StatusNotFound, status)
	status, _, raw = get("documents/"+id+"/evidence?member_id=child_a", issue("archive.member.evidence", "child_a"))
	require.Equal(t, http.StatusOK, status, raw)
	require.Contains(t, raw, "Synthetic checkup child_a")
}
