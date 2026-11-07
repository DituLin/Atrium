package agentserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentproject"
)

type ProjectCompanionPeer struct{ CompanionID, ProjectID, Token string }
type projectCompanionServer struct {
	store  *agentcore.Store
	broker *agentproject.Broker
	peer   ProjectCompanionPeer
}

// NewProjectCompanionHandler serves only the dedicated TLS companion listener.
// The next parameter is retained for caller compatibility but is never invoked.
// The caller must reject equality of peer and dashboard credentials. No route
// pairs peers, selects directories, changes file lists or reads files.
func NewProjectCompanionHandler(next http.Handler, store *agentcore.Store, broker *agentproject.Broker, peer ProjectCompanionPeer) (http.Handler, error) {
	if next == nil || store == nil || broker == nil || !agentproject.ValidID(peer.CompanionID) || !agentproject.ValidID(peer.ProjectID) || !agentproject.ValidDigest(peer.Token) {
		return nil, agentproject.ErrInvalid
	}
	return &projectCompanionServer{store, broker, peer}, nil
}
func (p *projectCompanionServer) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	actual, expected := sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer "))), sha256.Sum256([]byte(p.peer.Token))
	return subtle.ConstantTimeCompare(actual[:], expected[:]) == 1
}
func (p *projectCompanionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/api/project-companion") {
		problem(w, 404, "not_found")
		return
	}
	if r.TLS == nil {
		problem(w, 403, "tls_required")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !p.authorized(r) {
		problem(w, 401, "unauthorized")
		return
	}
	if r.Method != "POST" {
		problem(w, 405, "method_not_allowed")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" || r.Header.Get("Sec-Fetch-Mode") != "" {
		problem(w, 403, "companion_request_forbidden")
		return
	}
	switch r.URL.Path {
	case "/api/project-companion/poll", "/api/project-companion/response", "/api/project-companion/grant", "/api/project-companion/renew":
	default:
		problem(w, 404, "not_found")
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		problem(w, 415, "json_required")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, agentproject.MaxResponseBytes+1))
	if err != nil {
		problem(w, 400, "invalid_request")
		return
	}
	if len(raw) > agentproject.MaxResponseBytes {
		problem(w, 413, "request_too_large")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	switch r.URL.Path {
	case "/api/project-companion/grant":
		p.grant(ctx, w, raw)
	case "/api/project-companion/response":
		p.response(ctx, w, raw)
	default:
		p.pollOrRenew(ctx, w, raw, r.URL.Path == "/api/project-companion/renew")
	}
}

type companionIdentity struct {
	Schema          int    `json:"schema"`
	ProjectID       string `json:"project_id"`
	GrantGeneration int64  `json:"grant_generation"`
	SelectionDigest string `json:"selection_digest"`
}

func (p *projectCompanionServer) currentGrant(ctx context.Context) (agentcore.ProjectGrant, error) {
	grants, err := p.store.ProjectGrants(ctx)
	if err != nil {
		return agentcore.ProjectGrant{}, err
	}
	for _, g := range grants {
		if g.ProjectID == p.peer.ProjectID && g.CompanionID == p.peer.CompanionID {
			return g, nil
		}
	}
	return agentcore.ProjectGrant{}, agentcore.ErrConflict
}
func (p *projectCompanionServer) pollOrRenew(ctx context.Context, w http.ResponseWriter, raw []byte, renew bool) {
	var in companionIdentity
	if agentproject.StrictDecode(raw, &in, 4096) != nil || in.Schema != 1 || in.ProjectID != p.peer.ProjectID || in.GrantGeneration < 1 || !agentproject.ValidDigest(in.SelectionDigest) {
		problem(w, 400, "invalid_request")
		return
	}
	if renew {
		g, err := p.store.RenewProjectGrant(ctx, p.peer.CompanionID, in.ProjectID, in.GrantGeneration, in.SelectionDigest)
		if err != nil {
			storeError(w, err)
			return
		}
		respond(w, 200, map[string]any{"schema": 1, "grant": g})
		return
	}
	g, err := p.currentGrant(ctx)
	if err != nil {
		storeError(w, err)
		return
	}
	if g.State != "active" || g.Generation != in.GrantGeneration || g.SelectionDigest != in.SelectionDigest || g.ConnectedUntil == nil || !time.Now().Before(*g.ConnectedUntil) {
		problem(w, 409, "project_scope_changed")
		return
	}
	request, err := p.broker.Poll(ctx, in.ProjectID, in.GrantGeneration, in.SelectionDigest)
	if err != nil {
		companionError(w, err)
		return
	}
	respond(w, 200, map[string]any{"schema": 1, "request": request})
}
func (p *projectCompanionServer) grant(ctx context.Context, w http.ResponseWriter, raw []byte) {
	var in struct {
		Schema             int    `json:"schema"`
		ProjectID          string `json:"project_id"`
		SelectionDigest    string `json:"selection_digest"`
		State              string `json:"state"`
		Sequence           int64  `json:"sequence"`
		ExpectedGeneration int64  `json:"expected_generation"`
	}
	if agentproject.StrictDecode(raw, &in, 4096) != nil || in.Schema != 1 || in.ProjectID != p.peer.ProjectID {
		problem(w, 400, "invalid_request")
		return
	}
	old, err := p.currentGrant(ctx)
	if err != nil {
		storeError(w, err)
		return
	}
	g, err := p.store.ApplyProjectGrant(ctx, p.peer.CompanionID, agentcore.ProjectGrantUpdate{ProjectID: in.ProjectID, SelectionDigest: in.SelectionDigest, State: in.State, Sequence: in.Sequence, ExpectedGeneration: in.ExpectedGeneration})
	if err != nil {
		storeError(w, err)
		return
	}
	if old.Generation != g.Generation {
		p.broker.InvalidateBeforeGeneration(g.ProjectID, g.Generation)
	}
	respond(w, 200, map[string]any{"schema": 1, "grant": g})
}
func (p *projectCompanionServer) response(ctx context.Context, w http.ResponseWriter, raw []byte) {
	in, err := agentproject.DecodeResponse(raw)
	if err != nil {
		companionError(w, err)
		return
	}
	if in.ProjectID != p.peer.ProjectID {
		problem(w, 403, "project_scope_changed")
		return
	}
	g, err := p.currentGrant(ctx)
	if err != nil {
		storeError(w, err)
		return
	}
	if g.State != "active" || g.Generation != in.GrantGeneration || g.SelectionDigest != in.SelectionDigest || g.ConnectedUntil == nil || !time.Now().Before(*g.ConnectedUntil) {
		problem(w, 409, "project_scope_changed")
		return
	}
	if err = p.broker.Submit(ctx, in); err != nil {
		companionError(w, err)
		return
	}
	respond(w, 200, map[string]any{"schema": 1, "accepted": true})
}
func companionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agentproject.ErrLimit):
		problem(w, 413, "project_output_limit")
	case errors.Is(err, agentproject.ErrStale), errors.Is(err, agentproject.ErrBusy):
		problem(w, 409, "project_request_stale")
	default:
		problem(w, 400, "project_input_invalid")
	}
}

// Dashboard-authenticated metadata only; no pairing token or root directory.
func (s *server) projectGrants(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		problem(w, 400, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	grants, err := s.store.ProjectGrants(ctx)
	if err != nil {
		storeError(w, err)
		return
	}
	if grants == nil {
		grants = []agentcore.ProjectGrant{}
	}
	respond(w, 200, map[string]any{"grants": grants})
}
