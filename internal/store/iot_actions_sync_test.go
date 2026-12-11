package store

import (
	"context"
	"database/sql"
	"errors"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

func TestIoTActionTransactionUsesFullSyncAndRestoresPool(t *testing.T) {
	ctx := context.Background()
	db, e := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	require.NoError(t, e)
	defer db.Close()
	_, e = db.Migrate(ctx)
	require.NoError(t, e)
	db.sql.SetMaxOpenConns(1)
	for _, rollback := range []bool{false, true} {
		sentinel := errors.New("synthetic rollback")
		e = db.inIoTActionWriteTx(ctx, func(tx *sql.Tx) error {
			var synchronous int
			require.NoError(t, tx.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&synchronous))
			require.Equal(t, 2, synchronous)
			_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES('action-sync-test','synthetic','2026-12-11T00:00:00Z') ON CONFLICT(key) DO UPDATE SET value='changed'`)
			if err != nil {
				return err
			}
			if rollback {
				return sentinel
			}
			return nil
		})
		if rollback {
			require.ErrorIs(t, e, sentinel)
		} else {
			require.NoError(t, e)
		}
		var level int
		require.NoError(t, db.sql.QueryRow(`PRAGMA synchronous`).Scan(&level))
		require.Equal(t, 1, level, "do not change the pooled connection's normal policy")
	}
	var value string
	require.NoError(t, db.sql.QueryRow(`SELECT value FROM settings WHERE key='action-sync-test'`).Scan(&value))
	require.Equal(t, "synthetic", value)
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	called := false
	e = db.inIoTActionWriteTx(ctx, func(*sql.Tx) error { called = true; return nil })
	require.Error(t, e)
	require.False(t, called)
}
