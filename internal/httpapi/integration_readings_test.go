package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/httpapi"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/DituLin/Atrium/internal/iot"
	"github.com/stretchr/testify/require"
)

type readingReader struct {
	mu       sync.Mutex
	snapshot iot.Snapshot
	err      error
	calls    int
}

func (r *readingReader) Read(context.Context) (iot.Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.snapshot, r.err
}
func readingFixture(t *testing.T) (*harness, *readingReader, []string) {
	t.Helper()
	reader := &readingReader{}
	h := newHarnessWith(t, func(_ *harness, d *httpapi.Deps) { d.IoT = reader }, func(c *config.Config) {
		c.IoT = config.IoT{Enabled: true, HomeAssistant: config.HomeAssistant{ID: "synthetic-ha", URL: "https://private-provider.example.invalid", TokenFile: "/synthetic/private-token", Devices: []config.IoTDevice{
			{ID: "climate", Name: "Bedroom climate", Aliases: []string{"Climate meter"}, RoomID: "bedroom", RoomName: "Bedroom", RoomAliases: []string{"Sleeping room"}, Capabilities: []config.IoTCapability{
				{ID: "temperature", Kind: iot.Temperature, EntityID: "sensor.private_temperature", Reading: &config.IoTReading{Metric: "air_temperature", Label: "Bedroom air temperature", RoomDefault: true}},
				{ID: "humidity", Kind: iot.Humidity, EntityID: "sensor.private_humidity", Reading: &config.IoTReading{Metric: "relative_humidity", RoomDefault: true}},
				{ID: "legacy", Kind: iot.Battery, EntityID: "sensor.private_battery"},
			}},
			{ID: "humidifier", Name: "Humidifier", Aliases: []string{"Mist maker"}, RoomID: "bedroom", RoomName: "Bedroom", Capabilities: []config.IoTCapability{
				{ID: "temperature", Kind: iot.Temperature, EntityID: "sensor.private_device_temperature", Reading: &config.IoTReading{Metric: "device_temperature"}},
				{ID: "target", Kind: iot.Humidity, EntityID: "sensor.private_target", Reading: &config.IoTReading{Metric: "target_humidity"}},
				{ID: "power", Kind: iot.Power, EntityID: "switch.private_power", Reading: &config.IoTReading{Metric: "power"}},
			}},
			{ID: "tank", Name: "Aquarium", RoomID: "bedroom", RoomName: "Bedroom", Capabilities: []config.IoTCapability{{ID: "temperature", Kind: iot.Temperature, EntityID: "sensor.private_water_temperature", Reading: &config.IoTReading{Metric: "water_temperature"}}}},
			{ID: "hidden", Name: "Private hidden device", Aliases: []string{"Mist maker"}, RoomID: "hidden-room", RoomName: "Private hidden room", Capabilities: []config.IoTCapability{{ID: "temperature", Kind: iot.Temperature, EntityID: "sensor.private_hidden", Reading: &config.IoTReading{Metric: "air_temperature"}}}},
		}}}
	})
	now := h.clock.Now()
	sample := now.Add(-time.Minute)
	source := now.Add(-30 * time.Second)
	instance := iot.Instance{ID: "synthetic-ha", Status: iot.Connected, Generation: 1}
	ids := []string{}
	for _, d := range h.cfg.IoT.HomeAssistant.Devices {
		dev := iot.Device{ID: d.ID}
		for _, c := range d.Capabilities {
			value := any(24.5)
			unit := "°C"
			if c.Kind == iot.Humidity {
				value = float64(0)
				unit = "%"
			}
			if c.Kind == iot.Power {
				value = false
				unit = ""
			}
			if c.Kind == iot.Battery {
				value = float64(50)
				unit = "%"
			}
			dev.Capabilities = append(dev.Capabilities, iot.Capability{ID: c.ID, Kind: c.Kind, Observation: iot.Observation{InstanceID: instance.ID, DeviceID: d.ID, CapabilityID: c.ID, Generation: 1, Value: value, Unit: unit, Availability: iot.Available, SampledAt: &sample, SourceUpdatedAt: &source, ReceivedAt: now, ConfirmedAt: now}})
			if c.Reading != nil && d.ID != "hidden" {
				ids = append(ids, d.ID+"."+c.ID)
			}
		}
		instance.Devices = append(instance.Devices, dev)
	}
	reader.snapshot = iot.Snapshot{Instances: []iot.Instance{instance}}
	return h, reader, ids
}
func readingsToken(t *testing.T, h *harness, permissions, ids []string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"permissions": permissions, "reading_ids": ids})
	require.NoError(t, err)
	var policy domain.IntegrationPolicy
	require.NoError(t, json.Unmarshal(raw, &policy))
	_, token, err := auth.NewIntegrationService(h.db, h.clock.Now).Issue(context.Background(), "synthetic reading client", policy, h.clock.Now().Add(time.Hour))
	require.NoError(t, err)
	return token
}
func readingList(t *testing.T, h *harness, token, path string) integration.ReadingList {
	t.Helper()
	resp := h.request(http.MethodGet, path, "", bearer(token))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	reply := decode[integration.Response[integration.ReadingList]](t, resp)
	require.Equal(t, "1", reply.SchemaVersion)
	require.Equal(t, "available", reply.Availability)
	return reply.Data
}
func TestIntegrationReadingsCatalogScopesAndExactSemantics(t *testing.T) {
	h, reader, ids := readingFixture(t)
	token := readingsToken(t, h, []string{"iot.read"}, ids)
	all := readingList(t, h, token, "/api/v1/integrations/readings")
	require.Len(t, all.Readings, 6)
	for _, row := range all.Readings {
		require.NotContains(t, row.ReadingID, "hidden")
		require.NotContains(t, row.ReadingID, "legacy")
	}
	list := readingList(t, h, token, "/api/v1/integrations/readings?room=Sleeping%20room&metric=air_temperature")
	require.Len(t, list.Readings, 1)
	require.Equal(t, "climate.temperature", list.Readings[0].ReadingID)
	require.True(t, list.Readings[0].RoomDefault)
	list = readingList(t, h, token, "/api/v1/integrations/readings?device=%20MIST%20%20MAKER%20&metric=target_humidity")
	require.Len(t, list.Readings, 1)
	require.Equal(t, "humidifier.target", list.Readings[0].ReadingID)
	require.False(t, list.Readings[0].RoomDefault)
	require.Empty(t, readingList(t, h, token, "/api/v1/integrations/readings?room=unknown").Readings)
	require.Empty(t, readingList(t, h, token, "/api/v1/integrations/readings?device=climate&metric=water_temperature").Readings)
	reader.mu.Lock()
	require.Zero(t, reader.calls, "catalog must not contact the observation reader")
	reader.mu.Unlock()
	empty := readingsToken(t, h, []string{"iot.read"}, nil)
	require.Empty(t, readingList(t, h, empty, "/api/v1/integrations/readings").Readings)
	require.Equal(t, http.StatusNotFound, h.request(http.MethodGet, "/api/v1/integrations/readings/climate.temperature", "", bearer(empty)).StatusCode)
	noPermission := readingsToken(t, h, []string{"home.read"}, ids)
	require.Equal(t, http.StatusForbidden, h.request(http.MethodGet, "/api/v1/integrations/readings", "", bearer(noPermission)).StatusCode)
	raw := decodeRaw(t, h, "/api/v1/integrations/readings", token)
	for _, secret := range []string{"private-provider", "private-token", "sensor.private", "switch.private", "Private hidden", "entity_id", "attribute"} {
		require.NotContains(t, raw, secret)
	}
}
func TestIntegrationReadingValuesClocksAndDisconnect(t *testing.T) {
	h, reader, ids := readingFixture(t)
	token := readingsToken(t, h, []string{"iot.read"}, ids)
	get := func(id string) integration.Reading {
		resp := h.request(http.MethodGet, "/api/v1/integrations/readings/"+id, "", bearer(token))
		require.Equal(t, http.StatusOK, resp.StatusCode)
		return decode[integration.Response[integration.Reading]](t, resp).Data
	}
	value := get("humidifier.power")
	require.Equal(t, false, value.Value)
	require.Equal(t, "available", value.Availability)
	value = get("humidifier.target")
	require.Equal(t, float64(0), value.Value)
	require.Equal(t, "target_humidity", value.Metric)
	value = get("climate.temperature")
	require.Equal(t, h.clock.Now().Add(-time.Minute), *value.SampledAt)
	require.Equal(t, h.clock.Now().Add(-30*time.Second), *value.SourceUpdatedAt)
	require.Equal(t, h.clock.Now(), *value.ConfirmedAt)
	reader.mu.Lock()
	reader.snapshot.Instances[0].Status = iot.Disconnected
	reader.mu.Unlock()
	value = get("climate.temperature")
	require.Equal(t, "stale", value.Availability)
	require.Equal(t, 24.5, value.Value)
	require.Equal(t, "disconnected", value.Reason)
	reader.mu.Lock()
	o := &reader.snapshot.Instances[0].Devices[0].Capabilities[0].Observation
	o.Availability = iot.Unavailable
	o.Value = 99
	o.SampledAt = nil
	o.SourceUpdatedAt = nil
	o.ConfirmedAt = time.Time{}
	o.ReceivedAt = time.Time{}
	reader.mu.Unlock()
	value = get("climate.temperature")
	require.Equal(t, "unavailable", value.Availability)
	require.Nil(t, value.Value)
	require.Nil(t, value.SampledAt)
	require.Nil(t, value.SourceUpdatedAt)
	require.Nil(t, value.ConfirmedAt)
	require.Nil(t, value.ReceivedAt)
	raw := decodeRaw(t, h, "/api/v1/integrations/readings/climate.temperature", token)
	for _, field := range []string{"sampled_at", "source_updated_at", "confirmed_at", "received_at"} {
		require.Contains(t, raw, `"`+field+`":null`)
	}
	reader.mu.Lock()
	reader.err = errors.New("private provider address and token")
	reader.mu.Unlock()
	resp := h.request(http.MethodGet, "/api/v1/integrations/readings/climate.temperature", "", bearer(token))
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	body, err := json.Marshal(decode[map[string]any](t, resp))
	require.NoError(t, err)
	require.NotContains(t, string(body), "private provider address and token")
}
func TestIntegrationReadingsFilterBoundsAndAmbiguity(t *testing.T) {
	h, _, ids := readingFixture(t)
	token := readingsToken(t, h, []string{"iot.read"}, append(ids, "hidden.temperature"))
	for _, query := range []string{"device=Mist%20maker", "metric=temperature", "room=bedroom&room=bedroom", "room=", "source=x", "room=%FF", "room=%0A", "room=" + strings.Repeat("x", 129), "room=%zz"} {
		resp := h.request(http.MethodGet, "/api/v1/integrations/readings?"+query, "", bearer(token))
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, query)
	}
	require.Equal(t, http.StatusBadRequest, h.request(http.MethodGet, "/api/v1/integrations/readings/climate.temperature?room=bedroom", "", bearer(token)).StatusCode)
	require.Equal(t, http.StatusNotFound, h.request(http.MethodGet, "/api/v1/integrations/readings/climate.legacy", "", bearer(token)).StatusCode)
	h.cfg.IoT.Enabled = false
	require.Empty(t, readingList(t, h, token, "/api/v1/integrations/readings").Readings)
	require.Equal(t, http.StatusNotFound, h.request(http.MethodGet, "/api/v1/integrations/readings/climate.temperature", "", bearer(token)).StatusCode)
}

func TestIntegrationReadingNewSensorNeedsExplicitGrantAndExactSource(t *testing.T) {
	h, reader, ids := readingFixture(t)
	oldToken := readingsToken(t, h, []string{"iot.read"}, ids)
	d := config.IoTDevice{ID: "new-meter", Name: "New synthetic meter", RoomID: "office", RoomName: "Office", Capabilities: []config.IoTCapability{{ID: "air", Kind: iot.Temperature, EntityID: "sensor.synthetic_new", Reading: &config.IoTReading{Metric: "air_temperature", RoomDefault: true}}}}
	h.cfg.IoT.HomeAssistant.Devices = append(h.cfg.IoT.HomeAssistant.Devices, d)
	require.NoError(t, h.cfg.IoT.Validate())
	require.Len(t, readingList(t, h, oldToken, "/api/v1/integrations/readings").Readings, 6)
	require.Equal(t, http.StatusNotFound, h.request(http.MethodGet, "/api/v1/integrations/readings/new-meter.air", "", bearer(oldToken)).StatusCode)
	newToken := readingsToken(t, h, []string{"iot.read"}, []string{"new-meter.air"})
	rows := readingList(t, h, newToken, "/api/v1/integrations/readings?room=office&metric=air_temperature")
	require.Len(t, rows.Readings, 1)
	response := h.request(http.MethodGet, "/api/v1/integrations/readings/new-meter.air", "", bearer(newToken))
	value := decode[integration.Response[integration.Reading]](t, response).Data
	require.Equal(t, "unknown", value.Availability)
	require.Nil(t, value.Value)
	reader.mu.Lock()
	reader.snapshot.Instances[0].Devices[0].Capabilities[0].Observation.DeviceID = "different-device"
	reader.mu.Unlock()
	response = h.request(http.MethodGet, "/api/v1/integrations/readings/climate.temperature", "", bearer(oldToken))
	value = decode[integration.Response[integration.Reading]](t, response).Data
	require.Equal(t, "unknown", value.Availability)
	require.Nil(t, value.Value)
	require.Nil(t, value.ConfirmedAt)
}
