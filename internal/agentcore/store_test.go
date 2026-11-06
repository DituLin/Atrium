package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func setup(t *testing.T) (*Store, *time.Time, string) {
	t.Helper()
	now := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "private")
	require.NoError(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, "agent.db")
	s, e := Open(path, Options{Now: func() time.Time { return now }, Capabilities: []Capability{{Name: "read", Risk: "read", MaxLevel: 5, Available: true}, {Name: "send", Risk: "external", MaxLevel: 4, Available: true}, {Name: "missing", Risk: "read", MaxLevel: 5}}})
	require.NoError(t, e)
	t.Cleanup(func() { s.Close() })
	return s, &now, path
}
func spec(kind, key string) TaskSpec {
	return TaskSpec{Kind: kind, Title: key, SourceKey: key, Input: json.RawMessage(`{"synthetic":true}`)}
}
func TestDedupDAGAndFencedRecovery(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	a, replay, e := s.Enqueue(ctx, spec("read", "a"))
	require.NoError(t, e)
	require.False(t, replay)
	_, replay, e = s.Enqueue(ctx, spec("read", "a"))
	require.NoError(t, e)
	require.True(t, replay)
	changed := spec("read", "a")
	changed.Title = "changed"
	_, _, e = s.Enqueue(ctx, changed)
	require.Error(t, e)
	b := spec("read", "b")
	b.Dependencies = []string{a.ID}
	child, _, e := s.Enqueue(ctx, b)
	require.NoError(t, e)
	var wg sync.WaitGroup
	winners := make(chan *Task, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := s.Claim(ctx, "worker", time.Minute)
			require.NoError(t, err)
			if task != nil {
				winners <- task
			}
		}()
	}
	wg.Wait()
	close(winners)
	var first *Task
	for task := range winners {
		require.Nil(t, first)
		first = task
	}
	require.Equal(t, a.ID, first.ID)
	*now = now.Add(2 * time.Minute)
	require.Error(t, s.Complete(ctx, a.ID, first.LeaseToken, Result{Summary: "late"}))
	require.NoError(t, s.Close())
	s2, e := Open(path, s.opts)
	require.NoError(t, e)
	defer s2.Close()
	second, e := s2.Claim(ctx, "worker2", time.Minute)
	require.NoError(t, e)
	require.Equal(t, a.ID, second.ID)
	require.NotEqual(t, first.LeaseToken, second.LeaseToken)
	require.NoError(t, s2.Complete(ctx, a.ID, second.LeaseToken, Result{Summary: "verified"}))
	third, e := s2.Claim(ctx, "worker", time.Minute)
	require.NoError(t, e)
	require.Equal(t, child.ID, third.ID)
}
func TestApprovalBoundExpiryAndSingleConsumption(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	task, _, e := s.Enqueue(ctx, spec("send", "send"))
	require.NoError(t, e)
	require.Equal(t, "waiting_approval", task.Status)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	approval := snap.Outbox[0]
	require.Error(t, s.Decide(ctx, approval.ID, "wrong", true, "human"))
	require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	require.Error(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	claimed, e := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, claimed)
	*now = now.Add(2 * time.Minute)
	none, e := s.Claim(ctx, "other", time.Minute)
	require.NoError(t, e)
	require.Nil(t, none)
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	require.Equal(t, "blocked", snap.Tasks[0].Status)
	other, _, e := s.Enqueue(ctx, spec("send", "expired"))
	require.NoError(t, e)
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	for _, a := range snap.Outbox {
		if a.TaskID == other.ID {
			*now = now.Add(48 * time.Hour)
			require.Error(t, s.Decide(ctx, a.ID, a.Digest, true, "human"))
		}
	}
}
func TestPolicyCancellationAndPrivateStorage(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	_, _, e := s.Enqueue(ctx, spec("unknown", "bad"))
	require.Error(t, e)
	task, _, e := s.Enqueue(ctx, spec("missing", "missing"))
	require.NoError(t, e)
	require.Equal(t, "blocked", task.Status)
	a, _, e := s.Enqueue(ctx, spec("read", "cancel"))
	require.NoError(t, e)
	claim, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Equal(t, a.ID, claim.ID)
	require.NoError(t, s.Cancel(ctx, a.ID))
	require.Error(t, s.Complete(ctx, a.ID, claim.LeaseToken, Result{}))
	info, e := os.Stat(path)
	require.NoError(t, e)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	require.NoError(t, os.Chmod(path, 0644))
	_, e = Open(path, s.opts)
	require.Error(t, e)
}

func TestPriorityRetryBudgetAndApprovalPolicyDrift(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	low := spec("read", "low")
	low.Priority = 10
	_, _, e := s.Enqueue(ctx, low)
	require.NoError(t, e)
	high := spec("read", "high")
	high.Priority = 90
	high.Category = "research"
	task, _, e := s.Enqueue(ctx, high)
	require.NoError(t, e)
	for i := 0; i < 3; i++ {
		run, e := s.Claim(ctx, "w", time.Minute)
		require.NoError(t, e)
		require.Equal(t, task.ID, run.ID)
		require.NoError(t, s.Fail(ctx, run.ID, run.LeaseToken, "temporary", true))
		*now = now.Add(time.Minute)
	}
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	for _, task := range snap.Tasks {
		if task.SourceKey == "high" {
			require.Equal(t, "failed", task.Status)
			require.Equal(t, 3, task.Attempts)
		}
	}
	_, _, e = s.Enqueue(ctx, spec("send", "policy"))
	require.NoError(t, e)
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	a := snap.Outbox[0]
	require.NoError(t, s.Close())
	opts := s.opts
	opts.Capabilities = append([]Capability{}, opts.Capabilities...)
	opts.Capabilities[1].MaxLevel = 3
	s2, e := Open(path, opts)
	require.NoError(t, e)
	defer s2.Close()
	require.Error(t, s2.Decide(ctx, a.ID, a.Digest, true, "human"))
}
func TestApprovalPayloadImmutableAtSQLBoundary(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	_, _, e := s.Enqueue(ctx, spec("send", "immutable"))
	require.NoError(t, e)
	_, e = s.db.ExecContext(ctx, `UPDATE agent_approvals SET body=json_set(body,'$.payload.kind','read')`)
	require.Error(t, e)
}
func TestSymlinkAndForeignDBRefused(t *testing.T) {
	s, _, path := setup(t)
	link := filepath.Join(filepath.Dir(path), "link.db")
	require.NoError(t, os.Symlink(path, link))
	_, e := Open(link, s.opts)
	require.Error(t, e)
	dir := filepath.Join(t.TempDir(), "wide")
	require.NoError(t, os.Mkdir(dir, 0755))
	_, e = Open(filepath.Join(dir, "db"), s.opts)
	require.Error(t, e)
}

func TestRunsPreserveFailedAttemptsAndExpiredApprovalCanRefresh(t *testing.T) {
	s, now, _ := setup(t)
	ctx := context.Background()
	task, _, e := s.Enqueue(ctx, spec("read", "runs"))
	require.NoError(t, e)
	run, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NoError(t, s.Fail(ctx, task.ID, run.LeaseToken, "transient", true))
	*now = now.Add(time.Minute)
	run, e = s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NoError(t, s.Complete(ctx, task.ID, run.LeaseToken, Result{Summary: "delivered"}))
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	require.Len(t, snap.Runs, 2)
	require.Equal(t, "failed", snap.Runs[0].Status)
	require.Equal(t, "delivered", snap.Runs[1].Result.Summary)
	task, _, e = s.Enqueue(ctx, spec("send", "refresh"))
	require.NoError(t, e)
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	old := snap.Outbox[0]
	*now = now.Add(48 * time.Hour)
	require.NoError(t, s.Retry(ctx, task.ID))
	require.Error(t, s.Decide(ctx, old.ID, old.Digest, true, "human"))
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	require.Len(t, snap.Outbox, 2)
	require.Equal(t, "superseded", snap.Outbox[0].Status)
}

func TestBlockedDependencyPropagatesAndResumesAfterRepair(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	a, _, e := s.Enqueue(ctx, spec("read", "root"))
	require.NoError(t, e)
	child := spec("read", "child")
	child.Dependencies = []string{a.ID}
	b, _, e := s.Enqueue(ctx, child)
	require.NoError(t, e)
	grand := spec("read", "grandchild")
	grand.Dependencies = []string{b.ID}
	_, _, e = s.Enqueue(ctx, grand)
	require.NoError(t, e)
	require.NoError(t, s.Cancel(ctx, a.ID))
	for i := 0; i < 2; i++ {
		task, e := s.Claim(ctx, "w", time.Minute)
		require.NoError(t, e)
		require.Nil(t, task)
	}
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	for _, task := range snap.Tasks {
		if task.ID != a.ID {
			require.Equal(t, "blocked", task.Status)
		}
	}
	require.NoError(t, s.Retry(ctx, a.ID))
	run, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Equal(t, a.ID, run.ID)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{}))
	run, e = s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, run)
	require.Equal(t, b.ID, run.ID)
}

func TestRunRateBudgetIsAtomicAndSurvivesReopen(t *testing.T) {
	s, now, path := setup(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		_, _, e := s.Enqueue(ctx, spec("read", string(rune('a'+i))))
		require.NoError(t, e)
	}
	require.NoError(t, s.Close())
	opts := s.opts
	opts.MaxRunsPerHour = 1
	limited, e := Open(path, opts)
	require.NoError(t, e)
	var wg sync.WaitGroup
	wins := make(chan *Task, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, e := limited.Claim(ctx, "w", time.Minute)
			require.NoError(t, e)
			if task != nil {
				wins <- task
			}
		}()
	}
	wg.Wait()
	close(wins)
	var winner *Task
	for task := range wins {
		require.Nil(t, winner)
		winner = task
	}
	require.NotNil(t, winner)
	require.NoError(t, limited.Complete(ctx, winner.ID, winner.LeaseToken, Result{}))
	require.NoError(t, limited.Close())
	reopened, e := Open(path, opts)
	require.NoError(t, e)
	defer reopened.Close()
	task, e := reopened.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, task)
	*now = now.Add(time.Hour + time.Second)
	task, e = reopened.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, task)
}

func TestCompletedHistoryDoesNotExhaustActiveCapacity(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	var first Task
	for i := 0; i < 2005; i++ {
		task, _, e := s.Enqueue(ctx, spec("read", fmt.Sprintf("history-%04d", i)))
		require.NoError(t, e, "task %d", i)
		if i == 0 {
			first = task
		}
		run, e := s.Claim(ctx, "worker", time.Minute)
		require.NoError(t, e)
		require.NotNil(t, run)
		require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "archived history"}))
	}
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	require.LessOrEqual(t, len(snap.Tasks), 200)
	require.Len(t, snap.Runs, 2000)
	old, replay, e := s.Enqueue(ctx, spec("read", "history-0000"))
	require.NoError(t, e)
	require.True(t, replay)
	require.Equal(t, first.ID, old.ID)
	require.Equal(t, "succeeded", old.Status)
	next := spec("read", "after-history")
	next.Dependencies = []string{first.ID}
	task, _, e := s.Enqueue(ctx, next)
	require.NoError(t, e)
	run, e := s.Claim(ctx, "worker", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, run)
	require.Equal(t, task.ID, run.ID)
	var count int
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_tasks`).Scan(&count))
	require.Equal(t, 2006, count)
	archived, e := s.Get(ctx, first.ID)
	require.NoError(t, e)
	require.Equal(t, "archived history", archived.Result.Summary)
	page, e := s.History(ctx, "", 200)
	require.NoError(t, e)
	require.Len(t, page, 200)
	nextPage, e := s.History(ctx, page[len(page)-1].ID, 200)
	require.NoError(t, e)
	require.Len(t, nextPage, 200)
	seen := map[string]bool{}
	for _, task := range page {
		seen[task.ID] = true
	}
	for _, task := range nextPage {
		require.False(t, seen[task.ID])
	}
	_, e = s.History(ctx, "invalid", 200)
	require.Error(t, e)
	_, e = s.History(ctx, "", 201)
	require.Error(t, e)
}

func TestTaskInputPreservesExactJSONNumbers(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	request := spec("read", "exact-number")
	request.Input = json.RawMessage(`{"integer":9007199254740993,"decimal":0.12345678901234567890123456789}`)
	task, _, e := s.Enqueue(ctx, request)
	require.NoError(t, e)
	require.Contains(t, string(task.Input), "9007199254740993")
	require.Contains(t, string(task.Input), "0.12345678901234567890123456789")
	stored, e := s.Get(ctx, task.ID)
	require.NoError(t, e)
	require.Equal(t, string(task.Input), string(stored.Input))
	_, replay, e := s.Enqueue(ctx, request)
	require.NoError(t, e)
	require.True(t, replay)
}

func TestDependentApprovalWaitsAndBindsFinalEvidence(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	dependency, _, e := s.Enqueue(ctx, spec("read", "evidence"))
	require.NoError(t, e)
	request := spec("send", "dependent-sensitive")
	request.Dependencies = []string{dependency.ID}
	task, _, e := s.Enqueue(ctx, request)
	require.NoError(t, e)
	require.Equal(t, "queued", task.Status)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	require.Empty(t, snap.Outbox)
	run, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Equal(t, dependency.ID, run.ID)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "Exact private evidence", Data: json.RawMessage(`{"value":9007199254740993}`)}))
	run, e = s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, run)
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	require.Len(t, snap.Outbox, 1)
	approval := snap.Outbox[0]
	require.Contains(t, string(approval.Payload), "Exact private evidence")
	require.Contains(t, string(approval.Payload), "result_sha256")
	require.Contains(t, string(approval.Payload), dependency.ID)
	require.NoError(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	_, e = s.db.ExecContext(ctx, `UPDATE agent_tasks SET body=json_set(body,'$.result.summary','Changed after approval') WHERE id=?`, dependency.ID)
	require.NoError(t, e)
	run, e = s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, run)
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	require.Len(t, snap.Outbox, 2)
	require.Equal(t, "superseded", snap.Outbox[0].Status)
	fresh := snap.Outbox[1]
	require.NotEqual(t, approval.Digest, fresh.Digest)
	require.Contains(t, string(fresh.Payload), "Changed after approval")
	require.Error(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	require.NoError(t, s.Decide(ctx, fresh.ID, fresh.Digest, true, "human"))
	run, e = s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, run)
	require.Equal(t, task.ID, run.ID)
}
func TestDecisionRejectsDependencyChangedOrNoLongerReady(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	dep, _, e := s.Enqueue(ctx, spec("read", "ready"))
	require.NoError(t, e)
	run, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NoError(t, s.Complete(ctx, run.ID, run.LeaseToken, Result{Summary: "version one"}))
	request := spec("send", "waiting")
	request.Dependencies = []string{dep.ID}
	_, _, e = s.Enqueue(ctx, request)
	require.NoError(t, e)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	approval := snap.Outbox[0]
	_, e = s.db.ExecContext(ctx, `UPDATE agent_tasks SET body=json_set(body,'$.status','queued') WHERE id=?`, dep.ID)
	require.NoError(t, e)
	require.Error(t, s.Decide(ctx, approval.ID, approval.Digest, true, "human"))
	snap, e = s.Snapshot(ctx)
	require.NoError(t, e)
	require.Equal(t, "superseded", snap.Outbox[0].Status)
}
func TestCapabilityPolicyRefInvalidatesApproval(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	_, _, e := s.Enqueue(ctx, spec("send", "policy-reference"))
	require.NoError(t, e)
	snap, e := s.Snapshot(ctx)
	require.NoError(t, e)
	approval := snap.Outbox[0]
	require.NoError(t, s.Close())
	options := s.opts
	options.Capabilities = append([]Capability{}, options.Capabilities...)
	options.Capabilities[1].PolicyRef = "new-model-config-digest"
	changed, e := Open(path, options)
	require.NoError(t, e)
	defer changed.Close()
	require.Error(t, changed.Decide(ctx, approval.ID, approval.Digest, true, "human"))
}

func TestApprovalIdentifiesBoundDestination(t *testing.T) {
	s, _, path := setup(t)
	require.NoError(t, s.Close())
	options := s.opts
	options.Capabilities = append([]Capability{}, options.Capabilities...)
	options.Capabilities[1].Destination = "codex / synthetic-model / api.example"
	configured, e := Open(path, options)
	require.NoError(t, e)
	defer configured.Close()
	_, _, e = configured.Enqueue(context.Background(), spec("send", "destination"))
	require.NoError(t, e)
	snapshot, e := configured.Snapshot(context.Background())
	require.NoError(t, e)
	require.Contains(t, string(snapshot.Outbox[0].Payload), `"destination":"codex / synthetic-model / api.example"`)
	approval := snapshot.Outbox[0]
	require.NoError(t, configured.Decide(context.Background(), approval.ID, approval.Digest, true, "human"))
	require.NoError(t, configured.Close())
	options.Capabilities[1].Destination = "codex / changed-model / other.example"
	changed, e := Open(path, options)
	require.NoError(t, e)
	defer changed.Close()
	run, e := changed.Claim(context.Background(), "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, run)
	snapshot, e = changed.Snapshot(context.Background())
	require.NoError(t, e)
	require.Len(t, snapshot.Outbox, 2)
	require.Equal(t, "superseded", snapshot.Outbox[0].Status)
	require.Contains(t, string(snapshot.Outbox[1].Payload), "other.example")
}
