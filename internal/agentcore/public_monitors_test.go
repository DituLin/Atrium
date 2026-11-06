package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func monitorSpec() PublicMonitorSpec {
	return PublicMonitorSpec{ID: "synthetic", Title: "Synthetic public monitor", Sources: []PublicMonitorSource{{ID: "alpha", URL: "https://example.com/alpha"}, {ID: "beta", URL: "https://example.com/beta"}}, IntervalSeconds: 300, Priority: 40}
}
func monitorStore(t *testing.T) (*Store, *time.Time, string) {
	t.Helper()
	s, now, path := setup(t)
	for _, c := range []Capability{{Name: "public.monitor.fetch", Risk: "read", MaxLevel: 1, Available: true}, {Name: "public.monitor.report", Risk: "local", MaxLevel: 3, Available: true}} {
		s.capabilities[c.Name] = c
		s.opts.Capabilities = append(s.opts.Capabilities, c)
	}
	return s, now, path
}
func monitorArtifact(body, media string) Artifact {
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	return Artifact{Path: sha + ".txt", SHA256: sha, Bytes: int64(len(body)), MediaType: media}
}
func onlyMonitor(t *testing.T, s *Store) PublicMonitor {
	t.Helper()
	all, e := s.PublicMonitors(context.Background())
	require.NoError(t, e)
	require.Len(t, all, 1)
	return all[0]
}
func monitorCompleteCycle(t *testing.T, s *Store, c PublicMonitorCycle, tag string, alter ...func(*PublicMonitorFetchResult, *Artifact)) (string, Artifact, PublicMonitorProof) {
	t.Helper()
	ctx := context.Background()
	m := onlyMonitor(t, s)
	proof := PublicMonitorProof{Schema: 1, MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID, Sources: []PublicMonitorEvidence{}, CoverageComplete: true}
	ids := []string{}
	for _, source := range m.Sources {
		input, _ := json.Marshal(PublicMonitorTaskInput{MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID, SourceID: source.ID})
		task, _, err := s.Enqueue(ctx, TaskSpec{Kind: "public.monitor.fetch", Title: "Fetch synthetic", SourceKey: PublicMonitorTaskSourceKey(c.ID, source.ID), Input: input, Priority: m.Priority})
		require.NoError(t, err)
		require.NoError(t, s.BindPublicMonitorTask(ctx, c.ID, source.ID, task.ID))
		active, err := s.Claim(ctx, "synthetic", time.Minute)
		require.NoError(t, err)
		require.NotNil(t, active)
		require.Equal(t, task.ID, active.ID)
		a := monitorArtifact(source.ID+tag, "text/plain")
		data := PublicMonitorFetchResult{Schema: 1, MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID, SourceID: source.ID, RequestedURL: source.URL, FinalURL: source.URL, SourceSHA256: a.SHA256, SourceBytes: a.Bytes, RetrievedAt: s.opts.Now().UTC(), Truncated: false}
		for _, mutate := range alter {
			mutate(&data, &a)
		}
		raw, _ := json.Marshal(data)
		require.NoError(t, s.Complete(ctx, task.ID, active.LeaseToken, Result{Artifacts: []Artifact{a}, Data: raw}))
		proof.Sources = append(proof.Sources, PublicMonitorEvidence{SourceID: source.ID, TaskID: task.ID, RunID: active.RunID, RequestedURL: source.URL, FinalURL: source.URL, SHA256: a.SHA256, Bytes: a.Bytes, RetrievedAt: data.RetrievedAt, Artifact: a})
		ids = append(ids, task.ID)
	}
	input, _ := json.Marshal(PublicMonitorTaskInput{MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID})
	report, _, err := s.Enqueue(ctx, TaskSpec{Kind: "public.monitor.report", Title: "Report synthetic", SourceKey: PublicMonitorTaskSourceKey(c.ID, ""), Input: input, Priority: m.Priority, Dependencies: ids})
	require.NoError(t, err)
	require.NoError(t, s.BindPublicMonitorTask(ctx, c.ID, "", report.ID))
	active, err := s.Claim(ctx, "synthetic", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, active)
	require.Equal(t, report.ID, active.ID)
	a := monitorArtifact("Synthetic report "+c.ID, "text/markdown")
	data, _ := json.Marshal(proof)
	require.NoError(t, s.Complete(ctx, report.ID, active.LeaseToken, Result{Artifacts: []Artifact{a}, Data: data}))
	return report.ID, a, proof
}
func TestPublicMonitorNormalizationBoundsAndCanonicalRevision(t *testing.T) {
	spec := monitorSpec()
	a, revision, err := NormalizePublicMonitorSpec(spec)
	require.NoError(t, err)
	spec.Sources[0], spec.Sources[1] = spec.Sources[1], spec.Sources[0]
	b, again, err := NormalizePublicMonitorSpec(spec)
	require.NoError(t, err)
	require.Equal(t, a, b)
	require.Equal(t, revision, again)
	spec.Sources[0].URL += "/changed"
	_, different, err := NormalizePublicMonitorSpec(spec)
	require.NoError(t, err)
	require.NotEqual(t, revision, different)
	for _, bad := range []string{"http://example.com/a", "https://user:pass@example.com/a", "https://example.com/a?q=1", "https://example.com/a#x", "https://example.com:8443/a", "https://localhost/a", "https://127.0.0.1/a"} {
		spec := monitorSpec()
		spec.Sources[0].URL = bad
		_, _, err := NormalizePublicMonitorSpec(spec)
		require.Error(t, err, bad)
	}
	for _, bad := range []int{0, 299, 604801} {
		spec := monitorSpec()
		spec.IntervalSeconds = bad
		_, _, err := NormalizePublicMonitorSpec(spec)
		require.Error(t, err)
	}
	spec = monitorSpec()
	spec.Sources = append(spec.Sources, spec.Sources[0])
	_, _, err = NormalizePublicMonitorSpec(spec)
	require.Error(t, err)
}
func TestPublicMonitorBeginRestartAndConcurrentDedup(t *testing.T) {
	s, _, path := monitorStore(t)
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, s)
	results := make(chan PublicMonitorCycle, 12)
	errs := make(chan error, 12)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
			results <- c
			errs <- e
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}
	id := ""
	for c := range results {
		if id == "" {
			id = c.ID
		}
		require.Equal(t, id, c.ID)
	}
	require.NoError(t, s.Close())
	next, err := Open(path, s.opts)
	require.NoError(t, err)
	defer next.Close()
	cycle, err := next.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	require.Equal(t, id, cycle.ID)
	due, err := next.DuePublicMonitors(ctx, 16)
	require.NoError(t, err)
	require.Len(t, due, 1)
}
func TestPublicMonitorAcceptanceAdvancesOnlyCompleteBoundEvidence(t *testing.T) {
	s, now, _ := monitorStore(t)
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	for i, tag := range []string{"same", "same", "changed"} {
		m := onlyMonitor(t, s)
		cycle, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
		require.NoError(t, err)
		require.Error(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, "missing", Artifact{}, PublicMonitorProof{}))
		report, a, proof := monitorCompleteCycle(t, s, cycle, tag)
		invalid := proof
		invalid.Sources = append([]PublicMonitorEvidence(nil), proof.Sources...)
		invalid.Sources[0].SHA256 = strings.Repeat("0", 64)
		require.Error(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, report, a, invalid))
		require.Equal(t, m.Baseline, onlyMonitor(t, s).Baseline)
		incomplete := proof
		incomplete.CoverageComplete = false
		require.Error(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, report, a, incomplete))
		require.NoError(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, report, a, proof))
		require.NoError(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, report, a, proof))
		accepted, err := s.GetPublicMonitorCycle(ctx, cycle.ID)
		require.NoError(t, err)
		require.Equal(t, []string{"initial", "unchanged", "changed"}[i], accepted.Classification)
		require.Equal(t, "accepted", accepted.State)
		require.Equal(t, 2, len(onlyMonitor(t, s).Baseline))
		require.Equal(t, "active", onlyMonitor(t, s).State)
		_, err = s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
		require.ErrorIs(t, err, ErrConflict)
		*now = now.Add(5 * time.Minute)
	}
}
func TestPublicMonitorConfigPauseResumeAndFailureFences(t *testing.T) {
	s, now, _ := monitorStore(t)
	ctx := context.Background()
	spec := monitorSpec()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{spec}))
	m := onlyMonitor(t, s)
	cycle, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	require.NoError(t, s.PausePublicMonitor(ctx, m.ID, m.Generation))
	paused := onlyMonitor(t, s)
	require.Equal(t, "paused", paused.State)
	require.Greater(t, paused.Generation, m.Generation)
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{spec}))
	require.Equal(t, "paused", onlyMonitor(t, s).State)
	require.ErrorIs(t, s.ResumePublicMonitor(ctx, m.ID, m.Generation), ErrConflict)
	require.NoError(t, s.ResumePublicMonitor(ctx, m.ID, paused.Generation))
	old, err := s.GetPublicMonitorCycle(ctx, cycle.ID)
	require.NoError(t, err)
	require.Equal(t, "superseded", old.State)
	for i := 1; i <= 3; i++ {
		m = onlyMonitor(t, s)
		cycle, err = s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
		require.NoError(t, err)
		require.NoError(t, s.FailPublicMonitorCycle(ctx, cycle.ID, "source_failed"))
		require.NoError(t, s.FailPublicMonitorCycle(ctx, cycle.ID, "source_failed"))
		require.Equal(t, i, onlyMonitor(t, s).ConsecutiveFailures)
		*now = now.Add(10 * time.Minute)
	}
	stopped := onlyMonitor(t, s)
	require.Equal(t, "needs_review", stopped.State)
	require.Nil(t, stopped.NextDueAt)
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{spec}))
	require.Equal(t, "needs_review", onlyMonitor(t, s).State)
	require.NoError(t, s.SyncPublicMonitors(ctx, nil))
	retired := onlyMonitor(t, s)
	require.Equal(t, "retired", retired.State)
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{spec}))
	readded := onlyMonitor(t, s)
	require.Greater(t, readded.Generation, retired.Generation)
	require.Equal(t, "active", readded.State)
	cycle, err = s.BeginPublicMonitorCycle(ctx, readded.ID, readded.Generation)
	require.NoError(t, err)
	spec.Sources[0].URL += "/new"
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{spec}))
	require.ErrorIs(t, s.BindPublicMonitorTask(ctx, cycle.ID, "alpha", "fake"), ErrConflict)
	current := onlyMonitor(t, s)
	require.Empty(t, current.Baseline)
	require.NotEqual(t, readded.Revision, current.Revision)
}
func TestPublicMonitorBindingRejectsWrongOwnershipAndDependencies(t *testing.T) {
	for _, name := range []string{"input", "source key", "priority", "kind", "deps"} {
		t.Run(name, func(t *testing.T) {
			s, _, _ := monitorStore(t)
			ctx := context.Background()
			require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
			m := onlyMonitor(t, s)
			c, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
			require.NoError(t, err)
			in := PublicMonitorTaskInput{MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID, SourceID: "alpha"}
			if name == "input" {
				in.SourceID = "beta"
			}
			input, _ := json.Marshal(in)
			spec := TaskSpec{Kind: "public.monitor.fetch", Title: "Synthetic bad " + name, Input: input, SourceKey: PublicMonitorTaskSourceKey(c.ID, "alpha"), Priority: m.Priority}
			switch name {
			case "source key":
				spec.SourceKey = "unowned"
			case "priority":
				spec.Priority++
			case "kind":
				spec.Kind = "read"
			case "deps":
				dep, _, e := s.Enqueue(ctx, TaskSpec{Kind: "read", Title: "Dependency", SourceKey: "dummy-dep"})
				require.NoError(t, e)
				spec.Dependencies = []string{dep.ID}
			}
			task, _, e := s.Enqueue(ctx, spec)
			require.NoError(t, e)
			require.ErrorIs(t, s.BindPublicMonitorTask(ctx, c.ID, "alpha", task.ID), ErrInvalid)
		})
	}
	s, _, _ := monitorStore(t)
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, s)
	c, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	input, _ := json.Marshal(PublicMonitorTaskInput{MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID})
	report, _, err := s.Enqueue(ctx, TaskSpec{Kind: "public.monitor.report", Title: "Early report", Input: input, SourceKey: PublicMonitorTaskSourceKey(c.ID, ""), Priority: m.Priority})
	require.NoError(t, err)
	require.Error(t, s.BindPublicMonitorTask(ctx, c.ID, "", report.ID))
}
func TestPublicMonitorAcceptanceRollbackAndHistoryRetention(t *testing.T) {
	s, now, _ := monitorStore(t)
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, s)
	cycle, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	report, a, proof := monitorCompleteCycle(t, s, cycle, "stable")
	_, err = s.db.Exec(`CREATE TRIGGER reject_public_update BEFORE UPDATE ON agent_public_monitors BEGIN SELECT RAISE(ABORT,'synthetic rollback'); END`)
	require.NoError(t, err)
	require.Error(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, report, a, proof))
	stored, err := s.GetPublicMonitorCycle(ctx, cycle.ID)
	require.NoError(t, err)
	require.NotEqual(t, "accepted", stored.State)
	require.Empty(t, onlyMonitor(t, s).Baseline)
	_, err = s.db.Exec(`DROP TRIGGER reject_public_update`)
	require.NoError(t, err)
	require.NoError(t, s.AcceptPublicMonitorCycle(ctx, cycle.ID, report, a, proof))
	for i := 0; i < 135; i++ {
		*now = now.Add(10 * time.Minute)
		m = onlyMonitor(t, s)
		if m.State == "needs_review" {
			require.NoError(t, s.ResumePublicMonitor(ctx, m.ID, m.Generation))
			m = onlyMonitor(t, s)
		}
		c, e := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
		require.NoError(t, e)
		require.NoError(t, s.FailPublicMonitorCycle(ctx, c.ID, "source_failed"))
	}
	history, err := s.PublicMonitorCycles(ctx, m.ID, "", 128)
	require.NoError(t, err)
	require.LessOrEqual(t, len(history), 128)
	_, err = s.GetPublicMonitorCycle(ctx, cycle.ID)
	require.NoError(t, err, "last accepted cycle must remain")
	task, err := s.Get(ctx, report)
	require.NoError(t, err)
	require.Equal(t, "succeeded", task.Status, "task evidence never pruned")
	_, err = s.PublicMonitorCycles(ctx, "", "missing", 128)
	require.Error(t, err)
	all := []PublicMonitorSpec{}
	for i := 0; i < 16; i++ {
		sp := monitorSpec()
		sp.ID = fmt.Sprintf("monitor-%d", i)
		all = append(all, sp)
	}
	require.Error(t, s.SyncPublicMonitors(ctx, all), "16 new IDs plus retained original exceed cumulative bound")
}

func TestPublicMonitorRejectsIncompleteFetchMetadataWithoutBaselineAdvance(t *testing.T) {
	for _, name := range []string{"truncated", "wrong request", "wrong hash", "wrong size", "future clock", "before run", "unsafe redirect", "extra source", "duplicate source", "wrong run"} {
		t.Run(name, func(t *testing.T) {
			s, now, _ := monitorStore(t)
			ctx := context.Background()
			require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
			m := onlyMonitor(t, s)
			c, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
			require.NoError(t, err)
			report, a, proof := monitorCompleteCycle(t, s, c, "synthetic", func(data *PublicMonitorFetchResult, artifact *Artifact) {
				switch name {
				case "truncated":
					data.Truncated = true
				case "wrong request":
					data.RequestedURL = "https://example.com/wrong"
				case "wrong hash":
					data.SourceSHA256 = strings.Repeat("0", 64)
				case "wrong size":
					data.SourceBytes++
				case "future clock":
					data.RetrievedAt = now.Add(time.Hour)
				case "before run":
					data.RetrievedAt = now.Add(-time.Hour)
				case "unsafe redirect":
					data.FinalURL = "https://127.0.0.1/private"
				}
			})
			switch name {
			case "extra source":
				extra := proof.Sources[0]
				extra.SourceID = "extra"
				proof.Sources = append(proof.Sources, extra)
			case "duplicate source":
				proof.Sources[1] = proof.Sources[0]
			case "wrong run":
				proof.Sources[0].RunID = "wrong"
			}
			require.ErrorIs(t, s.AcceptPublicMonitorCycle(ctx, c.ID, report, a, proof), ErrInvalid)
			require.Empty(t, onlyMonitor(t, s).Baseline)
			cycle, err := s.GetPublicMonitorCycle(ctx, c.ID)
			require.NoError(t, err)
			require.Equal(t, "running", cycle.State)
		})
	}
}
func TestPublicMonitorProofInputRemainsUnmodifiedAndTaskBindingReplays(t *testing.T) {
	s, _, _ := monitorStore(t)
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, s)
	c, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	report, a, proof := monitorCompleteCycle(t, s, c, "same")
	for _, evidence := range proof.Sources {
		require.NoError(t, s.BindPublicMonitorTask(ctx, c.ID, evidence.SourceID, evidence.TaskID))
	}
	require.NoError(t, s.BindPublicMonitorTask(ctx, c.ID, "", report))
	proof.Sources[0], proof.Sources[1] = proof.Sources[1], proof.Sources[0]
	before, _ := json.Marshal(proof)
	require.NoError(t, s.AcceptPublicMonitorCycle(ctx, c.ID, report, a, proof))
	after, _ := json.Marshal(proof)
	require.Equal(t, string(before), string(after))
}
func TestPublicMonitorLegacySchemaAndConsistentSQLiteCopy(t *testing.T) {
	s, _, path := monitorStore(t)
	ctx := context.Background()
	_, err := s.db.Exec(`DROP TABLE agent_public_monitor_tasks; DROP TABLE agent_public_monitor_cycles; DROP TABLE agent_public_monitors`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	next, err := Open(path, s.opts)
	require.NoError(t, err)
	defer next.Close()
	require.NoError(t, next.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, next)
	c, err := next.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	input, _ := json.Marshal(PublicMonitorTaskInput{MonitorID: m.ID, Generation: m.Generation, CycleID: c.ID, SourceID: "alpha"})
	task, _, err := next.Enqueue(ctx, TaskSpec{Kind: "public.monitor.fetch", Title: "Synthetic resumable fetch", SourceKey: PublicMonitorTaskSourceKey(c.ID, "alpha"), Priority: m.Priority, Input: input})
	require.NoError(t, err)
	require.NoError(t, next.BindPublicMonitorTask(ctx, c.ID, "alpha", task.ID))
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	backup := filepath.Join(dir, "backup.db")
	_, err = next.db.Exec(`VACUUM INTO ?`, backup)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(backup, 0600))
	restored, err := Open(backup, next.opts)
	require.NoError(t, err)
	defer restored.Close()
	cycle, err := restored.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	require.Equal(t, c.ID, cycle.ID)
	require.Equal(t, task.ID, cycle.Tasks["alpha"])
	require.Equal(t, m.Generation, onlyMonitor(t, restored).Generation)
	original, err := next.Get(ctx, task.ID)
	require.NoError(t, err)
	copied, err := restored.Get(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, original, copied)
}
func TestPublicMonitorGlobalRetentionKeepsActiveAndLastAccepted(t *testing.T) {
	s, now, _ := monitorStore(t)
	ctx := context.Background()
	require.NoError(t, s.SyncPublicMonitors(ctx, []PublicMonitorSpec{monitorSpec()}))
	m := onlyMonitor(t, s)
	accepted, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	report, a, proof := monitorCompleteCycle(t, s, accepted, "baseline")
	require.NoError(t, s.AcceptPublicMonitorCycle(ctx, accepted.ID, report, a, proof))
	*now = now.Add(5 * time.Minute)
	m = onlyMonitor(t, s)
	active, err := s.BeginPublicMonitorCycle(ctx, m.ID, m.Generation)
	require.NoError(t, err)
	specs := []PublicMonitorSpec{monitorSpec()}
	for i := 0; i < 5; i++ {
		spec := monitorSpec()
		spec.ID = fmt.Sprintf("extra-%d", i)
		specs = append(specs, spec)
	}
	require.NoError(t, s.SyncPublicMonitors(ctx, specs))
	for _, spec := range specs[1:] {
		for i := 0; i < 108; i++ {
			all, e := s.PublicMonitors(ctx)
			require.NoError(t, e)
			var current PublicMonitor
			for _, item := range all {
				if item.ID == spec.ID {
					current = item
				}
			}
			if current.State == "needs_review" {
				require.NoError(t, s.ResumePublicMonitor(ctx, current.ID, current.Generation))
				current.Generation++
			}
			*now = now.Add(10 * time.Minute)
			c, e := s.BeginPublicMonitorCycle(ctx, current.ID, current.Generation)
			require.NoError(t, e)
			require.NoError(t, s.FailPublicMonitorCycle(ctx, c.ID, "source_failed"))
		}
	}
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM agent_public_monitor_cycles`).Scan(&count))
	require.Equal(t, 512, count)
	for _, id := range []string{active.ID, accepted.ID} {
		_, err = s.GetPublicMonitorCycle(ctx, id)
		require.NoError(t, err)
	}
	task, err := s.Get(ctx, report)
	require.NoError(t, err)
	require.Equal(t, "succeeded", task.Status)
}
