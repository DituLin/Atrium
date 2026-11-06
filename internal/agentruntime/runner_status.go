package agentruntime

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/agentcore"
)

const runnerStatusLimit = 16 * 1024
const runnerStatusTTL = 180 * time.Second

var errRunnerStatusUnsafe = errors.New("runner_status_unsafe")
var runnerServiceReasons = map[string]bool{
	"not_checked": true, "controller_busy": true, "verified": true, "start_dispatched": true, "start_rate_limited": true, "startup_unknown": true, "vm_missing": true, "vm_state_unknown": true, "isolation_mismatch": true, "vm_disk_missing": true, "docker_mismatch": true, "image_unavailable": true, "command_timeout": true, "command_output_limit": true, "command_failed": true, "interrupted": true, "verification_failed": true,
}

type runnerStatusFile struct {
	Schema            int        `json:"schema"`
	Profile           string     `json:"profile"`
	ObservedAt        time.Time  `json:"observed_at"`
	State             string     `json:"state"`
	Reason            string     `json:"reason"`
	VMState           string     `json:"vm_state"`
	DockerReady       bool       `json:"docker_ready"`
	ImageReady        bool       `json:"image_ready"`
	IsolationVerified bool       `json:"isolation_verified"`
	NextAttemptAt     *time.Time `json:"next_attempt_at"`
	AttemptCountHour  int        `json:"attempt_count_hour"`
	ControllerVersion string     `json:"controller_version"`
	RootIdentity      string     `json:"root_identity"`
}

// RunnerEnvironment reads only the fixed private status file. It never invokes
// the service/controller, probes Docker, reads source content or changes state.
func (t *Tools) RunnerEnvironment(ctx context.Context) agentcore.RunnerEnvironmentStatus {
	return readRunnerEnvironment(ctx, t.Config.RunnerRoot, time.Now().UTC())
}
func readRunnerEnvironment(ctx context.Context, root string, now time.Time) agentcore.RunnerEnvironmentStatus {
	out := agentcore.RunnerEnvironmentStatus{CheckedAt: now.UTC()}
	fail := func(state, reason string) agentcore.RunnerEnvironmentStatus {
		return agentcore.RunnerEnvironmentStatus{CheckedAt: out.CheckedAt, State: state, Reason: reason}
	}
	if root == "" {
		return fail("unconfigured", "runner_unconfigured")
	}
	if !utf8.ValidString(root) || strings.ContainsRune(root, 0) || len(root) > 4096 || !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return fail("invalid", "status_path_invalid")
	}
	if ctx.Err() != nil {
		return fail("unavailable", "status_read_cancelled")
	}
	raw, err := readRunnerStatusFile(ctx, root)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			return fail("missing", "status_missing")
		case errors.Is(err, errRunnerStatusUnsafe):
			return fail("invalid", "status_file_unsafe")
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			return fail("unavailable", "status_read_cancelled")
		default:
			return fail("unavailable", "status_read_failed")
		}
	}
	file, err := decodeRunnerStatus(raw)
	if err != nil {
		return fail("invalid", "status_schema_invalid")
	}
	if file.RootIdentity != digest(root) {
		return fail("invalid", "status_identity_mismatch")
	}
	if file.ObservedAt.After(now.Add(30 * time.Second)) {
		return fail("invalid", "status_future_observation")
	}
	age := now.Sub(file.ObservedAt)
	seconds := int64(age / time.Second)
	out.State = file.State
	out.Reason = file.Reason
	out.RecordedState = file.State
	out.ObservedAt = &file.ObservedAt
	out.NextAttemptAt = file.NextAttemptAt
	out.AgeSeconds = &seconds
	out.VMState = file.VMState
	out.DockerReady = &file.DockerReady
	out.ImageReady = &file.ImageReady
	out.IsolationVerified = &file.IsolationVerified
	out.AttemptCountHour = &file.AttemptCountHour
	out.ControllerVersion = file.ControllerVersion
	if age > runnerStatusTTL {
		out.State = "stale"
		out.Reason = "status_stale"
	}
	return out
}

func privateRunnerStatusNode(info os.FileInfo, dir bool) bool {
	if info == nil {
		return false
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) {
		return false
	}
	if dir {
		return info.IsDir() && info.Mode().Perm() == 0700 && info.Mode()&os.ModeSymlink == 0
	}
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600
}

// Pin each path component from the filesystem root, rejecting ancestor links
// before and after opening. Only the configured root and service directory must
// be private; ordinary system ancestors may have their usual permissions.
func openRunnerStatusRoot(ctx context.Context, path string) (*os.Root, error) {
	current, err := os.OpenRoot(string(os.PathSeparator))
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.Root, error) { current.Close(); return nil, err }
	parts := strings.Split(strings.TrimPrefix(path, string(os.PathSeparator)), string(os.PathSeparator))
	for i, part := range parts {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		before, err := current.Lstat(part)
		if err != nil {
			return fail(err)
		}
		if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 || (i == len(parts)-1 && !privateRunnerStatusNode(before, true)) {
			return fail(errRunnerStatusUnsafe)
		}
		child, err := current.OpenRoot(part)
		if err != nil {
			return fail(err)
		}
		pinned, pinErr := child.Lstat(".")
		after, afterErr := current.Lstat(part)
		if pinErr != nil || afterErr != nil || !after.IsDir() || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, pinned) || !os.SameFile(before, after) || (i == len(parts)-1 && !privateRunnerStatusNode(after, true)) {
			child.Close()
			return fail(errRunnerStatusUnsafe)
		}
		current.Close()
		current = child
	}
	return current, nil
}
func readRunnerStatusFile(ctx context.Context, path string) ([]byte, error) {
	root, err := openRunnerStatusRoot(ctx, path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var before, pinned, current os.FileInfo
	before, err = root.Lstat("service")
	if err != nil {
		return nil, err
	}
	if !privateRunnerStatusNode(before, true) {
		return nil, errRunnerStatusUnsafe
	}
	service, err := root.OpenRoot("service")
	if err != nil {
		return nil, err
	}
	defer service.Close()
	pinned, err = service.Lstat(".")
	if err != nil {
		return nil, err
	}
	current, err = root.Lstat("service")
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, pinned) || !os.SameFile(before, current) || !privateRunnerStatusNode(current, true) {
		return nil, errRunnerStatusUnsafe
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	before, err = service.Lstat("status.json")
	if err != nil {
		return nil, err
	}
	if !privateRunnerStatusNode(before, false) || before.Size() > runnerStatusLimit {
		return nil, errRunnerStatusUnsafe
	}
	file, err := service.OpenFile("status.json", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	pinned, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !privateRunnerStatusNode(pinned, false) || !os.SameFile(before, pinned) || pinned.Size() > runnerStatusLimit {
		return nil, errRunnerStatusUnsafe
	}
	raw, err := io.ReadAll(io.LimitReader(file, runnerStatusLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > runnerStatusLimit {
		return nil, errRunnerStatusUnsafe
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeRunnerStatus(raw []byte) (runnerStatusFile, error) {
	var value runnerStatusFile
	if len(raw) > runnerStatusLimit || !utf8.Valid(raw) {
		return value, errRunnerStatusUnsafe
	}
	required := map[string]bool{"schema": true, "profile": true, "observed_at": true, "state": true, "reason": true, "vm_state": true, "docker_ready": true, "image_ready": true, "isolation_verified": true, "next_attempt_at": true, "attempt_count_hour": true, "controller_version": true, "root_identity": true}
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return value, errRunnerStatusUnsafe
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return value, errRunnerStatusUnsafe
		}
		name, ok := key.(string)
		if !ok || !required[name] || seen[name] {
			return value, errRunnerStatusUnsafe
		}
		seen[name] = true
		var field json.RawMessage
		if d.Decode(&field) != nil || (name != "next_attempt_at" && bytes.Equal(bytes.TrimSpace(field), []byte("null"))) {
			return value, errRunnerStatusUnsafe
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(seen) != len(required) {
		return value, errRunnerStatusUnsafe
	}
	if _, err = d.Token(); err != io.EOF {
		return value, errRunnerStatusUnsafe
	}
	if json.Unmarshal(raw, &value) != nil || value.Schema != 1 || value.Profile != "atrium-runner" || value.ObservedAt.IsZero() || !runnerServiceReasons[value.Reason] || value.AttemptCountHour < 0 || value.AttemptCountHour > 3 || !runnerStatusDigest(value.ControllerVersion) || !runnerStatusDigest(value.RootIdentity) {
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	switch value.State {
	case "ready", "starting", "stopped", "busy", "backoff", "unavailable", "invalid":
	default:
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	switch value.VMState {
	case "Running", "Stopped", "Unknown":
	default:
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	if value.NextAttemptAt != nil && value.NextAttemptAt.IsZero() {
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	if value.ImageReady && (!value.DockerReady || !value.IsolationVerified) {
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	if value.DockerReady && (!value.IsolationVerified || value.VMState != "Running") {
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	if value.State == "ready" && (value.Reason != "verified" || value.VMState != "Running" || !value.DockerReady || !value.ImageReady || !value.IsolationVerified || value.NextAttemptAt != nil) {
		return runnerStatusFile{}, errRunnerStatusUnsafe
	}
	return value, nil
}
func runnerStatusDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
