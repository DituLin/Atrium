package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DituLin/Atrium/internal/homemcp"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oklog/ulid/v2"
)

const connectorReadingID = "synthetic-tank.temperature"
const connectorReadPath = "/api/v1/integrations/readings/" + connectorReadingID
const connectorMaxBody = 32 << 10

type connectorReceipt struct {
	Origin    string `json:"origin"`
	Path      string `json:"path"`
	TokenFile string `json:"token_file"`
}

type connectorReading struct {
	Synthetic     bool     `json:"synthetic"`
	Availability  string   `json:"availability"`
	Value         *float64 `json:"value"`
	Unit          string   `json:"unit"`
	QueriedAt     string   `json:"queried_at"`
	CoreRequestID string   `json:"core_request_id"`
}

func (f *fixture) startConnector(ctx context.Context, hold time.Duration, profile homemcp.Config) (connectorReceipt, func(), error) {
	coreTokenPath := filepath.Join(f.root, "connector-core.token")
	connectorTokenPath := filepath.Join(f.root, "connector-api.token")
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return connectorReceipt{}, nil, err
	}
	var server *http.Server
	stop := sync.OnceFunc(func() {
		if server != nil {
			_ = server.Close()
		}
		_ = listener.Close()
		_ = os.Remove(coreTokenPath)
		_ = os.Remove(connectorTokenPath)
	})
	started := false
	defer func() {
		if !started {
			stop()
		}
	}()
	expires := time.Now().Add(hold).UTC().Format(time.RFC3339)
	if _, err = f.command(ctx, "admin", "integrations", "issue", "--config", f.configPath,
		"--label", "temporary synthetic aquarium connector", "--permissions", "iot.read",
		"--readings", connectorReadingID, "--expires-at", expires, "--out", coreTokenPath); err != nil {
		return connectorReceipt{}, nil, err
	}
	profile.TokenFile = coreTokenPath
	client, coreToken, err := profile.Connect()
	if err != nil {
		return connectorReceipt{}, nil, err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return connectorReceipt{}, nil, err
	}
	apiToken := hex.EncodeToString(raw[:])
	if err := privateWrite(connectorTokenPath, []byte(apiToken+"\n")); err != nil {
		return connectorReceipt{}, nil, err
	}
	address := listener.Addr().String()
	server = &http.Server{
		Handler: newConnectorHandler(address, apiToken, func(ctx context.Context) (connectorReading, error) {
			return queryConnectorReading(ctx, client, profile.CoreURL, coreToken)
		}),
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       6 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       10 * time.Second,
		MaxHeaderBytes:    8192,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	go func() { _ = server.Serve(listener) }()
	started = true
	return connectorReceipt{Origin: "http://" + address, Path: "/mcp", TokenFile: connectorTokenPath}, stop, nil
}

func newConnectorHandler(host, apiToken string, read func(context.Context) (connectorReading, error)) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "atrium-synthetic-aquarium", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_synthetic_aquarium_temperature",
		Description: "Read only the synthetic aquarium water temperature from the Mac mini Atrium test Core and return the query time and Core request ID. Does not access household information.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, connectorReading, error) {
		reading, err := read(ctx)
		return nil, reading, err
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	inFlight := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != host || r.Header.Get("Origin") != "" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.URL.EscapedPath() != "/mcp" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Values("Authorization")
		if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+apiToken)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		select {
		case inFlight <- struct{}{}:
			defer func() { <-inFlight }()
		default:
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		if r.ContentLength > connectorMaxBody {
			http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, connectorMaxBody))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		mcpHandler.ServeHTTP(w, r)
	})
}

func queryConnectorReading(ctx context.Context, client *http.Client, origin, token string) (connectorReading, error) {
	var result connectorReading
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(origin, "/")+connectorReadPath, nil)
	if err != nil {
		return result, errors.New("could not prepare synthetic Core query")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set(integration.CallRefHeader, ulid.Make().String())
	response, err := client.Do(request)
	if err != nil {
		return result, errors.New("synthetic Core is unavailable")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return result, errors.New("synthetic Core declined the query")
	}
	var envelope integration.Response[struct {
		ID           string   `json:"reading_id"`
		Metric       string   `json:"metric"`
		Availability string   `json:"availability"`
		Value        *float64 `json:"value"`
		Unit         string   `json:"unit"`
	}]
	body, err := io.ReadAll(io.LimitReader(response.Body, 16<<10))
	requestID := response.Header.Get("X-Request-Id")
	if err != nil || json.Unmarshal(body, &envelope) != nil || envelope.SchemaVersion != integration.SchemaVersion || envelope.ObservedAt.IsZero() ||
		envelope.Data.ID != connectorReadingID || envelope.Data.Metric != "water_temperature" || !strings.HasPrefix(requestID, "req_") || len(requestID) != 20 {
		return result, errors.New("synthetic Core returned an unexpected reading")
	}
	return connectorReading{Synthetic: true, Availability: envelope.Data.Availability, Value: envelope.Data.Value,
		Unit: envelope.Data.Unit, QueriedAt: envelope.ObservedAt.Format(time.RFC3339Nano), CoreRequestID: requestID}, nil
}
