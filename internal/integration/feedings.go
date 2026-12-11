package integration

import (
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/domain"
)

// Feeding is a conservative projection of one current canonical family record.
// Equal values or timestamps do not establish duplicate identity.
type Feeding struct {
	ID           string                     `json:"id"`
	MemberID     string                     `json:"member_id"`
	OccurredAt   time.Time                  `json:"occurred_at"`
	Kind         string                     `json:"kind"`
	Title        string                     `json:"title"`
	Measurements []domain.FamilyMeasurement `json:"measurements"`
	Source       string                     `json:"source"`
}

// FeedingCoverage describes stored-record coverage without asserting complete real-world intake.
type FeedingCoverage struct {
	Sources          []string `json:"sources"`
	ArchivesIncluded bool     `json:"archives_included"`
	Completeness     string   `json:"completeness"`
	RecordsScanned   int      `json:"records_scanned"`
	RecordsTruncated bool     `json:"records_truncated"`
	Reasons          []string `json:"reasons"`
}

// FeedingList contains a scoped page ordered by recorded occurrence time.
type FeedingList struct {
	MemberID   string          `json:"member_id"`
	Date       string          `json:"date,omitempty"`
	Timezone   string          `json:"timezone"`
	Kind       string          `json:"kind"`
	Order      string          `json:"order"`
	Items      []Feeding       `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
	Coverage   FeedingCoverage `json:"coverage"`
}

// FeedingTotal preserves one original measurement and unit group as an exact decimal sum.
type FeedingTotal struct {
	Metric       string `json:"metric"`
	Unit         string `json:"unit"`
	Value        string `json:"value"`
	Measurements int    `json:"measurements"`
}

// FeedingSummary summarizes bounded current records for a household calendar day.
type FeedingSummary struct {
	MilkAmountSummary
	MemberID     string          `json:"member_id"`
	Date         string          `json:"date"`
	Timezone     string          `json:"timezone"`
	Kind         string          `json:"kind"`
	RecordCount  int             `json:"record_count"`
	CountsByKind map[string]int  `json:"counts_by_kind"`
	Totals       []FeedingTotal  `json:"totals"`
	Latest       *Feeding        `json:"latest"`
	Coverage     FeedingCoverage `json:"coverage"`
}

// FeedingKindValid reports whether a public feeding filter is supported.
func FeedingKindValid(kind string) bool {
	switch kind {
	case "all", "milk", "solid", "mixed", "unknown":
		return true
	}
	return false
}

func feedingMetricKind(metric string) string {
	switch strings.ToLower(strings.TrimSpace(metric)) {
	case "formula", "breastmilk", "breast_milk", "milk_volume", "feeding_volume":
		return "milk"
	case "solid_food", "solid_food_weight", "solid_food_volume":
		return "solid"
	}
	return ""
}

func feedingTitleKind(title string) string {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "milk", "formula", "breastmilk", "breast milk", "喂奶", "奶量", "配方奶", "母乳":
		return "milk"
	case "solid food", "solids", "辅食":
		return "solid"
	}
	return ""
}

// ProjectFeeding deliberately does not infer milk from volume, free text, or
// category growth/health. Notes and unrelated health measurements are omitted.
func ProjectFeeding(r domain.FamilyRecord) (Feeding, bool) {
	out := Feeding{ID: r.ID, MemberID: r.MemberID, OccurredAt: r.OccurredAt, Title: r.Title, Source: "family_records", Measurements: []domain.FamilyMeasurement{}}
	if r.Retracted || r.SupersededBy != "" {
		return out, false
	}
	kinds := map[string]bool{}
	titleKind := feedingTitleKind(r.Title)
	if titleKind != "" {
		kinds[titleKind] = true
	}
	for _, m := range r.Measurements {
		kind := feedingMetricKind(m.Metric)
		if kind == "" && strings.EqualFold(m.Metric, "volume") {
			kind = titleKind
		}
		if kind != "" {
			kinds[kind] = true
			out.Measurements = append(out.Measurements, m)
		}
	}
	if len(kinds) == 0 && r.Category != "meal" {
		return out, false
	}
	out.Kind = "unknown"
	for kind := range kinds {
		out.Kind = kind
	}
	if len(kinds) > 1 {
		out.Kind = "mixed"
	}
	return out, true
}

// SummarizeFeedings reports record counts, not an inferred count of real meals.
// Keep metrics and units separate: total volume may overlap component metrics.
func SummarizeFeedings(items []Feeding) (map[string]int, []FeedingTotal, bool) {
	type sum struct {
		v        *big.Rat
		scale, n int
	}
	sums := map[[2]string]*sum{}
	counts := map[string]int{}
	invalid := false
	for _, item := range items {
		counts[item.Kind]++
		for _, m := range item.Measurements {
			if m.Value < 0 || math.IsNaN(m.Value) || math.IsInf(m.Value, 0) {
				invalid = true
				continue
			}
			raw := strconv.FormatFloat(m.Value, 'f', -1, 64)
			value, ok := new(big.Rat).SetString(raw)
			if !ok {
				invalid = true
				continue
			}
			scale := 0
			if at := strings.IndexByte(raw, '.'); at >= 0 {
				scale = len(raw) - at - 1
			}
			key := [2]string{m.Metric, m.Unit}
			s := sums[key]
			if s == nil {
				s = &sum{v: new(big.Rat)}
				sums[key] = s
			}
			s.v.Add(s.v, value)
			s.n++
			if scale > s.scale {
				s.scale = scale
			}
		}
	}
	totals := []FeedingTotal{}
	for key, s := range sums {
		totals = append(totals, FeedingTotal{Metric: key[0], Unit: key[1], Value: s.v.FloatString(s.scale), Measurements: s.n})
	}
	sort.Slice(totals, func(i, j int) bool {
		if totals[i].Metric == totals[j].Metric {
			return totals[i].Unit < totals[j].Unit
		}
		return totals[i].Metric < totals[j].Metric
	})
	return counts, totals, invalid
}

// MilkAmountSummary describes recorded milk amounts, never verified intake.
// A missing total is null; zero is emitted only for an explicit recorded zero.
type MilkAmountSummary struct {
	MilkVolumeML               *string        `json:"milk_volume_ml"`
	MilkRecordsWithAmount      int            `json:"milk_records_with_amount"`
	MilkRecordsWithoutAmount   int            `json:"milk_records_without_amount"`
	MilkRecordsAmbiguousAmount int            `json:"milk_records_ambiguous_amount"`
	MilkVolumeBasis            string         `json:"milk_volume_basis"`
	MilkAmountExclusions       map[string]int `json:"milk_amount_exclusions"`
}

// FeedingMatchesKind preserves mixed metadata while allowing an explicitly
// milk-typed measurement to answer a milk query. A title alone is insufficient
// to attribute part of a mixed meal to milk.
func FeedingMatchesKind(item Feeding, kind string) bool {
	if kind == "all" || item.Kind == kind {
		return true
	}
	if kind == "milk" && item.Kind == "mixed" {
		for _, m := range item.Measurements {
			if feedingMetricKind(m.Metric) == "milk" {
				return true
			}
		}
	}
	return false
}

// SummarizeMilkAmounts counts unique comparable amounts and explicit exclusions.
func SummarizeMilkAmounts(items []Feeding) MilkAmountSummary {
	out := MilkAmountSummary{MilkVolumeBasis: "recorded_amount_not_verified_intake", MilkAmountExclusions: map[string]int{}}
	accepted := []Feeding{}
	for _, item := range items {
		if !FeedingMatchesKind(item, "milk") {
			continue
		}
		measurements := []domain.FamilyMeasurement{}
		for _, m := range item.Measurements {
			if feedingMetricKind(m.Metric) == "milk" || (strings.EqualFold(m.Metric, "volume") && feedingTitleKind(item.Title) == "milk") {
				measurements = append(measurements, m)
			}
		}
		if len(measurements) == 0 {
			out.MilkRecordsWithoutAmount++
			continue
		}
		// No unproven precedence between totals and components, even if equal.
		reason := ""
		if len(measurements) > 1 {
			reason = "overlapping_measurements"
		} else {
			m := measurements[0]
			if !strings.EqualFold(strings.TrimSpace(m.Unit), "ml") {
				reason = "unsupported_unit"
			} else if m.Value < 0 || math.IsNaN(m.Value) || math.IsInf(m.Value, 0) {
				reason = "invalid_amount"
			}
		}
		if reason != "" {
			out.MilkRecordsAmbiguousAmount++
			out.MilkAmountExclusions[reason]++
			continue
		}
		out.MilkRecordsWithAmount++
		accepted = append(accepted, Feeding{Kind: "milk", Measurements: []domain.FamilyMeasurement{{Metric: "milk", Value: measurements[0].Value, Unit: "ml"}}})
	}
	_, totals, _ := SummarizeFeedings(accepted)
	if len(totals) == 1 {
		out.MilkVolumeML = &totals[0].Value
	}
	return out
}
