package homeassistant

import (
	"context"
	"encoding/json"
	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/iot"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func controlFixture(t *testing.T, server *httptest.Server) config.HomeAssistant {
	t.Helper()
	c := fixture(t)
	write := filepath.Join(t.TempDir(), "write.token")
	require.NoError(t, os.WriteFile(write, []byte("separate-write-token"), 0600))
	c.URL = server.URL
	c.Devices = []config.IoTDevice{{ID: "humidifier", Name: "Synthetic", RoomID: "room", RoomName: "Room", Capabilities: []config.IoTCapability{{ID: "target", Kind: iot.Humidity, EntityID: "humidifier.synthetic", Attribute: "humidity"}, {ID: "power", Kind: iot.Power, EntityID: "humidifier.synthetic"}}}}
	c.Control = config.HomeAssistantControl{Enabled: true, TokenFile: write, Actions: []config.IoTAction{{ID: "set-target", DeviceID: "humidifier", CapabilityID: "target", Kind: "target_humidity"}, {ID: "set-power", DeviceID: "humidifier", CapabilityID: "power", Kind: "power"}}}
	return c
}
func TestControlFixedServiceReadbackAndBounds(t *testing.T) {
	var sends atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer separate-write-token", r.Header.Get("Authorization"))
		if r.Method == "POST" {
			require.Equal(t, "/api/services/humidifier/set_humidity", r.URL.Path)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, map[string]any{"entity_id": "humidifier.synthetic", "humidity": float64(45)}, body)
			sends.Add(1)
			_, _ = w.Write([]byte(`[]`))
			return
		}
		require.Equal(t, "/api/states/humidifier.synthetic", r.URL.Path)
		_, _ = w.Write([]byte(`{"entity_id":"humidifier.synthetic","state":"on","attributes":{"humidity":45}}`))
	}))
	defer server.Close()
	c, e := NewControl(controlFixture(t, server), WithHTTPClient(server.Client()))
	require.NoError(t, e)
	for _, raw := range []string{`null`, `true`, `45.5`, `0`, `101`, `"45"`, `{"entity_id":"switch.other"}`} {
		_, _, _, e = c.Prepare("set-target", json.RawMessage(raw))
		require.Error(t, e)
	}
	require.Zero(t, sends.Load())
	r := c.Execute(context.Background(), "set-target", json.RawMessage(`45`))
	require.Equal(t, "succeeded", r.Status)
	require.JSONEq(t, `45`, string(r.ObservedValue))
	require.Equal(t, int32(1), sends.Load())
}
func TestControlRejectsRedirectAndUnconfirmedReadback(t *testing.T) {
	for _, mode := range []string{"redirect", "mismatch", "wrong_entity", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			var count atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				if mode == "redirect" {
					http.Redirect(w, r, "/leak", http.StatusFound)
					return
				}
				if r.Method == "POST" {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				body := `{"entity_id":"humidifier.synthetic","state":"on","attributes":{"humidity":30}}`
				if mode == "wrong_entity" {
					body = `{"entity_id":"humidifier.other","state":"on","attributes":{"humidity":45}}`
				}
				if mode == "invalid" {
					body = `not-json`
				}
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			c, e := NewControl(controlFixture(t, server), WithHTTPClient(server.Client()))
			require.NoError(t, e)
			r := c.Execute(context.Background(), "set-target", json.RawMessage(`45`))
			require.Equal(t, "unknown", r.Status)
			if mode == "redirect" {
				require.Equal(t, int32(1), count.Load())
			}
		})
	}
}
