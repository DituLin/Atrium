package agentcore

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/stretchr/testify/require"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunnerJobActiveReservationStopsClaimsBeforeLeaseRecovery(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	_, _, err := s.Enqueue(ctx, spec("read", "pending"))
	require.NoError(t, err)
	// A durable reservation must fence new execution even when its daemon died
	// before creating a container. Recovery, not elapsed time, releases this gate.
	_, err = s.db.Exec(`CREATE TABLE IF NOT EXISTS agent_runner_jobs(job_id TEXT PRIMARY KEY,run_id TEXT NOT NULL UNIQUE,state TEXT NOT NULL,deadline_at TEXT NOT NULL,body TEXT NOT NULL CHECK(json_valid(body)));
 INSERT INTO agent_runner_jobs VALUES('synthetic-job','synthetic-run','active','2020-01-01T00:00:00Z','{}')`)
	require.NoError(t, err)
	*now = now.Add(time.Hour)
	got, err := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, got, "an unresolved durable runner job must require explicit cleanup, even after its deadline")
}

func runnerSpec() RunnerJobSpec {
	return RunnerJobSpec{RequestSHA256: strings.Repeat("a", 64), ProfileDigest: strings.Repeat("b", 64), ImageDigest: strings.Repeat("c", 64), TimeoutSeconds: 300}
}
func runnerTask(t *testing.T, s *Store, key string) Task {
	t.Helper()
	s.capabilities["development.test"] = Capability{Name: "development.test", Risk: "local", MaxLevel: 3, Available: true}
	_, _, err := s.Enqueue(context.Background(), spec("development.test", key))
	require.NoError(t, err)
	task, err := s.Claim(context.Background(), "runner", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, task)
	return *task
}
func TestRunnerJobReservationFencedAndDurable(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "test")
	_, err := s.ReserveRunnerJob(ctx, task.ID, "forged", runnerSpec())
	require.ErrorIs(t, err, ErrConflict)
	job, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.Len(t, job.OwnerID, 64)
	require.True(t, strings.HasPrefix(job.JobID, "atrium-"))
	require.Equal(t, task.RunID, job.RunID)
	same, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.Equal(t, job, same)
	other := runnerSpec()
	other.RequestSHA256 = strings.Repeat("d", 64)
	_, err = s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, other)
	require.ErrorIs(t, err, ErrConflict)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, job.JobID, snap.Runs[0].RunnerJobID)
	require.NoError(t, s.Close())
	next, err := Open(path, s.opts)
	require.NoError(t, err)
	defer next.Close()
	jobs, err := next.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, []RunnerJob{job}, jobs)
	*now = now.Add(time.Hour)
	require.ErrorIs(t, next.FinishRunnerJob(ctx, job.JobID, strings.Repeat("d", 64), "recovered", ""), ErrConflict)
	got, err := next.Claim(ctx, "replacement", time.Minute)
	require.NoError(t, err)
	require.Nil(t, got)
	require.NoError(t, next.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "recovered", ""))
	require.NoError(t, next.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "recovered", ""))
	require.ErrorIs(t, next.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "completed", strings.Repeat("d", 64)), ErrConflict)
	jobs, err = next.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, jobs)
	stored, err := next.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "closed", stored.State)
	// Cleanup does not fabricate task success or accept a stale completion.
	current, err := next.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "running", current.Status)
	require.ErrorIs(t, next.Complete(ctx, task.ID, task.LeaseToken, Result{}), ErrConflict)
}
func TestRunnerJobConcurrentReservationHasOneIdentity(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "parallel")
	var wg sync.WaitGroup
	jobs := make(chan RunnerJob, 16)
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			job, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
			jobs <- job
			errs <- err
		}()
	}
	wg.Wait()
	close(jobs)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	id := ""
	for job := range jobs {
		if id == "" {
			id = job.JobID
		}
		require.Equal(t, id, job.JobID)
	}
}
func TestRunnerJobBoundsAndTransactionRollback(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "bounds")
	for _, seconds := range []int{0, 601} {
		bad := runnerSpec()
		bad.TimeoutSeconds = seconds
		_, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, bad)
		require.ErrorIs(t, err, ErrInvalid)
	}
	bad := runnerSpec()
	bad.ProfileDigest = "secret-marker"
	_, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, bad)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = s.db.Exec(`CREATE TRIGGER runner_reject BEFORE UPDATE ON agent_runs BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`)
	require.NoError(t, err)
	_, err = s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.Error(t, err)
	jobs, err := s.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, jobs)
	_, err = s.db.Exec(`DROP TRIGGER runner_reject`)
	require.NoError(t, err)
	job, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.ErrorIs(t, s.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "secret-marker", ""), ErrInvalid)
	require.ErrorIs(t, s.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "completed", "not-a-hash"), ErrInvalid)
}
func TestRunnerJobMigrationOnExistingSchemaThreeAndIndependentOwners(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "migrate")
	_, err := s.db.Exec(`DROP TABLE agent_runner_jobs; DROP TABLE agent_runner_identity`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	next, err := Open(path, s.opts)
	require.NoError(t, err)
	defer next.Close()
	job, err := next.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	other, _, _ := setup(t)
	task2 := runnerTask(t, other, "second")
	job2, err := other.ReserveRunnerJob(ctx, task2.ID, task2.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.NotEqual(t, job.OwnerID, job2.OwnerID)
}

func TestRunnerJobClosedHistoryBoundAndRunIdentitySurvivesPruning(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "retained-run")
	old, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.NoError(t, s.FinishRunnerJob(ctx, old.JobID, old.RequestSHA256, "completed", strings.Repeat("d", 64)))
	*now = now.Add(10 * time.Minute)
	// Retain the original task lease solely to prove pruning cannot permit the
	// same historical run to allocate a second external execution identity.
	_, err = s.db.Exec(`UPDATE agent_tasks SET body=json_set(body,'$.lease_expires_at',?) WHERE id=?`, now.Add(time.Hour).Format(time.RFC3339Nano), task.ID)
	require.NoError(t, err)
	for i := 0; i < 300; i++ {
		j := old
		j.JobID = fmt.Sprintf("z-%04d", i)
		j.RunID = fmt.Sprintf("historical-%04d", i)
		j.State = "closed"
		j.DeadlineAt = now.Add(-time.Minute)
		_, err = s.db.Exec(`INSERT INTO agent_runner_jobs VALUES(?,?,?,?,?)`, j.JobID, j.RunID, j.State, j.DeadlineAt.Format(time.RFC3339Nano), encode(j))
		require.NoError(t, err)
	}
	require.NoError(t, s.transact(ctx, func(tx *sql.Tx, at time.Time) error { return pruneRunnerJobs(ctx, tx, at) }))
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_runner_jobs`).Scan(&count))
	require.Equal(t, 256, count)
	_, err = s.RunnerJob(ctx, old.JobID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.ErrorIs(t, err, ErrConflict)
}
func TestRunnerJobFutureClosedTombstonesCannotBePrunedAndCapacityFailsClosed(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "bounded")
	for i := 0; i < 512; i++ {
		j := RunnerJob{JobID: fmt.Sprintf("future-%04d", i), RunID: fmt.Sprintf("future-run-%04d", i), State: "closed", DeadlineAt: now.Add(time.Minute)}
		_, err := s.db.Exec(`INSERT INTO agent_runner_jobs VALUES(?,?,?,?,?)`, j.JobID, j.RunID, j.State, j.DeadlineAt.Format(time.RFC3339Nano), encode(j))
		require.NoError(t, err)
	}
	_, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.ErrorIs(t, err, ErrConflict)
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_runner_jobs`).Scan(&count))
	require.Equal(t, 512, count)
	*now = now.Add(2 * time.Minute)
	_, err = s.db.Exec(`UPDATE agent_tasks SET body=json_set(body,'$.lease_expires_at',?) WHERE id=?`, now.Add(time.Hour).Format(time.RFC3339Nano), task.ID)
	require.NoError(t, err)
	_, err = s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_runner_jobs`).Scan(&count))
	require.Equal(t, 257, count)
}
func TestRunnerJobCleanupFailureKeepsBarrierAndDoesNotBlockExistingWork(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	ordinary, _, err := s.Enqueue(ctx, spec("read", "inflight"))
	require.NoError(t, err)
	running, err := s.Claim(ctx, "ordinary", time.Minute)
	require.NoError(t, err)
	require.Equal(t, ordinary.ID, running.ID)
	task := runnerTask(t, s, "cleanup")
	job, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	require.NoError(t, s.Heartbeat(ctx, task.ID, task.LeaseToken, time.Minute))
	require.NoError(t, s.Complete(ctx, running.ID, running.LeaseToken, Result{Summary: "independent completed"}))
	_, err = s.db.Exec(`CREATE TRIGGER runner_cleanup_failure BEFORE INSERT ON agent_events WHEN json_extract(NEW.body,'$.kind')='runner_cleaned' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`)
	require.NoError(t, err)
	require.Error(t, s.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "recovered", ""))
	got, err := s.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "active", got.State)
	require.NoError(t, s.Cancel(ctx, task.ID))
	queued, _, err := s.Enqueue(ctx, spec("read", "next"))
	require.NoError(t, err)
	gotTask, err := s.Claim(ctx, "next", time.Minute)
	require.NoError(t, err)
	require.Nil(t, gotTask)
	_, err = s.db.Exec(`DROP TRIGGER runner_cleanup_failure`)
	require.NoError(t, err)
	require.NoError(t, s.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "recovered", ""))
	gotTask, err = s.Claim(ctx, "next", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, gotTask)
	require.Equal(t, queued.ID, gotTask.ID)
	snap, err := s.Snapshot(ctx)
	require.NoError(t, err)
	for _, run := range snap.Runs {
		if run.ID == task.RunID {
			require.Equal(t, job.JobID, run.RunnerJobID)
		}
	}
}
func TestRunnerJobTwoPreclaimedRunsCannotReserveConcurrently(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	a := runnerTask(t, s, "a")
	b := runnerTask(t, s, "b")
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, task := range []Task{a, b} {
		go func(task Task) {
			<-start
			_, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
			errs <- err
		}(task)
	}
	close(start)
	winners := 0
	for i := 0; i < 2; i++ {
		err := <-errs
		if err == nil {
			winners++
		} else {
			require.ErrorIs(t, err, ErrConflict)
		}
	}
	require.Equal(t, 1, winners)
	jobs, err := s.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
}

func TestRunnerJobAssessmentReportsWaitingWithoutChangingRunningOrFinished(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	task := runnerTask(t, s, "assessment")
	job, err := s.ReserveRunnerJob(ctx, task.ID, task.LeaseToken, runnerSpec())
	require.NoError(t, err)
	pending, _, err := s.Enqueue(ctx, spec("read", "pending-assessment"))
	require.NoError(t, err)
	before, err := s.Snapshot(ctx)
	require.NoError(t, err)
	result, err := s.AssessTasks(ctx, []string{pending.ID, task.ID})
	require.NoError(t, err)
	require.Equal(t, "waiting_runner", result[0].Advance)
	require.Contains(t, result[0].Reasons, AssessmentReason{Code: "runner_job_active", Owner: "wait"})
	require.NotContains(t, result[0].Reasons, AssessmentReason{Code: "eligible_for_claim", Owner: "system"})
	require.Equal(t, "running", result[1].Advance)
	after, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.NoError(t, s.FinishRunnerJob(ctx, job.JobID, job.RequestSHA256, "recovered", ""))
	result, err = s.AssessTasks(ctx, []string{pending.ID})
	require.NoError(t, err)
	require.Equal(t, "ready", result[0].Advance)
}
