package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func observationStore(t *testing.T) (*Store, *time.Time, string) {
	t.Helper()
	s, now, path := setup(t)
	require.NoError(t, s.transact(context.Background(), func(tx *sql.Tx, _ time.Time) error { return ensureObservations(context.Background(), tx) }))
	return s, now, path
}
func observationInput(now time.Time, sequence int64) ObservationInput {
	return ObservationInput{InstanceID: strings.Repeat("a", 32), Sequence: sequence, ProcessStartedAt: now.Add(-time.Duration(sequence) * time.Minute), SampleStartedAt: now, MonotonicMS: sequence * 60000, Storage: StorageMeasurement{Bytes: 256, Files: 3, Complete: true}}
}
func TestObservationsRecordMetadataAndNoPrivatePayload(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	secret := "SYNTHETIC_PRIVATE_PAYLOAD_NOT_FOR_OBSERVATIONS"
	request := spec("read", "private-source")
	request.Title = secret
	request.Input = json.RawMessage(fmt.Sprintf(`{"secret":%q}`, secret))
	_, _, err := s.Enqueue(ctx, request)
	require.NoError(t, err)
	run, err := s.Claim(ctx, "private-worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: secret, Data: json.RawMessage(fmt.Sprintf(`{"private":%q}`, secret))}))
	_, _, err = s.Enqueue(ctx, spec("send", "pending"))
	require.NoError(t, err)
	request = spec("read", "lease")
	_, _, err = s.Enqueue(ctx, request)
	require.NoError(t, err)
	run, err = s.Claim(ctx, "worker", time.Second)
	require.NoError(t, err)
	require.NotNil(t, run)
	*now = now.Add(25 * time.Hour)
	got, err := s.RecordObservation(ctx, observationInput(*now, 1))
	require.NoError(t, err)
	require.Equal(t, int64(3), got.Counts.Tasks.Total)
	require.Equal(t, int64(1), got.Counts.Tasks.Succeeded)
	require.Equal(t, int64(1), got.Counts.ExpiredLeases)
	require.Equal(t, int64(1), got.Counts.ApprovalsExpired)
	require.Equal(t, int64(2), got.Counts.Runs.Total)
	require.Equal(t, int64(1), got.Counts.Runs.Succeeded)
	require.Zero(t, got.Counts.RunsLastHour)
	report, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	raw, err := json.Marshal(report)
	require.NoError(t, err)
	require.NotContains(t, string(raw), secret)
	require.NotContains(t, string(raw), run.LeaseToken)
	require.NotContains(t, string(raw), "private-worker")
	var body string
	require.NoError(t, s.db.QueryRow(`SELECT body FROM agent_observations`).Scan(&body))
	require.NotContains(t, body, secret)
	require.Equal(t, 1, report.SampleCount)
	require.Zero(t, report.SampledCoverageMS)
}
func TestObservationsFullHistoryCountsAndAllRunStates(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		for i := 0; i < 2105; i++ {
			status := []string{"running", "succeeded", "failed", "cancelled", "lease_expired"}[i%5]
			_, err := tx.Exec(`INSERT INTO agent_runs(id,body) VALUES(?,?)`, fmt.Sprint(i), encode(Run{ID: fmt.Sprint(i), Status: status, StartedAt: *now, Result: Result{Summary: "PRIVATE"}}))
			if err != nil {
				return err
			}
		}
		return nil
	}))
	got, err := s.RecordObservation(ctx, observationInput(*now, 1))
	require.NoError(t, err)
	require.Equal(t, int64(2105), got.Counts.Runs.Total)
	require.Equal(t, int64(2105), got.Counts.RunsLastHour)
	require.Equal(t, int64(421), got.Counts.Runs.Cancelled)
	require.Equal(t, int64(421), got.Counts.Runs.LeaseExpired)
}
func TestObservationsCoverageGapsClocksAndStorageFailures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		seq        int64
		wall, mono time.Duration
		instance   string
		covered    int64
		clock      bool
	}{
		{"normal", 2, time.Minute, time.Minute, "", 60000, false},
		{"tolerance-boundary", 2, 75 * time.Second, 70 * time.Second, "", 75000, false},
		{"missed-sequence", 3, time.Minute, time.Minute, "", 0, false},
		{"pause", 2, 76 * time.Second, 76 * time.Second, "", 0, false},
		{"clock-forward", 2, 70 * time.Second, 60 * time.Second, "", 0, true},
		{"clock-backward", 2, -time.Second, time.Minute, "", 0, true},
		{"monotonic-backward", 2, time.Minute, -time.Second, "", 0, true},
		{"zero-gap", 2, 0, time.Minute, "", 0, true},
		{"restart", 1, time.Minute, 0, strings.Repeat("b", 32), 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, now, _ := observationStore(t)
			ctx := context.Background()
			input := observationInput(*now, 1)
			_, err := s.RecordObservation(ctx, input)
			require.NoError(t, err)
			*now = now.Add(tc.wall)
			input.Sequence = tc.seq
			input.SampleStartedAt = *now
			input.MonotonicMS += tc.mono.Milliseconds()
			if tc.instance != "" {
				input.InstanceID = tc.instance
				input.ProcessStartedAt = *now
				input.MonotonicMS = 0
			}
			input.Storage = StorageMeasurement{Bytes: 10, Files: 1, ErrorCode: "storage_scan_timeout"}
			_, err = s.RecordObservation(ctx, input)
			require.NoError(t, err)
			r, err := s.ObservationReport(ctx)
			require.NoError(t, err)
			require.Equal(t, tc.covered, r.SampledCoverageMS)
			require.Equal(t, tc.covered, r.LongestSampledSegmentMS)
			require.Equal(t, 1, r.IncompleteStorageSamples)
			require.Equal(t, tc.clock, r.ClockAnomalies > 0)
			if tc.covered == 0 {
				require.Equal(t, 1, r.Discontinuities)
			} else {
				require.Zero(t, r.Discontinuities)
			}
		})
	}
}
func TestObservationsValidationIsAtomic(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*ObservationInput)
	}{
		{"id", func(v *ObservationInput) { v.InstanceID = "PRIVATE/token" }},
		{"uppercase", func(v *ObservationInput) { v.InstanceID = strings.Repeat("A", 32) }},
		{"sequence", func(v *ObservationInput) { v.Sequence = 0 }},
		{"mono", func(v *ObservationInput) { v.MonotonicMS = -1 }},
		{"started", func(v *ObservationInput) { v.ProcessStartedAt = time.Time{} }},
		{"sample", func(v *ObservationInput) { v.SampleStartedAt = time.Time{} }},
		{"bytes", func(v *ObservationInput) { v.Storage.Bytes = -1 }},
		{"files", func(v *ObservationInput) { v.Storage.Files = -1 }},
		{"error", func(v *ObservationInput) { v.Storage.Complete = false; v.Storage.ErrorCode = "PRIVATE/path/token" }},
		{"incomplete-no-error", func(v *ObservationInput) { v.Storage.Complete = false }},
		{"complete-error", func(v *ObservationInput) { v.Storage.ErrorCode = "storage_scan_failed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, now, _ := observationStore(t)
			v := observationInput(*now, 1)
			tc.change(&v)
			_, err := s.RecordObservation(context.Background(), v)
			require.ErrorIs(t, err, ErrInvalid)
			r, err := s.ObservationReport(context.Background())
			require.NoError(t, err)
			require.Zero(t, r.SampleCount)
		})
	}
}
func TestObservationsRestartDuplicateAndCancelledWrite(t *testing.T) {
	s, now, path := observationStore(t)
	ctx := context.Background()
	v := observationInput(*now, 1)
	_, err := s.RecordObservation(ctx, v)
	require.NoError(t, err)
	_, err = s.RecordObservation(ctx, v)
	require.ErrorIs(t, err, ErrConflict)
	changed := v
	changed.Sequence = 2
	changed.ProcessStartedAt = changed.ProcessStartedAt.Add(time.Second)
	_, err = s.RecordObservation(ctx, changed)
	require.ErrorIs(t, err, ErrConflict)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	v.Sequence = 2
	_, err = s.RecordObservation(cancelled, v)
	require.Error(t, err)
	require.NoError(t, s.Close())
	s, err = Open(path, s.opts)
	require.NoError(t, err)
	defer s.Close()
	*now = now.Add(time.Minute)
	v.Sequence = 3
	v.MonotonicMS += 60000
	v.SampleStartedAt = *now
	_, err = s.RecordObservation(ctx, v)
	require.NoError(t, err)
	r, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, r.SampleCount)
	require.Zero(t, r.SampledCoverageMS)
	require.Equal(t, 1, r.Discontinuities)
}
func TestObservationsRetentionAndEmptyReport(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	r, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Nil(t, r.Latest)
	require.Nil(t, r.LatestAgeMS)
	require.Zero(t, r.SampleCount)
	v := observationInput(*now, 1)
	_, err = s.RecordObservation(ctx, v)
	require.NoError(t, err)
	// Fixture inserts only observation metadata; exercise the real pruning transaction at the cap.
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		for i := 2; i <= 10081; i++ {
			o := Observation{ObservationInput: v, ObservedAt: *now}
			o.Sequence = int64(i)
			_, e := tx.Exec(`INSERT INTO agent_observations(instance_id,sequence,observed_ms,body) VALUES(?,?,?,?)`, v.InstanceID, i, now.UnixMilli(), encode(o))
			if e != nil {
				return e
			}
		}
		return nil
	}))
	v.Sequence = 10082
	_, err = s.RecordObservation(ctx, v)
	require.NoError(t, err)
	r, err = s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, 10080, r.SampleCount)
	require.True(t, r.Truncated)
	require.Equal(t, int64(2), r.PrunedByCount)
	*now = now.Add(7*24*time.Hour + time.Millisecond)
	r, err = s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Zero(t, r.SampleCount)
	require.Zero(t, r.PrunedByAge)
	require.Equal(t, int64(10080), r.OmittedExpired)
	require.True(t, r.Truncated)
	var stored int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_observations`).Scan(&stored))
	require.Equal(t, 10080, stored, "read-only report must not delete expired evidence")
	v.Sequence++
	v.SampleStartedAt = *now
	v.MonotonicMS += int64((7 * 24 * time.Hour).Milliseconds())
	_, err = s.RecordObservation(ctx, v)
	require.NoError(t, err)
	r, err = s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(10080), r.PrunedByAge)
	require.Zero(t, r.OmittedExpired)
	require.Equal(t, 1, r.SampleCount)
}
func TestObservationsNoExtrapolationAndNegativeLatestAge(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	v := observationInput(*now, 1)
	for i := int64(1); i <= 3; i++ {
		v.Sequence = i
		v.SampleStartedAt = *now
		v.MonotonicMS = i * 60000
		_, err := s.RecordObservation(ctx, v)
		require.NoError(t, err)
		*now = now.Add(time.Minute)
	}
	*now = now.Add(time.Hour)
	r, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(120000), r.SampledCoverageMS)
	require.Equal(t, int64(120000), r.LongestSampledSegmentMS)
	require.Equal(t, int64(3660000), *r.LatestAgeMS)
	*now = r.Latest.ObservedAt.Add(-time.Minute)
	r, err = s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(-60000), *r.LatestAgeMS)
	require.Positive(t, r.ClockAnomalies)
}

func TestObservationsFailedInsertCannotFabricateCoverage(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	v := observationInput(*now, 1)
	_, err := s.RecordObservation(ctx, v)
	require.NoError(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER observation_test_write_failure BEFORE INSERT ON agent_observations BEGIN SELECT RAISE(ABORT,'synthetic write failure'); END`)
	require.NoError(t, err)
	*now = now.Add(time.Minute)
	v.Sequence = 2
	v.SampleStartedAt = *now
	v.MonotonicMS += 60000
	got, err := s.RecordObservation(ctx, v)
	require.Error(t, err)
	require.Empty(t, got.InstanceID)
	_, err = s.db.Exec(`DROP TRIGGER observation_test_write_failure`)
	require.NoError(t, err)
	*now = now.Add(time.Minute)
	v.Sequence = 3
	v.SampleStartedAt = *now
	v.MonotonicMS += 60000
	_, err = s.RecordObservation(ctx, v)
	require.NoError(t, err)
	r, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, r.SampleCount)
	require.Zero(t, r.SampledCoverageMS)
	require.Equal(t, int64(120000), r.LargestGapMS)
}

func TestObservationsSyntheticDayRequiresEveryInterval(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	start := *now
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		for i := int64(0); i <= 1440; i++ {
			at := start.Add(time.Duration(i) * time.Minute)
			o := Observation{ObservationInput: ObservationInput{InstanceID: strings.Repeat("a", 32), Sequence: i + 1, ProcessStartedAt: start, SampleStartedAt: at, MonotonicMS: i * 60000, Storage: StorageMeasurement{Complete: true}}, ObservedAt: at}
			if _, e := tx.Exec(`INSERT INTO agent_observations(instance_id,sequence,observed_ms,body) VALUES(?,?,?,?)`, o.InstanceID, o.Sequence, at.UnixMilli(), encode(o)); e != nil {
				return e
			}
		}
		return nil
	}))
	*now = start.Add(24 * time.Hour)
	r, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, 1441, r.SampleCount)
	require.Equal(t, int64(86400000), r.SampledCoverageMS)
	require.Equal(t, int64(86400000), r.LongestSampledSegmentMS)
	_, err = s.db.Exec(`DELETE FROM agent_observations WHERE sequence=721`)
	require.NoError(t, err)
	r, err = s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(86280000), r.SampledCoverageMS)
	require.Equal(t, int64(43140000), r.LongestSampledSegmentMS)
	require.Equal(t, 1, r.Discontinuities)
	require.Equal(t, int64(120000), r.UncoveredBetweenSamplesMS)
}

func TestObservationsSevenDayBoundaryIsInclusive(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	_, err := s.RecordObservation(ctx, observationInput(*now, 1))
	require.NoError(t, err)
	*now = now.Add(7 * 24 * time.Hour)
	r, err := s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, r.SampleCount)
	require.Zero(t, r.OmittedExpired)
	*now = now.Add(time.Millisecond)
	r, err = s.ObservationReport(ctx)
	require.NoError(t, err)
	require.Zero(t, r.SampleCount)
	require.Equal(t, int64(1), r.OmittedExpired)
	require.Zero(t, r.PrunedByAge)
}

func TestObservationsRunBudgetMetadataDoesNotSpendBudget(t *testing.T) {
	s, now, _ := observationStore(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("read", "budget-observation"))
	require.NoError(t, err)
	run, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Synthetic success"}))
	v := observationInput(*now, 1)
	for i, limit := range []int{0, 1, 2} {
		s.opts.MaxRunsPerHour = limit
		v.Sequence = int64(i + 1)
		got, err := s.RecordObservation(ctx, v)
		require.NoError(t, err)
		require.Equal(t, int64(limit), got.Counts.RunBudgetLimit)
		require.Equal(t, limit == 1, got.Counts.RunBudgetExhausted)
		require.Equal(t, int64(1), got.Counts.Runs.Total)
	}
	*now = now.Add(time.Hour)
	v.Sequence++
	v.SampleStartedAt = *now
	v.MonotonicMS += 3600000
	s.opts.MaxRunsPerHour = 1
	got, err := s.RecordObservation(ctx, v)
	require.NoError(t, err)
	require.True(t, got.Counts.RunBudgetExhausted, "hour boundary matches Claim budget")
	*now = now.Add(time.Second)
	v.Sequence++
	v.SampleStartedAt = *now
	v.MonotonicMS += 1000
	got, err = s.RecordObservation(ctx, v)
	require.NoError(t, err)
	require.False(t, got.Counts.RunBudgetExhausted)
	require.Zero(t, got.Counts.RunsLastHour)
}
