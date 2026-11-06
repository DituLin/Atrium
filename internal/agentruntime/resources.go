package agentruntime

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Bound private state growth without removing evidence. Releases and external sources are excluded.
func (e *Engine) checkStorage(ctx context.Context) error {
	limit := int64(e.Tools.Config.MaxStorageMB) << 20
	if limit == 0 {
		limit = 1 << 30
	}
	var size int64
	for _, name := range []string{"agent.db", "agent.db-wal", "agent.db-shm", "artifacts", "plans", "logs"} {
		err := filepath.WalkDir(filepath.Join(e.Tools.Config.DataDir, name), func(_ string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return errors.New("unsafe_state_symlink")
			}
			if !entry.IsDir() {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				size += info.Size()
				if size >= limit {
					return errors.New("storage_budget_exceeded")
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
