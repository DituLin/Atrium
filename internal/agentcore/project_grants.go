package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

var projectDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var projectCompanionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

const maxProjectCounter int64 = 1<<53 - 1
const maxStoredProjectScopes = 16

type projectGrantRecord struct {
	Grant                ProjectGrant `json:"grant"`
	LastUpdateDigest     string       `json:"last_update_digest,omitempty"`
	LastUpdateGeneration int64        `json:"last_update_generation,omitempty"`
}

func NormalizeProjectScopeSpec(spec ProjectScopeSpec) (ProjectScopeSpec, error) {
	if !publicMonitorID.MatchString(spec.ID) || spec.Profile != ProjectProfile || !projectDigestPattern.MatchString(spec.SelectionDigest) {
		return spec, ErrInvalid
	}
	return spec, nil
}
func ensureProjectGrants(ctx context.Context, tx *sql.Tx) error {
	_, e := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS agent_project_grants(project_id TEXT PRIMARY KEY,body TEXT NOT NULL CHECK(json_valid(body)))`)
	return e
}
func readProjectGrant(ctx context.Context, tx *sql.Tx, id string) (r projectGrantRecord, e error) {
	var raw string
	e = tx.QueryRowContext(ctx, `SELECT body FROM agent_project_grants WHERE project_id=?`, id).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if e == nil {
		e = json.Unmarshal([]byte(raw), &r)
	}
	return
}
func readProjectGrants(ctx context.Context, tx *sql.Tx) (out []projectGrantRecord, e error) {
	out = []projectGrantRecord{}
	rows, e := tx.QueryContext(ctx, `SELECT body FROM agent_project_grants ORDER BY project_id`)
	if e != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var r projectGrantRecord
		if e = rows.Scan(&raw); e != nil {
			return
		}
		if e = json.Unmarshal([]byte(raw), &r); e != nil {
			return
		}
		out = append(out, r)
	}
	e = rows.Err()
	return
}
func writeProjectGrant(ctx context.Context, tx *sql.Tx, r projectGrantRecord, event string) error {
	if _, e := tx.ExecContext(ctx, `INSERT INTO agent_project_grants(project_id,body) VALUES(?,?) ON CONFLICT(project_id) DO UPDATE SET body=excluded.body`, r.Grant.ProjectID, encode(r)); e != nil {
		return e
	}
	if event != "" {
		_, e := tx.ExecContext(ctx, `INSERT INTO agent_events(body) VALUES(?)`, encode(Event{ID: newID(), Kind: event, At: r.Grant.UpdatedAt, Version: r.Grant.Generation, Detail: r.Grant.ProjectID + ":" + r.Grant.State}))
		return e
	}
	return nil
}
func advanceProjectGrant(r *projectGrantRecord, now time.Time, state string) error {
	if r.Grant.Generation >= maxProjectCounter {
		return ErrConflict
	}
	r.Grant.Generation++
	r.Grant.State = state
	r.Grant.ConnectedUntil = nil
	r.Grant.UpdatedAt = now
	r.LastUpdateDigest = ""
	r.LastUpdateGeneration = 0
	return nil
}
func (s *Store) SyncProjectScopes(ctx context.Context, specs []ProjectScopeSpec) error {
	if len(specs) > MaxProjectScopes {
		return ErrInvalid
	}
	wanted := map[string]ProjectScopeSpec{}
	for _, v := range specs {
		n, e := NormalizeProjectScopeSpec(v)
		if e != nil {
			return e
		}
		if _, ok := wanted[n.ID]; ok {
			return ErrInvalid
		}
		wanted[n.ID] = n
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		rows, e := readProjectGrants(ctx, tx)
		if e != nil {
			return e
		}
		known := map[string]projectGrantRecord{}
		for _, r := range rows {
			known[r.Grant.ProjectID] = r
		}
		count := len(known)
		for id := range wanted {
			if _, ok := known[id]; !ok {
				count++
			}
		}
		if count > maxStoredProjectScopes {
			return ErrInvalid
		}
		for id, r := range known {
			if _, ok := wanted[id]; !ok && r.Grant.State != "retired" {
				if e = advanceProjectGrant(&r, now, "retired"); e != nil {
					return e
				}
				if e = writeProjectGrant(ctx, tx, r, "project_scope_retired"); e != nil {
					return e
				}
			}
		}
		for id, v := range wanted {
			r, ok := known[id]
			if ok && r.Grant.Profile == v.Profile && r.Grant.SelectionDigest == v.SelectionDigest && r.Grant.State != "retired" {
				continue
			}
			if !ok {
				r.Grant.ProjectID = id
			}
			if e = advanceProjectGrant(&r, now, "needs_selection"); e != nil {
				return e
			}
			r.Grant.Profile = v.Profile
			r.Grant.SelectionDigest = v.SelectionDigest
			if e = writeProjectGrant(ctx, tx, r, "project_scope_configured"); e != nil {
				return e
			}
		}
		return nil
	})
}
func (s *Store) ProjectGrants(ctx context.Context) (out []ProjectGrant, e error) {
	out = []ProjectGrant{}
	e = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		rows, x := readProjectGrants(ctx, tx)
		if x != nil {
			return x
		}
		for _, r := range rows {
			out = append(out, r.Grant)
		}
		return nil
	})
	return
}
func (s *Store) BindProjectCompanion(ctx context.Context, projectID, companionID string, expectedGeneration int64) (out ProjectGrant, e error) {
	if !publicMonitorID.MatchString(projectID) || !projectCompanionPattern.MatchString(companionID) || expectedGeneration < 1 {
		return out, ErrInvalid
	}
	e = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, x := readProjectGrant(ctx, tx, projectID)
		if x != nil {
			return x
		}
		if r.Grant.State == "retired" || r.Grant.Generation != expectedGeneration {
			return ErrConflict
		}
		if r.Grant.CompanionID == companionID {
			out = r.Grant
			return nil
		}
		if x = advanceProjectGrant(&r, now, "needs_selection"); x != nil {
			return x
		}
		r.Grant.CompanionID = companionID
		r.Grant.Sequence = 0
		out = r.Grant
		return writeProjectGrant(ctx, tx, r, "project_companion_bound")
	})
	return
}
func (s *Store) ApplyProjectGrant(ctx context.Context, companionID string, u ProjectGrantUpdate) (out ProjectGrant, e error) {
	if !projectCompanionPattern.MatchString(companionID) || !publicMonitorID.MatchString(u.ProjectID) || !projectDigestPattern.MatchString(u.SelectionDigest) || u.Sequence < 1 || u.Sequence > maxProjectCounter || u.ExpectedGeneration < 1 || u.ExpectedGeneration > maxProjectCounter {
		return out, ErrInvalid
	}
	switch u.State {
	case "active", "paused", "revoked", "needs_selection":
	default:
		return out, ErrInvalid
	}
	e = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, x := readProjectGrant(ctx, tx, u.ProjectID)
		if x != nil {
			return x
		}
		g := &r.Grant
		if g.State == "retired" || g.CompanionID != companionID || g.SelectionDigest != u.SelectionDigest {
			return ErrConflict
		}
		digest := hash(u)
		if u.Sequence == g.Sequence {
			if digest != r.LastUpdateDigest || r.LastUpdateGeneration != g.Generation {
				return ErrConflict
			}
			out = *g
			return nil
		}
		if u.Sequence < g.Sequence || u.ExpectedGeneration != g.Generation {
			return ErrConflict
		}
		if x = advanceProjectGrant(&r, now, u.State); x != nil {
			return x
		}
		g.Sequence = u.Sequence
		if u.State == "active" {
			until := now.Add(ProjectConnectionTTL)
			g.ConnectedUntil = &until
		}
		r.LastUpdateDigest = digest
		r.LastUpdateGeneration = g.Generation
		out = *g
		return writeProjectGrant(ctx, tx, r, "project_grant_updated")
	})
	return
}
func (s *Store) RenewProjectGrant(ctx context.Context, companionID, projectID string, generation int64, selectionDigest string) (out ProjectGrant, e error) {
	if !projectCompanionPattern.MatchString(companionID) || !publicMonitorID.MatchString(projectID) || generation < 1 || !projectDigestPattern.MatchString(selectionDigest) {
		return out, ErrInvalid
	}
	e = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		r, x := readProjectGrant(ctx, tx, projectID)
		if x != nil {
			return x
		}
		g := &r.Grant
		if g.State != "active" || g.CompanionID != companionID || g.Generation != generation || g.SelectionDigest != selectionDigest {
			return ErrConflict
		}
		until := now.Add(ProjectConnectionTTL)
		g.ConnectedUntil = &until
		g.UpdatedAt = now
		out = *g
		return writeProjectGrant(ctx, tx, r, "")
	})
	return
}

// Reset is an explicit daemon startup operation, never an implicit side effect
// of opening the database for a read-only diagnostic process.
func (s *Store) ResetProjectConnections(ctx context.Context) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		rows, e := readProjectGrants(ctx, tx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			if r.Grant.ConnectedUntil == nil {
				continue
			}
			r.Grant.ConnectedUntil = nil
			r.Grant.UpdatedAt = now
			if e = writeProjectGrant(ctx, tx, r, "project_connection_reset"); e != nil {
				return e
			}
		}
		return nil
	})
}
func decodeProjectInput(raw json.RawMessage) (in ProjectSnapshotInput, e error) {
	if len(raw) > 1024 || publicDecode(raw, &in) != nil || !publicMonitorID.MatchString(in.ProjectID) || in.GrantGeneration < 1 || !projectDigestPattern.MatchString(in.SelectionDigest) {
		return in, ErrInvalid
	}
	return in, nil
}

// current is authorization identity; fresh is recent authenticated presence.
// An offline companion cannot alter the authorization generation or task input.
func projectTaskGrant(ctx context.Context, tx *sql.Tx, t Task, now time.Time) (current, fresh bool, e error) {
	if t.Kind != "project.snapshot" {
		return true, true, nil
	}
	in, x := decodeProjectInput(t.Input)
	if x != nil {
		return false, false, nil
	}
	r, x := readProjectGrant(ctx, tx, in.ProjectID)
	if errors.Is(x, ErrNotFound) {
		return false, false, nil
	}
	if x != nil {
		return false, false, x
	}
	g := r.Grant
	current = g.State == "active" && g.CompanionID != "" && g.Profile == ProjectProfile && g.Generation == in.GrantGeneration && g.SelectionDigest == in.SelectionDigest
	fresh = current && g.ConnectedUntil != nil && now.Before(*g.ConnectedUntil) && !g.ConnectedUntil.After(now.Add(ProjectConnectionTTL+30*time.Second))
	return current, fresh, nil
}
func (s *Store) ValidateProjectLease(ctx context.Context, taskID, runID, leaseToken string) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		t, e := get(ctx, tx, taskID)
		if e != nil {
			return e
		}
		if t.Kind != "project.snapshot" || t.RunID != runID || !leased(t, leaseToken, now) {
			return ErrConflict
		}
		current, fresh, e := projectTaskGrant(ctx, tx, t, now)
		if e != nil {
			return e
		}
		if !current || !fresh {
			return ErrConflict
		}
		return nil
	})
}

func projectObservationBusy(ctx context.Context, tx *sql.Tx, t Task) (bool, error) {
	if t.Kind != "project.snapshot" {
		return false, nil
	}
	input, e := decodeProjectInput(t.Input)
	if e != nil {
		return false, e
	}
	var count int
	e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_tasks WHERE json_extract(body,'$.status')='running' AND json_extract(body,'$.kind')='project.snapshot' AND json_extract(body,'$.input.project_id')=? AND id<>?`, input.ProjectID, t.ID).Scan(&count)
	return count > 0, e
}
