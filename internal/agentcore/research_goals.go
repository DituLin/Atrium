package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

func researchKind(k string) bool {
	return k == "public.research.plan" || k == "public.research.analyze" || k == "public.research.synthesize" || k == "public.research.verify"
}
func researchTerminal(state string) bool {
	return state == "delivered" || state == "failed" || state == "rejected" || state == "superseded"
}
func NormalizeResearchGoalSpec(v ResearchGoalSpec) (ResearchGoalSpec, string, error) {
	if !publicMonitorID.MatchString(v.ID) || !publicMonitorID.MatchString(v.MonitorID) || !contextText(v.Title, 200) || !contextText(v.Objective, 2048) || v.Profile != ResearchProfile || v.Priority < 0 || v.Priority > 100 {
		return v, "", ErrInvalid
	}
	return v, hash(struct {
		Spec     ResearchGoalSpec
		Verifier string
	}{v, ResearchVerifier}), nil
}
func ensureResearchGoals(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS agent_research_goals(id TEXT PRIMARY KEY,body TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS agent_research_runs(id TEXT PRIMARY KEY,goal_id TEXT NOT NULL REFERENCES agent_research_goals(id),monitor_cycle_id TEXT NOT NULL REFERENCES agent_public_monitor_cycles(id),state TEXT NOT NULL,body TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS agent_research_runs_goal ON agent_research_runs(goal_id,id)`,
		`CREATE TABLE IF NOT EXISTS agent_research_tasks(task_id TEXT PRIMARY KEY REFERENCES agent_tasks(id),run_id TEXT NOT NULL REFERENCES agent_research_runs(id) ON DELETE CASCADE,slot TEXT NOT NULL,round INTEGER NOT NULL,UNIQUE(run_id,slot,round))`,
	} {
		if _, e := tx.ExecContext(ctx, q); e != nil {
			return e
		}
	}
	return nil
}
func researchGoal(ctx context.Context, tx *sql.Tx, id string) (g ResearchGoal, e error) {
	var b string
	e = tx.QueryRowContext(ctx, `SELECT body FROM agent_research_goals WHERE id=?`, id).Scan(&b)
	if errors.Is(e, sql.ErrNoRows) {
		return g, ErrNotFound
	}
	if e == nil {
		e = json.Unmarshal([]byte(b), &g)
	}
	return
}
func researchRun(ctx context.Context, tx *sql.Tx, id string) (r ResearchRun, e error) {
	var b string
	e = tx.QueryRowContext(ctx, `SELECT body FROM agent_research_runs WHERE id=?`, id).Scan(&b)
	if errors.Is(e, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if e != nil {
		return
	}
	e = json.Unmarshal([]byte(b), &r)
	if e != nil {
		return
	}
	r.Tasks = []ResearchTaskBinding{}
	rows, e := tx.QueryContext(ctx, `SELECT task_id,run_id,slot,round FROM agent_research_tasks WHERE run_id=? ORDER BY round,slot`, id)
	if e != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var b ResearchTaskBinding
		if e = rows.Scan(&b.TaskID, &b.RunID, &b.Slot, &b.Round); e != nil {
			return
		}
		r.Tasks = append(r.Tasks, b)
	}
	e = rows.Err()
	return
}
func saveResearchGoal(ctx context.Context, tx *sql.Tx, g ResearchGoal) error {
	_, e := tx.ExecContext(ctx, `INSERT INTO agent_research_goals(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body`, g.ID, encode(g))
	return e
}
func saveResearchRun(ctx context.Context, tx *sql.Tx, r ResearchRun) error {
	r.Tasks = nil
	_, e := tx.ExecContext(ctx, `INSERT INTO agent_research_runs(id,goal_id,monitor_cycle_id,state,body) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state,body=excluded.body`, r.ID, r.GoalID, r.MonitorCycleID, r.State, encode(r))
	return e
}
func researchGoals(ctx context.Context, tx *sql.Tx) (out []ResearchGoal, e error) {
	out = []ResearchGoal{}
	rows, e := tx.QueryContext(ctx, `SELECT body FROM agent_research_goals ORDER BY id`)
	if e != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var b string
		var g ResearchGoal
		if e = rows.Scan(&b); e != nil {
			return
		}
		if e = json.Unmarshal([]byte(b), &g); e != nil {
			return
		}
		out = append(out, g)
	}
	e = rows.Err()
	return
}
func (s *Store) ResearchGoals(ctx context.Context) (out []ResearchGoal, e error) {
	e = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error { var x error; out, x = researchGoals(ctx, tx); return x })
	return
}
func (s *Store) GetResearchRun(ctx context.Context, id string) (out ResearchRun, e error) {
	e = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error { var x error; out, x = researchRun(ctx, tx, id); return x })
	return
}
func (s *Store) ResearchRuns(ctx context.Context, goalID, beforeID string, limit int) (out []ResearchRun, e error) {
	if limit < 1 || limit > 64 {
		return nil, ErrInvalid
	}
	out = []ResearchRun{}
	e = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		if beforeID != "" {
			r, x := researchRun(ctx, tx, beforeID)
			if x != nil {
				return x
			}
			if goalID != "" && r.GoalID != goalID {
				return ErrInvalid
			}
		}
		rows, x := tx.QueryContext(ctx, `SELECT id FROM agent_research_runs WHERE (?='' OR goal_id=?) AND (?='' OR id<?) ORDER BY id DESC LIMIT ?`, goalID, goalID, beforeID, beforeID, limit)
		if x != nil {
			return x
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if x = rows.Scan(&id); x != nil {
				rows.Close()
				return x
			}
			ids = append(ids, id)
		}
		x = rows.Err()
		rows.Close()
		if x != nil {
			return x
		}
		for _, id := range ids {
			r, x := researchRun(ctx, tx, id)
			if x != nil {
				return x
			}
			out = append(out, r)
		}
		return nil
	})
	return
}
func (s *Store) researchPolicy() string {
	caps := []Capability{}
	for _, k := range []string{"public.research.plan", "public.research.analyze", "public.research.synthesize", "public.research.verify", "delivery.review"} {
		c := s.capabilities[k]
		caps = append(caps, c)
	}
	return hash(struct {
		Capabilities []Capability
		Verifier     string
	}{caps, ResearchVerifier})
}
func researchEvidence(c PublicMonitorCycle) ([]PublicMonitorEvidence, string) {
	ev := []PublicMonitorEvidence{}
	for _, v := range c.Accepted {
		ev = append(ev, v)
	}
	sort.Slice(ev, func(i, j int) bool { return ev[i].SourceID < ev[j].SourceID })
	type entry struct {
		SourceID, RequestedURL, FinalURL, SHA256 string
		Bytes                                    int64
	}
	values := []entry{}
	for _, v := range ev {
		values = append(values, entry{v.SourceID, v.RequestedURL, v.FinalURL, v.SHA256, v.Bytes})
	}
	return ev, hash(values)
}
func (s *Store) retireResearchRun(ctx context.Context, tx *sql.Tx, r *ResearchRun, now time.Time, state, code string) error {
	if researchTerminal(r.State) {
		return nil
	}
	r.State = state
	r.ErrorCode = code
	r.FinishedAt = &now
	for _, b := range r.Tasks {
		t, e := get(ctx, tx, b.TaskID)
		if e != nil {
			return e
		}
		if t.Status == "succeeded" || t.Status == "failed" || t.Status == "cancelled" || t.Status == "running" || outcomeUnknown(t) {
			continue
		}
		if e = cancelTask(ctx, tx, &t, now, "research_scope_changed"); e != nil {
			return e
		}
	}
	return saveResearchRun(ctx, tx, *r)
}
func (s *Store) SyncResearchGoals(ctx context.Context, specs []ResearchGoalSpec) error {
	if len(specs) > MaxResearchGoals {
		return ErrInvalid
	}
	norm := map[string]ResearchGoalSpec{}
	revs := map[string]string{}
	for _, v := range specs {
		n, r, e := NormalizeResearchGoalSpec(v)
		if e != nil {
			return e
		}
		if _, ok := norm[n.ID]; ok {
			return ErrInvalid
		}
		norm[n.ID] = n
		revs[n.ID] = r
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		all, e := researchGoals(ctx, tx)
		if e != nil {
			return e
		}
		for _, g := range all {
			if _, ok := norm[g.ID]; !ok {
				norm[g.ID] = ResearchGoalSpec{}
			}
		}
		if len(norm) > MaxResearchGoals {
			return ErrInvalid
		}
		old := map[string]ResearchGoal{}
		for _, g := range all {
			old[g.ID] = g
		}
		for id, n := range norm {
			g, exists := old[id]
			if n.ID != "" {
				m, e := readPublicMonitor(ctx, tx, n.MonitorID)
				if e != nil {
					return e
				}
				if len(m.Sources) < 1 || len(m.Sources) > 2 {
					return ErrInvalid
				}
			}
			if exists && n.ID != "" && g.Revision == revs[id] && g.State != "retired" {
				continue
			}
			if exists && n.ID == "" && g.State == "retired" {
				continue
			}
			if exists && g.CurrentRunID != "" {
				r, e := researchRun(ctx, tx, g.CurrentRunID)
				if e != nil {
					return e
				}
				if e = s.retireResearchRun(ctx, tx, &r, now, "superseded", "goal_changed"); e != nil {
					return e
				}
			}
			if !exists {
				g.CreatedAt = now
			}
			g.Generation++
			g.UpdatedAt = now
			g.CurrentRunID = ""
			g.LastConsideredEvidenceDigest = ""
			if n.ID == "" {
				g.State = "retired"
			} else {
				g.ResearchGoalSpec = n
				g.Revision = revs[id]
				g.State = "active"
			}
			if e = saveResearchGoal(ctx, tx, g); e != nil {
				return e
			}
		}
		return pruneResearchRuns(ctx, tx)
	})
}
func (s *Store) researchCurrent(ctx context.Context, tx *sql.Tx, r ResearchRun) error {
	g, e := researchGoal(ctx, tx, r.GoalID)
	if e != nil {
		return e
	}
	if g.State != "active" || g.Generation != r.Generation || g.Revision != r.Revision || g.CurrentRunID != r.ID || researchTerminal(r.State) || r.PolicyDigest != s.researchPolicy() {
		return ErrConflict
	}
	m, e := readPublicMonitor(ctx, tx, r.MonitorID)
	if e != nil {
		return e
	}
	if m.State != "active" || m.Generation != r.MonitorGeneration || m.Revision != r.MonitorRevision || m.LastAcceptedCycleID == "" {
		return ErrConflict
	}
	c, e := readPublicCycle(ctx, tx, m.LastAcceptedCycleID)
	if e != nil {
		return e
	}
	_, digest := researchEvidence(c)
	if c.State != "accepted" || digest != r.EvidenceDigest {
		return ErrConflict
	}
	return nil
}
func (s *Store) BeginResearchRun(ctx context.Context, goalID string, generation int64, cycleID string) (out ResearchRun, e error) {
	e = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		g, x := researchGoal(ctx, tx, goalID)
		if x != nil {
			return x
		}
		if g.State != "active" || g.Generation != generation {
			return ErrConflict
		}
		m, x := readPublicMonitor(ctx, tx, g.MonitorID)
		if x != nil {
			return x
		}
		c, x := readPublicCycle(ctx, tx, cycleID)
		if x != nil {
			return x
		}
		if m.State != "active" || m.LastAcceptedCycleID != cycleID || c.State != "accepted" || c.MonitorID != m.ID || c.Generation != m.Generation || c.Revision != m.Revision {
			return ErrConflict
		}
		ev, digest := researchEvidence(c)
		if len(ev) < 1 || len(ev) > 2 {
			return ErrInvalid
		}
		for _, v := range ev {
			t, x := get(ctx, tx, v.TaskID)
			if x != nil {
				return x
			}
			run, x := publicSuccessfulRun(ctx, tx, t)
			if x != nil || t.Status != "succeeded" || run.ID != v.RunID {
				return ErrInvalid
			}
		}
		if g.LastConsideredEvidenceDigest == digest {
			g.LastConsideredCycleID = cycleID
			g.UpdatedAt = now
			if x = saveResearchGoal(ctx, tx, g); x != nil {
				return x
			}
			if g.CurrentRunID != "" {
				out, x = researchRun(ctx, tx, g.CurrentRunID)
			}
			return x
		}
		if g.CurrentRunID != "" {
			r, x := researchRun(ctx, tx, g.CurrentRunID)
			if x != nil {
				return x
			}
			if x = s.retireResearchRun(ctx, tx, &r, now, "superseded", "evidence_changed"); x != nil {
				return x
			}
		}
		if x = pruneResearchRuns(ctx, tx); x != nil {
			return x
		}
		var n int
		if x = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_research_runs`).Scan(&n); x != nil {
			return x
		}
		if n >= 512 {
			return ErrConflict
		}
		out = ResearchRun{ID: newID(), GoalID: g.ID, Generation: g.Generation, Revision: g.Revision, MonitorID: m.ID, MonitorGeneration: m.Generation, MonitorRevision: m.Revision, MonitorCycleID: c.ID, EvidenceDigest: digest, PolicyDigest: s.researchPolicy(), Evidence: ev, State: "pending", Phase: "plan", CreatedAt: now, Tasks: []ResearchTaskBinding{}}
		g.CurrentRunID = out.ID
		g.LastConsideredCycleID = c.ID
		g.LastConsideredEvidenceDigest = digest
		g.UpdatedAt = now
		if x = saveResearchRun(ctx, tx, out); x != nil {
			return x
		}
		return saveResearchGoal(ctx, tx, g)
	})
	return
}
func (s *Store) PauseResearchGoal(ctx context.Context, id string, generation int64) error {
	return s.controlResearchGoal(ctx, id, generation, false)
}
func (s *Store) ResumeResearchGoal(ctx context.Context, id string, generation int64) error {
	return s.controlResearchGoal(ctx, id, generation, true)
}
func (s *Store) controlResearchGoal(ctx context.Context, id string, generation int64, resume bool) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		g, e := researchGoal(ctx, tx, id)
		if e != nil {
			return e
		}
		if g.Generation != generation || g.State == "retired" {
			return ErrConflict
		}
		if g.CurrentRunID != "" {
			r, e := researchRun(ctx, tx, g.CurrentRunID)
			if e != nil {
				return e
			}
			if e = s.retireResearchRun(ctx, tx, &r, now, "superseded", "goal_controlled"); e != nil {
				return e
			}
		}
		g.Generation++
		g.CurrentRunID = ""
		g.UpdatedAt = now
		g.State = "paused"
		if resume {
			g.State = "active"
			g.LastConsideredEvidenceDigest = ""
		}
		return saveResearchGoal(ctx, tx, g)
	})
}
func pruneResearchRuns(ctx context.Context, tx *sql.Tx) error {
	goals, e := researchGoals(ctx, tx)
	if e != nil {
		return e
	}
	protected := map[string]bool{}
	for _, g := range goals {
		protected[g.CurrentRunID] = true
		protected[g.LastDeliveredRunID] = true
	}
	rows, e := tx.QueryContext(ctx, `SELECT id,goal_id,state FROM agent_research_runs ORDER BY id DESC`)
	if e != nil {
		return e
	}
	type row struct{ id, goal, state string }
	all := []row{}
	for rows.Next() {
		var r row
		if e = rows.Scan(&r.id, &r.goal, &r.state); e != nil {
			rows.Close()
			return e
		}
		all = append(all, r)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	counts := map[string]int{}
	total := 0
	// Reserve protected records first, including old deliveries, so protection
	// does not silently add records beyond the retention allowance.
	for _, r := range all {
		if researchTerminal(r.state) && protected[r.id] {
			counts[r.goal]++
			total++
		}
	}
	for _, r := range all {
		if !researchTerminal(r.state) || protected[r.id] {
			continue
		}
		if counts[r.goal] < 32 && total < 256 {
			counts[r.goal]++
			total++
			continue
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM agent_research_tasks WHERE run_id=?`, r.id); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM agent_research_runs WHERE id=?`, r.id); e != nil {
			return e
		}
	}
	return nil
}
