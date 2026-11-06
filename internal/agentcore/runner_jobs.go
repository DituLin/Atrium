package agentcore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// RunnerJob is host-owned execution metadata. It never contains source, logs,
// credentials, task lease tokens, or model-selected executable arguments.
type RunnerJob struct {
	JobID         string     `json:"job_id"`
	TaskID        string     `json:"task_id"`
	RunID         string     `json:"run_id"`
	OwnerID       string     `json:"owner_id"`
	RequestSHA256 string     `json:"request_sha256"`
	ProfileDigest string     `json:"profile_digest"`
	ImageDigest   string     `json:"image_digest"`
	State         string     `json:"state"`
	ReservedAt    time.Time  `json:"reserved_at"`
	DeadlineAt    time.Time  `json:"deadline_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	Outcome       string     `json:"outcome,omitempty"`
	ResultSHA256  string     `json:"result_sha256,omitempty"`
}
type RunnerJobSpec struct {
	RequestSHA256  string
	ProfileDigest  string
	ImageDigest    string
	TimeoutSeconds int
}

func ensureRunnerJobs(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS agent_runner_identity(id INTEGER PRIMARY KEY CHECK(id=1),owner_id TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS agent_runner_jobs(job_id TEXT PRIMARY KEY,run_id TEXT NOT NULL UNIQUE,state TEXT NOT NULL,deadline_at TEXT NOT NULL,body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE INDEX IF NOT EXISTS agent_runner_state ON agent_runner_jobs(state,job_id);`)
	if err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_runner_identity`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		var random [32]byte
		if _, err = rand.Read(random[:]); err != nil {
			return err
		}
		id := sha256.Sum256(random[:])
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_runner_identity VALUES(1,?)`, hex.EncodeToString(id[:]))
		return err
	}
	return nil
}
func runnerDigest(v string) bool {
	if len(v) != 64 || v != strings.ToLower(v) {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}
func runnerActive(ctx context.Context, tx *sql.Tx) (bool, error) {
	var count int
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_runner_jobs WHERE state='active')`).Scan(&count)
	return count != 0, err
}
func readRunnerJob(ctx context.Context, tx *sql.Tx, id string) (RunnerJob, error) {
	var job RunnerJob
	var body string
	err := tx.QueryRowContext(ctx, `SELECT body FROM agent_runner_jobs WHERE job_id=?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return job, ErrNotFound
	}
	if err != nil {
		return job, err
	}
	err = json.Unmarshal([]byte(body), &job)
	return job, err
}

// Bound hot runner metadata. Exact identities remain on historical Run records;
// expired closed records can be removed, never unresolved or still-live jobs.
func pruneRunnerJobs(ctx context.Context, tx *sql.Tx, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_runner_jobs WHERE state='closed' ORDER BY job_id DESC`)
	if err != nil {
		return err
	}
	var remove []string
	index := 0
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			rows.Close()
			return err
		}
		var job RunnerJob
		if err = json.Unmarshal([]byte(body), &job); err != nil {
			rows.Close()
			return err
		}
		if index >= 256 && !now.Before(job.DeadlineAt) {
			remove = append(remove, job.JobID)
		}
		index++
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range remove {
		if _, err = tx.ExecContext(ctx, `DELETE FROM agent_runner_jobs WHERE job_id=? AND state='closed'`, id); err != nil {
			return err
		}
	}
	return nil
}

// ReserveRunnerJob commits ownership before any controller may create a VM job.
// A live lease is required even for replay. Replaying a closed job is a conflict.
func (s *Store) ReserveRunnerJob(ctx context.Context, taskID, leaseToken string, spec RunnerJobSpec) (job RunnerJob, err error) {
	if !runnerDigest(spec.RequestSHA256) || !runnerDigest(spec.ProfileDigest) || !runnerDigest(spec.ImageDigest) || spec.TimeoutSeconds < 1 || spec.TimeoutSeconds > 600 {
		return job, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		task, e := get(ctx, tx, taskID)
		if e != nil {
			return e
		}
		if task.Kind != "development.test" || !leased(task, leaseToken, now) || task.RunID == "" {
			return ErrConflict
		}
		var body string
		if e = tx.QueryRowContext(ctx, `SELECT body FROM agent_runs WHERE id=?`, task.RunID).Scan(&body); e != nil {
			return e
		}
		var run Run
		if e = json.Unmarshal([]byte(body), &run); e != nil {
			return e
		}
		if run.RunnerJobID != "" {
			existing, e := readRunnerJob(ctx, tx, run.RunnerJobID)
			if e != nil {
				return ErrConflict
			}
			if existing.State != "active" || existing.RequestSHA256 != spec.RequestSHA256 || existing.ProfileDigest != spec.ProfileDigest || existing.ImageDigest != spec.ImageDigest || existing.DeadlineAt.Sub(existing.ReservedAt) != time.Duration(spec.TimeoutSeconds)*time.Second {
				return ErrConflict
			}
			job = existing
			return nil
		}
		active, e := runnerActive(ctx, tx)
		if e != nil {
			return e
		}
		if active {
			return ErrConflict
		}
		if e = pruneRunnerJobs(ctx, tx, now); e != nil {
			return e
		}
		var count int
		if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_runner_jobs`).Scan(&count); e != nil {
			return e
		}
		if count >= 512 {
			return ErrConflict
		}
		var owner string
		if e = tx.QueryRowContext(ctx, `SELECT owner_id FROM agent_runner_identity WHERE id=1`).Scan(&owner); e != nil {
			return e
		}
		if !runnerDigest(owner) {
			return ErrInvalid
		}
		job = RunnerJob{JobID: "atrium-" + newID(), TaskID: task.ID, RunID: run.ID, OwnerID: owner, RequestSHA256: spec.RequestSHA256, ProfileDigest: spec.ProfileDigest, ImageDigest: spec.ImageDigest, State: "active", ReservedAt: now, DeadlineAt: now.Add(time.Duration(spec.TimeoutSeconds) * time.Second)}
		if _, e = tx.ExecContext(ctx, `INSERT INTO agent_runner_jobs VALUES(?,?,?,?,?)`, job.JobID, job.RunID, job.State, job.DeadlineAt.Format(time.RFC3339Nano), encode(job)); e != nil {
			return e
		}
		run.RunnerJobID = job.JobID
		if _, e = tx.ExecContext(ctx, `UPDATE agent_runs SET body=? WHERE id=?`, encode(run), run.ID); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), TaskID: task.ID, Kind: "runner_reserved", At: now, Version: task.Version, Detail: job.JobID}))
		return e
	})
	return job, err
}
func (s *Store) RunnerJobs(ctx context.Context, limit int) (jobs []RunnerJob, err error) {
	if limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	jobs = []RunnerJob{}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		rows, e := tx.QueryContext(ctx, `SELECT body FROM agent_runner_jobs WHERE state='active' ORDER BY job_id LIMIT ?`, limit)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var b string
			if e = rows.Scan(&b); e != nil {
				return e
			}
			var j RunnerJob
			if e = json.Unmarshal([]byte(b), &j); e != nil {
				return e
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	return jobs, err
}
func (s *Store) RunnerJob(ctx context.Context, id string) (job RunnerJob, err error) {
	if id == "" || len(id) > 64 {
		return job, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error { var e error; job, e = readRunnerJob(ctx, tx, id); return e })
	return job, err
}

// FinishRunnerJob records trusted controller confirmation of cleanup. An expired
// task lease cannot prevent cleanup, but this does not complete or authorize a
// task. Callers MUST NOT call it for unreachable Docker or ambiguous creation.
func (s *Store) FinishRunnerJob(ctx context.Context, id, requestSHA256, outcome, resultSHA256 string) error {
	if id == "" || len(id) > 64 || !runnerDigest(requestSHA256) || (resultSHA256 != "" && !runnerDigest(resultSHA256)) {
		return ErrInvalid
	}
	switch outcome {
	case "completed", "recovered", "cancelled", "timeout", "output_limit", "infrastructure_error", "interrupted", "inconclusive", "passed", "failed":
	default:
		return ErrInvalid
	}
	if outcome == "completed" && resultSHA256 == "" {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		job, e := readRunnerJob(ctx, tx, id)
		if e != nil {
			return e
		}
		if job.RequestSHA256 != requestSHA256 {
			return ErrConflict
		}
		if job.State == "closed" {
			if job.Outcome == outcome && job.ResultSHA256 == resultSHA256 {
				return nil
			}
			return ErrConflict
		}
		if job.State != "active" {
			return ErrConflict
		}
		job.State = "closed"
		job.FinishedAt = &now
		job.Outcome = outcome
		job.ResultSHA256 = resultSHA256
		if _, e = tx.ExecContext(ctx, `UPDATE agent_runner_jobs SET state='closed',body=? WHERE job_id=?`, encode(job), id); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), TaskID: job.TaskID, Kind: "runner_cleaned", At: now, Detail: id}))
		if e != nil {
			return e
		}
		return pruneRunnerJobs(ctx, tx, now)
	})
}
