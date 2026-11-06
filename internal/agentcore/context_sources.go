package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ContextSourceMetadata records observation scope independently of fact change
// identity. FreshUntil is an execution fence, not a promise of source accuracy.
type ContextSourceTimestamp struct {
	Pointer  string     `json:"pointer"`
	EntityID string     `json:"entity_id"`
	At       *time.Time `json:"at"`
}
type ContextSourceMetadata struct {
	SourceGeneration string                   `json:"source_generation,omitempty"`
	Timestamps       []ContextSourceTimestamp `json:"timestamps,omitempty"`
	Tool             string                   `json:"tool"`
	Availability     string                   `json:"availability"`
	Reason           string                   `json:"reason,omitempty"`
	ObservedAt       time.Time                `json:"observed_at,omitzero"`
	ReceivedAt       time.Time                `json:"received_at"`
	FreshUntil       time.Time                `json:"fresh_until,omitzero"`
	CoverageComplete bool                     `json:"coverage_complete"`
	HasMore          bool                     `json:"has_more"`
	CoverageReason   string                   `json:"coverage_reason,omitempty"`
	IndexStatus      string                   `json:"index_status,omitempty"`
}
type ContextSourceStatus struct {
	Source       string                 `json:"source"`
	Revision     string                 `json:"revision"`
	Generation   int64                  `json:"generation"`
	Active       bool                   `json:"active"`
	LastSeen     time.Time              `json:"last_seen"`
	Availability string                 `json:"availability"`
	Metadata     *ContextSourceMetadata `json:"metadata,omitempty"`
}

func (m ContextSourceMetadata) current(now time.Time) bool {
	return (m.Availability == "available" || m.Availability == "partial") && !m.ObservedAt.IsZero() && !m.ReceivedAt.After(now.Add(30*time.Second)) && !m.ObservedAt.After(now.Add(30*time.Second)) && now.Before(m.FreshUntil)
}
func (m ContextSourceMetadata) valid() bool {
	if len(m.Timestamps) > 600 || len(m.SourceGeneration) > 256 {
		return false
	}
	for _, stamp := range m.Timestamps {
		if !contextText(stamp.Pointer, 1024) || !contextText(stamp.EntityID, 128) {
			return false
		}
	}
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > 65536 {
		return false
	}
	if !contextText(m.Tool, 128) || m.ReceivedAt.IsZero() {
		return false
	}
	switch m.Availability {
	case "available", "partial", "unavailable", "invalid", "stale":
	default:
		return false
	}
	for _, v := range []string{m.Reason, m.CoverageReason, m.IndexStatus} {
		if v != "" && !contextText(v, 512) {
			return false
		}
	}
	if m.Availability == "available" || m.Availability == "partial" {
		if m.ObservedAt.IsZero() || !m.FreshUntil.After(m.ObservedAt) || m.FreshUntil.Sub(m.ObservedAt) > 24*time.Hour {
			return false
		}
	}
	return true
}
func readContextMetadata(ctx context.Context, tx *sql.Tx, source string) (*ContextSourceMetadata, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT body FROM agent_context_metadata WHERE source=?`, source).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m ContextSourceMetadata
	if err = json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return &m, nil
}
func putContextMetadata(ctx context.Context, tx *sql.Tx, source string, m *ContextSourceMetadata) error {
	if m == nil {
		_, err := tx.ExecContext(ctx, `DELETE FROM agent_context_metadata WHERE source=?`, source)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_context_metadata(source,body) VALUES(?,?) ON CONFLICT(source) DO UPDATE SET body=excluded.body`, source, encode(m))
	return err
}

// ObserveStructuredContext commits source scope, clocks and literal observations
// atomically. A fresh observation after expiry starts a new generation even when
// its semantic revision is unchanged, so old consent cannot revive.
func (s *Store) ObserveStructuredContext(ctx context.Context, source, revision string, items []ContextObservation, m ContextSourceMetadata) (bool, error) {
	if !m.valid() || ((m.Availability != "available" && m.Availability != "partial") && len(items) > 0) {
		return false, ErrInvalid
	}
	for _, item := range items {
		for _, evidence := range item.Evidence {
			if evidence.Type != "json" || evidence.Tool != m.Tool {
				return false, ErrInvalid
			}
		}
	}
	return s.observeContext(ctx, source, revision, items, &m)
}

// ContextSources is a bounded read-only view; it derives stale status at read
// time without changing history or presenting a fresh poll as new evidence.
func (s *Store) ContextSources(ctx context.Context) (out []ContextSourceStatus, err error) {
	out = []ContextSourceStatus{}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		rows, e := tx.QueryContext(ctx, `SELECT s.source,s.revision,s.generation,s.active,s.last_seen,m.body FROM agent_context_sources s LEFT JOIN agent_context_metadata m ON m.source=s.source ORDER BY s.active DESC,s.last_seen DESC,s.source LIMIT 128`)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var v ContextSourceStatus
			var stamp string
			var raw sql.NullString
			if e = rows.Scan(&v.Source, &v.Revision, &v.Generation, &v.Active, &stamp, &raw); e != nil {
				return e
			}
			if v.LastSeen, e = time.Parse(time.RFC3339Nano, stamp); e != nil {
				return e
			}
			v.Availability = "explicit"
			if raw.Valid {
				var m ContextSourceMetadata
				if e = json.Unmarshal([]byte(raw.String), &m); e != nil {
					return e
				}
				v.Metadata = &m
				v.Availability = m.Availability
				if (m.Availability == "available" || m.Availability == "partial") && !m.current(now) {
					v.Availability = "stale"
				}
			}
			if !v.Active {
				v.Availability = "inactive"
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return
}
