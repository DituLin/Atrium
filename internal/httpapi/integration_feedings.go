package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
)

const feedingScanLimit = 1000

type feedingQuery struct {
	member, day, kind string
	limit             int
	from, until       time.Time
	cursor            integrationCursor
}

func (a *API) parseFeedingQuery(r *http.Request, summary bool) (feedingQuery, error) {
	out := feedingQuery{kind: "all", limit: 20}
	q := r.URL.Query()
	for key, values := range q {
		if len(values) != 1 {
			return out, domain.Errorf(domain.CodeInvalidRequest, "duplicate feeding query field")
		}
		switch key {
		case "member_id", "date", "kind":
		case "limit", "order", "cursor":
			if summary {
				return out, domain.Errorf(domain.CodeInvalidRequest, "unsupported summary query field")
			}
		default:
			return out, domain.Errorf(domain.CodeInvalidRequest, "unknown feeding query field")
		}
	}
	p := auth.FromContext(r.Context()).Integration
	out.member = q.Get("member_id")
	if !p.Policy.AllowsMember(out.member) {
		return out, domain.ErrNotFound
	}
	if a.deps.Home == nil {
		return out, domain.Errorf(domain.CodeInternal, "home timezone unavailable")
	}
	out.day = q.Get("date")
	if summary && out.day == "" {
		out.day = "today"
	}
	now := a.now().In(a.deps.Home.Location())
	switch out.day {
	case "today":
		out.day = now.Format("2006-01-02")
	case "yesterday":
		out.day = now.AddDate(0, 0, -1).Format("2006-01-02")
	}
	if out.day != "" {
		day, err := time.ParseInLocation("2006-01-02", out.day, a.deps.Home.Location())
		if err != nil || day.Year() < 1900 || day.Year() > 2200 {
			return out, domain.Errorf(domain.CodeInvalidRequest, "date must be today, yesterday or YYYY-MM-DD")
		}
		out.from = day
		out.until = day.AddDate(0, 0, 1)
	}
	if q.Get("kind") != "" {
		out.kind = q.Get("kind")
	}
	if !integration.FeedingKindValid(out.kind) {
		return out, domain.Errorf(domain.CodeInvalidRequest, "invalid feeding kind")
	}
	if order := q.Get("order"); order != "" && order != "newest" {
		return out, domain.Errorf(domain.CodeInvalidRequest, "order must be newest")
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			return out, domain.Errorf(domain.CodeInvalidRequest, "limit must be 1 to 100")
		}
		out.limit = n
	}
	// Signed cursor is scoped to the principal, policy version and resolved query.
	binding, _ := json.Marshal([]string{out.member, out.day, out.kind, a.deps.Home.Location().String()})
	cur, err := a.readIntegrationCursor(q.Get("cursor"), integrationCursor{Principal: p.ID, Version: p.PolicyVersion, Collection: domain.Collection("feedings"), Day: string(binding)})
	if err != nil {
		return out, err
	}
	if (cur.ID == "") != cur.Time.IsZero() {
		return out, domain.Errorf(domain.CodeInvalidRequest, "invalid feeding cursor")
	}
	out.cursor = cur
	return out, nil
}

func feedingCoverage(scanned int, truncated bool) integration.FeedingCoverage {
	reasons := []string{"recording_completeness_unknown", "archives_not_included"}
	if truncated {
		reasons = append(reasons, "scan_limit")
	}
	return integration.FeedingCoverage{Sources: []string{"family_records"}, Completeness: "unknown", RecordsScanned: scanned, RecordsTruncated: truncated, Reasons: reasons}
}

func (a *API) integrationFeedings(w http.ResponseWriter, r *http.Request) {
	q, err := a.parseFeedingQuery(r, false)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	rows, err := a.deps.DB.FamilyRecords().CurrentFeedingCandidates(r.Context(), q.member, q.from, q.until, q.cursor.Time, q.cursor.ID, feedingScanLimit+1)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	out := integration.FeedingList{MemberID: q.member, Date: q.day, Timezone: a.deps.Home.Location().String(), Kind: q.kind, Order: "newest", Items: []integration.Feeding{}}
	scanned := 0
	for _, row := range rows {
		if scanned == feedingScanLimit || len(out.Items) == q.limit {
			break
		}
		scanned++
		q.cursor.ID = row.ID
		q.cursor.Time = row.OccurredAt
		item, ok := integration.ProjectFeeding(row)
		if ok && integration.FeedingMatchesKind(item, q.kind) {
			out.Items = append(out.Items, item)
		}
	}
	more := scanned < len(rows)
	out.Coverage = feedingCoverage(scanned, more && scanned == feedingScanLimit)
	if more {
		out.NextCursor = a.signIntegrationCursor(q.cursor)
		out.Coverage.Reasons = append(out.Coverage.Reasons, "more_records_available")
	}
	replyFeeding(a, w, r, out)
}

func (a *API) integrationFeedingSummary(w http.ResponseWriter, r *http.Request) {
	q, err := a.parseFeedingQuery(r, true)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	rows, err := a.deps.DB.FamilyRecords().CurrentFeedingCandidates(r.Context(), q.member, q.from, q.until, time.Time{}, "", feedingScanLimit+1)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	truncated := len(rows) > feedingScanLimit
	if truncated {
		rows = rows[:feedingScanLimit]
	}
	items := []integration.Feeding{}
	for _, row := range rows {
		item, ok := integration.ProjectFeeding(row)
		if ok && integration.FeedingMatchesKind(item, q.kind) {
			items = append(items, item)
		}
	}
	counts, totals, invalid := integration.SummarizeFeedings(items)
	out := integration.FeedingSummary{MilkAmountSummary: integration.SummarizeMilkAmounts(items), MemberID: q.member, Date: q.day, Timezone: a.deps.Home.Location().String(), Kind: q.kind, RecordCount: len(items), CountsByKind: counts, Totals: totals, Coverage: feedingCoverage(len(rows), truncated)}
	if len(items) > 0 {
		out.Latest = &items[0]
	}
	if invalid {
		out.Coverage.Reasons = append(out.Coverage.Reasons, "invalid_amount_excluded")
	}
	replyFeeding(a, w, r, out)
}

// Keep successful results below the CLI's 256 KiB envelope limit. A result
// cannot silently omit measurement groups just to fit the transport budget.
func replyFeeding[T any](a *API, w http.ResponseWriter, r *http.Request, data T) {
	raw, err := json.Marshal(data)
	if err != nil {
		WriteError(w, r, domain.Errorf(domain.CodeInternal, "invalid feeding result"))
		return
	}
	if len(raw) > 240<<10 {
		WriteError(w, r, domain.Errorf(domain.CodeConflict, "feeding result exceeds limit; narrow the query or page size"))
		return
	}
	integrationReply(a, w, data)
}
