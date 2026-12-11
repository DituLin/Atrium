package httpapi

import (
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/DituLin/Atrium/internal/iot"
)

type integrationReadingEntry struct {
	metadata   integration.ReadingMetadata
	device     config.IoTDevice
	capability config.IoTCapability
}

// Scope filtering precedes selector resolution: hidden labels and aliases cannot
// create visible ambiguity or expose the existence of an unauthorized device.
func (a *API) readingCatalog(r *http.Request) []integrationReadingEntry {
	out := []integrationReadingEntry{}
	p := auth.FromContext(r.Context()).Integration
	if p == nil || a.deps.Config == nil || !a.deps.Config.IoT.Enabled {
		return out
	}
	for _, d := range a.deps.Config.IoT.HomeAssistant.Devices {
		for _, c := range d.Capabilities {
			id := d.ID + "." + c.ID
			if c.Reading == nil || !slices.Contains(p.Policy.ReadingIDs, id) {
				continue
			}
			label := c.Reading.Label
			if label == "" {
				label = c.Name
			}
			if label == "" {
				label = c.ID
			}
			out = append(out, integrationReadingEntry{integration.ReadingMetadata{ReadingID: id, Room: d.RoomName, Device: d.Name, RoomID: d.RoomID, DeviceID: d.ID, Label: label, Metric: c.Reading.Metric, RoomDefault: c.Reading.RoomDefault}, d, c})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].metadata.ReadingID < out[j].metadata.ReadingID })
	return out
}
func readingFilters(raw string) (url.Values, error) {
	bad := func() (url.Values, error) {
		return nil, domain.Errorf(domain.CodeInvalidRequest, "invalid reading filters")
	}
	if len(raw) > 1024 {
		return bad()
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return bad()
	}
	for k, vs := range q {
		if (k != "room" && k != "device" && k != "metric") || len(vs) != 1 {
			return bad()
		}
		v := vs[0]
		if len(v) > 128 || strings.TrimSpace(v) == "" || !utf8.ValidString(v) {
			return bad()
		}
		for _, r := range v {
			if unicode.IsControl(r) {
				return bad()
			}
		}
		if k == "metric" {
			if _, ok := config.ReadingMetricKind(v); !ok {
				return bad()
			}
		}
	}
	return q, nil
}
func resolveReadingSelector(entries []integrationReadingEntry, selector string, room bool) (string, error) {
	if selector == "" {
		return "", nil
	}
	key := config.NormalizeReadingSelector(selector)
	matches := map[string]bool{}
	for _, e := range entries {
		id, name, aliases := e.device.ID, e.device.Name, e.device.Aliases
		if room {
			id, name, aliases = e.device.RoomID, e.device.RoomName, e.device.RoomAliases
		}
		if id == selector {
			return id, nil
		}
		if config.NormalizeReadingSelector(name) == key {
			matches[id] = true
		}
		for _, alias := range aliases {
			if config.NormalizeReadingSelector(alias) == key {
				matches[id] = true
			}
		}
	}
	if len(matches) > 1 {
		return "", domain.Errorf(domain.CodeInvalidRequest, "ambiguous reading selector")
	}
	for id := range matches {
		return id, nil
	}
	// IDs cannot contain NUL. An unknown selector must never become no filter.
	return "\x00", nil
}
func (a *API) integrationReadings(w http.ResponseWriter, r *http.Request) {
	q, err := readingFilters(r.URL.RawQuery)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	entries := a.readingCatalog(r)
	room, err := resolveReadingSelector(entries, q.Get("room"), true)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	device, err := resolveReadingSelector(entries, q.Get("device"), false)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	out := integration.ReadingList{Readings: []integration.ReadingMetadata{}}
	for _, e := range entries {
		if room != "" && e.metadata.RoomID != room || device != "" && e.metadata.DeviceID != device || q.Get("metric") != "" && e.metadata.Metric != q.Get("metric") {
			continue
		}
		out.Readings = append(out.Readings, e.metadata)
	}
	integrationReply(a, w, out)
}
func (a *API) integrationReading(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "reading detail does not accept filters"))
		return
	}
	var entry *integrationReadingEntry
	for _, e := range a.readingCatalog(r) {
		if e.metadata.ReadingID == r.PathValue("id") {
			entry = &e
			break
		}
	}
	if entry == nil {
		WriteError(w, r, domain.ErrNotFound)
		return
	}
	out := integration.Reading{ReadingID: entry.metadata.ReadingID, Label: entry.metadata.Label, Metric: entry.metadata.Metric, Availability: "unknown", Reason: string(iot.ReasonMissing)}
	if a.deps.IoT == nil {
		integrationReply(a, w, out)
		return
	}
	snapshot, err := a.deps.IoT.Read(r.Context())
	if err != nil {
		WriteError(w, r, domain.Errorf(domain.CodeSourceOffline, "reading source unavailable"))
		return
	}
	observation, status, found := findReadingObservation(snapshot, a.deps.Config.IoT.HomeAssistant.ID, *entry)
	if found {
		out = projectIntegrationReading(out, observation, status, entry.capability.Kind)
	}
	integrationReply(a, w, out)
}
func findReadingObservation(snapshot iot.Snapshot, instanceID string, e integrationReadingEntry) (iot.Observation, iot.ConnectionStatus, bool) {
	var observation iot.Observation
	var status iot.ConnectionStatus
	matches := 0
	for _, instance := range snapshot.Instances {
		if instance.ID != instanceID {
			continue
		}
		for _, d := range instance.Devices {
			if d.ID != e.device.ID {
				continue
			}
			for _, c := range d.Capabilities {
				if c.ID != e.capability.ID {
					continue
				}
				matches++
				o := c.Observation
				if c.Kind != e.capability.Kind || o.InstanceID != instanceID || o.DeviceID != d.ID || o.CapabilityID != c.ID {
					return iot.Observation{}, "", false
				}
				observation, status = o, instance.Status
			}
		}
	}
	return observation, status, matches == 1
}
func readingTime(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.UTC()
	return &v
}
func projectIntegrationReading(out integration.Reading, o iot.Observation, status iot.ConnectionStatus, kind iot.Kind) integration.Reading {
	n := iot.Normalize(kind, o.Value, o.Unit, map[string]string{"off": "off", "idle": "idle", "active": "active", "paused": "paused", "error": "error"})
	if o.Availability != iot.Available {
		n = iot.Normalized{Availability: iot.Unknown, Reason: iot.ReasonMissing}
		if o.Availability == iot.Unavailable {
			n.Availability = iot.Unavailable
			n.Reason = iot.ReasonUnavailable
		} else {
			switch o.Reason {
			case iot.ReasonUnknown, iot.ReasonInvalid, iot.ReasonDisconnected:
				n.Reason = o.Reason
			}
		}
	}
	out.Availability = string(n.Availability)
	out.Value = n.Value
	out.Unit = n.Unit
	out.Reason = string(n.Reason)
	if n.Availability == iot.Available && status != iot.Connected {
		out.Availability = "stale"
		out.Reason = string(iot.ReasonDisconnected)
	}
	out.SampledAt = readingTime(o.SampledAt)
	out.SourceUpdatedAt = readingTime(o.SourceUpdatedAt)
	out.ConfirmedAt = readingTime(&o.ConfirmedAt)
	out.ReceivedAt = readingTime(&o.ReceivedAt)
	return out
}
