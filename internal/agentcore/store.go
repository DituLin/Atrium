package agentcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	_ "modernc.org/sqlite"
)

type Store struct {
	db           *sql.DB
	opts         Options
	capabilities map[string]Capability
}

func Open(path string, opts Options) (*Store, error) {
	if opts.MaxRunsPerHour < 0 || opts.MaxRunsPerHour > 1000 {
		return nil, ErrInvalid
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ApprovalTTL == 0 {
		opts.ApprovalTTL = 24 * time.Hour
	}
	if opts.ApprovalTTL < time.Minute || opts.ApprovalTTL > 7*24*time.Hour {
		return nil, ErrInvalid
	}
	caps := map[string]Capability{}
	for _, c := range opts.Capabilities {
		if c.Name == "" || len(c.Name) > 128 || len(c.PolicyRef) > 256 || len(c.Destination) > 8192 || c.MaxLevel < 1 || c.MaxLevel > 5 {
			return nil, ErrInvalid
		}
		switch c.Risk {
		case "read", "local", "external", "sensitive":
		default:
			return nil, ErrInvalid
		}
		if _, ok := caps[c.Name]; ok {
			return nil, ErrInvalid
		}
		caps[c.Name] = c
	}
	absolute, e := filepath.Abs(path)
	if e != nil {
		return nil, e
	}
	parent, e := os.Lstat(filepath.Dir(absolute))
	if e != nil || !parent.IsDir() || parent.Mode().Perm() != 0700 {
		return nil, errors.New("agent store requires private 0700 parent")
	}
	f, e := os.OpenFile(absolute, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e == nil {
		_ = f.Close()
	} else if !errors.Is(e, os.ErrExist) {
		return nil, e
	}
	info, e := os.Lstat(absolute)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("agent database must be regular non-symlink 0600 file")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if fi, err := os.Lstat(absolute + suffix); err == nil && (!fi.Mode().IsRegular() || fi.Mode().Perm() != 0600) {
			return nil, errors.New("unsafe agent database sidecar")
		}
	}
	uri := url.URL{Scheme: "file", Path: absolute}
	db, e := sql.Open("sqlite", uri.String()+"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(FULL)")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	fail := func(err error) (*Store, error) { db.Close(); return nil, err }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return fail(e)
	}
	defer tx.Rollback()
	var count, meta int
	e = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(name='agent_meta'),0) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&count, &meta)
	if e != nil {
		return fail(e)
	}
	if count > 0 && meta == 0 {
		return fail(errors.New("foreign database"))
	}
	_, e = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS agent_meta(id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER NOT NULL);
 INSERT OR IGNORE INTO agent_meta VALUES(1,1);
 CREATE TABLE IF NOT EXISTS agent_tasks(id TEXT PRIMARY KEY,source_key TEXT NOT NULL UNIQUE,spec_digest TEXT NOT NULL,body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE TABLE IF NOT EXISTS agent_approvals(id TEXT PRIMARY KEY,task_id TEXT NOT NULL REFERENCES agent_tasks(id),body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE TABLE IF NOT EXISTS agent_runs(id TEXT PRIMARY KEY,body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE INDEX IF NOT EXISTS agent_tasks_status ON agent_tasks(json_extract(body,'$.status'),id);
 CREATE INDEX IF NOT EXISTS agent_runs_started ON agent_runs(julianday(json_extract(body,'$.started_at')));
 CREATE INDEX IF NOT EXISTS agent_approvals_status ON agent_approvals(json_extract(body,'$.status'),id);
 CREATE TABLE IF NOT EXISTS agent_policy(digest TEXT PRIMARY KEY,body TEXT NOT NULL,created_at TEXT NOT NULL);
 CREATE TRIGGER IF NOT EXISTS agent_approval_payload_immutable BEFORE UPDATE ON agent_approvals
 WHEN json_extract(OLD.body,'$.payload') IS NOT json_extract(NEW.body,'$.payload')
 OR json_extract(OLD.body,'$.digest') IS NOT json_extract(NEW.body,'$.digest')
 OR json_extract(OLD.body,'$.task_id') IS NOT json_extract(NEW.body,'$.task_id')
 OR json_extract(OLD.body,'$.task_version') IS NOT json_extract(NEW.body,'$.task_version')
 OR json_extract(OLD.body,'$.policy_digest') IS NOT json_extract(NEW.body,'$.policy_digest')
 OR json_extract(OLD.body,'$.expires_at') IS NOT json_extract(NEW.body,'$.expires_at')
 BEGIN SELECT RAISE(ABORT,'immutable approval payload'); END;
 CREATE TABLE IF NOT EXISTS agent_events(seq INTEGER PRIMARY KEY AUTOINCREMENT,body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE TRIGGER IF NOT EXISTS agent_events_immutable BEFORE UPDATE ON agent_events BEGIN SELECT RAISE(ABORT,'immutable event'); END;`)
	if e != nil {
		return fail(e)
	}
	var version int
	if e = tx.QueryRowContext(ctx, `SELECT version FROM agent_meta WHERE id=1`).Scan(&version); e != nil {
		return fail(e)
	}
	if version < 1 || version > 3 {
		return fail(errors.New("unsupported agent schema"))
	}
	if version == 1 {
		if e = migrateDeliveries(ctx, tx); e != nil {
			return fail(e)
		}
	}
	if version <= 2 {
		if e = migrateContext(ctx, tx); e != nil {
			return fail(e)
		}
	}
	if e = ensureDevelopmentDeliveries(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensureRunnerJobs(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensurePublicMonitors(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensureProjectGrants(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensureResearchGoals(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensureContextMetadata(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensureCapabilityHealthIndexes(ctx, tx); e != nil {
		return fail(e)
	}
	if e = ensureObservations(ctx, tx); e != nil {
		return fail(e)
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_policy(digest,body,created_at) VALUES(?,?,?)`, hash(caps), encode(caps), opts.Now().UTC().Format(time.RFC3339Nano)); e != nil {
		return fail(e)
	}
	if e = tx.Commit(); e != nil {
		return fail(e)
	}
	if _, e = db.ExecContext(ctx, `PRAGMA journal_mode=WAL`); e != nil {
		return fail(e)
	}
	opts.Capabilities = append([]Capability(nil), opts.Capabilities...)
	return &Store{db: db, opts: opts, capabilities: caps}, nil
}
func (s *Store) Close() error { return s.db.Close() }
func hash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func newID() string       { return ulid.Make().String() }
func encode(v any) string { b, _ := json.Marshal(v); return string(b) }
func (s *Store) transact(ctx context.Context, f func(*sql.Tx, time.Time) error) error {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	now := s.opts.Now().UTC()
	if now.IsZero() {
		return ErrInvalid
	}
	if e = f(tx, now); e != nil {
		return e
	}
	return tx.Commit()
}
func get(ctx context.Context, tx *sql.Tx, id string) (Task, error) {
	var b string
	var t Task
	e := tx.QueryRowContext(ctx, `SELECT body FROM agent_tasks WHERE id=?`, id).Scan(&b)
	if errors.Is(e, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if e != nil {
		return t, e
	}
	e = json.Unmarshal([]byte(b), &t)
	return t, e
}
func readTasks(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]Task, error) {
	rows, e := tx.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		var b string
		var t Task
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(b), &t); e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func save(ctx context.Context, tx *sql.Tx, t *Task, now time.Time, kind, detail string) error {
	var finishedRun *Run
	if t.RunID != "" && (kind == "completed" || kind == "failed" || kind == "cancelled" || kind == "lease_expired") {
		var body string
		if e := tx.QueryRowContext(ctx, `SELECT body FROM agent_runs WHERE id=?`, t.RunID).Scan(&body); e != nil {
			return e
		}
		var run Run
		if e := json.Unmarshal([]byte(body), &run); e != nil {
			return e
		}
		if run.Status == "running" {
			run.Status = kind
			if kind == "completed" {
				run.Status = "succeeded"
			}
			run.FinishedAt = &now
			run.Result = t.Result
			run.ErrorCode = t.ErrorCode
			finishedRun = &run
		}
	}
	t.Version++
	t.UpdatedAt = now
	if _, e := tx.ExecContext(ctx, `UPDATE agent_tasks SET body=? WHERE id=?`, encode(t), t.ID); e != nil {
		return e
	}
	event, e := tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), TaskID: t.ID, Kind: kind, At: now, Version: t.Version, Detail: detail}))
	if e != nil {
		return e
	}
	if finishedRun != nil {
		// Sequence orders actual terminal transitions even when clocks coincide or
		// move backwards. Captured claim provenance is preserved across restarts.
		if finishedRun.CapabilityName != "" && finishedRun.CapabilityPolicyDigest != "" {
			finishedRun.FinishedSequence, e = event.LastInsertId()
			if e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `UPDATE agent_runs SET body=? WHERE id=?`, encode(finishedRun), finishedRun.ID)
	}
	return e
}
func approvalRequired(c Capability) bool { return c.Risk == "external" || c.Risk == "sensitive" }
func (s *Store) makeApproval(ctx context.Context, tx *sql.Tx, t *Task, now time.Time) error {
	t.RequireApproval = taskRequiresApproval(*t)
	c := effectiveCapability(s.capabilities[t.Kind], taskRequiresApproval(*t))
	payload, ready, err := approvalPayload(ctx, tx, *t, c.Destination)
	if err != nil {
		return err
	}
	if t.ApprovalID != "" {
		old, e := readApproval(ctx, tx, t.ApprovalID)
		if e != nil {
			return e
		}
		if old.Status == "pending" || old.Status == "approved" {
			old.Status = "superseded"
			if e = writeApproval(ctx, tx, old); e != nil {
				return e
			}
		}
	}
	if !ready {
		t.ApprovalID = ""
		t.Status = "queued"
		return nil
	}
	a := Approval{ID: newID(), TaskID: t.ID, Status: "pending", Title: t.Title, TaskVersion: t.Version + 1, PolicyDigest: hash(c), CreatedAt: now, ExpiresAt: now.Add(s.opts.ApprovalTTL)}
	a.Payload = payload
	a.Digest = hash(struct {
		TaskID  string
		Version int64
		Payload json.RawMessage
		Policy  string
		Expires time.Time
	}{t.ID, a.TaskVersion, a.Payload, a.PolicyDigest, a.ExpiresAt})
	t.ApprovalID = a.ID
	t.Status = "waiting_approval"
	_, e := tx.ExecContext(ctx, `INSERT INTO agent_approvals(id,task_id,body) VALUES(?,?,?)`, a.ID, t.ID, encode(a))
	return e
}
func (s *Store) Enqueue(ctx context.Context, spec TaskSpec) (task Task, replay bool, err error) {
	if researchKind(spec.Kind) || strings.HasPrefix(spec.SourceKey, "research:") {
		return task, false, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		var e error
		task, replay, e = s.enqueueTaskTx(ctx, tx, now, spec, nil)
		return e
	})
	return
}
func (s *Store) enqueueTaskTx(ctx context.Context, tx *sql.Tx, now time.Time, spec TaskSpec, bind func(*Task) error) (task Task, replay bool, err error) {
	if spec.Kind == "project.snapshot" {
		if _, e := decodeProjectInput(spec.Input); e != nil {
			return task, false, e
		}
		current, _, e := projectTaskGrant(ctx, tx, Task{Kind: spec.Kind, Input: spec.Input}, now)
		if e != nil {
			return task, false, e
		}
		if !current {
			return task, false, ErrConflict
		}
	}

	spec.RequireApproval = spec.RequireApproval || generatedNetwork(spec.Kind, spec.SourceKey)
	c, ok := s.capabilities[spec.Kind]
	c = effectiveCapability(c, spec.RequireApproval)
	if (spec.ContextSource == "" && spec.ContextGeneration != 0) || (spec.ContextSource != "" && (!contextText(spec.ContextSource, 128) || spec.ContextGeneration < 1)) {
		return task, false, ErrInvalid
	}
	if spec.Priority < 0 || spec.Priority > 100 || len(spec.Category) > 64 {
		return task, false, ErrInvalid
	}
	if !ok || strings.TrimSpace(spec.Title) == "" || len(spec.Title) > 500 || spec.SourceKey == "" || len(spec.SourceKey) > 512 || len(spec.Dependencies) > 64 || len(spec.Input) > 128*1024 || spec.RequestedLevel < 0 || spec.RequestedLevel > 5 {
		return task, false, ErrInvalid
	}
	if len(spec.Input) == 0 {
		spec.Input = json.RawMessage(`{}`)
	}
	var obj map[string]any
	decoder := json.NewDecoder(bytes.NewReader(spec.Input))
	decoder.UseNumber()
	if decoder.Decode(&obj) != nil || obj == nil || decoder.Decode(new(any)) != io.EOF {
		return task, false, ErrInvalid
	}
	spec.Input = json.RawMessage(encode(obj))
	if len(spec.Input) > 128*1024 {
		return task, false, ErrInvalid
	}
	spec.Dependencies = append([]string{}, spec.Dependencies...)
	sort.Strings(spec.Dependencies)
	for i, id := range spec.Dependencies {
		if id == "" || (i > 0 && id == spec.Dependencies[i-1]) {
			return task, false, ErrInvalid
		}
	}
	digest := hash(spec)
	err = func() error {
		current, contextErr := contextCurrent(ctx, tx, spec.ContextSource, spec.ContextGeneration, now)
		if contextErr != nil {
			return contextErr
		}
		if !current {
			return ErrConflict
		}
		var old, d string
		e := tx.QueryRowContext(ctx, `SELECT body,spec_digest FROM agent_tasks WHERE source_key=?`, spec.SourceKey).Scan(&old, &d)
		if e == nil {
			if d != digest {
				return ErrConflict
			}
			replay = true
			return json.Unmarshal([]byte(old), &task)
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var taskCount int
		if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_tasks WHERE json_extract(body,'$.status') IN ('queued','running','retry_wait','blocked','waiting_approval')`).Scan(&taskCount); e != nil {
			return e
		}
		if taskCount >= 2000 {
			return errors.New("agent active task capacity reached; complete or cancel outstanding work")
		}
		for _, id := range spec.Dependencies {
			if _, e = get(ctx, tx, id); e != nil {
				return e
			}
		}
		category, level, scopeErr := deriveTaskScope(spec, c)
		if scopeErr != nil {
			return scopeErr
		}
		task = Task{RequireApproval: spec.RequireApproval, ContextSource: spec.ContextSource, ContextGeneration: spec.ContextGeneration, Priority: spec.Priority, Category: category, ID: newID(), Kind: spec.Kind, Title: spec.Title, Input: spec.Input, SourceKey: spec.SourceKey, Dependencies: spec.Dependencies, Level: level, Risk: c.Risk, Status: "queued", MaxAttempts: 3, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
		if !c.Available {
			task.Status = "blocked"
			task.ErrorCode = "capability_unavailable"
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO agent_tasks VALUES(?,?,?,?)`, task.ID, task.SourceKey, digest, encode(task)); e != nil {
			return e
		}
		if bind != nil {
			if e = bind(&task); e != nil {
				return e
			}
		}
		if c.Available && approvalRequired(c) {
			if e = s.makeApproval(ctx, tx, &task, now); e != nil {
				return e
			}
		}
		return save(ctx, tx, &task, now, "enqueued", "")
	}()
	return
}
func clearLease(t *Task) { t.LeaseToken = ""; t.LeaseExpiresAt = nil }
func leased(t Task, token string, now time.Time) bool {
	return t.Status == "running" && token != "" && token == t.LeaseToken && t.LeaseExpiresAt != nil && now.Before(*t.LeaseExpiresAt)
}
func validTTL(ttl time.Duration) bool { return ttl >= time.Second && ttl <= time.Hour }
func (s *Store) Claim(ctx context.Context, worker string, ttl time.Duration) (claimed *Task, err error) {
	if worker == "" || len(worker) > 128 || !validTTL(ttl) {
		return nil, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		active, e := runnerActive(ctx, tx)
		if e != nil {
			return e
		}
		if active {
			return nil
		}
		tasks, e := readTasks(ctx, tx, `SELECT body FROM agent_tasks WHERE json_extract(body,'$.status') IN ('queued','running','retry_wait','blocked','waiting_approval') ORDER BY id`)
		if e != nil {
			return e
		}
		for i := range tasks {
			t := &tasks[i]
			if t.Status == "running" && t.LeaseExpiresAt != nil && !now.Before(*t.LeaseExpiresAt) {
				clearLease(t)
				c := effectiveCapability(s.capabilities[t.Kind], taskRequiresApproval(*t))
				if approvalRequired(c) || t.Risk == "external" || t.Risk == "sensitive" {
					t.Status = "blocked"
					t.ErrorCode = "outcome_unknown"
				} else if t.Attempts >= t.MaxAttempts {
					t.Status = "failed"
					t.ErrorCode = "attempts_exhausted"
				} else {
					t.Status = "retry_wait"
					t.AvailableAt = now
				}
				if e = save(ctx, tx, t, now, "lease_expired", t.ErrorCode); e != nil {
					return e
				}
			}
			if t.Status != "running" {
				if t.Kind == "project.snapshot" {
					current, fresh, x := projectTaskGrant(ctx, tx, *t, now)
					if x != nil {
						return x
					}
					if !current {
						if !outcomeUnknown(*t) {
							if e = cancelTask(ctx, tx, t, now, "project_scope_changed"); e != nil {
								return e
							}
						}
						continue
					}
					if !fresh && (t.Status == "queued" || t.Status == "retry_wait" || t.Status == "blocked") && !outcomeUnknown(*t) {
						if t.Status != "blocked" || t.ErrorCode != "project_companion_unavailable" {
							t.Status = "blocked"
							t.ErrorCode = "project_companion_unavailable"
							if e = save(ctx, tx, t, now, "project_waiting", t.ErrorCode); e != nil {
								return e
							}
						}
						continue
					}
					if fresh && t.Status == "blocked" && t.ErrorCode == "project_companion_unavailable" {
						t.Status = "queued"
						t.ErrorCode = ""
						if e = save(ctx, tx, t, now, "project_ready", ""); e != nil {
							return e
						}
					}
				}
				if x := s.researchTaskCurrent(ctx, tx, *t); x != nil {
					if !errors.Is(x, ErrConflict) {
						return x
					}
					if !outcomeUnknown(*t) {
						if e = cancelTask(ctx, tx, t, now, "research_scope_changed"); e != nil {
							return e
						}
					}
					continue
				}
				if _, e = s.reconcileTaskPolicy(ctx, tx, t, now); e != nil {
					return e
				}
				current, contextErr := contextCurrent(ctx, tx, t.ContextSource, t.ContextGeneration, now)
				if contextErr != nil {
					return contextErr
				}
				if !current && !outcomeUnknown(*t) {
					if e = cancelTask(ctx, tx, t, now, "context_changed"); e != nil {
						return e
					}
				}
			}
			// Pending consent must be reviewable after a configuration upgrade.
			// Replacing it is bookkeeping, so it precedes the execution budget.
			// Other states and relaxed/unavailable policies never reopen here.
			if t.Status == "waiting_approval" {
				c, exists := s.capabilities[t.Kind]
				c = effectiveCapability(c, taskRequiresApproval(*t))
				if exists && c.Available && approvalRequired(c) {
					a, approvalErr := readApproval(ctx, tx, t.ApprovalID)
					if approvalErr != nil {
						return approvalErr
					}
					if a.Status == "pending" && a.PolicyDigest != hash(c) {
						t.Risk = c.Risk
						if t.Level > c.MaxLevel {
							t.Level = c.MaxLevel
						}
						if t.Level > 4 {
							t.Level = 4
						}
						if e = s.makeApproval(ctx, tx, t, now); e != nil {
							return e
						}
						if e = save(ctx, tx, t, now, "approval_policy_changed", ""); e != nil {
							return e
						}
					}
				}
			}
		}
		if s.opts.MaxRunsPerHour > 0 {
			var count int
			if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_runs WHERE julianday(json_extract(body,'$.started_at')) >= julianday(?)`, now.Add(-time.Hour).Format(time.RFC3339Nano)).Scan(&count); e != nil {
				return e
			}
			if count >= s.opts.MaxRunsPerHour {
				return nil
			}
		}
		sort.SliceStable(tasks, func(i, j int) bool {
			if tasks[i].Priority != tasks[j].Priority {
				return tasks[i].Priority > tasks[j].Priority
			}
			return tasks[i].ID < tasks[j].ID
		})
		states := map[string]string{}
		for _, t := range tasks {
			states[t.ID] = t.Status
		}
		// Completed dependencies remain in durable history and need not be loaded as full task payloads.
		for _, t := range tasks {
			for _, id := range t.Dependencies {
				if _, ok := states[id]; !ok {
					var status string
					if e = tx.QueryRowContext(ctx, `SELECT json_extract(body,'$.status') FROM agent_tasks WHERE id=?`, id).Scan(&status); e != nil {
						return e
					}
					states[id] = status
				}
			}
		}
		for i := range tasks {
			t := &tasks[i]
			if t.Status == "blocked" && t.ErrorCode == "dependency_failed" {
				ready := true
				for _, dep := range t.Dependencies {
					if states[dep] != "succeeded" {
						ready = false
					}
				}
				if ready {
					t.Status = "queued"
					t.ErrorCode = ""
					if e = save(ctx, tx, t, now, "dependency_resolved", ""); e != nil {
						return e
					}
					states[t.ID] = t.Status
				}
			}
			if (t.Status != "queued" && t.Status != "retry_wait") || t.AvailableAt.After(now) {
				continue
			}
			c, exists := s.capabilities[t.Kind]
			c = effectiveCapability(c, taskRequiresApproval(*t))
			if !exists || !c.Available {
				t.Status = "blocked"
				t.ErrorCode = "capability_unavailable"
				if e = save(ctx, tx, t, now, "blocked", t.ErrorCode); e != nil {
					return e
				}
				continue
			}

			if t.Kind == "project.snapshot" {
				current, fresh, x := projectTaskGrant(ctx, tx, *t, now)
				if x != nil {
					return x
				}
				if !current || !fresh {
					continue
				}
				busy, x := projectObservationBusy(ctx, tx, *t)
				if x != nil {
					return x
				}
				if busy {
					continue
				}
			}
			if !taskScopeSupported(t.Kind, c) {
				t.Status = "blocked"
				t.ErrorCode = "capability_scope_unsupported"
				if e = save(ctx, tx, t, now, "blocked", t.ErrorCode); e != nil {
					return e
				}
				continue
			}
			if t.Level > c.MaxLevel {
				t.Level = c.MaxLevel
			}
			if approvalRequired(c) && t.Level > 4 {
				t.Level = 4
			}
			t.Risk = c.Risk
			ready := true
			failed := false
			for _, id := range t.Dependencies {
				if states[id] != "succeeded" {
					ready = false
				}
				if states[id] == "failed" || states[id] == "cancelled" || states[id] == "blocked" {
					failed = true
				}
			}
			if failed {
				t.Status = "blocked"
				t.ErrorCode = "dependency_failed"
				states[t.ID] = "blocked"
				if e = save(ctx, tx, t, now, "blocked", t.ErrorCode); e != nil {
					return e
				}
				continue
			}
			if !ready {
				continue
			}
			if t.Attempts >= t.MaxAttempts {
				t.Status = "failed"
				t.ErrorCode = "attempts_exhausted"
				if e = save(ctx, tx, t, now, "failed", t.ErrorCode); e != nil {
					return e
				}
				continue
			}
			if approvalRequired(c) {
				payload, ready, payloadErr := approvalPayload(ctx, tx, *t, c.Destination)
				if payloadErr != nil {
					return payloadErr
				}
				a, e := readApproval(ctx, tx, t.ApprovalID)
				if e != nil || !ready || string(payload) != string(a.Payload) || a.Status != "approved" || a.PolicyDigest != hash(c) || !now.Before(a.ExpiresAt) {
					if e = s.makeApproval(ctx, tx, t, now); e != nil {
						return e
					}
					if e = save(ctx, tx, t, now, "approval_required", ""); e != nil {
						return e
					}
					continue
				}
				a.Status = "consumed"
				if e = writeApproval(ctx, tx, a); e != nil {
					return e
				}
			}
			t.Status = "running"
			t.Attempts++
			t.Worker = worker
			t.LeaseToken = newID()
			end := now.Add(ttl)
			t.LeaseExpiresAt = &end
			t.ErrorCode = ""
			if e = captureClaim(ctx, tx, t, s.capabilities[t.Kind], now); e != nil {
				return e
			}
			if e = save(ctx, tx, t, now, "claimed", worker); e != nil {
				return e
			}
			copy := *t
			claimed = &copy
			return nil
		}
		return nil
	})
	return
}
func (s *Store) Heartbeat(ctx context.Context, id, token string, ttl time.Duration) error {
	if !validTTL(ttl) {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		if !leased(t, token, now) {
			return ErrConflict
		}
		current, fresh, projectErr := projectTaskGrant(ctx, tx, t, now)
		if projectErr != nil {
			return projectErr
		}
		if !current || !fresh {
			return ErrConflict
		}
		end := now.Add(ttl)
		t.LeaseExpiresAt = &end
		return save(ctx, tx, &t, now, "heartbeat", "")
	})
}
func (s *Store) Complete(ctx context.Context, id, token string, result Result) error {
	if len(encode(result)) > 256*1024 || len(result.Artifacts) > 64 {
		return ErrInvalid
	}
	if len(result.Data) > 0 && !json.Valid(result.Data) {
		return ErrInvalid
	}
	for _, a := range result.Artifacts {
		if a.Path == "" || a.Bytes < 0 || len(a.SHA256) != 64 {
			return ErrInvalid
		}
		if _, e := hex.DecodeString(a.SHA256); e != nil {
			return ErrInvalid
		}
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		if !leased(t, token, now) {
			return ErrConflict
		}
		current, fresh, projectErr := projectTaskGrant(ctx, tx, t, now)
		if projectErr != nil {
			return projectErr
		}
		if !current || !fresh {
			return ErrConflict
		}

		if e = s.researchTaskCurrent(ctx, tx, t); e != nil {
			return e
		}
		t.Status = "succeeded"
		t.Result = result
		clearLease(&t)
		return save(ctx, tx, &t, now, "completed", "")
	})
}
func (s *Store) Fail(ctx context.Context, id, token, code string, retryable bool) error {
	if code == "" || len(code) > 128 {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		if !leased(t, token, now) {
			return ErrConflict
		}
		clearLease(&t)
		t.ErrorCode = code
		t.Status = "failed"
		if approvalRequired(effectiveCapability(s.capabilities[t.Kind], taskRequiresApproval(t))) || t.Risk == "external" || t.Risk == "sensitive" {
			t.Status = "blocked"
			t.ErrorCode = "outcome_unknown"
		} else if retryable && t.Attempts < t.MaxAttempts {
			t.Status = "retry_wait"
			t.AvailableAt = now.Add(time.Duration(1<<t.Attempts) * time.Second)
		}
		return save(ctx, tx, &t, now, "failed", t.ErrorCode)
	})
}
func readApproval(ctx context.Context, tx *sql.Tx, id string) (a Approval, e error) {
	var body string
	e = tx.QueryRowContext(ctx, `SELECT body FROM agent_approvals WHERE id=?`, id).Scan(&body)
	if errors.Is(e, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if e != nil {
		return
	}
	e = json.Unmarshal([]byte(body), &a)
	return
}
func writeApproval(ctx context.Context, tx *sql.Tx, a Approval) error {
	_, e := tx.ExecContext(ctx, `UPDATE agent_approvals SET body=? WHERE id=?`, encode(a), a.ID)
	return e
}
func (s *Store) Decide(ctx context.Context, id, digest string, approve bool, actor string) error {
	if actor == "" || len(actor) > 128 {
		return ErrInvalid
	}
	stale := false
	err := s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		a, e := readApproval(ctx, tx, id)
		if e != nil {
			return e
		}
		t, e := get(ctx, tx, a.TaskID)
		if e != nil {
			return e
		}
		// A consumed, rejected, or replaced decision is historical. Check its
		// identity before any reconciliation that could mutate the task.
		if a.Status != "pending" || t.Status != "waiting_approval" || t.ApprovalID != a.ID {
			return ErrConflict
		}

		currentProject, _, projectErr := projectTaskGrant(ctx, tx, t, now)
		if projectErr != nil {
			return projectErr
		}
		if !currentProject {
			if e = cancelTask(ctx, tx, &t, now, "project_scope_changed"); e != nil {
				return e
			}
			stale = true
			return nil
		}

		if x := s.researchTaskCurrent(ctx, tx, t); x != nil {
			if !errors.Is(x, ErrConflict) {
				return x
			}
			if e = cancelTask(ctx, tx, &t, now, "research_scope_changed"); e != nil {
				return e
			}
			stale = true
			return nil
		}

		changed, policyErr := s.reconcileTaskPolicy(ctx, tx, &t, now)
		if policyErr != nil {
			return policyErr
		}
		if changed || t.ErrorCode == "context_replan_required" {
			stale = true
			return nil
		}
		c, ok := s.capabilities[t.Kind]
		c = effectiveCapability(c, taskRequiresApproval(t))
		if !ok || !c.Available || !taskScopeSupported(t.Kind, c) || a.Status != "pending" || a.Digest != digest || t.Status != "waiting_approval" || t.ApprovalID != a.ID || t.Version != a.TaskVersion || a.PolicyDigest != hash(c) || !now.Before(a.ExpiresAt) {
			return ErrConflict
		}
		current, contextErr := contextCurrent(ctx, tx, t.ContextSource, t.ContextGeneration, now)
		if contextErr != nil {
			return contextErr
		}
		if !current {
			if e = cancelTask(ctx, tx, &t, now, "context_changed"); e != nil {
				return e
			}
			stale = true
			return nil
		}
		payload, ready, e := approvalPayload(ctx, tx, t, c.Destination)
		if e != nil {
			return e
		}
		if !ready || string(payload) != string(a.Payload) {
			// Commit revocation/replacement before reporting a stale decision. Returning
			// ErrConflict from inside this transaction would roll back that protection.
			if e = s.makeApproval(ctx, tx, &t, now); e != nil {
				return e
			}
			if e = save(ctx, tx, &t, now, "approval_evidence_changed", ""); e != nil {
				return e
			}
			stale = true
			return nil
		}
		a.Actor = actor
		a.DecidedAt = &now
		a.Status = "rejected"
		t.Status = "cancelled"
		if approve {
			a.Status = "approved"
			t.Status = "queued"
			t.AvailableAt = now
		}
		if e = writeApproval(ctx, tx, a); e != nil {
			return e
		}
		return save(ctx, tx, &t, now, "decision", a.Status)
	})
	if err == nil && stale {
		return ErrConflict
	}
	return err
}
func (s *Store) Cancel(ctx context.Context, id string) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		if t.Status == "succeeded" || t.Status == "cancelled" {
			return ErrConflict
		}
		clearLease(&t)
		t.Status = "cancelled"
		if t.ApprovalID != "" {
			a, e := readApproval(ctx, tx, t.ApprovalID)
			if e != nil {
				return e
			}
			if a.Status == "pending" || a.Status == "approved" {
				a.Status = "cancelled"
				if e = writeApproval(ctx, tx, a); e != nil {
					return e
				}
			}
		}
		return save(ctx, tx, &t, now, "cancelled", "")
	})
}
func (s *Store) Retry(ctx context.Context, id string) error {
	replan := false
	err := s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, e := get(ctx, tx, id)
		if e != nil {
			return e
		}
		currentProject, _, projectErr := projectTaskGrant(ctx, tx, t, now)
		if projectErr != nil {
			return projectErr
		}
		if !currentProject {
			return ErrConflict
		}

		if researchKind(t.Kind) || strings.HasPrefix(t.SourceKey, "research:") {
			return ErrConflict
		}

		if t.Status != "failed" && t.Status != "blocked" && t.Status != "cancelled" && t.Status != "waiting_approval" {
			return ErrConflict
		}
		if _, e = s.reconcileTaskPolicy(ctx, tx, &t, now); e != nil {
			return e
		}
		legacy, policyErr := legacyContextUnbound(ctx, tx, t)
		if policyErr != nil {
			return policyErr
		}
		if legacy || t.ErrorCode == "context_replan_required" {
			replan = true
			return nil
		}
		t.RequireApproval = taskRequiresApproval(t)
		c, ok := s.capabilities[t.Kind]
		c = effectiveCapability(c, taskRequiresApproval(t))
		if !ok || !c.Available || !taskScopeSupported(t.Kind, c) {
			return ErrConflict
		}
		current, contextErr := contextCurrent(ctx, tx, t.ContextSource, t.ContextGeneration, now)
		if contextErr != nil {
			return contextErr
		}
		if !current {
			return ErrConflict
		}
		t.Risk = c.Risk
		if t.Level > c.MaxLevel {
			t.Level = c.MaxLevel
		}
		if approvalRequired(c) && t.Level > 4 {
			t.Level = 4
		}
		if t.Status == "failed" || t.Status == "cancelled" {
			var active int
			if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_tasks WHERE json_extract(body,'$.status') IN ('queued','running','retry_wait','blocked','waiting_approval')`).Scan(&active); e != nil {
				return e
			}
			if active >= 2000 {
				return errors.New("agent active task capacity reached")
			}
		}
		t.Status = "queued"
		t.Attempts = 0
		t.ErrorCode = ""
		t.AvailableAt = now
		clearLease(&t)
		if approvalRequired(c) {
			if e = s.makeApproval(ctx, tx, &t, now); e != nil {
				return e
			}
		}
		return save(ctx, tx, &t, now, "retried", "")
	})
	if err == nil && replan {
		return fmt.Errorf("%w: context_replan_required", ErrConflict)
	}
	return err
}
func (s *Store) Snapshot(ctx context.Context) (snap Snapshot, err error) {
	snap = Snapshot{Runs: []Run{}, Tasks: []Task{}, Inbox: []InboxItem{}, Outbox: []Approval{}, Events: []Event{}, Capabilities: append([]Capability{}, s.opts.Capabilities...)}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		var e error
		snap.Tasks, e = readTasks(ctx, tx, `SELECT body FROM (
 SELECT body FROM agent_tasks WHERE json_extract(body,'$.status') IN ('queued','running','retry_wait','blocked','waiting_approval')
 UNION ALL SELECT body FROM (SELECT body FROM agent_tasks WHERE json_extract(body,'$.status') IN ('succeeded','failed','cancelled') ORDER BY id DESC LIMIT 200)
 ) ORDER BY json_extract(body,'$.id')`)
		if e != nil {
			return e
		}
		snap.Context, e = readContext(ctx, tx, `SELECT body FROM agent_context_items`+contextOrder, 500)
		if e != nil {
			return e
		}
		if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_context_items`).Scan(&snap.ContextCount); e != nil {
			return e
		}
		snap.ContextTruncated = snap.ContextCount > len(snap.Context)
		for _, t := range snap.Tasks {
			snap.Inbox = append(snap.Inbox, InboxItem{ID: t.ID, SourceKey: t.SourceKey, TaskID: t.ID, Title: t.Title, CreatedAt: t.CreatedAt})
		}
		for _, query := range []string{`SELECT body FROM (SELECT id,body FROM agent_runs ORDER BY id DESC LIMIT 2000) ORDER BY id`, `SELECT body FROM (SELECT body FROM agent_approvals WHERE json_extract(body,'$.status') IN ('pending','approved') UNION ALL SELECT body FROM (SELECT body FROM agent_approvals WHERE json_extract(body,'$.status') NOT IN ('pending','approved') ORDER BY id DESC LIMIT 200)) ORDER BY json_extract(body,'$.id')`, `SELECT body FROM (SELECT seq,body FROM agent_events ORDER BY seq DESC LIMIT 2000) ORDER BY seq`} {
			rows, e := tx.QueryContext(ctx, query)
			if e != nil {
				return e
			}
			for rows.Next() {
				var body string
				if e = rows.Scan(&body); e != nil {
					rows.Close()
					return e
				}
				if strings.Contains(query, "agent_runs") {
					var run Run
					e = json.Unmarshal([]byte(body), &run)
					snap.Runs = append(snap.Runs, run)
				} else if strings.Contains(query, "agent_approvals") {
					var a Approval
					e = json.Unmarshal([]byte(body), &a)
					snap.Outbox = append(snap.Outbox, a)
				} else {
					var event Event
					e = json.Unmarshal([]byte(body), &event)
					snap.Events = append(snap.Events, event)
				}
				if e != nil {
					rows.Close()
					return fmt.Errorf("agent snapshot: %w", e)
				}
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return e
			}
		}
		return nil
	})
	return
}

// Get returns a task including retained history outside the bounded dashboard snapshot.
func (s *Store) Get(ctx context.Context, id string) (task Task, err error) {
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error { var e error; task, e = get(ctx, tx, id); return e })
	return
}

// History lists at most 200 terminal tasks newest first. beforeID is the last ID
// from the previous page; an ID cursor preserves entries sharing a timestamp.
func (s *Store) History(ctx context.Context, beforeID string, limit int) (tasks []Task, err error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalid
	}
	if beforeID != "" {
		if _, e := ulid.ParseStrict(beforeID); e != nil {
			return nil, ErrInvalid
		}
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		var e error
		if beforeID == "" {
			tasks, e = readTasks(ctx, tx, `SELECT body FROM agent_tasks WHERE json_extract(body,'$.status') IN ('succeeded','failed','cancelled') ORDER BY id DESC LIMIT ?`, limit)
		} else {
			tasks, e = readTasks(ctx, tx, `SELECT body FROM agent_tasks WHERE json_extract(body,'$.status') IN ('succeeded','failed','cancelled') AND id<? ORDER BY id DESC LIMIT ?`, beforeID, limit)
		}
		return e
	})
	return
}
