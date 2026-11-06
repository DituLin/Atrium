package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

// This synthetic controller deliberately never invokes Docker, a VM, a model or
// a network service. Its sidecar selects protocol faults for host-boundary tests.
const reviewController = `import hashlib,json,pathlib,sys,time
root=pathlib.Path(sys.argv[sys.argv.index('--root')+1])
r=json.load(sys.stdin)
mode=(root/'mode').read_text()
with (root/'calls').open('a') as f: f.write(json.dumps({'operation':r['operation'],'has_payload':bool(r.get('payload_json'))})+'\n')
if mode=='sleep': time.sleep(5)
p={'exit_code':0,'oom_killed':False,'output_b64':'','output_sha256':hashlib.sha256(b'').hexdigest(),'output_bytes':0,'termination':''}
out={'schema':1,'job_id':r['job']['job_id'],'request_sha256':r['job']['request_sha256'],'cleanup_confirmed':mode!='unclean','outcome':'recovered' if r['operation']=='recover' else 'completed','baseline':dict(p),'candidate':dict(p)}
if mode=='missing_exit': del out['candidate']['exit_code']
if mode=='wrong_hash': out['candidate']['output_sha256']='0'*64
if mode=='wrong_job': out['job_id']='different-job'
if mode=='wrong_request': out['request_sha256']='0'*64
if mode=='truncated': print('{"schema":1,');sys.exit(0)
if mode=='duplicate': print(json.dumps(out).replace('"exit_code": 0','"exit_code": 1, "exit_code": 0',1));sys.exit(0)
print(json.dumps(out))
`

func reviewRunnerFixture(t *testing.T) *Engine {
	t.Helper()
	e, _ := runtimeFixture(t)
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("synthetic controller requires Python 3")
	}
	python, err = filepath.Abs(python)
	require.NoError(t, err)
	dir := filepath.Join(e.Tools.Config.DataDir, "synthetic-runner")
	require.NoError(t, os.Mkdir(dir, 0700))
	adapter := filepath.Join(dir, "controller.py")
	require.NoError(t, os.WriteFile(adapter, []byte(reviewController), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "runner.py"), []byte("# synthetic dependency; no execution\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "runner-lock.json"), []byte(`{"go_image":{"reference":"synthetic@sha256:`+strings.Repeat("a", 64)+`"}}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mode"), []byte("valid"), 0600))
	e.Tools.Config.RunnerRoot = dir
	e.Tools.Config.RunnerAdapterPath = adapter
	e.Tools.Config.RunnerPythonPath = python
	e.Tools.Config.DevelopmentSources = map[string]DevelopmentSource{"synthetic": {Path: filepath.Join(dir, "unread-synthetic-repository"), Commit: strings.Repeat("b", 40), Files: []string{"answer.go", "answer_test.go"}, TestProfile: runnerProfile}}
	require.NoError(t, e.Tools.Config.Validate())
	require.NoError(t, e.Store.Close())
	caps := e.Tools.Config.Capabilities()
	// Seed completed proposal/draft history without a model. Only this test Store
	// uses local fixture capabilities; production policy is never relaxed.
	for i := range caps {
		if caps[i].Name == "development.propose" || caps[i].Name == "document.draft" {
			caps[i].Available = true
			caps[i].Risk = "local"
		}
	}
	e.Store, err = agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: caps})
	require.NoError(t, err)
	t.Cleanup(func() { e.Store.Close() })
	return e
}
func reviewRunnerMode(t *testing.T, e *Engine, mode string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.RunnerRoot, "mode"), []byte(mode), 0600))
}
func reviewJob(e *Engine) agentcore.RunnerJob {
	return agentcore.RunnerJob{JobID: "atrium-synthetic", OwnerID: strings.Repeat("a", 64), RequestSHA256: digest("synthetic payload"), ProfileDigest: e.Tools.Config.RunnerFingerprint, ImageDigest: strings.Repeat("a", 64), DeadlineAt: time.Now().Add(time.Minute)}
}

func TestRunnerReviewControllerRejectsMissingTruncatedOrAlteredEvidence(t *testing.T) {
	e := reviewRunnerFixture(t)
	job := reviewJob(e)
	for _, mode := range []string{"missing_exit", "truncated", "duplicate", "wrong_hash", "wrong_job", "wrong_request"} {
		t.Run(mode, func(t *testing.T) {
			reviewRunnerMode(t, e, mode)
			_, raw, err := e.callRunner(context.Background(), job, "run", "synthetic payload")
			require.Error(t, err)
			require.Nil(t, raw)
		})
	}
	reviewRunnerMode(t, e, "valid")
	response, raw, err := e.callRunner(context.Background(), job, "run", "synthetic payload")
	require.NoError(t, err)
	require.NotEmpty(t, raw)
	require.Equal(t, "command_passed", runnerVerification(response))
}

func TestRunnerReviewTimeoutAndCancelledTaskKeepBarrierUntilConfirmedRecovery(t *testing.T) {
	e := reviewRunnerFixture(t)
	ctx := context.Background()
	task, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "development.test", Title: "Synthetic test", SourceKey: "synthetic-test", Input: json.RawMessage(`{"repository_id":"synthetic","profile_id":"go-stdlib-v1"}`)})
	require.NoError(t, err)
	active, err := e.Store.Claim(ctx, "synthetic-worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Equal(t, task.ID, active.ID)
	job, err := e.Store.ReserveRunnerJob(ctx, active.ID, active.LeaseToken, agentcore.RunnerJobSpec{RequestSHA256: digest("synthetic payload"), ProfileDigest: e.Tools.Config.RunnerFingerprint, ImageDigest: strings.Repeat("a", 64), TimeoutSeconds: 30})
	require.NoError(t, err)
	next, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Unrelated work", SourceKey: "unrelated-work", Input: json.RawMessage(`{"text":"synthetic"}`)})
	require.NoError(t, err)
	reviewRunnerMode(t, e, "sleep")
	runCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	_, _, err = e.callRunner(runCtx, job, "run", "synthetic payload")
	cancel()
	require.Error(t, err)
	reviewRunnerMode(t, e, "unclean")
	require.Error(t, e.recoverRunnerJobs(ctx, true))
	jobs, err := e.Store.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	claimed, err := e.Store.Claim(ctx, "must-wait", time.Minute)
	require.NoError(t, err)
	require.Nil(t, claimed)
	// Cancellation/lease revocation must not prevent host cleanup bookkeeping.
	require.NoError(t, e.Store.Cancel(ctx, task.ID))
	reviewRunnerMode(t, e, "valid")
	require.NoError(t, e.recoverRunnerJobs(ctx, true))
	jobs, err = e.Store.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, jobs)
	closed, err := e.Store.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "recovered", closed.Outcome)
	cancelled, err := e.Store.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", cancelled.Status)
	claimed, err = e.Store.Claim(ctx, "resume", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, next.ID, claimed.ID)
	calls, err := os.ReadFile(filepath.Join(e.Tools.Config.RunnerRoot, "calls"))
	require.NoError(t, err)
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		var call struct {
			Operation  string `json:"operation"`
			HasPayload bool   `json:"has_payload"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &call))
		if call.Operation == "recover" {
			require.False(t, call.HasPayload, "recovery must not disclose or rerun source")
		}
	}
}

func TestRunnerReviewStaleProposalDoesNotStarveLaterDraftDelivery(t *testing.T) {
	e := reviewRunnerFixture(t)
	ctx := context.Background()
	_, err := e.Store.ObserveContext(ctx, "synthetic-source", "revision-one", nil)
	require.NoError(t, err)
	proposal, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "development.propose", Title: "Historical proposal", SourceKey: "historical-proposal", ContextSource: "synthetic-source", ContextGeneration: 1, Input: json.RawMessage(`{"repository_id":"synthetic","goal":"synthetic change"}`)})
	require.NoError(t, err)
	active, err := e.Store.Claim(ctx, "seed", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Equal(t, proposal.ID, active.ID)
	artifacts := []agentcore.Artifact{}
	for _, media := range []string{"text/markdown", "text/x-diff", "application/json", "application/zip"} {
		a, err := writeArtifact(e.Tools.Config.ArtifactDir, "synthetic "+media, media)
		require.NoError(t, err)
		artifacts = append(artifacts, a)
	}
	require.NoError(t, e.Store.Complete(ctx, proposal.ID, active.LeaseToken, agentcore.Result{Summary: "Synthetic completed proposal", Artifacts: artifacts}))
	_, err = e.Store.ObserveContext(ctx, "synthetic-source", "revision-two", nil)
	require.NoError(t, err)
	draft, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "document.draft", Title: "Current draft", SourceKey: "current-draft", Input: json.RawMessage(`{"text":"synthetic draft"}`)})
	require.NoError(t, err)
	active, err = e.Store.Claim(ctx, "seed", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Equal(t, draft.ID, active.ID)
	result, err := e.Tools.artifact("Synthetic current draft", "Draft complete", nil)
	require.NoError(t, err)
	require.NoError(t, e.Store.Complete(ctx, draft.ID, active.LeaseToken, result))
	require.NoError(t, e.ReconcileDeliveries(ctx))
	snap, err := e.Store.Snapshot(ctx)
	require.NoError(t, err)
	found := false
	for _, task := range snap.Tasks {
		if task.Kind == "development.test" {
			t.Fatal("stale context must not spawn execution")
		}
		if task.Kind == "delivery.review" && len(task.Dependencies) == 1 && task.Dependencies[0] == draft.ID {
			found = true
		}
	}
	require.True(t, found, "stale proposal prevented later valid delivery")
	require.Len(t, snap.Outbox, 1)
}

func TestRunnerReviewRootPolicyDriftPreservesReservationWithoutControllerCall(t *testing.T) {
	e := reviewRunnerFixture(t)
	ctx := context.Background()
	task, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "development.test", Title: "Synthetic reserved test", SourceKey: "root-drift-test", Input: json.RawMessage(`{"repository_id":"synthetic","profile_id":"go-stdlib-v1"}`)})
	require.NoError(t, err)
	active, err := e.Store.Claim(ctx, "seed", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Equal(t, task.ID, active.ID)
	fingerprintA := e.Tools.Config.RunnerFingerprint
	job, err := e.Store.ReserveRunnerJob(ctx, active.ID, active.LeaseToken, agentcore.RunnerJobSpec{RequestSHA256: digest("synthetic payload"), ProfileDigest: fingerprintA, ImageDigest: strings.Repeat("a", 64), TimeoutSeconds: 30})
	require.NoError(t, err)
	originalRoot := e.Tools.Config.RunnerRoot
	replacementRoot := filepath.Join(e.Tools.Config.DataDir, "replacement-runner")
	require.NoError(t, os.Mkdir(replacementRoot, 0700))
	// Both roots are usable by the fake controller. Failure must be caused by
	// policy binding, not by a missing root, mode file or adapter dependency.
	require.NoError(t, os.WriteFile(filepath.Join(replacementRoot, "mode"), []byte("valid"), 0600))
	e.Tools.Config.RunnerRoot = replacementRoot
	require.NoError(t, e.Tools.Config.Validate())
	require.NotEqual(t, fingerprintA, e.Tools.Config.RunnerFingerprint)
	_, _, err = e.callRunner(ctx, job, "recover", "")
	require.EqualError(t, err, "development_runner_policy_changed")
	require.Error(t, e.recoverRunnerJobs(ctx, true))
	jobs, err := e.Store.RunnerJobs(ctx, 100)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.Equal(t, job, jobs[0])
	require.Equal(t, "active", jobs[0].State)
	claimed, err := e.Store.Claim(ctx, "must-still-wait", time.Minute)
	require.NoError(t, err)
	require.Nil(t, claimed)
	for _, root := range []string{originalRoot, replacementRoot} {
		_, err = os.Stat(filepath.Join(root, "calls"))
		require.True(t, os.IsNotExist(err), "controller was invoked across policy drift: %v", err)
	}
}

// Lifecycle pre-claim admission remains separate work: these checks only recover
// durable reservations whose originating execution can no longer be live.
func reserveReviewRunnerJob(t *testing.T, e *Engine, ttl time.Duration) (agentcore.Task, agentcore.RunnerJob) {
	t.Helper()
	ctx := context.Background()
	task, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "development.test", Title: "Synthetic lifecycle test", SourceKey: "lifecycle-test", Input: json.RawMessage(`{"repository_id":"synthetic","profile_id":"go-stdlib-v1"}`)})
	require.NoError(t, err)
	active, err := e.Store.Claim(ctx, "synthetic-worker", ttl)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Equal(t, task.ID, active.ID)
	job, err := e.Store.ReserveRunnerJob(ctx, active.ID, active.LeaseToken, agentcore.RunnerJobSpec{RequestSHA256: digest("synthetic payload"), ProfileDigest: e.Tools.Config.RunnerFingerprint, ImageDigest: strings.Repeat("a", 64), TimeoutSeconds: 600})
	require.NoError(t, err)
	return *active, job
}
func TestRunnerReviewPeriodicRecoveryBeforeDeadlineForTerminalOwner(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "succeeded"} {
		t.Run(status, func(t *testing.T) {
			e := reviewRunnerFixture(t)
			ctx := context.Background()
			task, job := reserveReviewRunnerJob(t, e, time.Minute)
			switch status {
			case "failed":
				require.NoError(t, e.Store.Fail(ctx, task.ID, task.LeaseToken, "synthetic_controller_busy", false))
			case "cancelled":
				require.NoError(t, e.Store.Cancel(ctx, task.ID))
			case "succeeded":
				require.NoError(t, e.Store.Complete(ctx, task.ID, task.LeaseToken, agentcore.Result{Summary: "synthetic terminal owner"}))
			}
			require.True(t, time.Now().Before(job.DeadlineAt))
			next, _, err := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Unrelated work", SourceKey: "unrelated-after-recovery", Input: json.RawMessage(`{"text":"synthetic"}`)})
			require.NoError(t, err)
			require.NoError(t, e.recoverRunnerJobs(ctx, false))
			closed, err := e.Store.RunnerJob(ctx, job.JobID)
			require.NoError(t, err)
			require.Equal(t, "closed", closed.State)
			owner, err := e.Store.Get(ctx, task.ID)
			require.NoError(t, err)
			require.Equal(t, status, owner.Status)
			require.Equal(t, 1, owner.Attempts)
			claimed, err := e.Store.Claim(ctx, "other-worker", time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claimed)
			require.Equal(t, next.ID, claimed.ID)
			calls, err := os.ReadFile(filepath.Join(e.Tools.Config.RunnerRoot, "calls"))
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(string(calls), `"operation": "recover"`))
			require.NotContains(t, string(calls), `"operation": "run"`)
			require.Contains(t, string(calls), `"has_payload": false`)
		})
	}
}
func TestRunnerReviewPeriodicRecoverySkipsLiveLeaseAndKeepsUnknownCleanup(t *testing.T) {
	e := reviewRunnerFixture(t)
	ctx := context.Background()
	task, job := reserveReviewRunnerJob(t, e, time.Minute)
	require.NoError(t, e.recoverRunnerJobs(ctx, false))
	_, err := os.Stat(filepath.Join(e.Tools.Config.RunnerRoot, "calls"))
	require.True(t, os.IsNotExist(err), "live execution must not receive recovery")
	active, err := e.Store.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "active", active.State)
	require.NoError(t, e.Store.Fail(ctx, task.ID, task.LeaseToken, "synthetic_failed", false))
	reviewRunnerMode(t, e, "unclean")
	require.Error(t, e.recoverRunnerJobs(ctx, false))
	active, err = e.Store.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "active", active.State)
	_, _, err = e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "context.digest", Title: "Wait for cleanup", SourceKey: "wait-unknown", Input: json.RawMessage(`{"text":"synthetic"}`)})
	require.NoError(t, err)
	claimed, err := e.Store.Claim(ctx, "must-wait", time.Minute)
	require.NoError(t, err)
	require.Nil(t, claimed)
	reviewRunnerMode(t, e, "valid")
	require.NoError(t, e.recoverRunnerJobs(ctx, false))
	active, err = e.Store.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "closed", active.State)
}
func TestRunnerReviewPeriodicRecoveryForExpiredLeaseBeforeJobDeadline(t *testing.T) {
	e := reviewRunnerFixture(t)
	ctx := context.Background()
	require.NoError(t, e.Store.Close())
	clock := time.Now().Add(-2 * time.Second)
	store, err := agentcore.Open(filepath.Join(e.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: e.Tools.Config.Capabilities(), Now: func() time.Time { return clock }})
	require.NoError(t, err)
	e.Store = store
	t.Cleanup(func() { store.Close() })
	task, job := reserveReviewRunnerJob(t, e, time.Second)
	clock = time.Now()
	require.True(t, task.LeaseExpiresAt.Before(clock))
	require.True(t, clock.Before(job.DeadlineAt))
	require.ErrorIs(t, e.Store.Heartbeat(ctx, task.ID, task.LeaseToken, time.Minute), agentcore.ErrConflict)
	require.NoError(t, e.recoverRunnerJobs(ctx, false))
	closed, err := e.Store.RunnerJob(ctx, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "closed", closed.State)
	owner, err := e.Store.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, "running", owner.Status, "cleanup does not claim, retry or complete the task")
	require.Equal(t, 1, owner.Attempts)
}
