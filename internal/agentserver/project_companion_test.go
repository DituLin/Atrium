package agentserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentproject"
	"github.com/stretchr/testify/require"
)

type companionFixture struct {
	store     *agentcore.Store
	broker    *agentproject.Broker
	peer      ProjectCompanionPeer
	selection agentproject.Selection
	grant     agentcore.ProjectGrant
	http      *httptest.Server
	dashboard *httptest.Server
}

func newCompanionFixture(t *testing.T) *companionFixture {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	s, e := agentcore.Open(filepath.Join(dir, "agent.db"), agentcore.Options{Capabilities: []agentcore.Capability{{Name: "project.snapshot", Risk: "read", MaxLevel: 1, Available: true}}})
	require.NoError(t, e)
	t.Cleanup(func() { s.Close() })
	selection, e := agentproject.NewSelection([]string{"README.md"})
	require.NoError(t, e)
	ctx := context.Background()
	require.NoError(t, s.SyncProjectScopes(ctx, []agentcore.ProjectScopeSpec{{ID: "project", Profile: agentproject.Profile, SelectionDigest: selection.Digest}}))
	grants, e := s.ProjectGrants(ctx)
	require.NoError(t, e)
	peer := ProjectCompanionPeer{CompanionID: "synthetic-peer", ProjectID: "project", Token: strings.Repeat("a", 64)}
	g, e := s.BindProjectCompanion(ctx, peer.ProjectID, peer.CompanionID, grants[0].Generation)
	require.NoError(t, e)
	b := agentproject.NewBroker()
	h, e := NewProjectCompanionHandler(New(s, testToken, dir), s, b, peer)
	require.NoError(t, e)
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	// Trust this test certificate and also require its exact leaf identity. Neither
	// hostname verification nor CA verification is disabled.
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	pin := sha256.Sum256(server.Certificate().Raw)
	server.Client().Transport = &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, MinVersion: tls.VersionTLS12,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 || sha256.Sum256(cs.PeerCertificates[0].Raw) != pin {
				return errors.New("test_pin_mismatch")
			}
			return nil
		},
	}}
	dashboard := httptest.NewServer(New(s, testToken, dir))
	t.Cleanup(dashboard.Close)
	return &companionFixture{s, b, peer, selection, g, server, dashboard}
}
func (f *companionFixture) call(t *testing.T, path, token, raw string, headers map[string]string) (int, []byte) {
	t.Helper()
	r, e := http.NewRequest("POST", f.http.URL+path, strings.NewReader(raw))
	require.NoError(t, e)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	response, e := f.http.Client().Do(r)
	require.NoError(t, e)
	defer response.Body.Close()
	data, e := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	require.NoError(t, e)
	require.NotContains(t, string(data), f.peer.Token)
	return response.StatusCode, data
}
func (f *companionFixture) active(t *testing.T) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"schema": 1, "project_id": f.peer.ProjectID, "selection_digest": f.selection.Digest, "state": "active", "sequence": 1, "expected_generation": f.grant.Generation})
	status, data := f.call(t, "/api/project-companion/grant", f.peer.Token, string(raw), nil)
	require.Equal(t, 200, status, string(data))
	var ack struct {
		Schema int
		Grant  agentcore.ProjectGrant
	}
	require.NoError(t, json.Unmarshal(data, &ack))
	f.grant = ack.Grant
}
func (f *companionFixture) identity() string {
	raw, _ := json.Marshal(companionIdentity{1, f.peer.ProjectID, f.grant.Generation, f.selection.Digest})
	return string(raw)
}

type companionResult struct {
	response agentproject.Response
	err      error
}

func (f *companionFixture) pending(t *testing.T) (agentcore.Task, agentproject.Request, <-chan companionResult) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	raw, _ := json.Marshal(agentcore.ProjectSnapshotInput{ProjectID: f.peer.ProjectID, GrantGeneration: f.grant.Generation, SelectionDigest: f.selection.Digest})
	_, _, e := f.store.Enqueue(ctx, agentcore.TaskSpec{Kind: "project.snapshot", Title: "Synthetic observation", SourceKey: "synthetic-companion", Input: raw})
	require.NoError(t, e)
	task, e := f.store.Claim(ctx, "synthetic-worker", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, task)
	done := make(chan companionResult, 1)
	go func() {
		r, e := f.broker.Do(ctx, agentproject.Binding{TaskID: task.ID, RunID: task.RunID, ProjectID: f.peer.ProjectID, GrantGeneration: f.grant.Generation}, f.selection, func(ctx context.Context) error {
			return f.store.ValidateProjectLease(ctx, task.ID, task.RunID, task.LeaseToken)
		})
		done <- companionResult{r, e}
	}()
	var q *agentproject.Request
	require.Eventually(t, func() bool {
		status, data := f.call(t, "/api/project-companion/poll", f.peer.Token, f.identity(), nil)
		require.Equal(t, 200, status, string(data))
		var ack struct{ Request *agentproject.Request }
		require.NoError(t, json.Unmarshal(data, &ack))
		q = ack.Request
		return q != nil
	}, time.Second, time.Millisecond)
	return *task, *q, done
}
func companionSuccess(q agentproject.Request) agentproject.Response {
	return agentproject.Response{Schema: 1, InstanceID: q.InstanceID, RequestID: q.RequestID, TaskID: q.TaskID, RunID: q.RunID, ProjectID: q.ProjectID, GrantGeneration: q.GrantGeneration, SelectionDigest: q.SelectionDigest, Profile: agentproject.Profile, ObservedAt: time.Now().UTC(), CompletedAt: time.Now().UTC(), Outcome: "succeeded", Files: []agentproject.File{{Path: "README.md", Text: "synthetic", Bytes: 9, SHA256: agentproject.Hash([]byte("synthetic"))}}, CoverageComplete: true}
}
func TestCompanionDedicatedTokenCannotReachGeneralAPI(t *testing.T) {
	f := newCompanionFixture(t)
	for _, path := range []string{"/api/snapshot", "/api/tasks", "/api/outbox/x/decision", "/api/project-companion-other"} {
		status, _ := f.call(t, path, f.peer.Token, `{}`, nil)
		require.Contains(t, []int{401, 404}, status, path)
	}
	for _, token := range []string{"", testToken, "wrong"} {
		status, _ := f.call(t, "/api/project-companion/poll", token, `{}`, nil)
		require.Equal(t, 401, status)
	}
	status, _ := f.call(t, "/api/project-companion/poll", f.peer.Token, `{}`, map[string]string{"Origin": f.http.URL})
	require.Equal(t, 403, status)
}
func TestCompanionGrantStrictSchemaAndKnownScope(t *testing.T) {
	f := newCompanionFixture(t)
	for _, body := range []string{`{"schema":1,"schema":1}`, `{"schema":null}`, `{"schema":1,"project_id":"project","root":"/private"}`, `{"schema":1,"project_id":"other"}`} {
		status, _ := f.call(t, "/api/project-companion/grant", f.peer.Token, body, nil)
		require.Equal(t, 400, status, body)
	}
	f.active(t)
	status, _ := f.call(t, "/api/project-companion/poll?url=https://example.org", f.peer.Token, f.identity(), nil)
	require.Equal(t, 403, status)
	status, _ = f.call(t, "/api/project-companion/response", f.peer.Token, strings.Repeat("x", 65537), nil)
	require.Equal(t, 413, status)
}
func TestCompanionRealHTTPResponseLeaseBindingAndReplay(t *testing.T) {
	f := newCompanionFixture(t)
	f.active(t)
	task, q, done := f.pending(t)
	require.NotEmpty(t, task.LeaseToken)
	wire, _ := json.Marshal(q)
	require.NotContains(t, string(wire), task.LeaseToken)
	r := companionSuccess(q)
	bad := r
	bad.RunID = "different"
	raw, _ := json.Marshal(bad)
	status, _ := f.call(t, "/api/project-companion/response", f.peer.Token, string(raw), nil)
	require.Equal(t, 409, status)
	raw, _ = json.Marshal(r)
	status, data := f.call(t, "/api/project-companion/response", f.peer.Token, string(raw), nil)
	require.Equal(t, 200, status, string(data))
	result := <-done
	require.NoError(t, result.err)
	require.Equal(t, r, result.response)
	require.NoError(t, f.store.Complete(context.Background(), task.ID, task.LeaseToken, agentcore.Result{Summary: "Synthetic observation accepted"}))
	status, _ = f.call(t, "/api/project-companion/response", f.peer.Token, string(raw), nil)
	require.Equal(t, 409, status)
}
func TestCompanionRevocationCancelsWaitingAndRejectsLateResponse(t *testing.T) {
	f := newCompanionFixture(t)
	f.active(t)
	task, q, done := f.pending(t)
	raw, _ := json.Marshal(map[string]any{"schema": 1, "project_id": f.peer.ProjectID, "selection_digest": f.selection.Digest, "state": "revoked", "sequence": 2, "expected_generation": f.grant.Generation})
	status, data := f.call(t, "/api/project-companion/grant", f.peer.Token, string(raw), nil)
	require.Equal(t, 200, status, string(data))
	require.ErrorIs(t, (<-done).err, agentproject.ErrStale)
	late, _ := json.Marshal(companionSuccess(q))
	status, _ = f.call(t, "/api/project-companion/response", f.peer.Token, string(late), nil)
	require.Equal(t, 409, status)
	require.Error(t, f.store.Complete(context.Background(), task.ID, task.LeaseToken, agentcore.Result{Summary: "must reject"}))
	status, replay := f.call(t, "/api/project-companion/grant", f.peer.Token, string(raw), nil)
	require.Equal(t, 200, status)
	require.True(t, bytes.Equal(data, replay))
}
func TestCompanionUnknownInstanceAndMalformedFileNeverComplete(t *testing.T) {
	f := newCompanionFixture(t)
	f.active(t)
	task, q, done := f.pending(t)
	r := companionSuccess(q)
	r.InstanceID = agentproject.NewBroker().InstanceID()
	raw, _ := json.Marshal(r)
	status, _ := f.call(t, "/api/project-companion/response", f.peer.Token, string(raw), nil)
	require.Equal(t, 409, status)
	r = companionSuccess(q)
	r.Files[0].Text = "changed"
	raw, _ = json.Marshal(r)
	status, _ = f.call(t, "/api/project-companion/response", f.peer.Token, string(raw), nil)
	require.Equal(t, 400, status)
	stored, e := f.store.Get(context.Background(), task.ID)
	require.NoError(t, e)
	require.Equal(t, "running", stored.Status)
	f.broker.Invalidate()
	require.Error(t, (<-done).err)
}

func TestCompanionGrantMetadataRequiresDashboardCredential(t *testing.T) {
	f := newCompanionFixture(t)
	for _, token := range []string{"", f.peer.Token, testToken} {
		r, e := http.NewRequest("GET", f.dashboard.URL+"/api/project-grants", nil)
		require.NoError(t, e)
		r.Header.Set("Authorization", "Bearer "+token)
		response, e := f.dashboard.Client().Do(r)
		require.NoError(t, e)
		data, e := io.ReadAll(response.Body)
		response.Body.Close()
		require.NoError(t, e)
		if token != testToken {
			require.Equal(t, 401, response.StatusCode)
			continue
		}
		require.Equal(t, 200, response.StatusCode)
		var payload struct{ Grants []agentcore.ProjectGrant }
		require.NoError(t, json.Unmarshal(data, &payload))
		require.Equal(t, []agentcore.ProjectGrant{f.grant}, payload.Grants)
		require.NotContains(t, string(data), f.peer.Token)
	}
}

func TestCompanionTaskCancellationFencesPreviouslyPolledReply(t *testing.T) {
	f := newCompanionFixture(t)
	f.active(t)
	task, q, done := f.pending(t)
	require.NoError(t, f.store.Cancel(context.Background(), task.ID))
	raw, _ := json.Marshal(companionSuccess(q))
	status, _ := f.call(t, "/api/project-companion/response", f.peer.Token, string(raw), nil)
	require.Equal(t, 409, status)
	require.ErrorIs(t, (<-done).err, agentproject.ErrStale)
	saved, e := f.store.Get(context.Background(), task.ID)
	require.NoError(t, e)
	require.Equal(t, "cancelled", saved.Status)
}

func TestCompanionPlaintextRejectedAndTLSHasNoDashboardFallback(t *testing.T) {
	f := newCompanionFixture(t)
	delegated := false
	h, err := NewProjectCompanionHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delegated = true
		w.WriteHeader(200)
	}), f.store, f.broker, f.peer)
	require.NoError(t, err)
	plain := httptest.NewServer(h)
	defer plain.Close()
	req, err := http.NewRequest("POST", plain.URL+"/api/project-companion/grant", strings.NewReader(`{}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+f.peer.Token)
	req.Header.Set("Content-Type", "application/json")
	response, err := plain.Client().Do(req)
	require.NoError(t, err)
	response.Body.Close()
	require.Equal(t, 403, response.StatusCode)
	grants, err := f.store.ProjectGrants(context.Background())
	require.NoError(t, err)
	require.Equal(t, "needs_selection", grants[0].State)
	for _, token := range []string{f.peer.Token, testToken, ""} {
		status, _ := f.call(t, "/api/snapshot", token, `{}`, nil)
		require.Equal(t, 404, status)
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "https://127.0.0.1/api/snapshot", nil)
	h.ServeHTTP(recorder, request)
	require.Equal(t, 404, recorder.Code)
	require.False(t, delegated)
}

func TestCompanionTLSClientRejectsDifferentLeafPin(t *testing.T) {
	f := newCompanionFixture(t)
	transport := f.http.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
		if sha256.Sum256(cs.PeerCertificates[0].Raw) != ([32]byte{}) {
			return errors.New("test_pin_mismatch")
		}
		return nil
	}
	client := &http.Client{Transport: transport, Timeout: time.Second}
	defer transport.CloseIdleConnections()
	_, err := client.Get(f.http.URL + "/api/project-companion/poll")
	require.Error(t, err)
	require.Contains(t, err.Error(), "test_pin_mismatch")
	grants, err := f.store.ProjectGrants(context.Background())
	require.NoError(t, err)
	require.Equal(t, "needs_selection", grants[0].State)
}
