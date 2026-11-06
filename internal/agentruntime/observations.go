package agentruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
)

// observe is independent of perception and workers: blocked business work must
// not silently turn into an apparent gap-free health report. It performs no
// network requests, model calls or capability probes.
func (e *Engine) observe(ctx context.Context) {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		e.log("observation_identity_failed")
		return
	}
	instance := hex.EncodeToString(entropy[:])
	started := time.Now()
	sequence := int64(0)
	record := func() {
		if ctx.Err() != nil {
			return
		}
		sequence++ // Failed writes leave an observable sequence gap on recovery.
		scanStarted := time.Now()
		sampleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		storage := e.measureStorage(sampleCtx)
		// A timed-out disk scan must remain visible when the database is reachable.
		// Give the metadata write its own short deadline; never retry/backfill a sample.
		writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
		defer writeCancel()
		_, err := e.Store.RecordObservation(writeCtx, agentcore.ObservationInput{
			InstanceID: instance, Sequence: sequence, ProcessStartedAt: started.UTC(),
			SampleStartedAt: scanStarted.UTC(), MonotonicMS: time.Since(started).Milliseconds(), Storage: storage,
		})
		if err != nil && ctx.Err() == nil {
			e.log("observation_record_failed")
		}
	}
	record()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			record()
		}
	}
}

// measureStorage counts logical regular-file bytes in the same private state
// scope as admission control. Partial measurements are never advertised as totals.
func (e *Engine) measureStorage(ctx context.Context) agentcore.StorageMeasurement {
	return e.measureStorageWithLimits(ctx, 20000, 64)
}

const observationDirectoryBatch = 128

func (e *Engine) measureStorageWithLimits(ctx context.Context, maxEntries, maxDepth int) agentcore.StorageMeasurement {
	result := agentcore.StorageMeasurement{}
	scanErr := scanObservationStorage(ctx, e.Tools.Config.DataDir, maxEntries, maxDepth, &result)

	switch {
	case scanErr == nil:
		result.Complete = true
	case errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded):
		result.ErrorCode = "storage_scan_timeout"
	case errors.Is(scanErr, errObservationSymlink):
		result.ErrorCode = "unsafe_state_symlink"
	case errors.Is(scanErr, errObservationScanLimit):
		result.ErrorCode = "storage_scan_limit"
	default:
		result.ErrorCode = "storage_scan_failed"
	}
	return result
}

// scanObservationStorage never opens regular-file contents. Directory handles
// stay pinned beneath the state root; each ReadDir call returns at most one
// bounded batch, without the full-directory allocation/sort of filepath.WalkDir.
// Context checks bound work between filesystem calls, not a stalled OS syscall.
func scanObservationStorage(ctx context.Context, dataDir string, maxEntries, maxDepth int, result *agentcore.StorageMeasurement) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(dataDir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errObservationSymlink
	}
	if !info.IsDir() {
		return errObservationSpecial
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Lstat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return errObservationSymlink
	}
	entries := 0
	var walk func(*os.Root, string, int, bool) error
	walk = func(parent *os.Root, name string, depth int, listed bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Count returned directory entries even when concurrent rotation removes
		// them before Lstat; churn must not evade the total traversal budget.
		if listed {
			if entries >= maxEntries || depth > maxDepth {
				return errObservationScanLimit
			}
			entries++
		}
		info, err := parent.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			// A missing fixed database is not normal optional-path rotation.
			if !listed && name == "agent.db" {
				return err
			}
			return nil
		} // Optional directories, sidecars, and concurrent log rotation.
		if err != nil {
			return err
		}
		if !listed {
			if entries >= maxEntries || depth > maxDepth {
				return errObservationScanLimit
			}
			entries++
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errObservationSymlink
		}
		if !listed && name == "agent.db" && !info.Mode().IsRegular() {
			return errObservationSpecial
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				return errObservationSpecial
			}
			if info.Size() < 0 || result.Bytes > (1<<62)-info.Size() {
				return errObservationScanLimit
			}
			result.Files++
			result.Bytes += info.Size()
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		child, err := parent.OpenRoot(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer child.Close()
		directory, err := child.Open(".")
		if err != nil {
			return err
		}
		defer directory.Close()
		openedInfo, err := directory.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(info, openedInfo) {
			return errObservationSymlink
		}
		// Detect a path replaced by a symlink while its directory was being opened.
		current, err := parent.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, current) {
			return errObservationSymlink
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			batchSize := observationDirectoryBatch
			// One extra entry detects truncation at an exact budget boundary while
			// allowing EOF on a complete scan that used the entire budget.
			if remaining := maxEntries - entries + 1; remaining < batchSize {
				batchSize = remaining
			}
			batch, readErr := directory.ReadDir(batchSize)
			if err := ctx.Err(); err != nil {
				return err
			}
			for _, entry := range batch {
				if err := walk(child, entry.Name(), depth+1, true); err != nil {
					return err
				}
			}
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	for _, name := range []string{"agent.db", "agent.db-wal", "agent.db-shm", "artifacts", "plans", "logs"} {
		if err := walk(root, name, 1, false); err != nil {
			return err
		}
	}
	return nil
}

var (
	errObservationScanLimit = errors.New("observation scan limit")
	errObservationSymlink   = errors.New("observation symlink")
	errObservationSpecial   = errors.New("observation special file")
)
