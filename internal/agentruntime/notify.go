package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
)

// ReconcileDeliveries closes the crash window between artifact completion and Outbox creation.
func (e *Engine) ReconcileDeliveries(ctx context.Context) error {
	tasks, err := e.Store.DeliveryCandidates(ctx, 100)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if task.Status != "succeeded" || (task.Kind != "document.draft" && task.Kind != "development.propose") || len(task.Result.Artifacts) == 0 {
			continue
		}
		artifact := task.Result.Artifacts[0]
		if VerifyArtifact(e.Tools.Config.ArtifactDir, artifact) != nil {
			continue
		}
		input, _ := json.Marshal(map[string]any{"artifact": artifact, "note": "Review the draft and approve local delivery. This does not send or publish content externally."})
		dependencies := []string{task.ID}
		if task.Kind == "development.propose" {
			valid := len(task.Result.Artifacts) == 4
			for _, entry := range task.Result.Artifacts {
				if VerifyArtifact(e.Tools.Config.ArtifactDir, entry) != nil {
					valid = false
					break
				}
			}
			if !valid {
				continue
			}
			artifacts := append([]agentcore.Artifact{}, task.Result.Artifacts...)
			note := "Review every attached patch, manifest and candidate ZIP before approving local delivery. Validation is static only; tests were not executed and the original repository was not modified. This approval does not apply, execute, send or publish the patch."
			selected, parseErr := developmentRequest(task.Input, true)
			if parseErr == nil && e.Tools.Config.DevelopmentSources[selected.RepositoryID].TestProfile == runnerProfile {
				testInput, _ := json.Marshal(map[string]string{"repository_id": selected.RepositoryID, "profile_id": runnerProfile})
				testTask, _, testErr := e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "development.test", Title: "Test: " + task.Title, Input: testInput, Dependencies: []string{task.ID}, SourceKey: "test:" + task.ID + ":" + digest(e.Tools.Config.RunnerFingerprint+e.Tools.Config.developmentFingerprint()), Priority: task.Priority, ContextSource: task.ContextSource, ContextGeneration: task.ContextGeneration})
				if testErr != nil {
					// A completed proposal can outlive its source generation. Keep
					// the fence and rotate this candidate without starving others.
					if errors.Is(testErr, agentcore.ErrConflict) {
						continue
					}
					return testErr
				}
				if testTask.Status != "succeeded" || len(testTask.Result.Artifacts) != 1 {
					continue
				}
				if VerifyArtifact(e.Tools.Config.ArtifactDir, testTask.Result.Artifacts[0]) != nil {
					continue
				}
				artifacts = append(artifacts, testTask.Result.Artifacts...)
				dependencies = append(dependencies, testTask.ID)
				note = "Review the patch, manifest, candidate ZIP and separate isolated test report. The report binds a fixed offline command to selected files; inspect its actual outcome and limits. It does not establish complete test coverage or whole-project correctness. Approval creates a local receipt only; it does not apply, execute, send or publish the patch."
			}
			input, _ = json.Marshal(map[string]any{"artifact": artifact, "artifacts": artifacts, "note": note})
		}
		_, _, err = e.Store.Enqueue(ctx, agentcore.TaskSpec{Kind: "delivery.review", Title: "Review: " + task.Title, Input: input, Dependencies: dependencies, SourceKey: "delivery:" + task.ID + ":" + artifact.SHA256, Priority: task.Priority, Category: "delivery"})
		if err != nil {
			return err
		}
		if err = e.Store.AcknowledgeDelivery(ctx, task.ID); err != nil {
			return err
		}
	}
	return nil
}
func pendingDigest(snapshot agentcore.Snapshot) string {
	keys := []string{}
	for _, a := range snapshot.Outbox {
		if a.Status == "pending" {
			keys = append(keys, a.ID+":"+a.Digest)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	return digest(strings.Join(keys, "\n"))
}
func (e *Engine) Notify(ctx context.Context) error {
	if !e.Tools.Config.DesktopNotifications || runtime.GOOS != "darwin" {
		return nil
	}
	return e.notifyPending(ctx, func(ctx context.Context, script string) error {
		notifyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := runBounded(notifyCtx, "/usr/bin/osascript", []string{"-e", script}, "", []string{"PATH=/usr/bin:/bin"}, nil); err != nil {
			return errors.New("desktop_notification_failed")
		}
		return nil
	})
}

// Notification state contains only digests. A public-monitor review is a
// request for an explicit dashboard decision, never an execution approval.
type notificationState struct {
	ApprovalDigest string `json:"approval_digest"`
	MonitorDigest  string `json:"monitor_digest"`
	ResearchDigest string `json:"research_digest,omitempty"`
}

func (e *Engine) notifyPending(ctx context.Context, send func(context.Context, string) error) error {
	snapshot, err := e.Store.Snapshot(ctx)
	if err != nil {
		return err
	}
	monitors, err := e.Store.PublicMonitors(ctx)
	if err != nil {
		return err
	}
	next := notificationState{ApprovalDigest: pendingDigest(snapshot)}
	goals, err := e.Store.ResearchGoals(ctx)
	if err != nil {
		return err
	}
	researchKeys := []string{}
	for _, goal := range goals {
		if goal.State == "needs_review" {
			researchKeys = append(researchKeys, goal.ID+":"+strconv.FormatInt(goal.Generation, 10)+":"+goal.CurrentRunID)
		}
	}
	if len(researchKeys) > 0 {
		sort.Strings(researchKeys)
		next.ResearchDigest = digest(strings.Join(researchKeys, "\n"))
	}
	monitorKeys := []string{}
	for _, monitor := range monitors {
		if monitor.State == "needs_review" {
			monitorKeys = append(monitorKeys, monitor.ID+":"+strconv.FormatInt(monitor.Generation, 10))
		}
	}
	if len(monitorKeys) > 0 {
		sort.Strings(monitorKeys)
		next.MonitorDigest = digest(strings.Join(monitorKeys, "\n"))
	}
	path := filepath.Join(e.Tools.Config.DataDir, "notification.json")
	oldText, _ := ReadSource(path)
	oldText = strings.TrimSpace(oldText)
	old := notificationState{}
	if strings.HasPrefix(oldText, "{") {
		// Corrupt markers may repeat a notice, but cannot alter its fixed content.
		if decode([]byte(oldText), &old) != nil {
			old = notificationState{}
		}
	} else {
		old.ApprovalDigest = oldText
	}
	changed := next.ApprovalDigest != "" && next.ApprovalDigest != old.ApprovalDigest || next.MonitorDigest != "" && next.MonitorDigest != old.MonitorDigest || next.ResearchDigest != "" && next.ResearchDigest != old.ResearchDigest
	if changed {
		count := 0
		for _, approval := range snapshot.Outbox {
			if approval.Status == "pending" {
				count++
			}
		}
		script := fmt.Sprintf(`display notification "%d decisions await review in your local Agent dashboard." with title "Atrium Agent"`, count)
		if len(monitorKeys) > 0 {
			script = fmt.Sprintf(`display notification "%d decisions and %d public monitors await review in your local Agent dashboard." with title "Atrium Agent"`, count, len(monitorKeys))
		}
		if len(researchKeys) > 0 {
			script = fmt.Sprintf(`display notification "%d decisions, %d public monitors and %d research goals await review in your local Agent dashboard." with title "Atrium Agent"`, count, len(monitorKeys), len(researchKeys))
		}
		if err = send(ctx, script); err != nil {
			return err
		}
	}
	// Keep the legacy approval-only marker byte-for-byte. Removing monitor reviews
	// updates bookkeeping without notifying again about already-delivered approvals.
	encoded := next.ApprovalDigest
	if next.MonitorDigest != "" || next.ResearchDigest != "" {
		raw, _ := json.Marshal(next)
		encoded = string(raw)
	}
	if encoded == oldText {
		return nil
	}
	return writeNotificationMarker(path, []byte(encoded))
}

// Unlike immutable artifacts, this digest-only marker must atomically replace
// earlier bookkeeping. An exclusive temporary file never follows a stale .next link.
func writeNotificationMarker(path string, content []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".notification-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(0600); err != nil {
		return err
	}
	if _, err = f.Write(content); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
