package httpapi_test

import (
	"context"
	"encoding/pem"
	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/DituLin/Atrium/internal/iot"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func actionHarness(t *testing.T, direct bool, beforeResponse ...func(*http.Request)) (*harness, *atomic.Int32) {
	t.Helper()
	count := new(atomic.Int32)
	ha := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer synthetic-write", r.Header.Get("Authorization"))
		if r.Method == "POST" {
			count.Add(1)
			for _, hook := range beforeResponse {
				hook(r)
			}
			require.Equal(t, "/api/services/humidifier/set_humidity", r.URL.Path)
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`{"entity_id":"humidifier.synthetic","state":"on","attributes":{"humidity":45}}`))
	}))
	t.Cleanup(ha.Close)
	dir := t.TempDir()
	read := filepath.Join(dir, "read")
	write := filepath.Join(dir, "write")
	ca := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(read, []byte("synthetic-read"), 0600))
	require.NoError(t, os.WriteFile(write, []byte("synthetic-write"), 0600))
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ha.Certificate().Raw}), 0600))
	approval := !direct
	h := newHarness(t, func(c *config.Config) {
		c.IoT = config.IoT{Enabled: true, HomeAssistant: config.HomeAssistant{ID: "ha", URL: ha.URL, TokenFile: read, CAFile: ca, Devices: []config.IoTDevice{{ID: "humidifier", Name: "Synthetic", RoomID: "room", RoomName: "Room", Capabilities: []config.IoTCapability{{ID: "target", Kind: iot.Humidity, EntityID: "humidifier.synthetic", Attribute: "humidity"}}}}, Control: config.HomeAssistantControl{Enabled: true, TokenFile: write, Actions: []config.IoTAction{{ID: "set-target", DeviceID: "humidifier", CapabilityID: "target", Kind: "target_humidity", ApprovalRequired: &approval}}}}}
	})
	// Authentication fixture and transaction-time authorization must agree on current expiry.
	h.clock.Set(time.Now().UTC())
	return h, count
}
func TestIntegrationIoTApprovalActualHAAndNoDuplicate(t *testing.T) {
	h, count := actionHarness(t, false)
	admin := h.newAdminToken()
	_, token, e := auth.NewIntegrationService(h.db, h.clock.Now).Issue(context.Background(), "agent", domain.IntegrationPolicy{Permissions: []string{"iot.control"}, ActionIDs: []string{"set-target"}}, h.clock.Now().Add(time.Hour))
	require.NoError(t, e)
	path := "/api/v1/integrations/actions/set-target"
	body := `{"request_id":"synthetic-1","value":45}`
	resp := h.request("POST", path, body, bearer(token))
	require.Equal(t, 202, resp.StatusCode)
	op := decode[integration.Response[integration.ActionOperation]](t, resp).Data
	require.Equal(t, "awaiting_approval", op.Status)
	require.Zero(t, count.Load())
	approve := "/api/v1/admin/iot/actions/operations/" + op.ID + "/approve"
	require.Equal(t, 403, h.request("POST", approve, `{"confirm":true}`, bearer(token)).StatusCode)
	require.Zero(t, count.Load())
	require.Equal(t, 400, h.request("POST", approve, `{"confirm":false}`, bearer(admin)).StatusCode)
	require.Zero(t, count.Load())
	resp = h.request("POST", approve, `{"confirm":true}`, bearer(admin))
	require.Equal(t, 200, resp.StatusCode)
	got := decode[integration.Response[integration.ActionOperation]](t, resp).Data
	require.Equal(t, "succeeded", got.Status)
	require.Equal(t, "provider_target_readback", got.Verification)
	require.Equal(t, int32(1), count.Load())
	require.Equal(t, 200, h.request("POST", approve, `{"confirm":true}`, bearer(admin)).StatusCode)
	require.Equal(t, 200, h.request("POST", path, body, bearer(token)).StatusCode)
	require.Equal(t, int32(1), count.Load())
	require.Equal(t, 409, h.request("POST", path, `{"request_id":"synthetic-1","value":46}`, bearer(token)).StatusCode)
	require.Equal(t, 200, h.request("GET", "/api/v1/integrations/actions/operations/"+op.ID, "", bearer(token)).StatusCode)
}
func TestIntegrationIoTDirectOnlyFromConfigurationAndCredentialChange(t *testing.T) {
	for _, direct := range []bool{false, true} {
		t.Run(map[bool]string{false: "approval", true: "direct"}[direct], func(t *testing.T) {
			h, count := actionHarness(t, direct)
			admin := h.newAdminToken()
			_, token, e := auth.NewIntegrationService(h.db, h.clock.Now).Issue(context.Background(), "agent", domain.IntegrationPolicy{Permissions: []string{"iot.control"}, ActionIDs: []string{"set-target"}}, h.clock.Now().Add(time.Hour))
			require.NoError(t, e)
			path := "/api/v1/integrations/actions/set-target"
			require.Equal(t, 400, h.request("POST", path, `{"request_id":"attempt","value":45,"approved":true}`, bearer(token)).StatusCode)
			require.Zero(t, count.Load())
			resp := h.request("POST", path, `{"request_id":"actual","value":45}`, bearer(token))
			op := decode[integration.Response[integration.ActionOperation]](t, resp).Data
			if direct {
				require.Equal(t, int32(1), count.Load())
				require.Equal(t, "succeeded", op.Status)
				return
			}
			require.NoError(t, os.WriteFile(h.cfg.IoT.HomeAssistant.Control.TokenFile, []byte("rotated-credential"), 0600))
			require.Equal(t, 409, h.request("POST", "/api/v1/admin/iot/actions/operations/"+op.ID+"/approve", `{"confirm":true}`, bearer(admin)).StatusCode)
			require.Zero(t, count.Load())
		})
	}
}

func TestIntegrationIoTActionListSelectorsScopedAndStrict(t *testing.T) {
	h, count := actionHarness(t, false)
	h.cfg.IoT.HomeAssistant.Devices[0].Aliases = []string{"Nursery humidifier"}
	h.cfg.IoT.HomeAssistant.Devices[0].RoomAliases = []string{"Bedroom"}
	_, token, e := auth.NewIntegrationService(h.db, h.clock.Now).Issue(context.Background(), "agent", domain.IntegrationPolicy{Permissions: []string{"iot.control"}, ActionIDs: []string{"set-target"}}, h.clock.Now().Add(time.Hour))
	require.NoError(t, e)
	resp := h.request("GET", "/api/v1/integrations/actions?device=Nursery+humidifier&room=bedroom", "", bearer(token))
	require.Equal(t, 200, resp.StatusCode)
	list := decode[integration.Response[integration.ActionList]](t, resp).Data
	require.Len(t, list.Items, 1)
	require.Equal(t, "Synthetic", list.Items[0].Device)
	require.Equal(t, "room", list.Items[0].RoomID)
	for _, query := range []string{"device=a&device=b", "room=", "unknown=value", "room=room&room=room"} {
		require.Equal(t, 400, h.request("GET", "/api/v1/integrations/actions?"+query, "", bearer(token)).StatusCode)
	}
	_, restricted, e := auth.NewIntegrationService(h.db, h.clock.Now).Issue(context.Background(), "restricted", domain.IntegrationPolicy{Permissions: []string{"iot.control"}}, h.clock.Now().Add(time.Hour))
	require.NoError(t, e)
	resp = h.request("GET", "/api/v1/integrations/actions?room=Bedroom", "", bearer(restricted))
	require.Empty(t, decode[integration.Response[integration.ActionList]](t, resp).Data.Items)
	require.Zero(t, count.Load())
}

func TestIntegrationIoTCancelAfterSendPersistsUnknownAndNeverRetries(t *testing.T) {
	dispatched := make(chan struct{})
	h, count := actionHarness(t, true, func(r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(dispatched)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	_, token, e := auth.NewIntegrationService(h.db, h.clock.Now).Issue(context.Background(), "agent", domain.IntegrationPolicy{Permissions: []string{"iot.control"}, ActionIDs: []string{"set-target"}}, h.clock.Now().Add(time.Hour))
	require.NoError(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := `{"request_id":"cancelled-call","value":45}`
	path := "/api/v1/integrations/actions/set-target"
	req, e := http.NewRequestWithContext(ctx, "POST", h.server.URL+path, strings.NewReader(body))
	require.NoError(t, e)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan error, 1)
	go func() {
		resp, err := h.server.Client().Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-dispatched:
	case <-time.After(5 * time.Second):
		t.Fatal("synthetic dispatch did not occur")
	}
	cancel()
	require.Error(t, <-done)
	var operationID string
	require.NoError(t, h.db.SQL().QueryRow(`SELECT id FROM iot_action_operations WHERE request_id='cancelled-call'`).Scan(&operationID))
	require.Eventually(t, func() bool {
		record, e := h.db.AdminIoTAction(context.Background(), operationID)
		return e == nil && record.Operation.Status == "unknown" && record.Operation.ErrorCode == "provider_outcome_unknown" && record.Operation.CompletedAt != nil
	}, 3*time.Second, 10*time.Millisecond)
	resp := h.request("POST", path, body, bearer(token))
	require.Equal(t, 200, resp.StatusCode)
	require.Equal(t, "unknown", decode[integration.Response[integration.ActionOperation]](t, resp).Data.Status)
	require.Equal(t, int32(1), count.Load())
}
