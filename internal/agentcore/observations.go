package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

const observationRetentionDays = 7
const observationRowLimit = 10080

// StorageMeasurement describes logical bytes in the daemon's managed state
// scope, not filesystem capacity. Scans are non-atomic; incomplete measurements
// describe only the measured portion, not a point-in-time lower bound.
type StorageMeasurement struct {
	Bytes     int64  `json:"bytes"`
	Files     int64  `json:"files"`
	Complete  bool   `json:"complete"`
	ErrorCode string `json:"error_code"`
}

// ObservationInput contains no task content, source identifiers, paths, or auth.
// Sequence advances on every sampling attempt, including attempts that fail to
// persist. InstanceID is freshly generated for each process, never restored.
type ObservationInput struct {
	InstanceID       string             `json:"instance_id"`
	Sequence         int64              `json:"sequence"`
	ProcessStartedAt time.Time          `json:"process_started_at"`
	SampleStartedAt  time.Time          `json:"sample_started_at"`
	MonotonicMS      int64              `json:"monotonic_ms"`
	Storage          StorageMeasurement `json:"storage"`
}
type ObservationTaskCounts struct {
	Total           int64 `json:"total"`
	Queued          int64 `json:"queued"`
	Running         int64 `json:"running"`
	RetryWait       int64 `json:"retry_wait"`
	Blocked         int64 `json:"blocked"`
	WaitingApproval int64 `json:"waiting_approval"`
	Succeeded       int64 `json:"succeeded"`
	Failed          int64 `json:"failed"`
	Cancelled       int64 `json:"cancelled"`
}
type ObservationRunCounts struct {
	Total        int64 `json:"total"`
	Running      int64 `json:"running"`
	Succeeded    int64 `json:"succeeded"`
	Failed       int64 `json:"failed"`
	Cancelled    int64 `json:"cancelled"`
	LeaseExpired int64 `json:"lease_expired"`
}
type ObservationCounts struct {
	Tasks            ObservationTaskCounts `json:"tasks"`
	Runs             ObservationRunCounts  `json:"runs"`
	ApprovalsPending int64                 `json:"approvals_pending"`
	ApprovalsExpired int64                 `json:"approvals_expired"`
	ExpiredLeases    int64                 `json:"expired_leases"`
	OutcomeUnknown   int64                 `json:"outcome_unknown"`
	DeliveryPending  int64                 `json:"delivery_pending"`
	RunsLastHour     int64                 `json:"runs_last_hour"`
	// Zero means no configured run-count limit; other resource limits still apply.
	RunBudgetLimit     int64 `json:"run_budget_limit"`
	RunBudgetExhausted bool  `json:"run_budget_exhausted"`
}
type Observation struct {
	ObservationInput
	ObservedAt time.Time         `json:"observed_at"`
	Counts     ObservationCounts `json:"counts"`
}

// ObservationReport describes sampled process presence, never continuous health
// or a business-success SLO. Storage completeness is reported separately and is
// not required for process-presence coverage. Nothing is extrapolated before
// the first or after the last retained observation.
type ObservationReport struct {
	GeneratedAt               time.Time    `json:"generated_at"`
	WindowStartedAt           time.Time    `json:"window_started_at"`
	RetentionDays             int          `json:"retention_days"`
	RowLimit                  int          `json:"row_limit"`
	SampleCount               int          `json:"sample_count"`
	InstanceCount             int          `json:"instance_count"`
	FirstObservedAt           *time.Time   `json:"first_observed_at,omitempty"`
	LastObservedAt            *time.Time   `json:"last_observed_at,omitempty"`
	Latest                    *Observation `json:"latest,omitempty"`
	LatestAgeMS               *int64       `json:"latest_age_ms,omitempty"`
	SampledCoverageMS         int64        `json:"sampled_coverage_ms"`
	LongestSampledSegmentMS   int64        `json:"longest_sampled_segment_ms"`
	UncoveredBetweenSamplesMS int64        `json:"uncovered_between_samples_ms"`
	LargestGapMS              int64        `json:"largest_gap_ms"`
	Discontinuities           int          `json:"discontinuities"`
	ClockAnomalies            int          `json:"clock_anomalies"`
	IncompleteStorageSamples  int          `json:"incomplete_storage_samples"`
	// These cumulative deletion counts survive restart/backup. Truncated means
	// retained data is not the complete observation history, including age pruning.
	Truncated      bool  `json:"truncated"`
	PrunedByAge    int64 `json:"pruned_by_age"`
	PrunedByCount  int64 `json:"pruned_by_count"`
	OmittedExpired int64 `json:"omitted_expired"`
}

func ensureObservations(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS agent_observations(
  id INTEGER PRIMARY KEY,
  instance_id TEXT NOT NULL CHECK(length(instance_id)=32),
  sequence INTEGER NOT NULL CHECK(sequence>0),
  observed_ms INTEGER NOT NULL,
  body TEXT NOT NULL CHECK(json_valid(body) AND length(body)<=8192),
  UNIQUE(instance_id,sequence));
 CREATE INDEX IF NOT EXISTS agent_observations_time ON agent_observations(observed_ms);
 CREATE TABLE IF NOT EXISTS agent_observation_retention(
  id INTEGER PRIMARY KEY CHECK(id=1),
  pruned_by_age INTEGER NOT NULL CHECK(pruned_by_age>=0),
  pruned_by_count INTEGER NOT NULL CHECK(pruned_by_count>=0));
 INSERT OR IGNORE INTO agent_observation_retention VALUES(1,0,0);`)
	return err
}

var observationInstance = regexp.MustCompile(`^[a-f0-9]{32}$`)

func validObservationTime(v time.Time) bool { return !v.IsZero() && v.Year() >= 1 && v.Year() <= 9999 }
func validateProcessObservation(v ObservationInput) error {
	if !observationInstance.MatchString(v.InstanceID) || v.Sequence < 1 || v.MonotonicMS < 0 || !validObservationTime(v.ProcessStartedAt) || !validObservationTime(v.SampleStartedAt) || v.Storage.Bytes < 0 || v.Storage.Files < 0 {
		return ErrInvalid
	}
	if v.Storage.Complete {
		if v.Storage.ErrorCode != "" {
			return ErrInvalid
		}
	} else {
		switch v.Storage.ErrorCode {
		case "unsafe_state_symlink", "storage_scan_failed", "storage_scan_timeout", "storage_scan_limit":
		default:
			return ErrInvalid
		}
	}
	return nil
}

// RecordObservation queries only fixed metadata projections. It never loads a
// Task, Result, Approval.Payload, task title/input, source path or lease token.
func (s *Store) RecordObservation(ctx context.Context, input ObservationInput) (out Observation, err error) {
	if err = validateProcessObservation(input); err != nil {
		return out, err
	}
	input.ProcessStartedAt = input.ProcessStartedAt.UTC()
	input.SampleStartedAt = input.SampleStartedAt.UTC()
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		var lastSequence int64
		var started string
		e := tx.QueryRowContext(ctx, `SELECT sequence,json_extract(body,'$.process_started_at') FROM agent_observations WHERE instance_id=? ORDER BY sequence DESC LIMIT 1`, input.InstanceID).Scan(&lastSequence, &started)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e == nil && (input.Sequence <= lastSequence || started != input.ProcessStartedAt.Format(time.RFC3339Nano)) {
			return ErrConflict
		}
		out = Observation{ObservationInput: input, ObservedAt: now}
		if e = observationCounts(ctx, tx, now, &out.Counts); e != nil {
			return e
		}
		out.Counts.RunBudgetLimit = int64(s.opts.MaxRunsPerHour)
		out.Counts.RunBudgetExhausted = s.opts.MaxRunsPerHour > 0 && out.Counts.RunsLastHour >= int64(s.opts.MaxRunsPerHour)
		if _, e = tx.ExecContext(ctx, `INSERT INTO agent_observations(instance_id,sequence,observed_ms,body) VALUES(?,?,?,?)`, input.InstanceID, input.Sequence, now.UnixMilli(), encode(out)); e != nil {
			return e
		}
		return pruneObservations(ctx, tx, now)
	})
	if err != nil {
		return Observation{}, err
	}
	return out, nil
}
func observationCounts(ctx context.Context, tx *sql.Tx, now time.Time, c *ObservationCounts) error {
	// COUNT with fixed predicates also counts history outside Snapshot's limits.
	e := tx.QueryRowContext(ctx, `SELECT COUNT(*),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='queued'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='running'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='retry_wait'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='blocked'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='waiting_approval'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='succeeded'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='failed'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='cancelled'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='running' AND julianday(json_extract(body,'$.lease_expires_at'))<=julianday(?)),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='blocked' AND json_extract(body,'$.error_code')='outcome_unknown')
 FROM agent_tasks`, now.Format(time.RFC3339Nano)).Scan(&c.Tasks.Total, &c.Tasks.Queued, &c.Tasks.Running, &c.Tasks.RetryWait, &c.Tasks.Blocked, &c.Tasks.WaitingApproval, &c.Tasks.Succeeded, &c.Tasks.Failed, &c.Tasks.Cancelled, &c.ExpiredLeases, &c.OutcomeUnknown)
	if e != nil {
		return e
	}
	e = tx.QueryRowContext(ctx, `SELECT COUNT(*),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='running'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='succeeded'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='failed'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='cancelled'),
 COUNT(*) FILTER(WHERE json_extract(body,'$.status')='lease_expired'),
 COUNT(*) FILTER(WHERE julianday(json_extract(body,'$.started_at'))>=julianday(?))
 FROM agent_runs`, now.Add(-time.Hour).Format(time.RFC3339Nano)).Scan(&c.Runs.Total, &c.Runs.Running, &c.Runs.Succeeded, &c.Runs.Failed, &c.Runs.Cancelled, &c.Runs.LeaseExpired, &c.RunsLastHour)
	if e != nil {
		return e
	}
	e = tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(*) FILTER(WHERE julianday(json_extract(body,'$.expires_at'))<=julianday(?)) FROM agent_approvals WHERE json_extract(body,'$.status')='pending'`, now.Format(time.RFC3339Nano)).Scan(&c.ApprovalsPending, &c.ApprovalsExpired)
	if e != nil {
		return e
	}
	return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_delivery_queue`).Scan(&c.DeliveryPending)
}
func pruneObservations(ctx context.Context, tx *sql.Tx, now time.Time) error {
	result, err := tx.ExecContext(ctx, `DELETE FROM agent_observations WHERE observed_ms<?`, now.Add(-observationRetentionDays*24*time.Hour).UnixMilli())
	if err != nil {
		return err
	}
	age, err := result.RowsAffected()
	if err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx, `DELETE FROM agent_observations WHERE id IN (SELECT id FROM agent_observations ORDER BY id DESC LIMIT -1 OFFSET ?)`, observationRowLimit)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if age == 0 && count == 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_observation_retention SET pruned_by_age=pruned_by_age+?,pruned_by_count=pruned_by_count+? WHERE id=1`, age, count)
	return err
}

// ObservationReport only reads metadata; retention deletion happens on recording.
// Expired rows are filtered and counted separately. Rows remain in insertion
// order: sorting by wall time
// would hide backward clock jumps. Future-dated samples remain visible with a
// signed latest age rather than being silently discarded or clamped.
func (s *Store) ObservationReport(ctx context.Context) (report ObservationReport, err error) {
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		report = ObservationReport{GeneratedAt: now, WindowStartedAt: now.Add(-observationRetentionDays * 24 * time.Hour), RetentionDays: observationRetentionDays, RowLimit: observationRowLimit}
		if e := tx.QueryRowContext(ctx, `SELECT pruned_by_age,pruned_by_count FROM agent_observation_retention WHERE id=1`).Scan(&report.PrunedByAge, &report.PrunedByCount); e != nil {
			return e
		}
		if e := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_observations WHERE observed_ms<?`, report.WindowStartedAt.UnixMilli()).Scan(&report.OmittedExpired); e != nil {
			return e
		}
		report.Truncated = report.PrunedByAge > 0 || report.PrunedByCount > 0 || report.OmittedExpired > 0
		rows, e := tx.QueryContext(ctx, `SELECT body FROM agent_observations WHERE observed_ms>=? ORDER BY id LIMIT ?`, report.WindowStartedAt.UnixMilli(), observationRowLimit)
		if e != nil {
			return e
		}
		defer rows.Close()
		var previous *Observation
		var segment int64
		instances := map[string]struct{}{}
		for rows.Next() {
			var raw string
			var sample Observation
			if e = rows.Scan(&raw); e != nil {
				return e
			}
			if e = decodeObservation(raw, &sample); e != nil {
				return e
			}
			report.SampleCount++
			instances[sample.InstanceID] = struct{}{}
			if !sample.Storage.Complete {
				report.IncompleteStorageSamples++
			}
			if sample.SampleStartedAt.After(sample.ObservedAt) || sample.ProcessStartedAt.After(sample.ObservedAt) {
				report.ClockAnomalies++
			}
			if previous == nil {
				first := sample.ObservedAt
				report.FirstObservedAt = &first
			} else {
				wall := sample.ObservedAt.Sub(previous.ObservedAt).Milliseconds()
				mono := sample.MonotonicMS - previous.MonotonicMS
				sameInstance := sample.InstanceID == previous.InstanceID
				clockBad := wall <= 0 || (sameInstance && (mono <= 0 || absoluteDifference(wall, mono) > 5000))
				if clockBad {
					report.ClockAnomalies++
				}
				continuous := sameInstance && sample.Sequence == previous.Sequence+1 && wall > 0 && wall <= 75000 && mono > 0 && mono <= 75000 && !clockBad
				if continuous {
					report.SampledCoverageMS += wall
					segment += wall
					if segment > report.LongestSampledSegmentMS {
						report.LongestSampledSegmentMS = segment
					}
				} else {
					report.Discontinuities++
					segment = 0
					if wall > 0 {
						report.UncoveredBetweenSamplesMS += wall
						if wall > report.LargestGapMS {
							report.LargestGapMS = wall
						}
					}
				}
			}
			previous = &sample
		}
		if e = rows.Err(); e != nil {
			return e
		}
		report.InstanceCount = len(instances)
		if previous != nil {
			report.Latest = previous
			last := previous.ObservedAt
			report.LastObservedAt = &last
			age := now.Sub(last).Milliseconds()
			report.LatestAgeMS = &age
			if age < 0 {
				report.ClockAnomalies++
			}
		}
		return nil
	})
	if err != nil {
		return ObservationReport{}, err
	}
	return report, nil
}

// Compare without subtracting untrusted int64 values, which could overflow.
func absoluteDifference(a, b int64) uint64 {
	if a >= b {
		return uint64(a) - uint64(b)
	}
	return uint64(b) - uint64(a)
}

func decodeObservation(raw string, out *Observation) error { return json.Unmarshal([]byte(raw), out) }
