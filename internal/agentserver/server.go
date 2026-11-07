// Package agentserver exposes an authenticated local operations console.
package agentserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
)

//go:embed static/*
var assets embed.FS

const bodyLimit = 256 * 1024
const artifactLimit = 16 * 1024 * 1024

type server struct {
	store             *agentcore.Store
	token             string
	artifactDir       string
	runnerEnvironment func(context.Context) agentcore.RunnerEnvironmentStatus
}

// New returns a handler. Its listener MUST bind only to loopback. All API requests
// require the bearer credential; browser mutations additionally require an exact
// Origin match. The credential is never embedded in public assets or URLs.
func New(store *agentcore.Store, token, artifactDir string, options ...Option) http.Handler {
	s := &server{store: store, token: token, artifactDir: artifactDir}
	for _, option := range options {
		if option != nil {
			option(s)
		}
	}
	return http.HandlerFunc(s.serve)
}

// Option configures a trusted read-only metadata provider; no request can select
// files, commands or a runner root through this interface.
type Option func(*server)

func WithRunnerEnvironment(provider func(context.Context) agentcore.RunnerEnvironmentStatus) Option {
	return func(s *server) { s.runnerEnvironment = provider }
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func problem(w http.ResponseWriter, status int, code string) {
	respond(w, status, map[string]string{"error": code})
}
func storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agentcore.ErrInvalid):
		problem(w, 400, "invalid_request")
	case errors.Is(err, agentcore.ErrNotFound):
		problem(w, 404, "not_found")
	case errors.Is(err, agentcore.ErrConflict):
		problem(w, 409, "state_conflict")
	default:
		problem(w, 500, "internal_error")
	}
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		problem(w, 415, "json_required")
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, bodyLimit+1))
	if err != nil {
		problem(w, 400, "invalid_request")
		return false
	}
	if len(raw) > bodyLimit {
		problem(w, 413, "request_too_large")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(any)) != io.EOF {
		problem(w, 400, "invalid_json")
		return false
	}
	return true
}
func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		s.asset(w, r)
		return
	}
	supplied := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	actualHash, expectedHash := sha256.Sum256([]byte(supplied)), sha256.Sum256([]byte(s.token))
	if s.token == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || subtle.ConstantTimeCompare(actualHash[:], expectedHash[:]) != 1 {
		problem(w, 401, "unauthorized")
		return
	}
	if r.Method != "GET" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if r.Header.Get("Origin") != scheme+"://"+r.Host || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			problem(w, 403, "origin_forbidden")
			return
		}
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/project-grants":
		s.projectGrants(w, r)
	case r.Method == "GET" && r.URL.Path == "/api/research-goals":
		s.researchGoals(w, r)
	case r.Method == "POST" && len(parts) == 4 && parts[1] == "research-goals" && (parts[3] == "pause" || parts[3] == "resume"):
		s.controlResearchGoal(w, r, parts[2], parts[3])
	case r.Method == "GET" && r.URL.Path == "/api/public-monitors":
		if len(r.URL.RawQuery) > 1024 {
			problem(w, 400, "invalid_request")
			return
		}
		query := r.URL.Query()
		for key, values := range query {
			if (key != "monitor_id" && key != "before" && key != "limit") || len(values) != 1 {
				problem(w, 400, "invalid_request")
				return
			}
		}
		limit := 64
		if raw := query.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 128 {
				problem(w, 400, "invalid_request")
				return
			}
			limit = n
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		monitors, err := s.store.PublicMonitors(ctx)
		if err != nil {
			storeError(w, err)
			return
		}
		cycles, err := s.store.PublicMonitorCycles(ctx, query.Get("monitor_id"), query.Get("before"), limit)
		if err != nil {
			storeError(w, err)
			return
		}
		next := ""
		if len(cycles) == limit {
			next = cycles[len(cycles)-1].ID
		}
		respond(w, 200, map[string]any{"monitors": monitors, "cycles": cycles, "next_cursor": next})
	case r.Method == "POST" && len(parts) == 4 && parts[1] == "public-monitors" && (parts[3] == "pause" || parts[3] == "resume"):
		var input struct {
			Generation *int64 `json:"generation"`
		}
		if !decode(w, r, &input) {
			return
		}
		if input.Generation == nil || *input.Generation < 1 {
			problem(w, 400, "invalid_request")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var err error
		if parts[3] == "pause" {
			err = s.store.PausePublicMonitor(ctx, parts[2], *input.Generation)
		} else {
			err = s.store.ResumePublicMonitor(ctx, parts[2], *input.Generation)
		}
		if err != nil {
			storeError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case r.Method == "GET" && r.URL.Path == "/api/observability":
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		capabilities, err := s.store.CapabilityHealth(ctx)
		if err != nil {
			storeError(w, err)
			return
		}
		observations, err := s.store.ObservationReport(ctx)
		if err != nil {
			storeError(w, err)
			return
		}
		runner := agentcore.RunnerEnvironmentStatus{State: "unconfigured", Reason: "runner_unconfigured", CheckedAt: time.Now().UTC()}
		if s.runnerEnvironment != nil {
			runner = s.runnerEnvironment(ctx)
		}
		respond(w, 200, map[string]any{"capability_health": capabilities, "observation_report": observations, "runner_environment": runner})
	case r.Method == "GET" && r.URL.Path == "/api/snapshot":
		snap, err := s.store.Snapshot(r.Context())
		if err != nil {
			storeError(w, err)
			return
		}
		for i := range snap.Tasks {
			snap.Tasks[i].LeaseToken = ""
		}
		sources, err := s.store.ContextSources(r.Context())
		if err != nil {
			storeError(w, err)
			return
		}
		jobs, err := s.store.RunnerJobs(r.Context(), 100)
		if err != nil {
			storeError(w, err)
			return
		}
		respond(w, 200, struct {
			agentcore.Snapshot
			Profiles   []agentcore.TaskProfile         `json:"task_profiles"`
			Sources    []agentcore.ContextSourceStatus `json:"context_sources"`
			RunnerJobs []agentcore.RunnerJob           `json:"runner_jobs"`
		}{snap, agentcore.TaskProfiles(), sources, jobs})
	case r.Method == "GET" && (r.URL.Path == "/api/tasks/assessments" || (len(parts) == 4 && parts[1] == "tasks" && parts[3] == "assessment")):
		var ids []string
		if len(parts) == 4 {
			ids = []string{parts[2]}
		} else {
			if len(r.URL.RawQuery) > 12000 {
				problem(w, 400, "invalid_request")
				return
			}
			ids = strings.Split(r.URL.Query().Get("ids"), ",")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		assessments, err := s.store.AssessTasks(ctx, ids)
		if err != nil {
			storeError(w, err)
			return
		}
		respond(w, 200, map[string]any{"assessments": assessments})
	case r.Method == "GET" && r.URL.Path == "/api/tasks/history":
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			n, e := strconv.Atoi(raw)
			if e != nil || n < 1 || n > 200 {
				problem(w, 400, "invalid_request")
				return
			}
			limit = n
		}
		tasks, err := s.store.History(r.Context(), r.URL.Query().Get("before"), limit)
		if err != nil {
			storeError(w, err)
			return
		}
		for i := range tasks {
			tasks[i].LeaseToken = ""
		}
		next := ""
		if len(tasks) == limit {
			next = tasks[len(tasks)-1].ID
		}
		respond(w, 200, map[string]any{"tasks": tasks, "next_cursor": next})
	case r.Method == "GET" && len(parts) == 3 && parts[1] == "tasks":
		task, err := s.store.Get(r.Context(), parts[2])
		if err != nil {
			storeError(w, err)
			return
		}
		task.LeaseToken = ""
		respond(w, 200, task)
	case r.Method == "POST" && r.URL.Path == "/api/tasks":
		var spec agentcore.TaskSpec
		if !decode(w, r, &spec) {
			return
		}
		if spec.Kind == "public.monitor.fetch" || spec.Kind == "public.monitor.report" || strings.HasPrefix(spec.Kind, "public.research.") {
			problem(w, 400, "invalid_request")
			return
		}
		task, replay, err := s.store.Enqueue(r.Context(), spec)
		if err != nil {
			storeError(w, err)
			return
		}
		task.LeaseToken = ""
		status := 201
		if replay {
			status = 200
		}
		respond(w, status, map[string]any{"task": task, "replay": replay})
	case r.Method == "POST" && len(parts) == 4 && parts[1] == "tasks" && (parts[3] == "retry" || parts[3] == "cancel"):
		var empty struct{}
		if !decode(w, r, &empty) {
			return
		}
		var err error
		if parts[3] == "retry" {
			err = s.store.Retry(r.Context(), parts[2])
		} else {
			err = s.store.Cancel(r.Context(), parts[2])
		}
		if err != nil {
			storeError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case r.Method == "POST" && len(parts) == 4 && parts[1] == "outbox" && parts[3] == "decision":
		var decision struct {
			Digest  string `json:"digest"`
			Approve *bool  `json:"approve"`
		}
		if !decode(w, r, &decision) {
			return
		}
		if decision.Approve == nil || decision.Digest == "" {
			problem(w, 400, "invalid_request")
			return
		}
		if err := s.store.Decide(r.Context(), parts[2], decision.Digest, *decision.Approve, "dashboard-operator"); err != nil {
			storeError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case r.Method == "GET" && len(parts) == 5 && parts[1] == "tasks" && parts[3] == "artifacts":
		s.artifact(w, r, parts[2], parts[4])
	default:
		problem(w, 404, "not_found")
	}
}
func (s *server) asset(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		problem(w, 405, "method_not_allowed")
		return
	}
	file := ""
	contentType := ""
	switch r.URL.Path {
	case "/":
		file = "index.html"
		contentType = "text/html; charset=utf-8"
	case "/app.js":
		file = "app.js"
		contentType = "text/javascript; charset=utf-8"
	case "/style.css":
		file = "style.css"
		contentType = "text/css; charset=utf-8"
	default:
		problem(w, 404, "not_found")
		return
	}
	body, err := assets.ReadFile("static/" + file)
	if err != nil {
		problem(w, 500, "asset_unavailable")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write(body)
	}
}
func (s *server) artifact(w http.ResponseWriter, r *http.Request, id, index string) {
	n, err := strconv.Atoi(index)
	if err != nil || n < 0 {
		problem(w, 404, "not_found")
		return
	}
	task, err := s.store.Get(r.Context(), id)
	if err != nil {
		storeError(w, err)
		return
	}
	var manifest *agentcore.Artifact
	if task.Status == "succeeded" && n < len(task.Result.Artifacts) {
		copy := task.Result.Artifacts[n]
		manifest = &copy
	}
	if manifest == nil || !filepath.IsLocal(manifest.Path) {
		problem(w, 404, "not_found")
		return
	}
	if manifest.Bytes < 0 || manifest.Bytes > artifactLimit {
		problem(w, 413, "artifact_too_large")
		return
	}
	root, err := os.OpenRoot(s.artifactDir)
	if err != nil {
		problem(w, 404, "artifact_unavailable")
		return
	}
	defer root.Close()
	file, err := root.OpenFile(manifest.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		problem(w, 404, "artifact_unavailable")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		problem(w, 404, "artifact_unavailable")
		return
	}
	if info.Size() != manifest.Bytes {
		problem(w, 409, "artifact_integrity_failed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(file, artifactLimit+1))
	if err != nil || int64(len(body)) != manifest.Bytes {
		problem(w, 409, "artifact_integrity_failed")
		return
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != manifest.SHA256 {
		problem(w, 409, "artifact_integrity_failed")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	// Keep storage identity stable while giving downloaded binary bundles a usable
	// filename. Unknown media remain plain attachments and never become HTML.
	extension := ".txt"
	switch manifest.MediaType {
	case "application/zip":
		extension = ".zip"
	case "application/json":
		extension = ".json"
	case "text/x-diff":
		extension = ".patch"
	case "text/markdown":
		extension = ".md"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": hex.EncodeToString(digest[:]) + extension}))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	_, _ = w.Write(body)
}
