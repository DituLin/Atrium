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
	snapshot, err := e.Store.Snapshot(ctx)
	if err != nil {
		return err
	}
	identity := pendingDigest(snapshot)
	if identity == "" {
		return nil
	}
	path := filepath.Join(e.Tools.Config.DataDir, "notification.json")
	old, _ := ReadSource(path)
	if strings.TrimSpace(old) == identity {
		return nil
	}
	count := 0
	for _, a := range snapshot.Outbox {
		if a.Status == "pending" {
			count++
		}
	}
	script := fmt.Sprintf(`display notification "%d decisions await review in your local Agent dashboard." with title "Atrium Agent"`, count)
	notifyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err = runBounded(notifyCtx, "/usr/bin/osascript", []string{"-e", script}, "", []string{"PATH=/usr/bin:/bin"}, nil); err != nil {
		return errors.New("desktop_notification_failed")
	}
	// The marker contains only a digest; losing it may duplicate a notification, never an action.
	tmp := path + ".next"
	if err = os.WriteFile(tmp, []byte(identity), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
