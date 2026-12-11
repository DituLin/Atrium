package integration

import (
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestProjectFeedingConservativeSemantics(t *testing.T) {
	for _, tc := range []struct {
		title, category, metric, kind string
		included                      bool
	}{
		{"Medicine", "health", "volume", "", false},
		{"Water", "meal", "volume", "unknown", true},
		{"milk", "meal", "volume", "milk", true},
		{"no milk today", "health", "volume", "", false},
		{"observation", "health", "formula", "milk", true},
		{"observation", "growth", "breast_milk", "milk", true},
		{"辅食", "meal", "solid_food_weight", "solid", true},
	} {
		t.Run(tc.title+tc.metric, func(t *testing.T) {
			r := domain.FamilyRecord{FamilyRecordInput: domain.FamilyRecordInput{Title: tc.title, Category: tc.category, Notes: "private unrelated note", Measurements: []domain.FamilyMeasurement{{Metric: tc.metric, Value: 10, Unit: "ml"}, {Metric: "height", Value: 70, Unit: "cm"}}}}
			got, ok := ProjectFeeding(r)
			require.Equal(t, tc.included, ok)
			if ok {
				require.Equal(t, tc.kind, got.Kind)
				for _, m := range got.Measurements {
					require.NotEqual(t, "height", m.Metric)
				}
				if got.Kind == "unknown" {
					require.Empty(t, got.Measurements)
				}
			}
			r.Retracted = true
			_, ok = ProjectFeeding(r)
			require.False(t, ok)
			r.Retracted = false
			r.SupersededBy = "new"
			_, ok = ProjectFeeding(r)
			require.False(t, ok)
		})
	}
	mixed, ok := ProjectFeeding(domain.FamilyRecord{FamilyRecordInput: domain.FamilyRecordInput{Category: "meal", Measurements: []domain.FamilyMeasurement{{Metric: "formula", Value: 20, Unit: "ml"}, {Metric: "solid_food_weight", Value: 10, Unit: "g"}}}})
	require.True(t, ok)
	require.Equal(t, "mixed", mixed.Kind)
}

func TestFeedingSummaryExactSeparateAmounts(t *testing.T) {
	counts, totals, invalid := SummarizeFeedings([]Feeding{
		{Kind: "milk", Measurements: []domain.FamilyMeasurement{{Metric: "formula", Value: 0.1, Unit: "ml"}, {Metric: "volume", Value: 0.1, Unit: "ml"}}},
		{Kind: "milk", Measurements: []domain.FamilyMeasurement{{Metric: "formula", Value: 0.2, Unit: "ml"}, {Metric: "formula", Value: 1, Unit: "oz"}, {Metric: "breastmilk", Value: -1, Unit: "ml"}}},
	})
	require.Equal(t, 2, counts["milk"])
	require.True(t, invalid)
	require.Equal(t, []FeedingTotal{{Metric: "formula", Unit: "ml", Value: "0.3", Measurements: 2}, {Metric: "formula", Unit: "oz", Value: "1", Measurements: 1}, {Metric: "volume", Unit: "ml", Value: "0.1", Measurements: 1}}, totals)
}

func TestMilkAmountsUniqueRecordedQuantityAndNull(t *testing.T) {
	record := func(title string, ms ...domain.FamilyMeasurement) Feeding {
		v, ok := ProjectFeeding(domain.FamilyRecord{FamilyRecordInput: domain.FamilyRecordInput{Title: title, Category: "meal", Measurements: ms}})
		require.True(t, ok)
		return v
	}
	measure := func(metric string, v float64, unit string) domain.FamilyMeasurement {
		return domain.FamilyMeasurement{Metric: metric, Value: v, Unit: unit}
	}
	mixed := record("Mixed meal", measure("formula", 20.1, "mL"), measure("solid_food_weight", 30, "g"))
	require.Equal(t, "mixed", mixed.Kind)
	require.True(t, FeedingMatchesKind(mixed, "milk"))
	// Mixed food with only a milk title has no explicitly milk-typed measure.
	require.False(t, FeedingMatchesKind(record("milk", measure("solid_food_weight", 30, "g")), "milk"))
	out := SummarizeMilkAmounts([]Feeding{
		mixed, record("milk", measure("volume", 0.2, "ml")), record("milk"),
		record("milk", measure("milk_volume", 60, "ml"), measure("formula", 60, "ml")),
		record("milk", measure("formula", 2, "oz")), record("milk", measure("formula", -1, "ml")),
	})
	require.NotNil(t, out.MilkVolumeML)
	require.Equal(t, "20.3", *out.MilkVolumeML)
	require.Equal(t, 2, out.MilkRecordsWithAmount)
	require.Equal(t, 1, out.MilkRecordsWithoutAmount)
	require.Equal(t, 3, out.MilkRecordsAmbiguousAmount)
	require.Equal(t, map[string]int{"overlapping_measurements": 1, "unsupported_unit": 1, "invalid_amount": 1}, out.MilkAmountExclusions)
	require.Equal(t, "recorded_amount_not_verified_intake", out.MilkVolumeBasis)
	none := SummarizeMilkAmounts([]Feeding{record("milk")})
	require.Nil(t, none.MilkVolumeML)
	require.Equal(t, 1, none.MilkRecordsWithoutAmount)
	zero := SummarizeMilkAmounts([]Feeding{record("milk", measure("formula", 0, "ml"))})
	require.NotNil(t, zero.MilkVolumeML)
	require.Equal(t, "0", *zero.MilkVolumeML)
}
