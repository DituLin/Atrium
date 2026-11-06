package agentcore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const PublicMonitorEvaluator = "content-sha256-v1"
const MaxPublicMonitors = 16
const MaxPublicMonitorSources = 8

type PublicMonitorSource struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}
type PublicMonitorSpec struct {
	ID              string                `json:"id"`
	Title           string                `json:"title"`
	Sources         []PublicMonitorSource `json:"sources"`
	IntervalSeconds int                   `json:"interval_seconds"`
	Priority        int                   `json:"priority"`
}
type PublicMonitor struct {
	PublicMonitorSpec
	Generation          int64                            `json:"generation"`
	Revision            string                           `json:"revision"`
	State               string                           `json:"state"`
	CurrentCycleID      string                           `json:"current_cycle_id,omitempty"`
	LastAcceptedCycleID string                           `json:"last_accepted_cycle_id,omitempty"`
	NextDueAt           *time.Time                       `json:"next_due_at"`
	ConsecutiveFailures int                              `json:"consecutive_failures"`
	Baseline            map[string]PublicMonitorEvidence `json:"baseline"`
	CreatedAt           time.Time                        `json:"created_at"`
	UpdatedAt           time.Time                        `json:"updated_at"`
}
type PublicMonitorCycle struct {
	ID             string                           `json:"id"`
	MonitorID      string                           `json:"monitor_id"`
	Generation     int64                            `json:"generation"`
	Revision       string                           `json:"revision"`
	State          string                           `json:"state"`
	Tasks          map[string]string                `json:"tasks"`
	ReportTaskID   string                           `json:"report_task_id,omitempty"`
	Previous       map[string]PublicMonitorEvidence `json:"previous"`
	Accepted       map[string]PublicMonitorEvidence `json:"accepted"`
	ReportArtifact *Artifact                        `json:"report_artifact,omitempty"`
	ErrorCode      string                           `json:"error_code,omitempty"`
	Classification string                           `json:"classification,omitempty"`
	CreatedAt      time.Time                        `json:"created_at"`
	FinishedAt     *time.Time                       `json:"finished_at,omitempty"`
}
type PublicMonitorTaskInput struct {
	MonitorID  string `json:"monitor_id"`
	Generation int64  `json:"generation"`
	CycleID    string `json:"cycle_id"`
	SourceID   string `json:"source_id,omitempty"`
}
type PublicMonitorFetchResult struct {
	Schema       int       `json:"schema"`
	MonitorID    string    `json:"monitor_id"`
	Generation   int64     `json:"generation"`
	CycleID      string    `json:"cycle_id"`
	SourceID     string    `json:"source_id"`
	RequestedURL string    `json:"requested_url"`
	FinalURL     string    `json:"final_url"`
	SourceSHA256 string    `json:"source_sha256"`
	SourceBytes  int64     `json:"source_bytes"`
	RetrievedAt  time.Time `json:"retrieved_at"`
	Truncated    bool      `json:"truncated"`
}
type PublicMonitorEvidence struct {
	SourceID     string    `json:"source_id"`
	TaskID       string    `json:"task_id"`
	RunID        string    `json:"run_id"`
	RequestedURL string    `json:"requested_url"`
	FinalURL     string    `json:"final_url"`
	SHA256       string    `json:"sha256"`
	Bytes        int64     `json:"bytes"`
	RetrievedAt  time.Time `json:"retrieved_at"`
	Artifact     Artifact  `json:"artifact"`
}

// Proof is the report task's Result.Data. Its own artifact manifest is supplied
// separately to acceptance, avoiding a self-referential report hash.
type PublicMonitorProof struct {
	Schema           int                     `json:"schema"`
	MonitorID        string                  `json:"monitor_id"`
	Generation       int64                   `json:"generation"`
	CycleID          string                  `json:"cycle_id"`
	Sources          []PublicMonitorEvidence `json:"sources"`
	CoverageComplete bool                    `json:"coverage_complete"`
}

var publicMonitorID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

// NormalizePublicMonitorSpec validates operator-owned scope without network I/O.
// The revision binds every field and the fixed byte-hash evaluator, independent
// of source ordering. Public DNS/redirect admission remains the runtime's duty.
func NormalizePublicMonitorSpec(spec PublicMonitorSpec) (PublicMonitorSpec, string, error) {
	if !publicMonitorID.MatchString(spec.ID) || !contextText(spec.Title, 200) || spec.IntervalSeconds < 300 || spec.IntervalSeconds > 604800 || spec.Priority < 0 || spec.Priority > 100 || len(spec.Sources) < 1 || len(spec.Sources) > MaxPublicMonitorSources {
		return PublicMonitorSpec{}, "", ErrInvalid
	}
	spec.Sources = append([]PublicMonitorSource(nil), spec.Sources...)
	seen := map[string]bool{}
	urls := map[string]bool{}
	for _, source := range spec.Sources {
		if !publicMonitorID.MatchString(source.ID) || seen[source.ID] || urls[source.URL] || !validPublicMonitorURL(source.URL, true) {
			return PublicMonitorSpec{}, "", ErrInvalid
		}
		seen[source.ID] = true
		urls[source.URL] = true
	}
	sort.Slice(spec.Sources, func(i, j int) bool { return spec.Sources[i].ID < spec.Sources[j].ID })
	return spec, hash(struct {
		Evaluator string            `json:"evaluator"`
		Spec      PublicMonitorSpec `json:"spec"`
	}{PublicMonitorEvaluator, spec}), nil
}
func validPublicMonitorURL(raw string, exact bool) bool {
	if !contextText(raw, 4096) || strings.ContainsAny(raw, "\r\n\t ") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" || strings.Contains(raw, "#") || (u.Port() != "" && u.Port() != "443") || (exact && (u.RawQuery != "" || u.ForceQuery)) {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsUnspecified() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast()
	}
	return len(host) <= 253 && strings.Contains(host, ".") && !strings.HasSuffix(host, ".")
}
func PublicMonitorTaskSourceKey(cycleID, sourceID string) string {
	if sourceID == "" {
		return "public-monitor:" + cycleID + ":report"
	}
	return "public-monitor:" + cycleID + ":fetch:" + sourceID
}
func ensurePublicMonitors(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS agent_public_monitors(id TEXT PRIMARY KEY,body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE TABLE IF NOT EXISTS agent_public_monitor_cycles(id TEXT PRIMARY KEY,monitor_id TEXT NOT NULL REFERENCES agent_public_monitors(id),state TEXT NOT NULL,body TEXT NOT NULL CHECK(json_valid(body)));
 CREATE INDEX IF NOT EXISTS agent_public_cycles_monitor ON agent_public_monitor_cycles(monitor_id,id);
 CREATE INDEX IF NOT EXISTS agent_public_cycles_state ON agent_public_monitor_cycles(state,id);
 CREATE TABLE IF NOT EXISTS agent_public_monitor_tasks(cycle_id TEXT NOT NULL REFERENCES agent_public_monitor_cycles(id) ON DELETE CASCADE,source_id TEXT NOT NULL,task_id TEXT NOT NULL UNIQUE REFERENCES agent_tasks(id),PRIMARY KEY(cycle_id,source_id));`)
	return err
}
func readPublicMonitor(ctx context.Context, tx *sql.Tx, id string) (PublicMonitor, error) {
	var m PublicMonitor
	var body string
	err := tx.QueryRowContext(ctx, `SELECT body FROM agent_public_monitors WHERE id=?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, err
	}
	err = json.Unmarshal([]byte(body), &m)
	return m, err
}
func readPublicCycle(ctx context.Context, tx *sql.Tx, id string) (PublicMonitorCycle, error) {
	var c PublicMonitorCycle
	var body string
	err := tx.QueryRowContext(ctx, `SELECT body FROM agent_public_monitor_cycles WHERE id=?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(body), &c)
	return c, err
}
func savePublicMonitor(ctx context.Context, tx *sql.Tx, m PublicMonitor) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_public_monitors(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body`, m.ID, encode(m))
	return err
}
func savePublicCycle(ctx context.Context, tx *sql.Tx, c PublicMonitorCycle) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_public_monitor_cycles(id,monitor_id,state,body) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state,body=excluded.body`, c.ID, c.MonitorID, c.State, encode(c))
	return err
}
func readPublicMonitors(ctx context.Context, tx *sql.Tx) ([]PublicMonitor, error) {
	rows, err := tx.QueryContext(ctx, `SELECT body FROM agent_public_monitors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicMonitor{}
	for rows.Next() {
		var raw string
		var m PublicMonitor
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		out = append(out, m)
		if len(out) > MaxPublicMonitors {
			return nil, ErrInvalid
		}
	}
	return out, rows.Err()
}
func supersedePublicCycle(ctx context.Context, tx *sql.Tx, m *PublicMonitor, now time.Time, code string) error {
	if m.CurrentCycleID == "" {
		return nil
	}
	c, err := readPublicCycle(ctx, tx, m.CurrentCycleID)
	if err != nil {
		return err
	}
	if c.State == "pending" || c.State == "running" {
		c.State = "superseded"
		c.ErrorCode = code
		c.FinishedAt = &now
		if err = savePublicCycle(ctx, tx, c); err != nil {
			return err
		}
	}
	m.CurrentCycleID = ""
	return nil
}

// Sync is trusted host configuration, not an HTTP/model-authorized mutation.
// Identical configuration preserves manual pause/review and existing baselines.
func (s *Store) SyncPublicMonitors(ctx context.Context, specs []PublicMonitorSpec) error {
	if len(specs) > MaxPublicMonitors {
		return ErrInvalid
	}
	normalized := map[string]PublicMonitorSpec{}
	revisions := map[string]string{}
	for _, spec := range specs {
		n, r, err := NormalizePublicMonitorSpec(spec)
		if err != nil {
			return err
		}
		if _, exists := normalized[n.ID]; exists {
			return ErrInvalid
		}
		normalized[n.ID] = n
		revisions[n.ID] = r
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		old, err := readPublicMonitors(ctx, tx)
		if err != nil {
			return err
		}
		existing := map[string]PublicMonitor{}
		for _, m := range old {
			existing[m.ID] = m
		}
		count := len(old)
		for id := range normalized {
			if _, ok := existing[id]; !ok {
				count++
			}
		}
		if count > MaxPublicMonitors {
			return ErrInvalid
		}
		for _, m := range old {
			spec, present := normalized[m.ID]
			if !present {
				if m.State == "retired" {
					continue
				}
				if err = supersedePublicCycle(ctx, tx, &m, now, "configuration_retired"); err != nil {
					return err
				}
				m.Generation++
				m.State = "retired"
				m.NextDueAt = nil
				m.UpdatedAt = now
				if err = savePublicMonitor(ctx, tx, m); err != nil {
					return err
				}
				continue
			}
			if revisions[m.ID] == m.Revision && m.State != "retired" {
				continue
			}
			if err = supersedePublicCycle(ctx, tx, &m, now, "configuration_changed"); err != nil {
				return err
			}
			if revisions[m.ID] != m.Revision {
				m.Baseline = map[string]PublicMonitorEvidence{}
				m.LastAcceptedCycleID = ""
			}
			m.PublicMonitorSpec = spec
			m.Revision = revisions[m.ID]
			m.Generation++
			m.ConsecutiveFailures = 0
			m.UpdatedAt = now
			if m.State != "paused" {
				m.State = "active"
				m.NextDueAt = &now
			} else {
				m.NextDueAt = nil
			}
			if err = savePublicMonitor(ctx, tx, m); err != nil {
				return err
			}
		}
		for id, spec := range normalized {
			if _, exists := existing[id]; exists {
				continue
			}
			m := PublicMonitor{PublicMonitorSpec: spec, Generation: 1, Revision: revisions[id], State: "active", NextDueAt: &now, Baseline: map[string]PublicMonitorEvidence{}, CreatedAt: now, UpdatedAt: now}
			if err = savePublicMonitor(ctx, tx, m); err != nil {
				return err
			}
		}
		return prunePublicCycles(ctx, tx)
	})
}
func (s *Store) PublicMonitors(ctx context.Context) (out []PublicMonitor, err error) {
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error { var e error; out, e = readPublicMonitors(ctx, tx); return e })
	return
}
func (s *Store) DuePublicMonitors(ctx context.Context, limit int) (out []PublicMonitor, err error) {
	if limit < 1 || limit > MaxPublicMonitors {
		return nil, ErrInvalid
	}
	out = []PublicMonitor{}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		all, e := readPublicMonitors(ctx, tx)
		if e != nil {
			return e
		}
		sort.Slice(all, func(i, j int) bool {
			if all[i].Priority != all[j].Priority {
				return all[i].Priority > all[j].Priority
			}
			return all[i].ID < all[j].ID
		})
		for _, m := range all {
			if m.State == "active" && (m.CurrentCycleID != "" || (m.NextDueAt != nil && !now.Before(*m.NextDueAt))) {
				out = append(out, m)
				if len(out) == limit {
					break
				}
			}
		}
		return nil
	})
	return
}
func (s *Store) BeginPublicMonitorCycle(ctx context.Context, id string, generation int64) (cycle PublicMonitorCycle, err error) {
	if !publicMonitorID.MatchString(id) || generation < 1 {
		return cycle, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		m, e := readPublicMonitor(ctx, tx, id)
		if e != nil {
			return e
		}
		if m.State != "active" || m.Generation != generation {
			return ErrConflict
		}
		if m.CurrentCycleID != "" {
			cycle, e = readPublicCycle(ctx, tx, m.CurrentCycleID)
			if e != nil {
				return e
			}
			if cycle.Generation != generation || cycle.Revision != m.Revision || (cycle.State != "pending" && cycle.State != "running") {
				return ErrConflict
			}
			return nil
		}
		if m.NextDueAt == nil || now.Before(*m.NextDueAt) {
			return ErrConflict
		}
		cycle = PublicMonitorCycle{ID: newID(), MonitorID: id, Generation: generation, Revision: m.Revision, State: "pending", Tasks: map[string]string{}, Previous: m.Baseline, Accepted: map[string]PublicMonitorEvidence{}, CreatedAt: now}
		if e = savePublicCycle(ctx, tx, cycle); e != nil {
			return e
		}
		m.CurrentCycleID = cycle.ID
		m.UpdatedAt = now
		if e = savePublicMonitor(ctx, tx, m); e != nil {
			return e
		}
		return prunePublicCycles(ctx, tx)
	})
	return
}
func currentPublicCycle(ctx context.Context, tx *sql.Tx, id string) (PublicMonitor, PublicMonitorCycle, error) {
	c, e := readPublicCycle(ctx, tx, id)
	if e != nil {
		return PublicMonitor{}, c, e
	}
	m, e := readPublicMonitor(ctx, tx, c.MonitorID)
	if e != nil {
		return m, c, e
	}
	if m.State != "active" || m.Generation != c.Generation || m.Revision != c.Revision || m.CurrentCycleID != c.ID || (c.State != "pending" && c.State != "running") {
		return m, c, ErrConflict
	}
	return m, c, nil
}
func publicTaskMatches(t Task, m PublicMonitor, c PublicMonitorCycle, sourceID string) bool {
	var in PublicMonitorTaskInput
	if publicDecode(t.Input, &in) != nil || in != (PublicMonitorTaskInput{MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID, SourceID: sourceID}) || t.SourceKey != PublicMonitorTaskSourceKey(c.ID, sourceID) || t.Priority != m.Priority || t.ContextSource != "" || t.ContextGeneration != 0 {
		return false
	}
	if sourceID != "" {
		found := false
		for _, source := range m.Sources {
			if source.ID == sourceID {
				found = true
			}
		}
		return found && t.Kind == "public.monitor.fetch" && len(t.Dependencies) == 0
	}
	if t.Kind != "public.monitor.report" || len(c.Tasks) != len(m.Sources) || len(t.Dependencies) != len(m.Sources) {
		return false
	}
	ids := make([]string, 0, len(c.Tasks))
	for _, source := range m.Sources {
		id := c.Tasks[source.ID]
		if id == "" {
			return false
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	deps := append([]string(nil), t.Dependencies...)
	sort.Strings(deps)
	return reflect.DeepEqual(ids, deps)
}
func (s *Store) BindPublicMonitorTask(ctx context.Context, cycleID, sourceID, taskID string) error {
	if !contextText(cycleID, 64) || !contextText(taskID, 128) || (sourceID != "" && !publicMonitorID.MatchString(sourceID)) {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		m, c, e := currentPublicCycle(ctx, tx, cycleID)
		if e != nil {
			return e
		}
		t, e := get(ctx, tx, taskID)
		if e != nil {
			return e
		}
		if !publicTaskMatches(t, m, c, sourceID) {
			return ErrInvalid
		}
		bound := c.Tasks[sourceID]
		if sourceID == "" {
			bound = c.ReportTaskID
		}
		if bound != "" {
			if bound == taskID {
				return nil
			}
			return ErrConflict
		}
		var owner, source string
		e = tx.QueryRowContext(ctx, `SELECT cycle_id,source_id FROM agent_public_monitor_tasks WHERE task_id=?`, taskID).Scan(&owner, &source)
		if e == nil {
			return ErrConflict
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO agent_public_monitor_tasks(cycle_id,source_id,task_id) VALUES(?,?,?)`, cycleID, sourceID, taskID); e != nil {
			return e
		}
		if sourceID == "" {
			c.ReportTaskID = taskID
		} else {
			c.Tasks[sourceID] = taskID
		}
		c.State = "running"
		return savePublicCycle(ctx, tx, c)
	})
}

// Accept validates durable execution evidence only. The runtime must verify and
// consume actual artifact bytes before calling; this method performs no file I/O.
func (s *Store) AcceptPublicMonitorCycle(ctx context.Context, cycleID, reportTaskID string, reportArtifact Artifact, proof PublicMonitorProof) error {
	if !contextText(cycleID, 64) || !contextText(reportTaskID, 128) || len(proof.Sources) > MaxPublicMonitorSources {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		c, e := readPublicCycle(ctx, tx, cycleID)
		if e != nil {
			return e
		}
		if proof.Schema != 1 || proof.MonitorID != c.MonitorID || proof.Generation != c.Generation || proof.CycleID != cycleID || !proof.CoverageComplete || len(proof.Sources) == 0 {
			return ErrInvalid
		}
		accepted := map[string]PublicMonitorEvidence{}
		for _, item := range proof.Sources {
			if _, ok := accepted[item.SourceID]; ok {
				return ErrInvalid
			}
			accepted[item.SourceID] = item
		}
		if c.State == "accepted" {
			if c.ReportTaskID == reportTaskID && c.ReportArtifact != nil && *c.ReportArtifact == reportArtifact && reflect.DeepEqual(c.Accepted, accepted) {
				return nil
			}
			return ErrConflict
		}
		m, c, e := currentPublicCycle(ctx, tx, cycleID)
		if e != nil {
			return e
		}
		if c.ReportTaskID != reportTaskID || len(accepted) != len(m.Sources) || len(c.Tasks) != len(m.Sources) {
			return ErrInvalid
		}
		report, e := get(ctx, tx, reportTaskID)
		if e != nil {
			return e
		}
		if !publicTaskMatches(report, m, c, "") || report.Status != "succeeded" || !publicArtifact(reportArtifact, "text/markdown", 2<<20) || len(report.Result.Artifacts) != 1 || report.Result.Artifacts[0] != reportArtifact {
			return ErrInvalid
		}
		var reported PublicMonitorProof
		if publicDecode(report.Result.Data, &reported) != nil {
			return ErrInvalid
		}
		proof.Sources = append([]PublicMonitorEvidence(nil), proof.Sources...)
		sort.Slice(proof.Sources, func(i, j int) bool { return proof.Sources[i].SourceID < proof.Sources[j].SourceID })
		sort.Slice(reported.Sources, func(i, j int) bool { return reported.Sources[i].SourceID < reported.Sources[j].SourceID })
		if !reflect.DeepEqual(proof, reported) {
			return ErrInvalid
		}
		if _, e = publicSuccessfulRun(ctx, tx, report); e != nil {
			return e
		}
		for _, source := range m.Sources {
			item, ok := accepted[source.ID]
			if !ok || item.TaskID != c.Tasks[source.ID] || item.RequestedURL != source.URL {
				return ErrInvalid
			}
			task, e := get(ctx, tx, item.TaskID)
			if e != nil {
				return e
			}
			if !publicTaskMatches(task, m, c, source.ID) || task.Status != "succeeded" || task.RunID != item.RunID || len(task.Result.Artifacts) != 1 || task.Result.Artifacts[0] != item.Artifact || !publicArtifact(item.Artifact, "text/plain", 65536) || item.Artifact.SHA256 != item.SHA256 || item.Artifact.Bytes != item.Bytes {
				return ErrInvalid
			}
			var data PublicMonitorFetchResult
			if publicDecode(task.Result.Data, &data) != nil {
				return ErrInvalid
			}
			expected := PublicMonitorFetchResult{Schema: 1, MonitorID: m.ID, Generation: c.Generation, CycleID: c.ID, SourceID: source.ID, RequestedURL: item.RequestedURL, FinalURL: item.FinalURL, SourceSHA256: item.SHA256, SourceBytes: item.Bytes, RetrievedAt: item.RetrievedAt, Truncated: false}
			if data != expected || !validPublicMonitorURL(item.FinalURL, false) || item.RetrievedAt.IsZero() {
				return ErrInvalid
			}
			run, e := publicSuccessfulRun(ctx, tx, task)
			if e != nil {
				return e
			}
			_, offset := item.RetrievedAt.Zone()
			if offset != 0 || item.RetrievedAt.Before(run.StartedAt.Add(-30*time.Second)) || item.RetrievedAt.After(run.FinishedAt.Add(30*time.Second)) || item.RetrievedAt.After(now.Add(30*time.Second)) {
				return ErrInvalid
			}
		}
		c.Classification = "unchanged"
		if len(c.Previous) == 0 {
			c.Classification = "initial"
		} else {
			for id, item := range accepted {
				if c.Previous[id].SHA256 != item.SHA256 {
					c.Classification = "changed"
					break
				}
			}
		}
		c.Accepted = accepted
		c.ReportArtifact = &reportArtifact
		c.State = "accepted"
		c.FinishedAt = &now
		if e = savePublicCycle(ctx, tx, c); e != nil {
			return e
		}
		m.Baseline = accepted
		m.LastAcceptedCycleID = c.ID
		m.CurrentCycleID = ""
		m.ConsecutiveFailures = 0
		m.UpdatedAt = now
		due := now.Add(time.Duration(m.IntervalSeconds) * time.Second)
		m.NextDueAt = &due
		if e = savePublicMonitor(ctx, tx, m); e != nil {
			return e
		}
		return prunePublicCycles(ctx, tx)
	})
}
func publicArtifact(a Artifact, media string, max int64) bool {
	if len(a.SHA256) != 64 || a.SHA256 != strings.ToLower(a.SHA256) || a.Path != a.SHA256+".txt" || a.MediaType != media || a.Bytes < 1 || a.Bytes > max {
		return false
	}
	_, e := hex.DecodeString(a.SHA256)
	return e == nil
}
func publicSuccessfulRun(ctx context.Context, tx *sql.Tx, t Task) (Run, error) {
	var run Run
	var body string
	if t.RunID == "" {
		return run, ErrInvalid
	}
	if e := tx.QueryRowContext(ctx, `SELECT body FROM agent_runs WHERE id=?`, t.RunID).Scan(&body); e != nil {
		return run, e
	}
	if json.Unmarshal([]byte(body), &run) != nil || run.ID != t.RunID || run.TaskID != t.ID || run.Status != "succeeded" || run.FinishedAt == nil || !reflect.DeepEqual(run.Result, t.Result) {
		return run, ErrInvalid
	}
	return run, nil
}
func (s *Store) FailPublicMonitorCycle(ctx context.Context, id, code string) error {
	switch code {
	case "source_failed", "report_failed", "artifact_invalid", "verification_failed", "execution_interrupted":
	default:
		return ErrInvalid
	}
	if !contextText(id, 64) {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		old, e := readPublicCycle(ctx, tx, id)
		if e != nil {
			return e
		}
		if old.State == "failed" {
			if old.ErrorCode == code {
				return nil
			}
			return ErrConflict
		}
		m, c, e := currentPublicCycle(ctx, tx, id)
		if e != nil {
			return e
		}
		c.State = "failed"
		c.ErrorCode = code
		c.FinishedAt = &now
		if e = savePublicCycle(ctx, tx, c); e != nil {
			return e
		}
		m.CurrentCycleID = ""
		m.ConsecutiveFailures++
		m.UpdatedAt = now
		if m.ConsecutiveFailures >= 3 {
			m.State = "needs_review"
			m.NextDueAt = nil
		} else {
			seconds := 300 << (m.ConsecutiveFailures - 1)
			if seconds > m.IntervalSeconds {
				seconds = m.IntervalSeconds
			}
			due := now.Add(time.Duration(seconds) * time.Second)
			m.NextDueAt = &due
		}
		if e = savePublicMonitor(ctx, tx, m); e != nil {
			return e
		}
		return prunePublicCycles(ctx, tx)
	})
}
func (s *Store) PausePublicMonitor(ctx context.Context, id string, generation int64) error {
	return s.controlPublicMonitor(ctx, id, generation, false)
}
func (s *Store) ResumePublicMonitor(ctx context.Context, id string, generation int64) error {
	return s.controlPublicMonitor(ctx, id, generation, true)
}
func (s *Store) controlPublicMonitor(ctx context.Context, id string, generation int64, resume bool) error {
	if !publicMonitorID.MatchString(id) || generation < 1 {
		return ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		m, e := readPublicMonitor(ctx, tx, id)
		if e != nil {
			return e
		}
		if m.Generation != generation || m.State == "retired" {
			return ErrConflict
		}
		target := "paused"
		if resume {
			target = "active"
		}
		if m.State == target {
			return nil
		}
		if m.State != "active" && m.State != "paused" && m.State != "needs_review" {
			return ErrConflict
		}
		if e = supersedePublicCycle(ctx, tx, &m, now, "operator_"+target); e != nil {
			return e
		}
		m.Generation++
		m.State = target
		m.UpdatedAt = now
		m.NextDueAt = nil
		if resume {
			m.ConsecutiveFailures = 0
			m.NextDueAt = &now
		}
		if e = savePublicMonitor(ctx, tx, m); e != nil {
			return e
		}
		return prunePublicCycles(ctx, tx)
	})
}
func (s *Store) GetPublicMonitorCycle(ctx context.Context, id string) (out PublicMonitorCycle, err error) {
	if !contextText(id, 64) {
		return out, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error { var e error; out, e = readPublicCycle(ctx, tx, id); return e })
	return
}
func readPublicCycles(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]PublicMonitorCycle, error) {
	rows, e := tx.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []PublicMonitorCycle{}
	for rows.Next() {
		var raw string
		var c PublicMonitorCycle
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(raw), &c); e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (s *Store) ActivePublicMonitorCycles(ctx context.Context, limit int) (out []PublicMonitorCycle, err error) {
	if limit < 1 || limit > 128 {
		return nil, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		var e error
		out, e = readPublicCycles(ctx, tx, `SELECT body FROM agent_public_monitor_cycles WHERE state IN ('pending','running') ORDER BY id LIMIT ?`, limit)
		return e
	})
	return
}
func (s *Store) PublicMonitorCycles(ctx context.Context, monitorID, beforeID string, limit int) (out []PublicMonitorCycle, err error) {
	if limit < 1 || limit > 128 || (monitorID != "" && !publicMonitorID.MatchString(monitorID)) || len(beforeID) > 64 {
		return nil, ErrInvalid
	}
	err = s.transact(ctx, func(tx *sql.Tx, _ time.Time) error {
		if monitorID != "" {
			if _, e := readPublicMonitor(ctx, tx, monitorID); e != nil {
				return e
			}
		}
		if beforeID != "" {
			c, e := readPublicCycle(ctx, tx, beforeID)
			if e != nil || (monitorID != "" && c.MonitorID != monitorID) {
				return ErrInvalid
			}
		}
		query := `SELECT body FROM agent_public_monitor_cycles WHERE 1=1`
		args := []any{}
		if monitorID != "" {
			query += ` AND monitor_id=?`
			args = append(args, monitorID)
		}
		if beforeID != "" {
			query += ` AND id<?`
			args = append(args, beforeID)
		}
		query += ` ORDER BY id DESC LIMIT ?`
		args = append(args, limit)
		var e error
		out, e = readPublicCycles(ctx, tx, query, args...)
		return e
	})
	return
}
func prunePublicCycles(ctx context.Context, tx *sql.Tx) error {
	monitors, e := readPublicMonitors(ctx, tx)
	if e != nil {
		return e
	}
	protected := map[string]bool{}
	for _, m := range monitors {
		protected[m.CurrentCycleID] = true
		protected[m.LastAcceptedCycleID] = true
	}
	researchRows, researchErr := tx.QueryContext(ctx, `SELECT DISTINCT monitor_cycle_id FROM agent_research_runs`)
	if researchErr != nil {
		return researchErr
	}
	for researchRows.Next() {
		var id string
		if researchErr = researchRows.Scan(&id); researchErr != nil {
			researchRows.Close()
			return researchErr
		}
		protected[id] = true
	}
	researchErr = researchRows.Err()
	researchRows.Close()
	if researchErr != nil {
		return researchErr
	}

	all, e := readPublicCycles(ctx, tx, `SELECT body FROM agent_public_monitor_cycles ORDER BY id DESC`)
	if e != nil {
		return e
	}
	counts := map[string]int{}
	kept := 0
	for _, c := range all {
		if c.State == "pending" || c.State == "running" {
			protected[c.ID] = true
		}
		if protected[c.ID] {
			counts[c.MonitorID]++
			kept++
		}
	}
	for _, c := range all {
		if protected[c.ID] {
			continue
		}
		if counts[c.MonitorID] < 128 && kept < 512 {
			counts[c.MonitorID]++
			kept++
			continue
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM agent_public_monitor_cycles WHERE id=? AND state NOT IN ('pending','running')`, c.ID); e != nil {
			return e
		}
	}
	return nil
}

// Reject duplicate/null/unknown/missing fields before interpreting evidence.
// Re-encoding the typed DTO requires explicit false/zero fields and canonical
// timestamps while preserving integer identities with UseNumber.
func publicDecode(raw []byte, target any) error {
	if len(raw) == 0 || len(raw) > 128*1024 || !utf8.Valid(raw) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 12 {
			return ErrInvalid
		}
		token, e := d.Token()
		if e != nil || token == nil {
			return ErrInvalid
		}
		delimiter, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, e := d.Token()
				if e != nil {
					return ErrInvalid
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return ErrInvalid
				}
				seen[name] = true
				if e = walk(depth + 1); e != nil {
					return e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim('}') {
				return ErrInvalid
			}
		case '[':
			for d.More() {
				if e = walk(depth + 1); e != nil {
					return e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim(']') {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		return nil
	}
	if walk(0) != nil {
		return ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrInvalid
	}
	typed := json.NewDecoder(bytes.NewReader(raw))
	typed.DisallowUnknownFields()
	if typed.Decode(target) != nil {
		return ErrInvalid
	}
	var original, normalized any
	decodeNumber := func(data []byte, out *any) error {
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		return d.Decode(out)
	}
	if decodeNumber(raw, &original) != nil || decodeNumber([]byte(encode(target)), &normalized) != nil || !reflect.DeepEqual(original, normalized) {
		return ErrInvalid
	}
	return nil
}
