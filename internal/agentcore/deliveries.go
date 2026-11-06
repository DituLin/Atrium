package agentcore

import (
	"context"
	"database/sql"
	"time"
)

// A transactional queue outlives the dashboard's bounded terminal history. The
// one-time migration recovers old drafts; subsequent completions enqueue via a
// trigger in the same transaction as the successful task result.
func migrateDeliveries(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
 CREATE TABLE agent_delivery_queue(task_id TEXT PRIMARY KEY REFERENCES agent_tasks(id), checked INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX agent_delivery_queue_order ON agent_delivery_queue(checked,task_id);
 CREATE TRIGGER agent_draft_completed AFTER UPDATE ON agent_tasks
 WHEN json_extract(NEW.body,'$.kind')='document.draft'
 AND json_extract(NEW.body,'$.status')='succeeded'
 AND json_extract(OLD.body,'$.status')!='succeeded'
 AND json_array_length(NEW.body,'$.result.artifacts')>0
 BEGIN INSERT OR IGNORE INTO agent_delivery_queue(task_id) VALUES(NEW.id); END;
 INSERT INTO agent_delivery_queue(task_id)
 SELECT t.id FROM agent_tasks t
 WHERE json_extract(t.body,'$.kind')='document.draft'
 AND json_extract(t.body,'$.status')='succeeded'
 AND json_array_length(t.body,'$.result.artifacts')>0
 AND NOT EXISTS(SELECT 1 FROM agent_tasks d WHERE d.source_key='delivery:'||t.id||':'||json_extract(t.body,'$.result.artifacts[0].sha256'));
 UPDATE agent_meta SET version=2 WHERE id=1;`)
	return err
}

// DeliveryCandidates rotates at most 200 pending drafts per call. Corrupt or
// temporarily unavailable artifacts cannot starve the rest of the backlog.
// Multiple workers may observe a candidate; delivery source-key deduplication
// and acknowledgment make the reconciliation idempotent across crashes.
func (s *Store) DeliveryCandidates(ctx context.Context, limit int) (tasks []Task, err error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		var e error
		tasks, e = readTasks(ctx, tx, `SELECT t.body FROM agent_delivery_queue q JOIN agent_tasks t ON t.id=q.task_id ORDER BY q.checked,q.task_id LIMIT ?`, limit)
		if e != nil {
			return e
		}
		if len(tasks) == 0 {
			return nil
		}
		var next int64
		if e = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(checked),0)+1 FROM agent_delivery_queue`).Scan(&next); e != nil {
			return e
		}
		for _, t := range tasks {
			if _, e = tx.ExecContext(ctx, `UPDATE agent_delivery_queue SET checked=? WHERE task_id=?`, next, t.ID); e != nil {
				return e
			}
		}
		return nil
	})
	return tasks, err
}

// AcknowledgeDelivery removes only candidates with the expected durable local
// review task. A crash before this acknowledgment safely replays that task.
func (s *Store) AcknowledgeDelivery(ctx context.Context, id string) error {
	return s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		if t.Status != "succeeded" || (t.Kind != "document.draft" && t.Kind != "development.propose") || len(t.Result.Artifacts) == 0 {
			return ErrConflict
		}
		var count int
		if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_tasks WHERE source_key=? AND json_extract(body,'$.kind')='delivery.review'`, "delivery:"+t.ID+":"+t.Result.Artifacts[0].SHA256).Scan(&count); e != nil {
			return e
		}
		if count != 1 {
			return ErrConflict
		}
		_, e = tx.ExecContext(ctx, `DELETE FROM agent_delivery_queue WHERE task_id=?`, id)
		return e
	})
}

// The trigger also marks this extension as installed. Its creation and one-time
// historical backfill are atomic, so upgrading an existing schema-3 database
// cannot miss proposals completed by an earlier process or rescan all history on
// every startup.
func ensureDevelopmentDeliveries(ctx context.Context, tx *sql.Tx) error {
	var installed int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name='agent_development_completed'`).Scan(&installed); err != nil {
		return err
	}
	if installed != 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
 CREATE TRIGGER agent_development_completed AFTER UPDATE ON agent_tasks
 WHEN json_extract(NEW.body,'$.kind')='development.propose'
 AND json_extract(NEW.body,'$.status')='succeeded'
 AND json_extract(OLD.body,'$.status')!='succeeded'
 AND json_array_length(NEW.body,'$.result.artifacts')>0
 BEGIN INSERT OR IGNORE INTO agent_delivery_queue(task_id) VALUES(NEW.id); END;
 INSERT OR IGNORE INTO agent_delivery_queue(task_id)
 SELECT t.id FROM agent_tasks t
 WHERE json_extract(t.body,'$.kind')='development.propose'
 AND json_extract(t.body,'$.status')='succeeded'
 AND json_array_length(t.body,'$.result.artifacts')>0
 AND NOT EXISTS(SELECT 1 FROM agent_tasks d WHERE d.source_key='delivery:'||t.id||':'||json_extract(t.body,'$.result.artifacts[0].sha256'));`)
	return err
}
