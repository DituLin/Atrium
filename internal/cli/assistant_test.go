package cli_test

import (
	"crypto/tls"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func assistantProfile(t *testing.T, handler http.Handler) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	token := filepath.Join(dir, "service.token")
	profile := filepath.Join(dir, "assistant.yaml")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
	require.NoError(t, os.WriteFile(token, []byte("atr_int_"+testSecret+"\n"), 0600))
	require.NoError(t, os.WriteFile(profile, []byte(fmt.Sprintf("core_url: %q\nca_file: %q\ntoken_file: %q\n", srv.URL, ca, token)), 0600))
	return profile
}

func TestAssistantReadingsContract(t *testing.T) {
	p := assistantProfile(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/integrations/readings" || r.URL.Query().Get("room") != "卧室" || r.URL.Query().Get("metric") != "air_temperature" || r.Header.Get("Authorization") != "Bearer atr_int_"+testSecret {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Request-Id", "synthetic-receipt-1")
		fmt.Fprint(w, `{"schema_version":"1","data":{"readings":[{"reading_id":"room_meter.temperature","room_default":true}]}}`)
	}))
	out, err := run(t, "readings", "list", "--profile", p, "--room", "卧室", "--metric", "air_temperature", "--json")
	require.NoError(t, err)
	require.JSONEq(t, `{"schema_version":1,"core_request_id":"synthetic-receipt-1","readings":[{"reading_id":"room_meter.temperature","room_default":true}]}`, out)
}

func TestAssistantScopeAndDestinations(t *testing.T) {
	p := assistantProfile(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/integrations/readings/room_meter.temperature" {
			http.Redirect(w, r, "/api/v1/admin/integrations", http.StatusTemporaryRedirect)
			return
		}
		t.Errorf("unexpected request to %q", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	_, err := run(t, "readings", "get", "../../admin/integrations", "--profile", p)
	require.Error(t, err)
	out, err := run(t, "readings", "get", "room_meter.temperature", "--profile", p)
	require.Error(t, err)
	require.Empty(t, out)
}
