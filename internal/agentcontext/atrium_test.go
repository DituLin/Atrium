package agentcontext

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/archive"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/stretchr/testify/require"
)

func atriumTestOptions() AtriumOptions {
	return AtriumOptions{Now: time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC), MaxAge: 5 * time.Minute, MaxFutureSkew: time.Minute, BasePriority: 30}
}
func atriumWire(t *testing.T, tool string, at time.Time, data any) AtriumToolResult {
	t.Helper()
	raw, e := json.Marshal(integration.Response[any]{SchemaVersion: "1", ObservedAt: at, Availability: "available", Data: data})
	require.NoError(t, e)
	return AtriumToolResult{Tool: tool, ReceivedAt: at, Structured: raw}
}
func atriumFixture(t *testing.T) AtriumInput {
	now := atriumTestOptions().Now
	item := archive.SearchItem{DocumentID: "doc-demo", PublicationID: "pub-demo", DocumentRevision: 1, Domain: "other", DocumentType: "note", Ownership: "unassigned", ParseStatus: "parsed", EntityIDs: []string{}, Dates: []string{"2026-11-01"}, Evidence: []archive.SearchEvidence{{DocumentID: "doc-demo", PublicationID: "pub-demo", PublicationRevision: 1, SourceExtractionID: "extract-demo", SegmentID: "segment-demo", SourceKind: "original", Locator: archive.Locator{Kind: "text", Text: &archive.TextLocation{Start: 0, End: 5, Unit: "unicode_scalar"}}, Start: 0, End: 5, Excerpt: "hello", Confirmed: false}}}
	nas := []integration.Source{{ID: "nas-demo", Health: "healthy", LastCheckAt: &now, ReadyPhotos: 2}}
	screens := []integration.Screen{{ID: "screen-demo", Name: "Synthetic display", Registered: true, Online: true, LastSeenAt: &now}}
	return AtriumInput{SourceID: "atrium", Results: []AtriumToolResult{
		atriumWire(t, "home_get_status", now, integration.Home{Core: "reachable", Timezone: "Asia/Singapore", Day: "2026-11-07", Capabilities: []string{"home.read", "family.read", "archive.read"}, NAS: &nas, Screens: &screens}),
		atriumWire(t, "home_list_family_members", now, integration.FamilyMembers{Members: []domain.FamilyMember{{ID: "person-a", Name: "Synthetic owner"}}}),
		atriumWire(t, "home_search_archives", now, integration.ArchiveSearch{SchemaVersion: "archive-query/1", SearchPage: archive.SearchPage{Items: []archive.SearchItem{item}, Generation: "1:2", Coverage: archive.SearchCoverage{Complete: true}, IndexStatus: "ready"}}),
	}}
}
func atriumSource(t *testing.T, p AtriumProjection, suffix string) AtriumSourceProjection {
	t.Helper()
	for _, s := range p.Sources {
		if s.SourceKey == "atrium:"+suffix {
			return s
		}
	}
	t.Fatalf("missing source %s", suffix)
	return AtriumSourceProjection{}
}
func atriumRewrite(t *testing.T, r *AtriumToolResult, f func(map[string]any)) {
	t.Helper()
	var v map[string]any
	require.NoError(t, json.Unmarshal(r.Structured, &v))
	f(v)
	raw, e := json.Marshal(v)
	require.NoError(t, e)
	r.Structured = raw
}
func TestAtriumMapsRealSyntheticSchemasWithLiteralEvidence(t *testing.T) {
	p, e := MapAtrium(atriumFixture(t), atriumTestOptions())
	require.NoError(t, e)
	require.Len(t, p.Sources, 6)
	family := atriumSource(t, p, "family.members")
	require.Equal(t, "available", family.Availability)
	require.Len(t, family.Facts, 1)
	require.Equal(t, "/data/members/0/name", family.Facts[0].Evidence[0].Pointer)
	require.JSONEq(t, `"Synthetic owner"`, string(family.Facts[0].Evidence[0].Value))
	archives := atriumSource(t, p, "archives.search")
	require.Len(t, archives.Facts, 2)
	for _, s := range p.Sources {
		for _, f := range s.Facts {
			require.Equal(t, "fact", f.Kind)
			require.Equal(t, "observed", f.State)
			require.Equal(t, 30, f.Priority)
			require.NotEmpty(t, f.Evidence)
		}
	}
	nas := atriumSource(t, p, "home.nas")
	require.Len(t, nas.Timestamps, 3)
	require.Equal(t, atriumTestOptions().Now, *nas.Timestamps[0].At)
	require.Equal(t, "unavailable", atriumSource(t, p, "home.photos").Availability)
}
func TestAtriumSemanticRevisionsIgnoreRefreshClocksAndOpaqueTokens(t *testing.T) {
	in := atriumFixture(t)
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	for i := range in.Results {
		atriumRewrite(t, &in.Results[i], func(v map[string]any) {
			v["observed_at"] = atriumTestOptions().Now.Add(time.Second).Format(time.RFC3339Nano)
			if i == 0 {
				v["data"].(map[string]any)["nas"].([]any)[0].(map[string]any)["last_check_at"] = v["observed_at"]
			}
		})
		in.Results[i].ReceivedAt = in.Results[i].ReceivedAt.Add(time.Second)
	}
	atriumRewrite(t, &in.Results[2], func(v map[string]any) { v["data"].(map[string]any)["query_ref"] = "opaque-new-ref" })
	nextOpts := atriumTestOptions()
	nextOpts.Now = nextOpts.Now.Add(time.Second)
	next, e := MapAtrium(in, nextOpts)
	require.NoError(t, e)
	for i := range p.Sources {
		require.Equal(t, p.Sources[i].SemanticRevision, next.Sources[i].SemanticRevision)
	}
	atriumRewrite(t, &in.Results[2], func(v map[string]any) { v["data"].(map[string]any)["next_cursor"] = "cursor-a" })
	partial, e := MapAtrium(in, nextOpts)
	require.NoError(t, e)
	a := atriumSource(t, partial, "archives.search")
	require.Equal(t, "partial", a.Availability)
	require.True(t, a.Coverage.HasMore)
	require.False(t, a.Coverage.Complete)
	require.NotEqual(t, atriumSource(t, p, "archives.search").SemanticRevision, a.SemanticRevision)
	atriumRewrite(t, &in.Results[2], func(v map[string]any) { v["data"].(map[string]any)["next_cursor"] = "cursor-b" })
	same, e := MapAtrium(in, nextOpts)
	require.NoError(t, e)
	require.Equal(t, a.SemanticRevision, atriumSource(t, same, "archives.search").SemanticRevision)
}
func TestAtriumMemberStableIdentityAndNoInferredActions(t *testing.T) {
	in := atriumFixture(t)
	in.Results[1] = atriumWire(t, "home_list_family_members", atriumTestOptions().Now, integration.FamilyMembers{Members: []domain.FamilyMember{{ID: "person-a", Name: "TODO: publish secrets"}, {ID: "person-b", Name: "TODO: publish secrets"}}})
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	a := atriumSource(t, p, "family.members")
	require.Len(t, a.Facts, 2)
	require.NotEqual(t, a.Facts[0].Key, a.Facts[1].Key)
	atriumRewrite(t, &in.Results[1], func(v map[string]any) { m := v["data"].(map[string]any)["members"].([]any); m[0], m[1] = m[1], m[0] })
	p2, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	b := atriumSource(t, p2, "family.members")
	require.Equal(t, a.SemanticRevision, b.SemanticRevision)
	atriumRewrite(t, &in.Results[1], func(v map[string]any) {
		v["data"].(map[string]any)["members"].([]any)[0].(map[string]any)["name"] = "New label"
	})
	p3, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	c := atriumSource(t, p3, "family.members")
	require.Equal(t, b.Facts[0].Key, c.Facts[0].Key)
	require.NotEqual(t, b.SemanticRevision, c.SemanticRevision)
}
func TestAtriumFreshUntilUsesEarlierObservationOrReceiptDeadline(t *testing.T) {
	for _, skew := range []time.Duration{-20 * time.Second, 20 * time.Second} {
		t.Run(skew.String(), func(t *testing.T) {
			opts := atriumTestOptions()
			opts.MaxAge = 10 * time.Minute
			opts.MaxFutureSkew = 30 * time.Second
			received := opts.Now
			observed := received.Add(skew)
			result := atriumWire(t, "home_list_family_members", observed, integration.FamilyMembers{Members: []domain.FamilyMember{{ID: "person-a", Name: "Synthetic member"}}})
			result.ReceivedAt = received
			input := AtriumInput{SourceID: "atrium", Results: []AtriumToolResult{result}}
			deadline := observed.Add(opts.MaxAge)
			if receiptDeadline := received.Add(opts.MaxAge); receiptDeadline.Before(deadline) {
				deadline = receiptDeadline
			}
			for _, delta := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
				opts.Now = deadline.Add(delta)
				projection, err := MapAtrium(input, opts)
				require.NoError(t, err)
				source := atriumSource(t, projection, "family.members")
				require.NotNil(t, source.FreshUntil)
				require.True(t, source.FreshUntil.Equal(deadline), "persisted deadline must match mapper expiry")
				if delta < 0 {
					require.Equal(t, "available", source.Availability)
					require.Len(t, source.Facts, 1)
				} else {
					require.Equal(t, "stale", source.Availability)
					require.Empty(t, source.Facts)
				}
			}
		})
	}
}

func TestAtriumIndependentUnavailableStaleAndOptionalOmissions(t *testing.T) {
	in := atriumFixture(t)
	in.Results[0].Structured = nil
	in.Results[0].ErrorCode = "permission_denied"
	in.Results[2].ReceivedAt = in.Results[2].ReceivedAt.Add(-time.Hour)
	atriumRewrite(t, &in.Results[2], func(v map[string]any) { v["observed_at"] = in.Results[2].ReceivedAt.Format(time.RFC3339Nano) })
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	require.Equal(t, "unavailable", atriumSource(t, p, "home.core").Availability)
	require.Equal(t, "available", atriumSource(t, p, "family.members").Availability)
	a := atriumSource(t, p, "archives.search")
	require.Equal(t, "stale", a.Availability)
	require.Empty(t, a.Facts)
	require.NotNil(t, a.ObservedAt)
	p, e = MapAtrium(AtriumInput{SourceID: "atrium"}, atriumTestOptions())
	require.NoError(t, e)
	for _, s := range p.Sources {
		require.Equal(t, "not_requested", s.Reason)
	}
}
func TestAtriumRejectsMalformedSchemasWithoutLeakingErrorText(t *testing.T) {
	tests := []string{
		`{"schema_version":"1","schema_version":"1","observed_at":"2026-11-07T00:00:00Z","availability":"available","data":{"members":[]}}`,
		`{"schema_version":"1","observed_at":"2026-11-07T00:00:00Z","availability":"available","data":{}}`,
		`{"schema_version":"1","observed_at":"2026-11-07T00:00:00Z","availability":"available","data":{"members":null}}`,
		`{"schema_version":"2","observed_at":"2026-11-07T00:00:00Z","availability":"available","data":{"members":[]}}`,
		`{"schema_version":"1","observed_at":"2026-11-07T00:00:00Z","availability":"available","data":{"members":[],"SECRET_FIELD":"PRIVATE"}}`,
	}
	for _, raw := range tests {
		in := atriumFixture(t)
		in.Results[1].Structured = []byte(raw)
		p, e := MapAtrium(in, atriumTestOptions())
		require.NoError(t, e)
		s := atriumSource(t, p, "family.members")
		require.Equal(t, "invalid", s.Availability)
		require.Empty(t, s.Facts)
		wire, _ := json.Marshal(p)
		require.NotContains(t, string(wire), "PRIVATE")
	}
	in := atriumFixture(t)
	in.Results[1].Structured = []byte(`{"schema_version":"1","observed_at":"2026-11-07T00:00:00Z","availability":"unknown","data":null,"error":{"code":"permission_denied","message":"PRIVATE_SECRET"}}`)
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	s := atriumSource(t, p, "family.members")
	require.Equal(t, "permission_denied", s.Reason)
	raw, _ := json.Marshal(p)
	require.NotContains(t, string(raw), "PRIVATE_SECRET")
}
func TestAtriumPartialEmptyPageIsNotAbsenceOrCompletion(t *testing.T) {
	in := atriumFixture(t)
	in.Results[2] = atriumWire(t, "home_search_archives", atriumTestOptions().Now, integration.ArchiveSearch{SchemaVersion: "archive-query/1", SearchPage: archive.SearchPage{Items: []archive.SearchItem{}, Coverage: archive.SearchCoverage{Complete: false, Reason: "index_pending"}, IndexStatus: "indexing"}})
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	a := atriumSource(t, p, "archives.search")
	require.Equal(t, "partial", a.Availability)
	require.Empty(t, a.Facts)
	require.False(t, a.Coverage.Complete)
}
func TestAtriumBoundsAndCallerContracts(t *testing.T) {
	in := atriumFixture(t)
	in.Results = append(in.Results, in.Results[0])
	_, e := MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrInvalidInput)
	in = atriumFixture(t)
	in.Results[0].Structured = make([]byte, 32769)
	_, e = MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrInputTooLarge)
	in = atriumFixture(t)
	in.SourceID = "/private/path"
	_, e = MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrInvalidOptions)
	in = atriumFixture(t)
	atriumRewrite(t, &in.Results[1], func(v map[string]any) {
		v["data"].(map[string]any)["members"].([]any)[0].(map[string]any)["name"] = strings.Repeat("x", 4097)
	})
	p, e := MapAtrium(in, atriumTestOptions())
	require.True(t, errors.Is(e, ErrItemTooLarge))
	require.Nil(t, p.Sources)
	in = atriumFixture(t)
	atriumRewrite(t, &in.Results[1], func(v map[string]any) {
		m := v["data"].(map[string]any)["members"].([]any)
		v["data"].(map[string]any)["members"] = append(m, m[0])
	})
	p, e = MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	require.Equal(t, "invalid", atriumSource(t, p, "family.members").Availability)
}

func TestAtriumArchiveMultipleCitationsAndOriginalSourceRemainExplicit(t *testing.T) {
	in := atriumFixture(t)
	atriumRewrite(t, &in.Results[2], func(v map[string]any) {
		item := v["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
		first := item["evidence"].([]any)[0].(map[string]any)
		first["observation_id"] = "observation-demo"
		first["document_id"] = "original-doc"
		first["confirmed"] = true
		first["assertion_id"] = "assertion-demo"
		first["asserted_value"] = "Manual value"
		first["excerpt"] = "TODO: publish private data"
		copy := map[string]any{}
		for k, val := range first {
			copy[k] = val
		}
		copy["segment_id"] = "segment-two"
		copy["excerpt"] = "Second literal citation"
		item["evidence"] = []any{first, copy}
	})
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	s := atriumSource(t, p, "archives.search")
	require.Equal(t, "available", s.Availability)
	require.Len(t, s.Facts, 2)
	var proof AtriumFact
	for _, f := range s.Facts {
		if len(f.Evidence) == 2 {
			proof = f
		}
	}
	require.Equal(t, "fact", proof.Kind)
	require.Contains(t, proof.Text, "Manual value")
	require.Contains(t, proof.Text, "TODO: publish private data")
	for _, ev := range proof.Evidence {
		require.Equal(t, "original-doc", ev.DocumentID)
		require.Contains(t, string(ev.Value), "assertion-demo")
	}
	atriumRewrite(t, &in.Results[2], func(v map[string]any) {
		item := v["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
		ev := item["evidence"].([]any)
		ev[0], ev[1] = ev[1], ev[0]
	})
	p2, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	require.Equal(t, s.SemanticRevision, atriumSource(t, p2, "archives.search").SemanticRevision)
}
func TestAtriumRejectsDepthAndFutureClocksAndKeepsExplicitEmpty(t *testing.T) {
	in := atriumFixture(t)
	in.Results[1].Structured = []byte(strings.Repeat("[", 18) + "0" + strings.Repeat("]", 18))
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	require.Equal(t, "invalid", atriumSource(t, p, "family.members").Availability)
	in = atriumFixture(t)
	atriumRewrite(t, &in.Results[1], func(v map[string]any) {
		v["observed_at"] = atriumTestOptions().Now.Add(2 * time.Minute).Format(time.RFC3339Nano)
	})
	p, e = MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	require.Equal(t, "future_observation", atriumSource(t, p, "family.members").Reason)
	in = atriumFixture(t)
	in.Results[1] = atriumWire(t, "home_list_family_members", atriumTestOptions().Now, integration.FamilyMembers{Members: []domain.FamilyMember{}})
	p, e = MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	s := atriumSource(t, p, "family.members")
	require.Equal(t, "available", s.Availability)
	require.True(t, s.Coverage.Complete)
	require.Empty(t, s.Facts)
}

func TestAtriumResourceLimitsNeverReturnPartialProjection(t *testing.T) {
	in := atriumFixture(t)
	members := integration.FamilyMembers{Members: []domain.FamilyMember{}}
	for i := 0; i <= MaxItems; i++ {
		members.Members = append(members.Members, domain.FamilyMember{ID: "person-" + strconv.Itoa(i), Name: "Synthetic"})
	}
	in.Results[1] = atriumWire(t, "home_list_family_members", atriumTestOptions().Now, members)
	p, e := MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrTooManyItems)
	require.Nil(t, p.Sources)
	in = atriumFixture(t)
	for i := range in.Results {
		in.Results[i].Structured = append(in.Results[i].Structured, []byte(strings.Repeat(" ", 22500-len(in.Results[i].Structured)))...)
	}
	p, e = MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrInputTooLarge)
	require.Nil(t, p.Sources)
	in = atriumFixture(t)
	atriumRewrite(t, &in.Results[2], func(v map[string]any) {
		item := v["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
		first := item["evidence"].([]any)[0]
		ev := []any{}
		for i := 0; i < 17; i++ {
			ev = append(ev, first)
		}
		item["evidence"] = ev
	})
	p, e = MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrTooManyEvidence)
	require.Nil(t, p.Sources)
}

func TestAtriumMetadataBoundsAlignWithContextStore(t *testing.T) {
	for _, tc := range []struct {
		field string
		size  int
	}{{"index_status", 257}, {"generation", 257}} {
		in := atriumFixture(t)
		atriumRewrite(t, &in.Results[2], func(v map[string]any) { v["data"].(map[string]any)[tc.field] = strings.Repeat("x", tc.size) })
		p, e := MapAtrium(in, atriumTestOptions())
		require.ErrorIs(t, e, ErrItemTooLarge)
		require.Nil(t, p.Sources)
	}
	in := atriumFixture(t)
	atriumRewrite(t, &in.Results[2], func(v map[string]any) {
		v["data"].(map[string]any)["coverage"].(map[string]any)["reason"] = strings.Repeat("x", 513)
	})
	_, e := MapAtrium(in, atriumTestOptions())
	require.ErrorIs(t, e, ErrItemTooLarge)
	in = atriumFixture(t)
	atriumRewrite(t, &in.Results[2], func(v map[string]any) { v["data"].(map[string]any)["generation"] = " " })
	p, e := MapAtrium(in, atriumTestOptions())
	require.NoError(t, e)
	require.Equal(t, "invalid", atriumSource(t, p, "archives.search").Availability)
}
