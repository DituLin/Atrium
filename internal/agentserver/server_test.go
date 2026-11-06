package agentserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/stretchr/testify/require"
)

const testToken = "synthetic-long-test-credential"

func fixture(t *testing.T) (*agentcore.Store, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	s, err := agentcore.Open(filepath.Join(dir, "agent.db"), agentcore.Options{Capabilities: []agentcore.Capability{{Name: "read", Risk: "read", MaxLevel: 5, Available: true}, {Name: "send", Risk: "external", MaxLevel: 4, Available: true}}})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s, New(s, testToken, dir), dir
}
func request(h http.Handler, method, path, body, token, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func enqueue(t *testing.T, s *agentcore.Store, kind, key string) agentcore.Task {
	t.Helper()
	task, _, err := s.Enqueue(context.Background(), agentcore.TaskSpec{Kind: kind, Title: key, SourceKey: key, Input: json.RawMessage(`{}`)})
	require.NoError(t, err)
	return task
}
func TestAuthAndPublicShell(t *testing.T) {
	_, h, _ := fixture(t)
	for _, token := range []string{"", "bad"} {
		require.Equal(t, 401, request(h, "GET", "/api/snapshot", "", token, "").Code)
	}
	require.Equal(t, 200, request(h, "GET", "/api/snapshot", "", testToken, "").Code)
	shell := request(h, "GET", "/", "", "", "")
	require.Equal(t, 200, shell.Code)
	require.Contains(t, shell.Header().Get("Content-Security-Policy"), "script-src 'self'")
	require.NotContains(t, shell.Body.String(), testToken)
	require.Equal(t, 404, request(h, "GET", "/unknown", "", "", "").Code)
}
func TestMutationsRequireSameOriginAndBoundedJSON(t *testing.T) {
	_, h, _ := fixture(t)
	body := `{"kind":"read","title":"Synthetic task","source_key":"s","input":{}}`
	for _, origin := range []string{"", "https://attacker.example", "null", "http://localhost.attacker.example"} {
		require.Equal(t, 403, request(h, "POST", "/api/tasks", body, testToken, origin).Code)
	}
	require.Equal(t, 400, request(h, "POST", "/api/tasks", body+` {}`, testToken, "http://localhost").Code)
	require.Equal(t, 400, request(h, "POST", "/api/tasks", `{"unknown":1}`, testToken, "http://localhost").Code)
	require.Equal(t, 413, request(h, "POST", "/api/tasks", strings.Repeat("x", 300000), testToken, "http://localhost").Code)
	require.Equal(t, 201, request(h, "POST", "/api/tasks", body, testToken, "http://localhost").Code)
}
func TestSnapshotRedactsActiveLease(t *testing.T) {
	s, h, _ := fixture(t)
	enqueue(t, s, "read", "one")
	active, err := s.Claim(context.Background(), "test-worker", time.Minute)
	require.NoError(t, err)
	require.NotEmpty(t, active.LeaseToken)
	snap := request(h, "GET", "/api/snapshot", "", testToken, "")
	require.Equal(t, 200, snap.Code)
	require.NotContains(t, snap.Body.String(), active.LeaseToken)
	require.NotContains(t, snap.Body.String(), "lease_token")
}
func TestApprovalConflictAndRetryCancel(t *testing.T) {
	s, h, _ := fixture(t)
	task := enqueue(t, s, "send", "external")
	snap, err := s.Snapshot(context.Background())
	require.NoError(t, err)
	a := snap.Outbox[0]
	route := "/api/outbox/" + a.ID + "/decision"
	require.Equal(t, 409, request(h, "POST", route, `{"digest":"stale","approve":true}`, testToken, "http://localhost").Code)
	body := fmt.Sprintf(`{"digest":%q,"approve":true}`, a.Digest)
	require.Equal(t, 200, request(h, "POST", route, body, testToken, "http://localhost").Code)
	require.Equal(t, 409, request(h, "POST", route, body, testToken, "http://localhost").Code)
	require.Equal(t, 200, request(h, "POST", "/api/tasks/"+task.ID+"/cancel", `{}`, testToken, "http://localhost").Code)
	require.Equal(t, 200, request(h, "POST", "/api/tasks/"+task.ID+"/retry", `{}`, testToken, "http://localhost").Code)
}
func TestArtifactsRequireCompletedManifestAndIntegrity(t *testing.T) {
	s, h, dir := fixture(t)
	task := enqueue(t, s, "read", "artifact")
	route := "/api/tasks/" + task.ID + "/artifacts/0"
	require.Equal(t, 404, request(h, "GET", route, "", testToken, "").Code)
	content := []byte("Synthetic verified deliverable\n")
	digest := sha256.Sum256(content)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "result.md"), content, 0600))
	active, err := s.Claim(context.Background(), "test", time.Minute)
	require.NoError(t, err)
	require.NoError(t, s.Complete(context.Background(), task.ID, active.LeaseToken, agentcore.Result{Summary: "Done", Artifacts: []agentcore.Artifact{{Path: "result.md", SHA256: hex.EncodeToString(digest[:]), Bytes: int64(len(content)), MediaType: "text/markdown"}}}))
	response := request(h, "GET", route, "", testToken, "")
	require.Equal(t, 200, response.Code)
	require.Equal(t, string(content), response.Body.String())
	require.Contains(t, response.Header().Get("Content-Disposition"), "attachment")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "result.md"), []byte("tampered"), 0600))
	require.Equal(t, 409, request(h, "GET", route, "", testToken, "").Code)
	require.Equal(t, 404, request(h, "GET", "/api/tasks/"+task.ID+"/artifacts/1", "", testToken, "").Code)
}

func TestTaskHistoryAndGetRedactLease(t *testing.T) {
	s, h, _ := fixture(t)
	task := enqueue(t, s, "read", "history")
	active, err := s.Claim(context.Background(), "test", time.Minute)
	require.NoError(t, err)
	response := request(h, "GET", "/api/tasks/"+task.ID, "", testToken, "")
	require.Equal(t, 200, response.Code)
	require.NotContains(t, response.Body.String(), active.LeaseToken)
	require.NoError(t, s.Complete(context.Background(), task.ID, active.LeaseToken, agentcore.Result{Summary: "Historical result"}))
	history := request(h, "GET", "/api/tasks/history?limit=50", "", testToken, "")
	require.Equal(t, 200, history.Code)
	require.Contains(t, history.Body.String(), "Historical result")
	require.Equal(t, 400, request(h, "GET", "/api/tasks/history?limit=201", "", testToken, "").Code)
}

func TestArtifactCannotEscapeRoot(t *testing.T) {
	for _, path := range []string{"../outside.md", "escape.md"} {
		t.Run(path, func(t *testing.T) {
			s, h, dir := fixture(t)
			secret := filepath.Join(t.TempDir(), "outside.md")
			content := []byte("must stay outside artifact root")
			require.NoError(t, os.WriteFile(secret, content, 0600))
			require.NoError(t, os.Symlink(secret, filepath.Join(dir, "escape.md")))
			task := enqueue(t, s, "read", "outside")
			active, err := s.Claim(context.Background(), "test", time.Minute)
			require.NoError(t, err)
			hash := sha256.Sum256(content)
			require.NoError(t, s.Complete(context.Background(), task.ID, active.LeaseToken, agentcore.Result{Artifacts: []agentcore.Artifact{{Path: path, SHA256: hex.EncodeToString(hash[:]), Bytes: int64(len(content))}}}))
			response := request(h, "GET", "/api/tasks/"+task.ID+"/artifacts/0", "", testToken, "")
			require.Equal(t, 404, response.Code)
			require.NotContains(t, response.Body.String(), string(content))
		})
	}
}
func TestEmptyTokenFailsClosed(t *testing.T) {
	s, _, dir := fixture(t)
	require.Equal(t, 401, request(New(s, "", dir), "GET", "/api/snapshot", "", testToken, "").Code)
}

func TestDependencyApprovalAppearsOnlyWithCompletedEvidence(t *testing.T) {
	s, h, _ := fixture(t)
	ctx := context.Background()
	source := enqueue(t, s, "read", "approval-source")
	dependent, _, err := s.Enqueue(ctx, agentcore.TaskSpec{Kind: "send", Title: "Share completed evidence", SourceKey: "dependent-share", Input: json.RawMessage(`{"purpose":"synthetic"}`), Dependencies: []string{source.ID}})
	require.NoError(t, err)
	response := request(h, "GET", "/api/snapshot", "", testToken, "")
	var before agentcore.Snapshot
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &before))
	require.Empty(t, before.Outbox)
	active, err := s.Claim(ctx, "test", time.Minute)
	require.NoError(t, err)
	require.Equal(t, source.ID, active.ID)
	require.NoError(t, s.Complete(ctx, source.ID, active.LeaseToken, agentcore.Result{Summary: "Synthetic evidence ready"}))
	_, err = s.Claim(ctx, "test", time.Minute)
	require.NoError(t, err)
	response = request(h, "GET", "/api/snapshot", "", testToken, "")
	var after agentcore.Snapshot
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &after))
	require.Len(t, after.Outbox, 1)
	require.Equal(t, dependent.ID, after.Outbox[0].TaskID)
	var payload map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(after.Outbox[0].Payload, &payload))
	require.Contains(t, string(payload["dependencies"]), source.ID)
	require.Contains(t, string(payload["dependencies"]), "Synthetic evidence ready")
	require.Contains(t, string(payload["dependencies"]), "result_sha256")
}

func TestBinaryArtifactDownloadUsesSafeTypeExtension(t *testing.T) {
	for _, tc := range []struct{ media, extension string }{{"application/zip", ".zip"}, {"text/html", ".txt"}} {
		t.Run(tc.media, func(t *testing.T) {
			s, h, dir := fixture(t)
			task := enqueue(t, s, "read", "binary-artifact")
			content := []byte{'P', 'K', 3, 4, 0, 255}
			sum := sha256.Sum256(content)
			hash := hex.EncodeToString(sum[:])
			name := hash + ".txt"
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0600))
			active, err := s.Claim(context.Background(), "test", time.Minute)
			require.NoError(t, err)
			require.NoError(t, s.Complete(context.Background(), task.ID, active.LeaseToken, agentcore.Result{Summary: "Binary candidate", Artifacts: []agentcore.Artifact{{Path: name, SHA256: hash, Bytes: int64(len(content)), MediaType: tc.media}}}))
			response := request(h, "GET", "/api/tasks/"+task.ID+"/artifacts/0", "", testToken, "")
			require.Equal(t, 200, response.Code)
			require.Equal(t, content, response.Body.Bytes())
			require.Equal(t, "application/octet-stream", response.Header().Get("Content-Type"))
			require.Contains(t, response.Header().Get("Content-Disposition"), "filename="+hash+tc.extension)
			require.FileExists(t, filepath.Join(dir, name), "storage identity remains unchanged")
		})
	}
}

func TestObservabilityRequiresAuthenticationAndOmitsPayload(t *testing.T) {
	s, h, _ := fixture(t)
	const marker = "synthetic-private-observation-marker"
	enqueue(t, s, "read", marker)
	require.Equal(t, 401, request(h, "GET", "/api/observability", "", "", "").Code)
	w := request(h, "GET", "/api/observability", "", testToken, "")
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), marker)
	require.NotContains(t, w.Body.String(), testToken)
	var report map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &report))
	require.Contains(t, report, "capability_health")
	require.Contains(t, report, "observation_report")
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, 404, request(h, "POST", "/api/observability", "{}", testToken, "http://localhost").Code)
}

func TestAssessmentRoutesReadOnlyAuthenticatedAndBounded(t *testing.T) {
	s, h, _ := fixture(t)
	task := enqueue(t, s, "read", "assessment-route")
	before, err := s.Snapshot(context.Background())
	require.NoError(t, err)
	for _, path := range []string{"/api/tasks/" + task.ID + "/assessment", "/api/tasks/assessments?ids=" + task.ID} {
		require.Equal(t, 401, request(h, "GET", path, "", "", "").Code)
		w := request(h, "GET", path, "", testToken, "")
		require.Equal(t, 200, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), "lease_token")
		var out struct {
			Assessments []agentcore.TaskAssessment `json:"assessments"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Len(t, out.Assessments, 1)
		require.Equal(t, task.ID, out.Assessments[0].TaskID)
		require.Equal(t, "ready", out.Assessments[0].Advance)
	}
	require.Equal(t, 400, request(h, "GET", "/api/tasks/assessments?ids="+task.ID+","+task.ID, "", testToken, "").Code)
	require.Equal(t, 400, request(h, "GET", "/api/tasks/assessments?ids="+strings.Repeat("a", 12001), "", testToken, "").Code)
	require.Equal(t, 404, request(h, "POST", "/api/tasks/"+task.ID+"/assessment", "{}", testToken, "http://localhost").Code)
	after, err := s.Snapshot(context.Background())
	require.NoError(t, err)
	require.Equal(t, before, after)
	w := request(h, "GET", "/api/snapshot", "", testToken, "")
	require.Contains(t, w.Body.String(), `"task_profiles"`)
	require.Contains(t, w.Body.String(), `"context_sources":[]`)
}
