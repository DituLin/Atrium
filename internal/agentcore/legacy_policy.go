package agentcore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Reserved model provenance can only strengthen policy. It never grants a tool,
// permission, or source binding, even if supplied by an API caller.
func generatedNetwork(kind, sourceKey string) bool {
	return (kind == "research.fetch" || kind == "browser.inspect") && strings.HasPrefix(sourceKey, "plan:")
}
func outcomeUnknown(t Task) bool { return t.Status == "blocked" && t.ErrorCode == "outcome_unknown" }

func taskRequiresApproval(t Task) bool {
	return t.RequireApproval || generatedNetwork(t.Kind, t.SourceKey)
}

// Follow durable parent IDs rather than the bounded dashboard history. Old
// source plans lack the evidence generation needed to safely resume or retry.
// Missing/cyclic/excessively deep reserved lineage must be replanned as well.
func legacyContextUnbound(ctx context.Context, tx *sql.Tx, t Task) (bool, error) {
	if t.ContextSource != "" {
		return false, nil
	}
	seen := map[string]bool{}
	for depth := 0; depth < 64; depth++ {
		if t.ContextSource != "" || (t.Kind == "task.plan" && (strings.HasPrefix(t.SourceKey, "context-plan:") || (strings.HasPrefix(t.SourceKey, "source:") && strings.HasSuffix(t.SourceKey, ":plan")))) {
			return true, nil
		}
		if !strings.HasPrefix(t.SourceKey, "plan:") {
			return false, nil
		}
		parts := strings.SplitN(t.SourceKey, ":", 3)
		if len(parts) != 3 || parts[1] == "" || seen[parts[1]] {
			return true, nil
		}
		seen[parts[1]] = true
		parent, err := get(ctx, tx, parts[1])
		if errors.Is(err, ErrNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		t = parent
	}
	return true, nil
}

// reconcileTaskPolicy leaves in-flight actions alone. All future attempts are
// checked again, including terminal tasks loaded directly by Retry.
func (s *Store) reconcileTaskPolicy(ctx context.Context, tx *sql.Tx, t *Task, now time.Time) (bool, error) {
	if t.Status == "running" || t.Status == "succeeded" {
		return false, nil
	}
	legacy, err := legacyContextUnbound(ctx, tx, *t)
	if err != nil {
		return false, err
	}
	if legacy && !outcomeUnknown(*t) {
		if t.Status == "cancelled" && t.ErrorCode == "context_replan_required" {
			return false, nil
		}
		return true, cancelTask(ctx, tx, t, now, "context_replan_required")
	}
	if !t.RequireApproval && generatedNetwork(t.Kind, t.SourceKey) {
		t.RequireApproval = true
		c := effectiveCapability(s.capabilities[t.Kind], true)
		t.Risk = c.Risk
		if t.Level > c.MaxLevel {
			t.Level = c.MaxLevel
		}
		if t.Level > 4 {
			t.Level = 4
		}
		if c.Available && (t.Status == "queued" || t.Status == "retry_wait" || t.Status == "waiting_approval") {
			if err = s.makeApproval(ctx, tx, t, now); err != nil {
				return false, err
			}
		}
		return true, save(ctx, tx, t, now, "approval_policy_upgraded", "")
	}
	return false, nil
}

// ReconcileLegacyPolicy is the startup/perception barrier. The active set is
// bounded independently of durable history; ancestry is fetched by primary key.
// Claim, Decide and Retry enforce the same policy transactionally, so a later
// Retry or concurrent worker cannot bypass this reconciliation.
func (s *Store) ReconcileLegacyPolicy(ctx context.Context) error {
	return s.transact(ctx, func(tx *sql.Tx, now time.Time) error {
		tasks, err := readTasks(ctx, tx, `SELECT body FROM agent_tasks WHERE json_extract(body,'$.status') IN ('queued','retry_wait','blocked','waiting_approval') ORDER BY id`)
		if err != nil {
			return err
		}
		for i := range tasks {
			if _, err = s.reconcileTaskPolicy(ctx, tx, &tasks[i], now); err != nil {
				return err
			}
		}
		return nil
	})
}
