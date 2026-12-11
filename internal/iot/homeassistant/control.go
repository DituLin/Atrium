package homeassistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/integration"
)

// Control executes only configured typed HA services using a distinct write credential.
type Control struct {
	client      *Client
	actions     map[string]config.IoTAction
	entities    map[string]string
	fingerprint string
}

// NewControl loads separate private credentials, without making a network request.
func NewControl(h config.HomeAssistant, options ...Option) (*Control, error) {
	if !h.Control.Enabled {
		return nil, errors.New("iot control disabled")
	}
	if e := h.ValidateControl(); e != nil {
		return nil, e
	}
	read, e := New(h, options...)
	if e != nil {
		return nil, e
	}
	writeConfig := h
	writeConfig.TokenFile = h.Control.TokenFile
	writeConfig.Control = config.HomeAssistantControl{}
	write, e := New(writeConfig, options...)
	if e != nil {
		return nil, e
	}
	if read.token == write.token {
		return nil, errors.New("iot control requires distinct credentials")
	}
	// No inherited proxy/cookies or automatic retries for an effectful request.
	transport, ok := write.http.Transport.(*http.Transport)
	if !ok {
		return nil, errors.New("HTTP client must use a verified transport")
	}
	transport.Proxy = nil
	write.http.Jar = nil
	write.http.Timeout = 4 * time.Second
	c := &Control{client: write, actions: map[string]config.IoTAction{}, entities: map[string]string{}}
	for _, a := range h.Control.Actions {
		c.actions[a.ID] = a
		for _, d := range h.Devices {
			if d.ID == a.DeviceID {
				for _, cap := range d.Capabilities {
					if cap.ID == a.CapabilityID {
						c.entities[a.ID] = cap.EntityID
					}
				}
			}
		}
	}
	ca := []byte{}
	if h.CAFile != "" {
		ca, e = os.ReadFile(h.CAFile)
		if e != nil {
			return nil, errors.New("CA unavailable")
		}
	}
	raw, _ := json.Marshal(struct {
		Config     config.HomeAssistant
		Credential [32]byte
		CA         [32]byte
	}{h, sha256.Sum256([]byte(write.token)), sha256.Sum256(ca)})
	sum := sha256.Sum256(raw)
	c.fingerprint = hex.EncodeToString(sum[:])
	return c, nil
}

// Prepare validates a typed value and returns its immutable configuration fingerprint.
func (c *Control) Prepare(id string, raw json.RawMessage) (integration.Action, json.RawMessage, string, error) {
	a, ok := c.actions[id]
	if !ok {
		return integration.Action{}, nil, "", errors.New("action unavailable")
	}
	dto := integration.Action{ID: a.ID, DeviceID: a.DeviceID, Kind: a.Kind, ApprovalRequired: a.RequiresApproval(), Label: a.Kind}
	for _, d := range c.client.cfg.Devices {
		if d.ID == a.DeviceID {
			dto.Device = d.Name
			dto.Room = d.RoomName
			dto.RoomID = d.RoomID
			for _, cap := range d.Capabilities {
				if cap.ID == a.CapabilityID && cap.Name != "" {
					dto.Label = cap.Name
				}
			}
		}
	}
	var value json.RawMessage
	text := string(bytes.TrimSpace(raw))
	switch a.Kind {
	case "power":
		dto.ValueType = "boolean"
		if text != "true" && text != "false" {
			return dto, nil, "", errors.New("boolean required")
		}
		value = []byte(text)
	case "target_humidity":
		dto.ValueType = "integer"
		min, max := 1, 100
		dto.Min = &min
		dto.Max = &max
		n, e := strconv.Atoi(text)
		if e != nil || n < 1 || n > 100 || strconv.Itoa(n) != text {
			return dto, nil, "", errors.New("integer humidity 1..100 required")
		}
		value = []byte(text)
	default:
		return dto, nil, "", errors.New("unsupported action")
	}
	return dto, value, c.fingerprint, nil
}

// Execute attempts one provider call and checks the exact target state without retrying.
// The caller must durably reserve the send before calling this method.
func (c *Control) Execute(ctx context.Context, id string, value json.RawMessage) integration.ActionResult {
	defer c.client.http.CloseIdleConnections()
	unknown := integration.ActionResult{Status: "unknown", ErrorCode: "provider_outcome_unknown"}
	a, value, _, e := c.Prepare(id, value)
	if e != nil {
		return unknown
	}
	entity := c.entities[id]
	domain, _, _ := strings.Cut(entity, ".")
	service := "set_humidity"
	payload := map[string]any{"entity_id": entity}
	if a.Kind == "power" {
		service = "turn_off"
		if string(value) == "true" {
			service = "turn_on"
		}
	} else {
		var n int
		_ = json.Unmarshal(value, &n)
		payload["humidity"] = n
	}
	raw, _ := json.Marshal(payload)
	_, e = c.request(ctx, http.MethodPost, "/api/services/"+domain+"/"+service, raw)
	if e != nil {
		return unknown
	}
	observed, e := c.request(ctx, http.MethodGet, "/api/states/"+entity, nil)
	if e != nil {
		return unknown
	}
	var state struct {
		EntityID   string `json:"entity_id"`
		State      string `json:"state"`
		Attributes struct {
			Humidity json.RawMessage `json:"humidity"`
		} `json:"attributes"`
	}
	if json.Unmarshal(observed, &state) != nil || state.EntityID != entity || state.State == "unknown" || state.State == "unavailable" {
		return unknown
	}
	var target json.RawMessage
	if a.Kind == "power" {
		if state.State != "on" && state.State != "off" {
			return unknown
		}
		target = []byte("false")
		if state.State == "on" {
			target = []byte("true")
		}
	} else {
		_, target, _, e = c.Prepare(id, state.Attributes.Humidity)
		if e != nil {
			return unknown
		}
	}
	unknown.ObservedValue = target
	if !bytes.Equal(value, target) {
		unknown.ErrorCode = "target_not_confirmed"
		return unknown
	}
	return integration.ActionResult{Status: "succeeded", ObservedValue: target, Verification: "provider_target_readback"}
}
func (c *Control) request(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.client.cfg.URL, "/")+path, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+c.client.token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.client.http.Do(req)
	if e != nil {
		return nil, e
	}
	defer func() { _ = resp.Body.Close() }()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if e != nil || len(b) > 65536 || resp.StatusCode != http.StatusOK {
		return nil, errors.New("provider response unavailable")
	}
	return b, nil
}
