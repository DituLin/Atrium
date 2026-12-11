package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/domain"
	"github.com/DituLin/Atrium/internal/homemcp"
	"github.com/DituLin/Atrium/internal/store"
	"gopkg.in/yaml.v3"
)

func (f *fixture) configureFull(cfg *config.Config) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	f.controlToken = hex.EncodeToString(raw)
	path := filepath.Join(f.root, "synthetic-ha-control.token")
	if err := privateWrite(path, []byte(f.controlToken)); err != nil {
		return err
	}
	cfg.Archives.Enabled = true
	cfg.IoT.HomeAssistant.Control = config.HomeAssistantControl{Enabled: true, TokenFile: path, Actions: []config.IoTAction{{ID: "synthetic-power", DeviceID: "synthetic-switch", CapabilityID: "power", Kind: "power"}}}
	return nil
}

// This is called only between init and serve. All writes use the actual Core
// repositories and archive projection, never a parallel schema approximation.
func (f *fixture) seedFull(ctx context.Context, dataDir string) (err error) {
	db, err := store.Open(ctx, filepath.Join(dataDir, "atrium.db"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	home, err := db.LocalHousehold(ctx)
	if err != nil {
		return err
	}
	f.householdID = home.ID
	now := time.Now().UTC()
	f.feedingDate = now.Format("2006-01-02")
	for _, member := range []domain.FamilyMember{{ID: "synthetic-child", Name: "Synthetic Child"}, {ID: "hidden-child", Name: "Hidden Synthetic Child"}} {
		if err = db.FamilyRecords().PutMember(ctx, member, now); err != nil {
			return err
		}
	}
	records := []domain.FamilyRecordInput{
		{MemberID: "synthetic-child", Category: "meal", Title: "milk", OccurredAt: now, Measurements: []domain.FamilyMeasurement{{Metric: "formula", Value: 80.1, Unit: "ml"}}},
		{MemberID: "synthetic-child", Category: "meal", Title: "milk", OccurredAt: now, Measurements: []domain.FamilyMeasurement{{Metric: "formula", Value: 20.2, Unit: "ml"}}},
		{MemberID: "synthetic-child", Category: "checkup", Title: "Synthetic fixture checkup", Notes: "Synthetic evidence marker MUSE-E2E-ONLY", OccurredAt: now},
		{MemberID: "hidden-child", Category: "checkup", Title: "Synthetic fixture hidden record", OccurredAt: now},
	}
	for i, input := range records {
		record, _, e := db.FamilyRecords().Record(ctx, "synthetic-fixture", string(rune('a'+i)), input, now)
		if e != nil {
			return e
		}
		if e = db.ProjectLegacyArchive(ctx, record.ID); e != nil {
			return e
		}
	}
	return nil
}
func (f *fixture) handleControl(w http.ResponseWriter, r *http.Request) {
	if !f.allSurfaces || r.Header.Get("Authorization") != "Bearer "+f.controlToken {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/services/switch/turn_on":
		var body struct {
			EntityID string `json:"entity_id"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, 1025))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&body) != nil || body.EntityID != "switch.synthetic_power" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.serviceCalls.Add(1)
		f.power.Store(true)
		_, _ = io.WriteString(w, "[]")
	case r.Method == http.MethodGet && r.URL.Path == "/api/states/switch.synthetic_power":
		value := "off"
		if f.power.Load() {
			value = "on"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"entity_id": "switch.synthetic_power", "state": value, "attributes": map[string]any{}})
	default:
		http.NotFound(w, r)
	}
}
func (f *fixture) cliJSON(ctx context.Context, args ...string) (map[string]any, error) {
	b, e := f.command(ctx, args...)
	if e != nil {
		return nil, e
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil, errors.New("synthetic CLI returned invalid JSON")
	}
	return out, nil
}
func (f *fixture) exerciseFull(ctx context.Context, profile homemcp.Config) error {
	tokenPath := filepath.Join(f.root, "all-surfaces.token")
	if _, err := f.command(ctx, "admin", "integrations", "issue", "--config", f.configPath, "--label", "synthetic full CLI validation", "--permissions", "feedings.read,archive.member.search,archive.member.evidence,iot.control", "--members", "synthetic-child", "--households", f.householdID, "--actions", "synthetic-power", "--expires-at", time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "--out", tokenPath); err != nil {
		return err
	}
	profile.TokenFile = tokenPath
	body, err := yaml.Marshal(profile)
	if err != nil {
		return err
	}
	fullProfile := filepath.Join(f.root, "all-surfaces.yaml")
	if err = privateWrite(fullProfile, body); err != nil {
		return err
	}
	call := func(args ...string) (map[string]any, error) {
		return f.cliJSON(ctx, append(args, "--profile", fullProfile)...)
	}
	rows, err := call("members", "list", "--query", "Synthetic Child")
	if err != nil {
		return err
	}
	members, ok := rows["members"].([]any)
	if !ok || len(members) != 1 || objectField(members[0], "id") != "synthetic-child" {
		return errors.New("member scope verification failed")
	}
	rows, err = call("feedings", "list", "--member", "synthetic-child", "--date", f.feedingDate, "--kind", "milk")
	if err != nil {
		return err
	}
	items, ok := rows["items"].([]any)
	if !ok || len(items) != 2 {
		return errors.New("feeding list verification failed")
	}
	rows, err = call("feedings", "summary", "--member", "synthetic-child", "--date", f.feedingDate, "--kind", "milk")
	if err != nil {
		return err
	}
	if rows["record_count"] != float64(2) || rows["milk_volume_ml"] != "100.3" || rows["milk_volume_basis"] != "recorded_amount_not_verified_intake" {
		return errors.New("feeding summary verification failed")
	}
	rows, err = call("archives", "search", "--member", "synthetic-child", "--query", "Synthetic fixture")
	if err != nil {
		return err
	}
	items, ok = rows["items"].([]any)
	if !ok || len(items) != 1 {
		return errors.New("archive search scope verification failed")
	}
	document, ok := objectField(items[0], "document_id").(string)
	if !ok || document == "" {
		return errors.New("archive document identity missing")
	}
	rows, err = call("archives", "evidence", document, "--member", "synthetic-child")
	if err != nil {
		return err
	}
	proof, _ := json.Marshal(rows)
	if !strings.Contains(string(proof), "Synthetic evidence marker MUSE-E2E-ONLY") {
		return errors.New("archive evidence verification failed")
	}
	// The separate Muse profile is still readings-only, including in full mode.
	if _, err = f.command(ctx, "members", "list", "--profile", f.profile); err == nil {
		return errors.New("readings-only profile acquired member access")
	}
	if _, err = f.command(ctx, "actions", "list", "--profile", f.profile); err == nil {
		return errors.New("readings-only profile acquired control access")
	}
	rows, err = call("actions", "list")
	if err != nil {
		return err
	}
	items, ok = rows["items"].([]any)
	if !ok || len(items) != 1 || objectField(items[0], "approval_required") != true {
		return errors.New("action catalog verification failed")
	}
	request := []string{"actions", "run", "synthetic-power", "--value", "true", "--request-id", "synthetic-once"}
	rows, err = call(request...)
	if err != nil {
		return err
	}
	operation, ok := rows["id"].(string)
	if !ok || rows["status"] != "awaiting_approval" || f.serviceCalls.Load() != 0 {
		return errors.New("action sent before approval")
	}
	preview, err := f.cliJSON(ctx, "admin", "iot-actions", "show", operation, "--config", f.configPath)
	if err != nil || preview["value"] != true || preview["action_id"] != "synthetic-power" {
		return errors.New("action preview verification failed")
	}
	approve := []string{"admin", "iot-actions", "approve", operation, "--confirm", "--config", f.configPath}
	approved, err := f.cliJSON(ctx, approve...)
	if err != nil || approved["status"] != "succeeded" || approved["verification"] != "provider_target_readback" || f.serviceCalls.Load() != 1 {
		return errors.New("approved action readback verification failed")
	}
	status, err := call("actions", "status", operation)
	if err != nil || status["observed_value"] != true || status["status"] != "succeeded" {
		return errors.New("action status verification failed")
	}
	replay, err := call(request...)
	if err != nil || replay["id"] != operation {
		return errors.New("action retry identity changed")
	}
	if _, err = f.cliJSON(ctx, approve...); err != nil || f.serviceCalls.Load() != 1 {
		return errors.New("action replay dispatched more than once")
	}
	f.fullPassed = true
	return nil
}

func objectField(value any, field string) any {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return object[field]
}
