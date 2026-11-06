package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func statusFixture(t *testing.T) (string, time.Time, map[string]any) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Chmod(root, 0700))
	require.NoError(t, os.Mkdir(filepath.Join(root, "service"), 0700))
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	body := map[string]any{"schema": 1, "profile": "atrium-runner", "observed_at": now.Format(time.RFC3339), "state": "ready", "reason": "verified", "vm_state": "Running", "docker_ready": true, "image_ready": true, "isolation_verified": true, "next_attempt_at": nil, "attempt_count_hour": 1, "controller_version": strings.Repeat("a", 64), "root_identity": digest(root)}
	return root, now, body
}
func writeStatus(t *testing.T, root string, body map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "service/status.json"), raw, 0600))
}
func TestRunnerEnvironmentValidatedReadOnlyStatusAndExactFreshness(t *testing.T) {
	root, now, body := statusFixture(t)
	writeStatus(t, root, body)
	for _, delta := range []time.Duration{0, 180 * time.Second, 180*time.Second + time.Nanosecond, -30 * time.Second, -30*time.Second - time.Nanosecond} {
		got := readRunnerEnvironment(context.Background(), root, now.Add(delta))
		switch {
		case delta > 180*time.Second:
			require.Equal(t, "stale", got.State)
			require.Equal(t, "ready", got.RecordedState)
		case delta < -30*time.Second:
			require.Equal(t, "invalid", got.State)
			require.Nil(t, got.DockerReady)
		default:
			require.Equal(t, "ready", got.State)
			require.NotNil(t, got.DockerReady)
			require.True(t, *got.DockerReady)
			require.NotNil(t, got.AgeSeconds)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "service/status.json"))
	require.NoError(t, err)
	var after map[string]any
	require.NoError(t, json.Unmarshal(raw, &after))
	require.Equal(t, "ready", after["state"])
	for _, state := range []string{"starting", "stopped", "busy", "backoff", "unavailable", "invalid"} {
		body["state"] = state
		body["reason"] = "not_checked"
		writeStatus(t, root, body)
		require.Equal(t, state, readRunnerEnvironment(context.Background(), root, now).State)
	}
}
func TestRunnerEnvironmentRejectsMalformedOrUntrustedEvidence(t *testing.T) {
	for _, name := range []string{"missing field", "unknown field", "unknown reason", "unknown state", "wrong profile", "wrong root", "invalid version", "bad time", "bad retry time", "null flag", "float attempts", "negative attempts", "duplicate field", "oversize", "nul reason", "invalid UTF8"} {
		t.Run(name, func(t *testing.T) {
			root, now, body := statusFixture(t)
			raw := []byte(nil)
			switch name {
			case "missing field":
				delete(body, "docker_ready")
			case "unknown field":
				body["secret_path"] = "PRIVATE_SECRET_MARKER"
			case "unknown reason":
				body["reason"] = "PRIVATE_SECRET_MARKER"
			case "unknown state":
				body["state"] = "PRIVATE_SECRET_MARKER"
			case "wrong profile":
				body["profile"] = "other"
			case "wrong root":
				body["root_identity"] = strings.Repeat("0", 64)
			case "invalid version":
				body["controller_version"] = "PRIVATE_SECRET_MARKER"
			case "bad time":
				body["observed_at"] = "not-a-time"
			case "bad retry time":
				body["next_attempt_at"] = "not-a-time"
			case "null flag":
				body["docker_ready"] = nil
			case "float attempts":
				body["attempt_count_hour"] = 1.5
			case "negative attempts":
				body["attempt_count_hour"] = -1
			case "duplicate field":
				raw = []byte(`{"schema":1,"schema":1}`)
			case "oversize":
				raw = []byte(strings.Repeat("x", 16385))
			case "nul reason":
				body["reason"] = "verified\x00PRIVATE_SECRET_MARKER"
			case "invalid UTF8":
				raw = []byte{'{', '"', 'x', '"', ':', '"', 255, '"', '}'}
			}
			if raw == nil {
				writeStatus(t, root, body)
			} else {
				require.NoError(t, os.WriteFile(filepath.Join(root, "service/status.json"), raw, 0600))
			}
			got := readRunnerEnvironment(context.Background(), root, now)
			require.Equal(t, "invalid", got.State)
			require.Nil(t, got.DockerReady)
			wire, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(wire), "PRIVATE_SECRET_MARKER")
			require.NotContains(t, string(wire), root)
		})
	}
}
func TestRunnerEnvironmentRejectsSymlinksSpecialFilesAndNonprivateModes(t *testing.T) {
	for _, name := range []string{"root symlink", "service symlink", "file symlink", "fifo", "root public", "service public", "file public", "ancestor symlink"} {
		t.Run(name, func(t *testing.T) {
			root, now, body := statusFixture(t)
			writeStatus(t, root, body)
			file := filepath.Join(root, "service/status.json")
			switch name {
			case "root symlink":
				link := filepath.Join(t.TempDir(), "link")
				body["root_identity"] = digest(link)
				writeStatus(t, root, body)
				require.NoError(t, os.Symlink(root, link))
				root = link
			case "ancestor symlink":
				holder, err := filepath.EvalSymlinks(t.TempDir())
				require.NoError(t, err)
				link := filepath.Join(holder, "parent-link")
				require.NoError(t, os.Symlink(filepath.Dir(root), link))
				alias := filepath.Join(link, filepath.Base(root))
				body["root_identity"] = digest(alias)
				writeStatus(t, root, body)
				root = alias
			case "service symlink":
				require.NoError(t, os.Rename(filepath.Join(root, "service"), filepath.Join(root, "real-service")))
				require.NoError(t, os.Symlink("real-service", filepath.Join(root, "service")))
			case "file symlink":
				require.NoError(t, os.Rename(file, file+".real"))
				require.NoError(t, os.Symlink("status.json.real", file))
			case "fifo":
				require.NoError(t, os.Remove(file))
				require.NoError(t, syscall.Mkfifo(file, 0600))
			case "root public":
				require.NoError(t, os.Chmod(root, 0755))
			case "service public":
				require.NoError(t, os.Chmod(filepath.Join(root, "service"), 0755))
			case "file public":
				require.NoError(t, os.Chmod(file, 0644))
			}
			got := readRunnerEnvironment(context.Background(), root, now)
			require.Equal(t, "invalid", got.State)
			require.Nil(t, got.DockerReady)
		})
	}
}
func TestRunnerEnvironmentMissingUnconfiguredCancelledAndVersionEvidence(t *testing.T) {
	root, now, body := statusFixture(t)
	require.Equal(t, "unconfigured", readRunnerEnvironment(context.Background(), "", now).State)
	require.Equal(t, "missing", readRunnerEnvironment(context.Background(), root, now).State)
	require.Equal(t, "missing", readRunnerEnvironment(context.Background(), filepath.Join(root, "absent"), now).State)
	writeStatus(t, root, body)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Equal(t, "unavailable", readRunnerEnvironment(ctx, root, now).State)
	body["state"] = "backoff"
	body["reason"] = "start_rate_limited"
	body["next_attempt_at"] = now.Add(time.Minute).Format(time.RFC3339)
	writeStatus(t, root, body)
	got := readRunnerEnvironment(context.Background(), root, now)
	require.NotNil(t, got.NextAttemptAt)
	require.Equal(t, strings.Repeat("a", 64), got.ControllerVersion)
	// Version is recorded evidence; the reader never probes executables or invokes commands.
	require.NoFileExists(t, filepath.Join(root, "runner-service.py"))
}

func TestRunnerEnvironmentRejectsContradictoryReadyEvidence(t *testing.T) {
	for _, name := range []string{"ready reason", "ready stopped", "ready isolation", "ready docker", "ready image", "ready retry", "image without docker", "docker without isolation", "docker while stopped"} {
		t.Run(name, func(t *testing.T) {
			root, now, body := statusFixture(t)
			switch name {
			case "ready reason":
				body["reason"] = "not_checked"
			case "ready stopped":
				body["vm_state"] = "Stopped"
			case "ready isolation":
				body["isolation_verified"] = false
			case "ready docker":
				body["docker_ready"] = false
			case "ready image":
				body["image_ready"] = false
			case "ready retry":
				body["next_attempt_at"] = now.Add(time.Minute).Format(time.RFC3339)
			case "image without docker":
				body["state"] = "unavailable"
				body["docker_ready"] = false
			case "docker without isolation":
				body["state"] = "unavailable"
				body["image_ready"] = false
				body["isolation_verified"] = false
			case "docker while stopped":
				body["state"] = "unavailable"
				body["image_ready"] = false
				body["vm_state"] = "Stopped"
			}
			writeStatus(t, root, body)
			got := readRunnerEnvironment(context.Background(), root, now)
			require.Equal(t, "invalid", got.State)
			require.Equal(t, "status_schema_invalid", got.Reason)
			require.Nil(t, got.DockerReady)
		})
	}
}
