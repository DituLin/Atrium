// Command muse-readings runs a synthetic TLS Home Assistant, a real Core child,
// and the real assistant CLI. It never contacts a production Core or sets a
// default assistant profile. --hold keeps only this isolated fixture available.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/DituLin/Atrium/internal/config"
	"github.com/DituLin/Atrium/internal/homemcp"
	"github.com/DituLin/Atrium/internal/iot"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"gopkg.in/yaml.v3"
)

const initialTemperature = 27.431
const eventTemperature = 28.619

type fixture struct {
	root, binary, profile, configPath      string
	connections, events, commands          atomic.Int64
	updated                                atomic.Bool
	change                                 chan struct{}
	token                                  string
	allSurfaces, fullPassed                bool
	controlToken, householdID, feedingDate string
	serviceCalls                           atomic.Int64
	power                                  atomic.Bool
}

func main() {
	binary := flag.String("atrium", "", "absolute path to the built atrium CLI")
	hold := flag.Duration("hold", 0, "keep isolated servers available after self-test (0..1h)")
	allSurfaces := flag.Bool("all-surfaces", false, "also verify synthetic members, feedings, archives and approval-gated actions with a separate profile")
	connector := flag.Bool("connector", false, "serve a temporary authenticated MCP tool for one synthetic aquarium reading")
	flag.Parse()
	if !filepath.IsAbs(*binary) || *hold < 0 || *hold > time.Hour {
		fmt.Fprintln(os.Stderr, "absolute --atrium and --hold within 0..1h required")
		os.Exit(2)
	}
	if *connector && (*hold <= 0 || *allSurfaces) {
		fmt.Fprintln(os.Stderr, "--connector requires a positive --hold and is incompatible with --all-surfaces")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *binary, *hold, *allSurfaces, *connector); err != nil {
		fmt.Fprintln(os.Stderr, "synthetic readings fixture failed:", err)
		os.Exit(1)
	}
}
func privateWrite(path string, b []byte) error { return os.WriteFile(path, b, 0600) }
func (f *fixture) command(ctx context.Context, args ...string) ([]byte, error) {
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(bounded, f.binary, args...) // #nosec G204 -- explicitly selected local test binary; fixed argument arrays, no shell.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.root, "TMPDIR=" + os.TempDir()}
	f.commands.Add(1)
	body, err := cmd.Output()
	if err != nil {
		return nil, errors.New("synthetic CLI command failed (output withheld)")
	}
	return body, nil
}
func (f *fixture) reading(ctx context.Context, id string) (map[string]any, error) {
	body, err := f.command(ctx, "readings", "get", id, "--profile", f.profile)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = json.Unmarshal(body, &out)
	return out, err
}
func (f *fixture) awaitReading(ctx context.Context, expected float64) error {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		row, err := f.reading(ctx, "synthetic-climate.temperature")
		if err == nil && row["availability"] == "available" && row["value"] == expected && row["metric"] == "air_temperature" && row["sampled_at"] == nil && row["source_updated_at"] != nil && row["confirmed_at"] != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("expected real provider observation not received")
}
func (f *fixture) states() []any {
	v := initialTemperature
	if f.updated.Load() {
		v = eventTemperature
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	state := func(entity string, value any, unit string) map[string]any {
		return map[string]any{"entity_id": entity, "state": fmt.Sprint(value), "attributes": map[string]any{"unit_of_measurement": unit}, "last_updated": now}
	}
	return []any{state("sensor.synthetic_air", v, "°C"), state("sensor.synthetic_humidity", 0, "%"), state("sensor.synthetic_water", 31.927, "°C"), state("switch.synthetic_power", "off", "")}
}
func (f *fixture) handleHA(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/websocket" {
		f.handleControl(w, r)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }() // Connection shutdown is best effort after a peer disconnect.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	write := func(v any) error { return wsjson.Write(ctx, c, v) }
	if write(map[string]any{"type": "auth_required"}) != nil {
		return
	}
	var auth map[string]any
	if wsjson.Read(ctx, c, &auth) != nil || auth["type"] != "auth" || auth["access_token"] != f.token {
		return
	}
	f.connections.Add(1)
	if write(map[string]any{"type": "auth_ok"}) != nil {
		return
	}
	type message struct {
		body map[string]any
		err  error
	}
	incoming := make(chan message, 1)
	go func() {
		for {
			var m map[string]any
			e := wsjson.Read(ctx, c, &m)
			select {
			case incoming <- message{m, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}()
	subscription := any(float64(1))
	changes := f.change
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-incoming:
			if m.err != nil {
				return
			}
			switch m.body["type"] {
			case "subscribe_events":
				subscription = m.body["id"]
				err = write(map[string]any{"id": subscription, "type": "result", "success": true})
			case "get_states":
				err = write(map[string]any{"id": m.body["id"], "type": "result", "success": true, "result": f.states()})
			case "ping":
				err = write(map[string]any{"id": m.body["id"], "type": "pong"})
			default:
				return
			}
			if err != nil {
				return
			}
		case <-changes:
			changes = nil
			state := f.states()[0]
			err = write(map[string]any{"id": subscription, "type": "event", "event": map[string]any{"event_type": "state_changed", "time_fired": time.Now().UTC().Format(time.RFC3339Nano), "data": map[string]any{"entity_id": "sensor.synthetic_air", "new_state": state}}})
			if err != nil {
				return
			}
			f.events.Add(1)
		}
	}
}
func run(ctx context.Context, binary string, hold time.Duration, allSurfaces, connector bool) (err error) {
	root, err := os.MkdirTemp("", "atrium-muse-readings-")
	if err != nil {
		return err
	}
	if err = os.Chmod(root, 0700); err != nil { // #nosec G302 -- private temporary directory requires owner traversal.
		return err
	}
	f := &fixture{root: root, binary: binary, profile: filepath.Join(root, "assistant.yaml"), configPath: filepath.Join(root, "core.yaml"), change: make(chan struct{}), allSurfaces: allSurfaces}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return err
	}
	f.token = hex.EncodeToString(raw)
	ha := httptest.NewTLSServer(http.HandlerFunc(f.handleHA))
	defer ha.Close()
	haCA := filepath.Join(root, "synthetic-ha-ca.pem")
	haToken := filepath.Join(root, "synthetic-ha.token")
	if err = privateWrite(haCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ha.Certificate().Raw})); err != nil {
		return err
	}
	if err = privateWrite(haToken, []byte(f.token)); err != nil {
		return err
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	address := reservation.Addr().String()
	_ = reservation.Close()
	origin := "https://" + address
	dataDir := filepath.Join(root, "data")
	cfg := config.Defaults()
	cfg.Home.Name = "Synthetic readings fixture"
	cfg.Home.Timezone = "UTC"
	cfg.Server.Listen = address
	cfg.Server.PublicURL = origin
	cfg.Storage.DataDir = dataDir
	cfg.Widgets.Weather.Enabled = false
	cfg.IoT = config.IoT{Enabled: true, HomeAssistant: config.HomeAssistant{ID: "synthetic-ha", URL: ha.URL, CAFile: haCA, TokenFile: haToken, Devices: []config.IoTDevice{
		{ID: "synthetic-climate", Name: "Synthetic bedroom climate", Aliases: []string{"Fixture climate"}, RoomID: "synthetic-bedroom", RoomName: "Synthetic bedroom", RoomAliases: []string{"Fixture bedroom"}, Capabilities: []config.IoTCapability{
			{ID: "temperature", Kind: iot.Temperature, EntityID: "sensor.synthetic_air", Reading: &config.IoTReading{Metric: "air_temperature", Label: "Synthetic air temperature", RoomDefault: true}},
			{ID: "humidity", Kind: iot.Humidity, EntityID: "sensor.synthetic_humidity", Reading: &config.IoTReading{Metric: "relative_humidity", RoomDefault: true}}}},
		{ID: "synthetic-tank", Name: "Synthetic aquarium", RoomID: "synthetic-bedroom", RoomName: "Synthetic bedroom", Capabilities: []config.IoTCapability{{ID: "temperature", Kind: iot.Temperature, EntityID: "sensor.synthetic_water", Reading: &config.IoTReading{Metric: "water_temperature"}}}},
		{ID: "synthetic-switch", Name: "Synthetic switch", RoomID: "synthetic-bedroom", RoomName: "Synthetic bedroom", Capabilities: []config.IoTCapability{{ID: "power", Kind: iot.Power, EntityID: "switch.synthetic_power", Reading: &config.IoTReading{Metric: "power"}}}},
	}}}
	if allSurfaces {
		if err = f.configureFull(cfg); err != nil {
			return err
		}
	}
	if err = cfg.Validate(); err != nil {
		return errors.New("synthetic config validation failed")
	}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err = privateWrite(f.configPath, body); err != nil {
		return err
	}
	// init prints an initial admin credential: capture and discard all output.
	if _, err = f.command(ctx, "init", "--config", f.configPath); err != nil {
		return err
	}
	if allSurfaces {
		if err = f.seedFull(ctx, dataDir); err != nil {
			return err
		}
	}
	logFile, err := os.OpenFile(filepath.Join(root, "core-process.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600) // #nosec G304 -- fixed filename inside a newly created private fixture directory.
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, logFile.Close()) }()
	process := exec.Command(f.binary, "serve", "--config", f.configPath) // #nosec G204 -- explicit local test binary and private synthetic config; no shell.
	process.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "TMPDIR=" + os.TempDir()}
	process.Stdout = logFile
	process.Stderr = logFile
	if err = process.Start(); err != nil {
		return errors.New("synthetic Core start failed")
	}
	done := make(chan error, 1)
	go func() { done <- process.Wait() }()
	defer func() {
		_ = process.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = process.Process.Kill()
			<-done
		}
	}()
	// Readiness uses the actual CLI's authenticated HTTPS diagnostic endpoint.
	ready := false
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if _, e := f.command(ctx, "admin", "diag", "--config", f.configPath, "--json"); e == nil {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !ready {
		return errors.New("synthetic Core readiness failed")
	}
	credential := filepath.Join(root, "assistant.token")
	allowed := "synthetic-climate.temperature,synthetic-climate.humidity,synthetic-tank.temperature,synthetic-switch.power"
	if _, err = f.command(ctx, "admin", "integrations", "issue", "--config", f.configPath, "--label", "synthetic Muse readings", "--permissions", "iot.read", "--readings", allowed, "--expires-at", time.Now().Add(2*time.Hour).UTC().Format(time.RFC3339), "--out", credential); err != nil {
		return err
	}
	profile := homemcp.Config{CoreURL: origin, CAFile: filepath.Join(dataDir, "tls", "ca.crt"), TokenFile: credential, RequestTimeoutMS: 5000}
	body, err = yaml.Marshal(profile)
	if err != nil {
		return err
	}
	if err = privateWrite(f.profile, body); err != nil {
		return err
	}
	if err = f.awaitReading(ctx, initialTemperature); err != nil {
		return err
	}
	f.updated.Store(true)
	close(f.change)
	if err = f.awaitReading(ctx, eventTemperature); err != nil {
		return err
	}
	for id, expected := range map[string]any{"synthetic-climate.humidity": float64(0), "synthetic-switch.power": false, "synthetic-tank.temperature": 31.927} {
		row, e := f.reading(ctx, id)
		if e != nil || row["availability"] != "available" || row["value"] != expected {
			return errors.New("synthetic reading normalization failed")
		}
	}
	body, err = f.command(ctx, "readings", "list", "--profile", f.profile, "--room", "Fixture bedroom", "--metric", "air_temperature")
	if err != nil {
		return err
	}
	var catalog struct {
		Readings []struct {
			ReadingID string `json:"reading_id"`
		}
	}
	if json.Unmarshal(body, &catalog) != nil || len(catalog.Readings) != 1 || catalog.Readings[0].ReadingID != "synthetic-climate.temperature" {
		return errors.New("synthetic catalog semantics failed")
	}
	if allSurfaces {
		if err = f.exerciseFull(ctx, profile); err != nil {
			return err
		}
	}
	traceBaseline, err := authenticatedReadCount(dataDir)
	if err != nil {
		return err
	}
	traceCount := traceBaseline
	var connectorState *connectorReceipt
	stopConnector := func() {}
	if connector {
		info, stop, e := f.startConnector(ctx, hold, profile)
		if e != nil {
			return e
		}
		defer stop()
		connectorState, stopConnector = &info, stop
	}
	receipt := func(state string) map[string]any {
		out := map[string]any{"schema": 1, "state": state, "synthetic_only": true, "profile": f.profile, "core_url": origin, "root": root, "expected_temperature": eventTemperature, "initial_temperature": initialTemperature, "provider_connections": f.connections.Load(), "provider_events_sent": f.events.Load(), "cli_commands": f.commands.Load(), "permissions": []string{"iot.read"}, "control_enabled": allSurfaces, "all_surfaces_passed": f.fullPassed, "synthetic_control_calls": f.serviceCalls.Load(), "models_configured": false, "held_seconds": hold.Seconds(), "pid": process.Process.Pid, "authenticated_read_trace_count": traceCount, "self_test_trace_baseline": traceBaseline}
		if state == "ready" && connectorState != nil {
			out["connector"] = connectorState
		}
		return out
	}
	writeReceipt := func(state string) error {
		b, e := json.MarshalIndent(receipt(state), "", "  ")
		if e != nil {
			return e
		}
		if e = privateWrite(filepath.Join(root, "receipt.json"), b); e != nil {
			return e
		}
		_, e = fmt.Fprintln(os.Stdout, string(b))
		return e
	}
	if err = writeReceipt("ready"); err != nil {
		return err
	}
	if hold > 0 {
		timer := time.NewTimer(hold)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	stopConnector()
	traceCount, err = authenticatedReadCount(dataDir)
	if err != nil {
		return err
	}
	if err = writeReceipt("self_test_passed"); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "authenticated_read_trace_count="+strconv.Itoa(traceCount))
	return nil
}

// Logs stay private; only bounded counting of the fixed authenticated event is exposed.
func authenticatedReadCount(dataDir string) (count int, err error) {
	root, err := os.OpenRoot(filepath.Join(dataDir, "logs"))
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, walkErr error) (err error) {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		file, err := root.Open(path)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, file.Close()) }()
		decoder := json.NewDecoder(io.LimitReader(file, 8<<20))
		for {
			var row map[string]any
			if err = decoder.Decode(&row); errors.Is(err, io.EOF) {
				return nil
			} else if err != nil {
				return err
			}
			if row["event"] == "integration.request" && row["permission"] == "iot.read" {
				count++
			}
		}
	})
	return count, err
}
