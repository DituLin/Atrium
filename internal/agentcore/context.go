package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ContextEvidence is literal source text and its one-based source line.
type ContextEvidence struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// ContextObservation contains only explicitly supplied facts and statements.
// Missing observations are not completion evidence. Keys identify statements
// independently of checkbox state, evidence line and priority metadata.
type ContextObservation struct {
	Key              string            `json:"key"`
	Kind             string            `json:"kind"`
	Text             string            `json:"text"`
	State            string            `json:"state"`
	Evidence         []ContextEvidence `json:"evidence"`
	DueDate          string            `json:"due_date,omitempty"`
	ExplicitPriority string            `json:"explicit_priority,omitempty"`
	Priority         int               `json:"priority"`
	Reasons          []string          `json:"reasons"`
}
type ContextItem struct {
	ContextObservation
	ID        string    `json:"id"`
	Source    string    `json:"source"`
	Revision  string    `json:"revision"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	UpdatedAt time.Time `json:"updated_at"`
	Present   bool      `json:"present"`
}

func migrateContext(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS agent_context_sources(source TEXT PRIMARY KEY,revision TEXT NOT NULL,digest TEXT NOT NULL,active INTEGER NOT NULL,generation INTEGER NOT NULL,first_seen TEXT NOT NULL,last_seen TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS agent_context_sources_active ON agent_context_sources(active,source);
 CREATE TABLE IF NOT EXISTS agent_context_items(id TEXT PRIMARY KEY,source TEXT NOT NULL REFERENCES agent_context_sources(source),item_key TEXT NOT NULL,present INTEGER NOT NULL,rank INTEGER NOT NULL,priority INTEGER NOT NULL,updated_at TEXT NOT NULL,body TEXT NOT NULL CHECK(json_valid(body)),UNIQUE(source,item_key));
 CREATE INDEX IF NOT EXISTS agent_context_rank ON agent_context_items(rank,priority DESC,updated_at DESC,id);
 CREATE INDEX IF NOT EXISTS agent_context_source_rank ON agent_context_items(source,rank,priority DESC,updated_at DESC,id);
 CREATE INDEX IF NOT EXISTS agent_context_source_present ON agent_context_items(source,present);
 UPDATE agent_meta SET version=3 WHERE id=1;`)
	return err
}
func contextText(value string, max int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= max && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
func validateObservation(item ContextObservation) error {
	if !contextText(item.Key, 128) || !contextText(item.Text, 4096) || item.Priority < 0 || item.Priority > 100 || len(item.Evidence) < 1 || len(item.Evidence) > 16 || len(item.Reasons) > 8 {
		return ErrInvalid
	}
	switch item.Kind {
	case "action", "goal", "preference", "fact":
	default:
		return ErrInvalid
	}
	switch item.State {
	case "open", "completed":
		if item.Kind != "action" && item.Kind != "goal" {
			return ErrInvalid
		}
	case "observed":
		if item.Kind != "preference" && item.Kind != "fact" && item.Kind != "goal" {
			return ErrInvalid
		}
	case "conflict":
	default:
		return ErrInvalid
	}
	switch item.ExplicitPriority {
	case "", "high", "medium", "low":
	default:
		return ErrInvalid
	}
	if item.DueDate != "" {
		date, err := time.Parse("2006-01-02", item.DueDate)
		if err != nil || date.Format("2006-01-02") != item.DueDate {
			return ErrInvalid
		}
	}
	for _, e := range item.Evidence {
		if e.Line < 1 || e.Line > 1000000 || !contextText(e.Text, 4096) {
			return ErrInvalid
		}
	}
	for _, reason := range item.Reasons {
		if !contextText(reason, 512) {
			return ErrInvalid
		}
	}
	return nil
}
func readContext(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]ContextItem, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ContextItem{}
	for rows.Next() {
		var body string
		var item ContextItem
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func putContext(ctx context.Context, tx *sql.Tx, item ContextItem) error {
	rank := 2
	if item.Present {
		rank = 1
		if item.State == "open" || item.State == "conflict" {
			rank = 0
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_context_items(id,source,item_key,present,rank,priority,updated_at,body) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET present=excluded.present,rank=excluded.rank,priority=excluded.priority,updated_at=excluded.updated_at,body=excluded.body`, item.ID, item.Source, item.Key, item.Present, rank, item.Priority, item.UpdatedAt.Format("2006-01-02T15:04:05.000000000Z07:00"), encode(item))
	return err
}
func markMissingContext(ctx context.Context, tx *sql.Tx, source string, present map[string]bool, now time.Time) error {
	items, err := readContext(ctx, tx, `SELECT body FROM agent_context_items WHERE source=? AND present=1`, source)
	if err != nil {
		return err
	}
	for _, item := range items {
		if present[item.Key] {
			continue
		}
		item.Present = false
		if item.State != "completed" {
			item.State = "not_observed"
		}
		item.UpdatedAt = now
		if err = putContext(ctx, tx, item); err != nil {
			return err
		}
	}
	return nil
}

// ObserveContext atomically replaces a source's latest explicit observations.
// Replay returns false but refreshes last_seen; the same current revision with
// different content is rejected. Omitted statements retain their last evidence.
func (s *Store) ObserveContext(ctx context.Context, source, revision string, observations []ContextObservation) (changed bool, err error) {
	if !contextText(source, 128) || !contextText(revision, 128) || len(observations) > 200 {
		return false, ErrInvalid
	}
	items := make([]ContextObservation, len(observations))
	copy(items, observations)
	seen := map[string]bool{}
	for _, item := range items {
		if validateObservation(item) != nil || seen[item.Key] {
			return false, ErrInvalid
		}
		seen[item.Key] = true
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	raw, e := json.Marshal(items)
	if e != nil || len(raw) > 256<<10 {
		return false, ErrInvalid
	}
	digest := hash(items)
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		var oldRevision, oldDigest string
		var active int
		e := tx.QueryRowContext(ctx, `SELECT revision,digest,active FROM agent_context_sources WHERE source=?`, source).Scan(&oldRevision, &oldDigest, &active)
		exists := e == nil
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if exists && oldRevision == revision && oldDigest != digest {
			return ErrConflict
		}
		if !exists || active == 0 {
			var count int
			if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_context_sources WHERE active=1`).Scan(&count); e != nil {
				return e
			}
			if count >= 64 {
				return ErrConflict
			}
		}
		stamp := now.Format(time.RFC3339Nano)
		if exists && active == 1 && oldRevision == revision {
			if _, e = tx.ExecContext(ctx, `UPDATE agent_context_sources SET last_seen=? WHERE source=?`, stamp, source); e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, `UPDATE agent_context_items SET body=json_set(body,'$.last_seen',?) WHERE source=? AND present=1`, stamp, source)
			return e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO agent_context_sources(source,revision,digest,active,generation,first_seen,last_seen) VALUES(?,?,?,1,1,?,?) ON CONFLICT(source) DO UPDATE SET revision=excluded.revision,digest=excluded.digest,active=1,generation=agent_context_sources.generation+1,last_seen=excluded.last_seen`, source, revision, digest, stamp, stamp); e != nil {
			return e
		}
		if e = markMissingContext(ctx, tx, source, seen, now); e != nil {
			return e
		}
		for _, observation := range items {
			id := hash([]string{source, observation.Key})
			item := ContextItem{ContextObservation: observation, ID: id, Source: source, Revision: revision, FirstSeen: now, LastSeen: now, UpdatedAt: now, Present: true}
			previous, e := readContext(ctx, tx, `SELECT body FROM agent_context_items WHERE id=?`, id)
			if e != nil {
				return e
			}
			if len(previous) > 0 {
				item.FirstSeen = previous[0].FirstSeen
			}
			if e = putContext(ctx, tx, item); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), Kind: "context_observed", At: now, Detail: source}))
		changed = e == nil
		return e
	})
	if err != nil {
		changed = false
	}
	return
}

// RetireContextSources keeps historical evidence while marking removed sources
// not observed. Explicit completion is retained; no task or approval is changed.
func (s *Store) RetireContextSources(ctx context.Context, activeSources []string) error {
	if len(activeSources) > 64 {
		return ErrInvalid
	}
	active := map[string]bool{}
	for _, source := range activeSources {
		if !contextText(source, 128) || active[source] {
			return ErrInvalid
		}
		active[source] = true
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		rows, err := tx.QueryContext(ctx, `SELECT source FROM agent_context_sources WHERE active=1`)
		if err != nil {
			return err
		}
		retired := []string{}
		for rows.Next() {
			var source string
			if err = rows.Scan(&source); err != nil {
				rows.Close()
				return err
			}
			if !active[source] {
				retired = append(retired, source)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, source := range retired {
			if err = markMissingContext(ctx, tx, source, nil, now); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE agent_context_sources SET active=0 WHERE source=?`, source); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), Kind: "context_source_retired", At: now, Detail: source})); err != nil {
				return err
			}
		}
		return nil
	})
}

const contextOrder = ` ORDER BY rank,priority DESC,updated_at DESC,id LIMIT ?`

// Context returns bounded evidence, prioritizing present open/conflicting items.
// Empty source reads all sources. Snapshot exposes total count and truncation.
func (s *Store) Context(ctx context.Context, source string, limit int) (items []ContextItem, err error) {
	if limit < 1 || limit > 500 || (source != "" && !contextText(source, 128)) {
		return nil, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		var e error
		if source == "" {
			items, e = readContext(ctx, tx, `SELECT body FROM agent_context_items`+contextOrder, limit)
		} else {
			items, e = readContext(ctx, tx, `SELECT body FROM agent_context_items WHERE source=?`+contextOrder, source, limit)
		}
		return e
	})
	return
}

// ContextGeneration distinguishes repeated source revisions after an intervening
// change or retirement, including revisions containing no observations.
func (s *Store) ContextGeneration(ctx context.Context, source string) (int64, error) {
	if !contextText(source, 128) {
		return 0, ErrInvalid
	}
	var generation int64
	err := s.db.QueryRowContext(ctx, `SELECT generation FROM agent_context_sources WHERE source=?`, source).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return generation, err
}

// SuspendContextSource invalidates one currently unavailable source without
// interpreting missing input as completion. Re-observation requires a new
// generation even when its literal content is unchanged. Unknown sources and
// repeated suspensions are no-ops.
func (s *Store) SuspendContextSource(ctx context.Context, source string) error {
	if !contextText(source, 128) {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		var active int
		err := tx.QueryRowContext(ctx, `SELECT active FROM agent_context_sources WHERE source=?`, source).Scan(&active)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if active == 0 {
			return nil
		}
		if err = markMissingContext(ctx, tx, source, nil, now); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE agent_context_sources SET active=0 WHERE source=?`, source); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), Kind: "context_source_suspended", At: now, Detail: source}))
		return err
	})
}
