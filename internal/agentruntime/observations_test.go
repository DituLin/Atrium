package agentruntime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestObservationStorageMetadataBoundaries(t *testing.T) {
	e, _ := runtimeFixture(t)
	require.NoError(t, os.MkdirAll(e.Tools.Config.ArtifactDir, 0700))
	path := filepath.Join(e.Tools.Config.ArtifactDir, "fixture.txt")
	require.NoError(t, os.WriteFile(path, []byte("synthetic private marker"), 0600))
	m := e.measureStorage(context.Background())
	require.True(t, m.Complete)
	require.GreaterOrEqual(t, m.Bytes, int64(24))
	require.GreaterOrEqual(t, m.Files, int64(1))
	require.NoError(t, os.Symlink(path, filepath.Join(e.Tools.Config.ArtifactDir, "link")))
	m = e.measureStorage(context.Background())
	require.False(t, m.Complete)
	require.Equal(t, "unsafe_state_symlink", m.ErrorCode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m = e.measureStorage(ctx)
	require.False(t, m.Complete)
	require.Equal(t, "storage_scan_timeout", m.ErrorCode)
}

func TestObservationsContinueBeforePerceptionBarrier(t *testing.T) {
	e, _ := runtimeFixture(t)
	e.Tools.Config.MaxStorageMB = 1
	require.NoError(t, os.MkdirAll(e.Tools.Config.ArtifactDir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.ArtifactDir, "budget.txt"), make([]byte, 2<<20), 0600))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("engine did not stop")
		}
	}()
	require.Eventually(t, func() bool {
		r, err := e.Store.ObservationReport(context.Background())
		return err == nil && r.SampleCount > 0
	}, 3*time.Second, 20*time.Millisecond)
	report, err := e.Store.ObservationReport(context.Background())
	require.NoError(t, err)
	require.NotNil(t, report.Latest)
	require.True(t, report.Latest.Storage.Complete)
	require.GreaterOrEqual(t, report.Latest.Storage.Bytes, int64(2<<20))
	snap, err := e.Store.Snapshot(context.Background())
	require.NoError(t, err)
	require.Empty(t, snap.Runs, "storage barrier must still prevent work")
}

func TestObservationLoopUsesFreshIdentity(t *testing.T) {
	e, _ := runtimeFixture(t)
	for n := int64(1); n <= 2; n++ {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); e.observe(ctx) }()
		require.Eventually(t, func() bool {
			r, err := e.Store.ObservationReport(context.Background())
			return err == nil && int64(r.SampleCount) >= n
		}, 3*time.Second, 20*time.Millisecond)
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("observer did not stop")
		}
	}
	r, err := e.Store.ObservationReport(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, r.InstanceCount)
	require.Zero(t, r.SampledCoverageMS, "new process must not extend earlier coverage")
}

func TestObservationStorageDepthLimit(t *testing.T) {
	e, _ := runtimeFixture(t)
	dir := e.Tools.Config.ArtifactDir
	for n := 0; n < 65; n++ {
		require.NoError(t, os.MkdirAll(dir, 0700))
		dir = filepath.Join(dir, "nested")
	}
	m := e.measureStorage(context.Background())
	require.False(t, m.Complete, "deep state must produce a bounded partial measurement")
	require.Equal(t, "storage_scan_limit", m.ErrorCode)
}

func TestObservationStorageSmallEntryBudget(t *testing.T) {
	e, _ := runtimeFixture(t)
	e.Tools.Config.DataDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.DataDir, "agent.db"), nil, 0600))
	dir := filepath.Join(e.Tools.Config.DataDir, "artifacts")
	require.NoError(t, os.Mkdir(dir, 0700))
	for n := 0; n < 257; n++ {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("item-%03d", n)), []byte("abc"), 0600))
	}
	for _, budget := range []int{2, 10, 128, 259, 400} {
		m := e.measureStorageWithLimits(context.Background(), budget, 64)
		if budget < 259 {
			require.False(t, m.Complete)
			require.Equal(t, "storage_scan_limit", m.ErrorCode)
			require.EqualValues(t, budget-1, m.Files, "database and root directory each consume an entry")
			require.EqualValues(t, 3*(budget-2), m.Bytes)
		} else {
			require.True(t, m.Complete)
			require.Empty(t, m.ErrorCode)
			require.EqualValues(t, 258, m.Files)
			require.EqualValues(t, 771, m.Bytes)
		}
	}
}

// Cancel during the scan deterministically, without relying on disk speed or a
// timing race. This still uses actual directories/files and a real cancellation.
type observationCancelContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *observationCancelContext) Err() error {
	c.checks++
	if c.checks == 100 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestObservationStorageCancellationDuringBatch(t *testing.T) {
	e, _ := runtimeFixture(t)
	e.Tools.Config.DataDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.DataDir, "agent.db"), nil, 0600))
	dir := filepath.Join(e.Tools.Config.DataDir, "artifacts")
	require.NoError(t, os.Mkdir(dir, 0700))
	for n := 0; n < 400; n++ {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("item-%03d", n)), []byte("abc"), 0600))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scanCtx := &observationCancelContext{Context: ctx, cancel: cancel}
	m := e.measureStorageWithLimits(scanCtx, 20000, 64)
	require.False(t, m.Complete)
	require.Equal(t, "storage_scan_timeout", m.ErrorCode)
	require.Positive(t, m.Files)
	require.Less(t, m.Files, int64(128), "must stop during the first batch")
}

func TestObservationStorageRejectsLinksAndSpecialWithoutReading(t *testing.T) {
	for _, mode := range []string{"root-link", "directory-link", "file-link", "fifo"} {
		t.Run(mode, func(t *testing.T) {
			e, _ := runtimeFixture(t)
			e.Tools.Config.DataDir = t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.DataDir, "agent.db"), nil, 0600))
			dir := filepath.Join(e.Tools.Config.DataDir, "artifacts")
			outside := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(outside, "private"), []byte("must not count"), 0600))
			if mode == "root-link" {
				link := filepath.Join(t.TempDir(), "linked-state")
				require.NoError(t, os.Symlink(e.Tools.Config.DataDir, link))
				e.Tools.Config.DataDir = link
			} else if mode == "directory-link" {
				require.NoError(t, os.Symlink(outside, dir))
			} else {
				require.NoError(t, os.Mkdir(dir, 0700))
				if mode == "file-link" {
					require.NoError(t, os.Symlink(filepath.Join(outside, "private"), filepath.Join(dir, "link")))
				} else {
					require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600))
				}
			}
			m := e.measureStorage(context.Background())
			require.False(t, m.Complete)
			if mode == "root-link" {
				require.Zero(t, m.Files)
			} else {
				require.EqualValues(t, 1, m.Files)
			}
			require.Zero(t, m.Bytes)
			want := "unsafe_state_symlink"
			if mode == "fifo" {
				want = "storage_scan_failed"
			}
			require.Equal(t, want, m.ErrorCode)
		})
	}
}

func TestObservationStorageMissingRequiredStateIsIncomplete(t *testing.T) {
	for _, missing := range []string{"root", "database"} {
		t.Run(missing, func(t *testing.T) {
			e, _ := runtimeFixture(t)
			e.Tools.Config.DataDir = t.TempDir()
			if missing == "root" {
				e.Tools.Config.DataDir = filepath.Join(e.Tools.Config.DataDir, "missing")
			}
			m := e.measureStorage(context.Background())
			require.False(t, m.Complete)
			require.Equal(t, "storage_scan_failed", m.ErrorCode)
		})
	}
}

func TestObservationStorageOptionalPathsMayBeAbsent(t *testing.T) {
	e, _ := runtimeFixture(t)
	e.Tools.Config.DataDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(e.Tools.Config.DataDir, "agent.db"), []byte("synthetic"), 0600))
	m := e.measureStorage(context.Background())
	require.True(t, m.Complete)
	require.Empty(t, m.ErrorCode)
	require.EqualValues(t, 1, m.Files)
	require.EqualValues(t, 9, m.Bytes)
}

func TestObservationStorageDatabaseDirectoryIsIncomplete(t *testing.T) {
	e, _ := runtimeFixture(t)
	e.Tools.Config.DataDir = t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(e.Tools.Config.DataDir, "agent.db"), 0700))
	m := e.measureStorage(context.Background())
	require.False(t, m.Complete)
	require.Equal(t, "storage_scan_failed", m.ErrorCode)
}
