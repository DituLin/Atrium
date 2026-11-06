package agentcore

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// CapabilityObservation is a historical task-attempt outcome. It does not prove
// current connectivity, installation, credentials, permission or tool dispatch:
// a failed attempt can have stopped during runtime preflight. Error strings and
// result content are deliberately excluded; authorized users can inspect the run.
type CapabilityObservation struct {
	RunID        string    `json:"run_id"`
	TaskID       string    `json:"task_id"`
	PolicyDigest string    `json:"policy_digest"`
	Outcome      string    `json:"outcome"`
	At           time.Time `json:"at"`
	Sequence     int64     `json:"sequence"`
}

// CapabilityHealth separates registry configuration from observed execution.
// Current fields match the exact base registry policy captured at claim time.
// HistoricalLatest, when present, explicitly belongs to a different policy.
// None of these fields participate in authorization, scheduling or retry policy.
type CapabilityHealth struct {
	Name             string                 `json:"name"`
	Configured       bool                   `json:"configured"`
	PolicyDigest     string                 `json:"policy_digest"`
	State            string                 `json:"state"`
	Latest           *CapabilityObservation `json:"latest,omitempty"`
	LastSuccess      *CapabilityObservation `json:"last_success,omitempty"`
	LastFailure      *CapabilityObservation `json:"last_failure,omitempty"`
	HistoricalLatest *CapabilityObservation `json:"historical_latest,omitempty"`
}

// Additive indexes over the retained run JSON avoid a second policy-history
// ledger. Legacy runs without captured provenance are never inferred/backfilled.
func ensureCapabilityHealthIndexes(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
 CREATE INDEX IF NOT EXISTS agent_runs_capability_policy ON agent_runs(
 json_extract(body,'$.capability_name'),json_extract(body,'$.capability_policy_digest'),
 json_extract(body,'$.status'),json_extract(body,'$.finished_sequence') DESC)
 WHERE json_extract(body,'$.capability_name') IS NOT NULL
 AND json_extract(body,'$.capability_policy_digest') IS NOT NULL
 AND json_extract(body,'$.finished_sequence') IS NOT NULL;
 CREATE INDEX IF NOT EXISTS agent_runs_capability_latest ON agent_runs(
 json_extract(body,'$.capability_name'),json_extract(body,'$.finished_sequence') DESC)
 WHERE json_extract(body,'$.capability_name') IS NOT NULL
 AND json_extract(body,'$.capability_policy_digest') IS NOT NULL
 AND json_extract(body,'$.finished_sequence') IS NOT NULL;`)
	return err
}
func captureClaim(ctx context.Context, tx *sql.Tx, t *Task, base Capability, now time.Time) error {
	if base.Name != t.Kind {
		return ErrInvalid
	}
	t.RunID = newID()
	run := Run{ID: t.RunID, TaskID: t.ID, Worker: t.Worker, Attempt: t.Attempts, Status: "running", StartedAt: now, CapabilityName: t.Kind, CapabilityPolicyDigest: hash(base)}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_runs(id,body) VALUES(?,?)`, run.ID, encode(run))
	return err
}

const capabilityObservationSelect = `SELECT id,json_extract(body,'$.task_id'),json_extract(body,'$.capability_policy_digest'),json_extract(body,'$.status'),json_extract(body,'$.finished_at'),json_extract(body,'$.finished_sequence') FROM agent_runs WHERE json_extract(body,'$.capability_name') IS NOT NULL AND json_extract(body,'$.capability_policy_digest') IS NOT NULL AND json_extract(body,'$.finished_sequence') IS NOT NULL AND json_extract(body,'$.capability_name')=?`

func readCapabilityObservation(ctx context.Context, tx *sql.Tx, name, policy, status string) (*CapabilityObservation, error) {
	query := capabilityObservationSelect
	args := []any{name}
	if policy != "" {
		query += ` AND json_extract(body,'$.capability_policy_digest')=? AND json_extract(body,'$.status')=?`
		args = append(args, policy, status)
	}
	query += ` ORDER BY json_extract(body,'$.finished_sequence') DESC LIMIT 1`
	var observation CapabilityObservation
	var finished string
	err := tx.QueryRowContext(ctx, query, args...).Scan(&observation.RunID, &observation.TaskID, &observation.PolicyDigest, &observation.Outcome, &finished, &observation.Sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	observation.At, err = time.Parse(time.RFC3339Nano, finished)
	if err != nil {
		return nil, err
	}
	if observation.Outcome == "cancelled" || observation.Outcome == "lease_expired" {
		observation.Outcome = "interrupted"
	}
	return &observation, nil
}

// CapabilityHealth performs five indexed LIMIT-1 lookups per configured
// capability. It neither scans the bounded dashboard history nor materializes
// unbounded per-policy maps. The full retained runs remain the source of truth.
func (s *Store) CapabilityHealth(ctx context.Context) (health []CapabilityHealth, err error) {
	health = []CapabilityHealth{}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		names := make([]string, 0, len(s.capabilities))
		for name := range s.capabilities {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			c := s.capabilities[name]
			row := CapabilityHealth{Name: name, Configured: c.Available, PolicyDigest: hash(c), State: "unknown"}
			for _, status := range []string{"succeeded", "failed", "cancelled", "lease_expired"} {
				observation, e := readCapabilityObservation(ctx, tx, name, row.PolicyDigest, status)
				if e != nil {
					return e
				}
				if observation == nil {
					continue
				}
				if status == "succeeded" {
					row.LastSuccess = observation
				}
				if status == "failed" {
					row.LastFailure = observation
				}
				if row.Latest == nil || observation.Sequence > row.Latest.Sequence {
					row.Latest = observation
					row.State = observation.Outcome
				}
			}
			latest, e := readCapabilityObservation(ctx, tx, name, "", "")
			if e != nil {
				return e
			}
			if latest != nil && latest.PolicyDigest != row.PolicyDigest {
				row.HistoricalLatest = latest
			}
			health = append(health, row)
		}
		return nil
	})
	return
}
