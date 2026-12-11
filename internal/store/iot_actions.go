package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"regexp"
	"slices"
	"time"
)

// IoTActionRecord binds a public operation to its authenticated actor and frozen policy.
type IoTActionRecord struct {
	Operation        integration.ActionOperation `json:"operation"`
	Actor            domain.IntegrationActor     `json:"actor"`
	ScopeDigest      string                      `json:"scope_digest"`
	PolicyVersion    int64                       `json:"policy_version"`
	ApprovalRequired bool                        `json:"approval_required"`
}

var actionRequestID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (d *DB) authorizeIoTAction(ctx context.Context, tx *sql.Tx, actor domain.IntegrationActor, id string, now time.Time) (*domain.IntegrationPrincipal, error) {
	repo := d.Integrations().WithTx(tx)
	cred, e := repo.GetCredential(ctx, actor.CredentialID)
	if e != nil {
		return nil, e
	}
	if cred.PrincipalID != actor.PrincipalID || !cred.Active(now) {
		return nil, domain.Errorf(domain.CodeUnauthorized, "integration credential inactive")
	}
	p, e := repo.Get(ctx, actor.PrincipalID)
	if e != nil {
		return nil, e
	}
	if !p.Active(now) || !p.Policy.Allows("iot.control") || !slices.Contains(p.Policy.ActionIDs, id) {
		return nil, domain.Errorf(domain.CodeForbidden, "action permission denied")
	}
	return p, nil
}
func readIoTAction(ctx context.Context, ex execer, id string) (IoTActionRecord, error) {
	var record IoTActionRecord
	var raw string
	e := ex.QueryRowContext(ctx, `SELECT body FROM iot_action_operations WHERE id=?`, id).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return record, domain.ErrNotFound
	}
	if e != nil {
		return record, e
	}
	e = json.Unmarshal([]byte(raw), &record)
	return record, e
}
func saveIoTAction(ctx context.Context, ex execer, r IoTActionRecord) error {
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	_, e = ex.ExecContext(ctx, `INSERT INTO iot_action_operations(id,principal_id,request_id,body) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body`, r.Operation.ID, r.Actor.PrincipalID, r.Operation.RequestID, string(raw))
	return e
}

// QueueIoTAction atomically checks live credentials, binds the exact request and reserves one send.
func (d *DB) QueueIoTAction(ctx context.Context, actor domain.IntegrationActor, request string, a integration.Action, value json.RawMessage, scope string) (out integration.ActionOperation, dispatch bool, err error) {
	if !actionRequestID.MatchString(request) || len(scope) != 64 || len(value) > 16 || !json.Valid(value) {
		return out, false, domain.Errorf(domain.CodeInvalidRequest, "invalid action request")
	}
	err = d.inIoTActionWriteTx(ctx, func(tx *sql.Tx) error {
		dispatch = false
		now := time.Now().UTC()
		p, e := d.authorizeIoTAction(ctx, tx, actor, a.ID, now)
		if e != nil {
			return e
		}
		var id string
		e = tx.QueryRowContext(ctx, `SELECT id FROM iot_action_operations WHERE principal_id=? AND request_id=?`, actor.PrincipalID, request).Scan(&id)
		if e == nil {
			r, e := readIoTAction(ctx, tx, id)
			if e != nil {
				return e
			}
			if r.Operation.ActionID != a.ID || string(r.Operation.Value) != string(value) || r.ScopeDigest != scope {
				return domain.Errorf(domain.CodeIdempotencyConflict, "request ID is bound to another action")
			}
			out = projectIoTAction(r.Operation, now)
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var count int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM iot_action_operations`).Scan(&count); e != nil {
			return e
		}
		if count >= 100000 {
			return domain.Errorf(domain.CodeRateLimited, "action ledger capacity reached")
		}
		out = integration.ActionOperation{ID: domain.NewID(), Device: a.Device, Room: a.Room, RoomID: a.RoomID, Label: a.Label, RequestID: request, ActionID: a.ID, DeviceID: a.DeviceID, Kind: a.Kind, Value: append(json.RawMessage(nil), value...), Status: "awaiting_approval", CreatedAt: now, ExpiresAt: now.Add(15 * time.Minute)}
		if !a.ApprovalRequired {
			out.Status = "unknown"
			out.ErrorCode = "dispatch_reserved"
			dispatch = true
		}
		return saveIoTAction(ctx, tx, IoTActionRecord{Operation: out, Actor: actor, ScopeDigest: scope, PolicyVersion: p.PolicyVersion, ApprovalRequired: a.ApprovalRequired})
	})
	if err != nil {
		dispatch = false
	}
	return
}

// AdminIoTAction is an operator preview; callers must apply admin authentication.
func (d *DB) AdminIoTAction(ctx context.Context, id string) (IoTActionRecord, error) {
	record, err := readIoTAction(ctx, d.sql, id)
	if err == nil {
		record.Operation = projectIoTAction(record.Operation, time.Now().UTC())
	}
	return record, err
}

// GetIoTAction returns an operation only within the caller's current authenticated action scope.
func (d *DB) GetIoTAction(ctx context.Context, actor domain.IntegrationActor, id string) (out integration.ActionOperation, err error) {
	err = d.InReadTx(ctx, func(tx *sql.Tx) error {
		r, e := readIoTAction(ctx, tx, id)
		if e != nil {
			return e
		}
		if r.Actor.PrincipalID != actor.PrincipalID {
			return domain.ErrNotFound
		}
		if _, e = d.authorizeIoTAction(ctx, tx, actor, r.Operation.ActionID, time.Now().UTC()); e != nil {
			return e
		}
		out = projectIoTAction(r.Operation, time.Now().UTC())
		return nil
	})
	return
}

// ApproveIoTAction consumes the exact pending operation before any provider call.
func (d *DB) ApproveIoTAction(ctx context.Context, id, scope string) (out integration.ActionOperation, dispatch bool, err error) {
	err = d.inIoTActionWriteTx(ctx, func(tx *sql.Tx) error {
		dispatch = false
		now := time.Now().UTC()
		r, e := readIoTAction(ctx, tx, id)
		if e != nil {
			return e
		}
		p, e := d.authorizeIoTAction(ctx, tx, r.Actor, r.Operation.ActionID, now)
		if e != nil {
			return e
		}
		if r.ScopeDigest != scope || r.PolicyVersion != p.PolicyVersion {
			return domain.Errorf(domain.CodeConflict, "action policy changed")
		}
		if r.Operation.Status != "awaiting_approval" {
			out = r.Operation
			return nil
		}
		if !now.Before(r.Operation.ExpiresAt) {
			return domain.Errorf(domain.CodeOperationExpired, "action approval expired")
		}
		r.Operation.Status = "unknown"
		r.Operation.ErrorCode = "dispatch_reserved"
		r.Operation.ApprovedAt = &now
		if e = saveIoTAction(ctx, tx, r); e != nil {
			return e
		}
		out = r.Operation
		dispatch = true
		return nil
	})
	if err != nil {
		dispatch = false
	}
	return
}

// CompleteIoTAction records a reserved send's result without granting another send.
func (d *DB) CompleteIoTAction(ctx context.Context, id, scope string, result integration.ActionResult) (out integration.ActionOperation, err error) {
	if result.Status != "succeeded" && result.Status != "unknown" {
		return out, domain.Errorf(domain.CodeInvalidRequest, "invalid action result")
	}
	if len(result.ObservedValue) > 16 || len(result.ErrorCode) > 64 {
		return out, domain.Errorf(domain.CodeInvalidRequest, "invalid action result")
	}
	err = d.inIoTActionWriteTx(ctx, func(tx *sql.Tx) error {
		r, e := readIoTAction(ctx, tx, id)
		if e != nil {
			return e
		}
		if r.ScopeDigest != scope || r.Operation.Status != "unknown" || r.Operation.ErrorCode != "dispatch_reserved" {
			return domain.Errorf(domain.CodeConflict, "action already completed")
		}
		now := time.Now().UTC()
		r.Operation.Status = result.Status
		r.Operation.ErrorCode = result.ErrorCode
		r.Operation.CompletedAt = &now
		r.Operation.ObservedValue = result.ObservedValue
		r.Operation.Verification = result.Verification
		if e = saveIoTAction(ctx, tx, r); e != nil {
			return e
		}
		out = r.Operation
		return nil
	})
	return
}

// Physical effects require the reservation WAL commit to be synced before send.
// Use one pinned connection, then restore its prior policy before returning it.
func (d *DB) inIoTActionWriteTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return RetryBusy(ctx, func() (err error) {
		connection, e := d.sql.Conn(ctx)
		if e != nil {
			return e
		}
		defer func() { _ = connection.Close() }()
		discard := func() { _ = connection.Raw(func(any) error { return driver.ErrBadConn }) }
		var previous int
		if e = connection.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&previous); e != nil {
			return e
		}
		if previous < 0 || previous > 3 {
			return errors.New("invalid SQLite sync policy")
		}
		if _, e = connection.ExecContext(ctx, fmt.Sprintf("PRAGMA synchronous=%d", max(2, previous))); e != nil {
			discard()
			return e
		}
		defer func() {
			restore, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, failure := connection.ExecContext(restore, fmt.Sprintf("PRAGMA synchronous=%d", previous))
			if failure != nil {
				discard()
				if err == nil {
					err = errors.New("action transaction connection restoration failed")
				}
			}
		}()
		var current int
		if e = connection.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&current); e != nil {
			return e
		}
		if current < 2 {
			return errors.New("action transaction requires FULL synchronous")
		}
		tx, e := connection.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer func() { _ = tx.Rollback() }()
		if e = fn(tx); e != nil {
			return e
		}
		return tx.Commit()
	})
}

// Expiry is a read projection. Preserve the original consent record for audit and CAS.
func projectIoTAction(operation integration.ActionOperation, now time.Time) integration.ActionOperation {
	if operation.Status == "awaiting_approval" && !now.Before(operation.ExpiresAt) {
		operation.Status = "expired"
		operation.ErrorCode = "operation_expired"
	}
	return operation
}
