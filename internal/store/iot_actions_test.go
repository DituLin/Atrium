package store_test

import (
	"context"
	"encoding/json"
	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/DituLin/Atrium/internal/store"
	"github.com/DituLin/Atrium/internal/store/testutil"
	"github.com/stretchr/testify/require"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func actionActor(t *testing.T, db *store.DB) domain.IntegrationActor {
	t.Helper()
	p, token, e := auth.NewIntegrationService(db, nil).Issue(context.Background(), "synthetic", domain.IntegrationPolicy{Permissions: []string{"iot.control"}, ActionIDs: []string{"set-target"}}, time.Now().Add(time.Hour))
	require.NoError(t, e)
	_, cred, e := db.Integrations().GetByTokenHash(context.Background(), auth.HashToken(token))
	require.NoError(t, e)
	return domain.IntegrationActor{PrincipalID: p.ID, CredentialID: cred.ID}
}
func TestIoTActionApprovalConcurrentOnceAndDurableUnknown(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := context.Background()
	actor := actionActor(t, db)
	a := integration.Action{ID: "set-target", DeviceID: "humidifier", Kind: "target_humidity", ApprovalRequired: true}
	scope := strings.Repeat("a", 64)
	op, send, e := db.QueueIoTAction(ctx, actor, "request-1", a, json.RawMessage(`45`), scope)
	require.NoError(t, e)
	require.False(t, send)
	require.Equal(t, "awaiting_approval", op.Status)
	_, _, e = db.QueueIoTAction(ctx, actor, "request-1", a, json.RawMessage(`46`), scope)
	require.Error(t, e)
	var sends atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, send, e := db.ApproveIoTAction(ctx, op.ID, scope)
			require.NoError(t, e)
			if send {
				sends.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), sends.Load())
	// A new DB connection/process sees the durable reservation and cannot dispatch again.
	reopened, e := store.Open(ctx, db.Path())
	require.NoError(t, e)
	defer reopened.Close()
	got, send, e := reopened.ApproveIoTAction(ctx, op.ID, scope)
	require.NoError(t, e)
	require.False(t, send)
	require.Equal(t, "unknown", got.Status)
	got, send, e = reopened.QueueIoTAction(ctx, actor, "request-1", a, json.RawMessage(`45`), scope)
	require.NoError(t, e)
	require.False(t, send)
	require.Equal(t, "unknown", got.Status)
}
func TestIoTActionRejectsExpiredChangedPolicyCredentialAndCrossPrincipal(t *testing.T) {
	for _, mode := range []string{"scope", "expiry", "credential", "policy"} {
		t.Run(mode, func(t *testing.T) {
			db := testutil.NewDB(t)
			ctx := context.Background()
			actor := actionActor(t, db)
			scope := strings.Repeat("a", 64)
			a := integration.Action{ID: "set-target", ApprovalRequired: true}
			op, _, e := db.QueueIoTAction(ctx, actor, "request", a, json.RawMessage(`40`), scope)
			require.NoError(t, e)
			other := actionActor(t, db)
			_, e = db.GetIoTAction(ctx, other, op.ID)
			require.ErrorIs(t, e, domain.ErrNotFound)
			e = nil
			switch mode {
			case "scope":
				scope = strings.Repeat("b", 64)
			case "expiry":
				_, e = db.SQL().Exec(`UPDATE iot_action_operations SET body=json_set(body,'$.operation.expires_at','2000-01-01T00:00:00Z') WHERE id=?`, op.ID)
			case "credential":
				_, e = db.SQL().Exec(`UPDATE integration_credentials SET revoked_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339Nano), actor.CredentialID)
			case "policy":
				_, e = db.SQL().Exec(`UPDATE integration_principals SET policy_version=policy_version+1 WHERE id=?`, actor.PrincipalID)
			}
			require.NoError(t, e)
			_, send, e := db.ApproveIoTAction(ctx, op.ID, scope)
			require.Error(t, e)
			require.False(t, send)
			stored, e := db.AdminIoTAction(ctx, op.ID)
			require.NoError(t, e)
			if mode == "expiry" {
				require.Equal(t, "expired", stored.Operation.Status)
			} else {
				require.Equal(t, "awaiting_approval", stored.Operation.Status)
			}
		})
	}
}
func TestIoTActionExplicitDirectModeStillOnlyReservesOneSend(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := context.Background()
	actor := actionActor(t, db)
	a := integration.Action{ID: "set-target", ApprovalRequired: false}
	scope := strings.Repeat("a", 64)
	op, send, e := db.QueueIoTAction(ctx, actor, "direct", a, json.RawMessage(`40`), scope)
	require.NoError(t, e)
	require.True(t, send)
	require.Equal(t, "unknown", op.Status)
	_, send, e = db.QueueIoTAction(ctx, actor, "direct", a, json.RawMessage(`40`), scope)
	require.NoError(t, e)
	require.False(t, send)
}

func TestIoTActionFailedReservationNeverAuthorizesDispatch(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := context.Background()
	actor := actionActor(t, db)
	scope := strings.Repeat("a", 64)
	a := integration.Action{ID: "set-target", ApprovalRequired: false}
	_, e := db.SQL().Exec(`CREATE TRIGGER reject_action_insert BEFORE INSERT ON iot_action_operations BEGIN SELECT RAISE(ABORT,'synthetic reservation failure'); END`)
	require.NoError(t, e)
	_, send, e := db.QueueIoTAction(ctx, actor, "failed-write", a, json.RawMessage(`40`), scope)
	require.Error(t, e)
	require.False(t, send)
	var count int
	require.NoError(t, db.SQL().QueryRow(`SELECT count(*) FROM iot_action_operations`).Scan(&count))
	require.Zero(t, count)
	_, e = db.SQL().Exec(`DROP TRIGGER reject_action_insert`)
	require.NoError(t, e)
	a.ApprovalRequired = true
	op, _, e := db.QueueIoTAction(ctx, actor, "approval", a, json.RawMessage(`40`), scope)
	require.NoError(t, e)
	_, e = db.SQL().Exec(`CREATE TRIGGER reject_action_update BEFORE UPDATE ON iot_action_operations BEGIN SELECT RAISE(ABORT,'synthetic approval failure'); END`)
	require.NoError(t, e)
	_, send, e = db.ApproveIoTAction(ctx, op.ID, scope)
	require.Error(t, e)
	require.False(t, send)
	stored, e := db.AdminIoTAction(ctx, op.ID)
	require.NoError(t, e)
	require.Equal(t, "awaiting_approval", stored.Operation.Status)
}

func TestIoTActionExpiredProjectionNeverMutatesConsentOrResends(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := context.Background()
	actor := actionActor(t, db)
	scope := strings.Repeat("a", 64)
	action := integration.Action{ID: "set-target", ApprovalRequired: true}
	op, _, err := db.QueueIoTAction(ctx, actor, "expire-read", action, json.RawMessage(`40`), scope)
	require.NoError(t, err)
	_, err = db.SQL().Exec(`UPDATE iot_action_operations SET body=json_set(body,'$.operation.expires_at','2000-01-01T00:00:00Z') WHERE id=?`, op.ID)
	require.NoError(t, err)
	var before string
	require.NoError(t, db.SQL().QueryRow(`SELECT body FROM iot_action_operations WHERE id=?`, op.ID).Scan(&before))
	read, err := db.GetIoTAction(ctx, actor, op.ID)
	require.NoError(t, err)
	require.Equal(t, "expired", read.Status)
	require.Equal(t, "operation_expired", read.ErrorCode)
	preview, err := db.AdminIoTAction(ctx, op.ID)
	require.NoError(t, err)
	require.Equal(t, "expired", preview.Operation.Status)
	replay, send, err := db.QueueIoTAction(ctx, actor, "expire-read", action, json.RawMessage(`40`), scope)
	require.NoError(t, err)
	require.False(t, send)
	require.Equal(t, op.ID, replay.ID)
	require.Equal(t, "expired", replay.Status)
	_, send, err = db.ApproveIoTAction(ctx, op.ID, scope)
	require.False(t, send)
	var apiError *domain.Error
	require.ErrorAs(t, err, &apiError)
	require.Equal(t, domain.CodeOperationExpired, apiError.Code)
	var after string
	require.NoError(t, db.SQL().QueryRow(`SELECT body FROM iot_action_operations WHERE id=?`, op.ID).Scan(&after))
	require.Equal(t, before, after)
}
