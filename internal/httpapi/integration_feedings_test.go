package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/stretchr/testify/require"
)

func feedingFixture(t *testing.T) (*photoHarness, string, func(string, string, string, time.Time, []domain.FamilyMeasurement) *domain.FamilyRecord) {
	t.Helper()
	h := newPhotoHarness(t)
	ctx := context.Background()
	for _, id := range []string{"child", "other"} {
		require.NoError(t, h.db.FamilyRecords().PutMember(ctx, domain.FamilyMember{ID: id, Name: id}, h.clock.Now()))
	}
	_, token := integrationToken(t, h, domain.IntegrationPolicy{Permissions: []string{"feedings.read"}, MemberIDs: []string{"child"}})
	n := 0
	put := func(member, category, title string, at time.Time, measurements []domain.FamilyMeasurement) *domain.FamilyRecord {
		n++
		row, _, err := h.db.FamilyRecords().Record(ctx, "synthetic", fmt.Sprint(n), domain.FamilyRecordInput{MemberID: member, Category: category, Title: title, Notes: "unrelated private note", OccurredAt: at, Measurements: measurements}, h.clock.Now())
		require.NoError(t, err)
		return row
	}
	return h, token, put
}

func TestIntegrationFeedingsScopeDatesAndSummary(t *testing.T) {
	h, token, put := feedingFixture(t)
	now := h.clock.Now()
	amount := func(metric string, value float64) []domain.FamilyMeasurement {
		return []domain.FamilyMeasurement{{Metric: metric, Value: value, Unit: "ml"}}
	}
	first := put("child", "meal", "milk", now, amount("formula", 0.1))
	put("child", "growth", "observation", now.Add(-time.Hour), amount("formula", 0.2))
	put("child", "meal", "Water", now.Add(-2*time.Hour), amount("volume", 90))
	put("child", "health", "Medicine", now.Add(-3*time.Hour), amount("volume", 500))
	put("other", "meal", "milk", now, amount("formula", 999))
	// Home day starts at 16:00 UTC the previous day, not UTC midnight.
	put("child", "meal", "milk", time.Date(2026, 9, 4, 16, 0, 0, 0, time.UTC), amount("formula", 10))
	yesterday := put("child", "meal", "milk", time.Date(2026, 9, 4, 15, 59, 59, 0, time.UTC), amount("formula", 20))
	// Legacy archive projection must not create another feeding.
	require.NoError(t, h.db.ProjectLegacyArchive(context.Background(), first.ID))
	resp := h.request(http.MethodGet, "/api/v1/integrations/feedings/summary?member_id=child", "", bearer(token))
	require.Equal(t, 200, resp.StatusCode)
	summary := decode[integration.Response[integration.FeedingSummary]](t, resp).Data
	require.Equal(t, "2026-09-05", summary.Date)
	require.Equal(t, "Asia/Singapore", summary.Timezone)
	require.Equal(t, 4, summary.RecordCount)
	require.Equal(t, 3, summary.CountsByKind["milk"])
	require.Equal(t, 1, summary.CountsByKind["unknown"])
	require.Equal(t, []integration.FeedingTotal{{Metric: "formula", Unit: "ml", Value: "10.3", Measurements: 3}}, summary.Totals)
	require.Equal(t, first.ID, summary.Latest.ID)
	require.False(t, summary.Coverage.ArchivesIncluded)
	require.Equal(t, "unknown", summary.Coverage.Completeness)
	resp = h.request(http.MethodGet, "/api/v1/integrations/feedings?member_id=child&date=yesterday&kind=milk", "", bearer(token))
	list := decode[integration.Response[integration.FeedingList]](t, resp).Data
	require.Len(t, list.Items, 1)
	require.Equal(t, yesterday.ID, list.Items[0].ID)
	raw := decodeRaw(t, h.harness, "/api/v1/integrations/feedings?member_id=child", token)
	require.NotContains(t, raw, "unrelated private note")
	require.NotContains(t, raw, "Medicine")
	require.NotContains(t, raw, "999")
	for _, q := range []string{"member_id=other", "member_id=missing", ""} {
		resp = h.request(http.MethodGet, "/api/v1/integrations/feedings?"+q, "", bearer(token))
		require.Equal(t, 404, resp.StatusCode)
		resp.Body.Close()
	}
	_, denied := integrationToken(t, h, domain.IntegrationPolicy{Permissions: []string{"family.read"}, MemberIDs: []string{"child"}})
	resp = h.request(http.MethodGet, "/api/v1/integrations/feedings?member_id=child", "", bearer(denied))
	require.Equal(t, 403, resp.StatusCode)
	resp.Body.Close()
	resp = h.request(http.MethodGet, "/api/v1/integrations/family/records?member_id=child", "", bearer(token))
	require.Equal(t, 403, resp.StatusCode)
	resp.Body.Close()
}

func TestIntegrationFeedingsRevisionPaginationAndCursorFence(t *testing.T) {
	h, token, put := feedingFixture(t)
	ctx := context.Background()
	at := h.clock.Now().AddDate(0, 0, -10)
	old := put("child", "meal", "milk", at, []domain.FamilyMeasurement{{Metric: "formula", Value: 100, Unit: "ml"}})
	revised := old.FamilyRecordInput
	revised.SupersedesID = old.ID
	revised.RevisionReason = "synthetic correction"
	revised.Measurements[0].Value = 50
	current, _, err := h.db.FamilyRecords().Record(ctx, "synthetic", "revision", revised, h.clock.Now())
	require.NoError(t, err)
	removed := put("child", "meal", "milk", h.clock.Now(), nil)
	retract := removed.FamilyRecordInput
	retract.SupersedesID = removed.ID
	retract.RevisionReason = "synthetic retract"
	retract.Retracted = true
	_, _, err = h.db.FamilyRecords().Record(ctx, "synthetic", "retraction", retract, h.clock.Now())
	require.NoError(t, err)
	another := put("child", "meal", "milk", at, nil)
	base := "/api/v1/integrations/feedings?member_id=child&limit=1"
	page := decode[integration.Response[integration.FeedingList]](t, h.request(http.MethodGet, base, "", bearer(token))).Data
	require.Len(t, page.Items, 1)
	require.NotEmpty(t, page.NextCursor)
	require.Empty(t, page.Date, "list default spans all dates")
	next := base + "&cursor=" + url.QueryEscape(page.NextCursor)
	page2 := decode[integration.Response[integration.FeedingList]](t, h.request(http.MethodGet, next, "", bearer(token))).Data
	require.Len(t, page2.Items, 1)
	require.Empty(t, page2.NextCursor)
	require.ElementsMatch(t, []string{current.ID, another.ID}, []string{page.Items[0].ID, page2.Items[0].ID})
	policy := domain.IntegrationPolicy{Permissions: []string{"feedings.read"}, MemberIDs: []string{"child"}}
	principal, other := integrationToken(t, h, policy)
	for _, path := range []string{next + "&kind=milk", next + "&date=today", base + "&cursor=bogus", base + "&order=oldest", base + "&kind=invalid", base + "&date=2026-02-30", base + "&member_id=child"} {
		resp := h.request(http.MethodGet, path, "", bearer(token))
		require.Equal(t, 400, resp.StatusCode, path)
		resp.Body.Close()
	}
	resp := h.request(http.MethodGet, next, "", bearer(other))
	require.Equal(t, 400, resp.StatusCode)
	resp.Body.Close()
	otherPage := decode[integration.Response[integration.FeedingList]](t, h.request(http.MethodGet, base, "", bearer(other))).Data
	_, err = auth.NewIntegrationService(h.db, h.clock.Now).UpdatePolicy(ctx, principal.ID, policy)
	require.NoError(t, err)
	resp = h.request(http.MethodGet, base+"&cursor="+url.QueryEscape(otherPage.NextCursor), "", bearer(other))
	require.Equal(t, 400, resp.StatusCode)
	resp.Body.Close()
}

func TestIntegrationFeedingSummaryBoundDoesNotClaimComplete(t *testing.T) {
	h, token, put := feedingFixture(t)
	for i := 0; i < 1001; i++ {
		put("child", "meal", "milk", h.clock.Now().Add(-time.Duration(i)*time.Second), []domain.FamilyMeasurement{{Metric: "formula", Value: 1, Unit: "ml"}})
	}
	summary := decode[integration.Response[integration.FeedingSummary]](t, h.request(http.MethodGet, "/api/v1/integrations/feedings/summary?member_id=child", "", bearer(token))).Data
	require.Equal(t, 1000, summary.RecordCount)
	require.True(t, summary.Coverage.RecordsTruncated)
	require.Equal(t, "unknown", summary.Coverage.Completeness)
	require.Contains(t, summary.Coverage.Reasons, "scan_limit")
	require.Equal(t, "1000", summary.Totals[0].Value)
}

func TestIntegrationFeedingMilkSummaryIncludesExplicitMixedAndMissing(t *testing.T) {
	h, token, put := feedingFixture(t)
	amount := func(metric string, value float64, unit string) domain.FamilyMeasurement {
		return domain.FamilyMeasurement{Metric: metric, Value: value, Unit: unit}
	}
	mixed := put("child", "meal", "Mixed meal", h.clock.Now(), []domain.FamilyMeasurement{amount("formula", 60.1, "ml"), amount("solid_food_weight", 30, "g")})
	put("child", "meal", "milk", h.clock.Now(), nil)
	put("child", "meal", "milk", h.clock.Now(), []domain.FamilyMeasurement{amount("milk_volume", 90, "ml"), amount("formula", 90, "ml")})
	put("child", "meal", "milk", h.clock.Now(), []domain.FamilyMeasurement{amount("formula", 0.2, "ml")})
	list := decode[integration.Response[integration.FeedingList]](t, h.request(http.MethodGet, "/api/v1/integrations/feedings?member_id=child&kind=milk", "", bearer(token))).Data
	require.Len(t, list.Items, 4)
	found := false
	for _, item := range list.Items {
		if item.ID == mixed.ID {
			found = true
			require.Equal(t, "mixed", item.Kind)
		}
	}
	require.True(t, found)
	result := decode[integration.Response[integration.FeedingSummary]](t, h.request(http.MethodGet, "/api/v1/integrations/feedings/summary?member_id=child&kind=milk", "", bearer(token))).Data
	require.Equal(t, 4, result.RecordCount)
	require.Equal(t, 1, result.CountsByKind["mixed"])
	require.NotNil(t, result.MilkVolumeML)
	require.Equal(t, "60.3", *result.MilkVolumeML)
	require.Equal(t, 2, result.MilkRecordsWithAmount)
	require.Equal(t, 1, result.MilkRecordsWithoutAmount)
	require.Equal(t, 1, result.MilkRecordsAmbiguousAmount)
	require.Equal(t, 1, result.MilkAmountExclusions["overlapping_measurements"])
	require.Equal(t, "recorded_amount_not_verified_intake", result.MilkVolumeBasis)
}
