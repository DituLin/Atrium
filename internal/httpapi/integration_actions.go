package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/DituLin/Atrium/internal/iot/homeassistant"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"
	"unicode/utf8"
)

func (a *API) iotControl() (*homeassistant.Control, error) {
	if a.deps.Config == nil || !a.deps.Config.IoT.Enabled || !a.deps.Config.IoT.HomeAssistant.Control.Enabled {
		return nil, domain.Errorf(domain.CodeSourceOffline, "IoT control is unavailable")
	}
	c, e := homeassistant.NewControl(a.deps.Config.IoT.HomeAssistant)
	if e != nil {
		return nil, domain.Errorf(domain.CodeSourceOffline, "IoT control configuration or credential unavailable")
	}
	return c, nil
}
func (a *API) integrationActions(w http.ResponseWriter, r *http.Request) {
	p := auth.FromContext(r.Context()).Integration
	query, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "invalid action query"))
		return
	}
	for key, values := range query {
		if (key != "room" && key != "device") || len(values) != 1 || len(values[0]) > 128 || !utf8.ValidString(values[0]) || config.NormalizeReadingSelector(values[0]) == "" {
			WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "invalid action query"))
			return
		}
	}
	out := integration.ActionList{Items: []integration.Action{}}
	if a.deps.Config == nil || !a.deps.Config.IoT.Enabled || !a.deps.Config.IoT.HomeAssistant.Control.Enabled {
		integrationReply(a, w, out)
		return
	}
	c, e := a.iotControl()
	if e != nil {
		WriteError(w, r, e)
		return
	}
	device := query.Get("device")
	room := query.Get("room")
	for _, cfg := range a.deps.Config.IoT.HomeAssistant.Control.Actions {
		if !slices.Contains(p.Policy.ActionIDs, cfg.ID) {
			continue
		}
		matched := false
		for _, d := range a.deps.Config.IoT.HomeAssistant.Devices {
			if d.ID == cfg.DeviceID {
				matched = actionSelectorMatches(device, append([]string{d.ID, d.Name}, d.Aliases...)) && actionSelectorMatches(room, append([]string{d.RoomID, d.RoomName}, d.RoomAliases...))
			}
		}
		if !matched {
			continue
		}
		sample := json.RawMessage(`false`)
		if cfg.Kind == "target_humidity" {
			sample = json.RawMessage(`1`)
		}
		dto, _, _, e := c.Prepare(cfg.ID, sample)
		if e != nil {
			WriteError(w, r, domain.Errorf(domain.CodeInternal, "invalid action configuration"))
			return
		}
		out.Items = append(out.Items, dto)
	}
	integrationReply(a, w, out)
}
func (a *API) integrationActionRun(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Value     json.RawMessage `json:"value"`
		RequestID string          `json:"request_id"`
	}
	if e := decodeIoTActionJSON(w, r, &request); e != nil {
		WriteError(w, r, e)
		return
	}
	id := r.PathValue("id")
	identity := auth.FromContext(r.Context())
	if !slices.Contains(identity.Integration.Policy.ActionIDs, id) {
		WriteError(w, r, domain.ErrNotFound)
		return
	}
	c, e := a.iotControl()
	if e != nil {
		WriteError(w, r, e)
		return
	}
	action, value, scope, e := c.Prepare(id, request.Value)
	if e != nil {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "action or value invalid"))
		return
	}
	op, dispatch, e := a.deps.DB.QueueIoTAction(r.Context(), identity.IntegrationActor(), request.RequestID, action, value, scope)
	if e != nil {
		WriteError(w, r, e)
		return
	}
	if dispatch {
		op, e = a.executeIoTAction(r.Context(), c, op, scope)
		if e != nil {
			WriteError(w, r, e)
			return
		}
	}
	a.audit(r.Context(), r, "integration.iot.action", op.ID, op.Status)
	a.replyIoTAction(w, op)
}
func (a *API) integrationActionStatus(w http.ResponseWriter, r *http.Request) {
	op, e := a.deps.DB.GetIoTAction(r.Context(), auth.FromContext(r.Context()).IntegrationActor(), r.PathValue("id"))
	if e != nil {
		WriteError(w, r, e)
		return
	}
	integrationReply(a, w, op)
}
func (a *API) adminGetIoTAction(w http.ResponseWriter, r *http.Request) {
	record, e := a.deps.DB.AdminIoTAction(r.Context(), r.PathValue("id"))
	if e != nil {
		WriteError(w, r, e)
		return
	}
	integrationReply(a, w, record.Operation)
}
func (a *API) adminApproveIoTAction(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Confirm bool `json:"confirm"`
	}
	if e := decodeIoTActionJSON(w, r, &request); e != nil {
		WriteError(w, r, e)
		return
	}
	if !request.Confirm {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "explicit confirmation required"))
		return
	}
	record, e := a.deps.DB.AdminIoTAction(r.Context(), r.PathValue("id"))
	if e != nil {
		WriteError(w, r, e)
		return
	}
	c, e := a.iotControl()
	if e != nil {
		WriteError(w, r, e)
		return
	}
	_, _, scope, e := c.Prepare(record.Operation.ActionID, record.Operation.Value)
	if e != nil {
		WriteError(w, r, domain.Errorf(domain.CodeConflict, "action configuration changed"))
		return
	}
	op, dispatch, e := a.deps.DB.ApproveIoTAction(r.Context(), record.Operation.ID, scope)
	if e != nil {
		WriteError(w, r, e)
		return
	}
	if dispatch {
		op, e = a.executeIoTAction(r.Context(), c, op, scope)
		if e != nil {
			WriteError(w, r, e)
			return
		}
	}
	a.audit(r.Context(), r, "admin.iot.action.approve", op.ID, op.Status)
	a.replyIoTAction(w, op)
}
func (a *API) executeIoTAction(ctx context.Context, c *homeassistant.Control, op integration.ActionOperation, scope string) (integration.ActionOperation, error) {
	result := c.Execute(ctx, op.ActionID, op.Value)
	// Preserve an uncertain outcome even if the HTTP caller disconnected after send.
	finish, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return a.deps.DB.CompleteIoTAction(finish, op.ID, scope, result)
}
func (a *API) replyIoTAction(w http.ResponseWriter, op integration.ActionOperation) {
	status := http.StatusOK
	if op.Status == "awaiting_approval" {
		status = http.StatusAccepted
	}
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, status, integration.Response[integration.ActionOperation]{SchemaVersion: integration.SchemaVersion, ObservedAt: a.now(), Availability: "available", Data: op})
}

// Actions have a strict flat request envelope; duplicate keys cannot alter consent.
func decodeIoTActionJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	fail := func() error { return domain.Errorf(domain.CodeInvalidRequest, "invalid action request") }
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if e != nil {
		return fail()
	}
	check := json.NewDecoder(bytes.NewReader(raw))
	token, e := check.Token()
	if e != nil || token != json.Delim('{') {
		return fail()
	}
	seen := map[string]bool{}
	for check.More() {
		key, e := check.Token()
		if e != nil {
			return fail()
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return fail()
		}
		seen[name] = true
		var value json.RawMessage
		if check.Decode(&value) != nil {
			return fail()
		}
	}
	if _, e = check.Token(); e != nil {
		return fail()
	}
	var extra any
	if !errors.Is(check.Decode(&extra), io.EOF) {
		return fail()
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil {
		return fail()
	}
	return nil
}

func actionSelectorMatches(value string, allowed []string) bool {
	if value == "" {
		return true
	}
	value = config.NormalizeReadingSelector(value)
	for _, candidate := range allowed {
		if config.NormalizeReadingSelector(candidate) == value {
			return true
		}
	}
	return false
}
