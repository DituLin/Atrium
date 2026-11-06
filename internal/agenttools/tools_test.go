package agenttools

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDocumentExtractRealSourcesAndRejectPathInjection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	require.NoError(t, os.WriteFile(path, []byte("# Synthetic project\n- [ ] Review backup\n"), 0600))
	tools, e := New(Config{Sources: map[string]string{"notes": path}})
	require.NoError(t, e)
	out, e := tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"notes"}`))
	require.NoError(t, e)
	require.Contains(t, out.Text, "Review backup")
	require.Contains(t, string(out.Data), "sha256")
	for _, raw := range []string{`{"source_id":"../notes"}`, `{"source_id":"notes","path":"/etc/passwd"}`, `{"source_id":"missing"}`} {
		_, e = tools.Run(context.Background(), "document.extract", json.RawMessage(raw))
		require.Error(t, e)
	}
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink("/etc/passwd", path))
	_, e = tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"notes"}`))
	require.Error(t, e)
}
func TestDocumentReusesRealOfficeParsers(t *testing.T) {
	fixtures := map[string]string{"word": "../../testdata/archive/e01.docx", "sheet": "../../testdata/archive/e02.xlsx"}
	for id, relative := range fixtures {
		path, e := filepath.Abs(relative)
		require.NoError(t, e)
		_, e = os.Stat(path)
		if os.IsNotExist(e) {
			t.Fatal("required synthetic fixture missing")
		}
		tools, e := New(Config{Sources: map[string]string{id: path}})
		require.NoError(t, e)
		raw, _ := json.Marshal(map[string]string{"source_id": id})
		out, e := tools.Run(context.Background(), "document.extract", raw)
		require.NoError(t, e)
		require.NotEmpty(t, out.Text)
		require.Contains(t, string(out.Data), "parser_version")
	}
}
func TestResearchHTTPSIntegrationAndRedirectPolicy(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://evil.example/private", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("# Verified public documentation"))
	}))
	defer server.Close()
	tools, e := New(Config{ResearchHosts: []string{"docs.example"}})
	require.NoError(t, e)
	tools.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	tools.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	tools.tls = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tools.tls.ServerName = server.Certificate().DNSNames[0]
	out, e := tools.Run(context.Background(), "research.fetch", json.RawMessage(`{"url":"https://docs.example/reference"}`))
	require.NoError(t, e)
	require.Contains(t, out.Text, "Verified public documentation")
	require.Contains(t, string(out.Data), "sha256")
	_, e = tools.Run(context.Background(), "research.fetch", json.RawMessage(`{"url":"https://docs.example/redirect"}`))
	require.Error(t, e)
}
func TestResearchRejectsPrivateDNSAndUnsafeURLs(t *testing.T) {
	tools, e := New(Config{ResearchHosts: []string{"docs.example"}})
	require.NoError(t, e)
	tools.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	for _, raw := range []string{`{"url":"https://docs.example/private"}`, `{"url":"http://docs.example/plain"}`, `{"url":"https://docs.example:8443/"}`, `{"url":"https://user:secret@docs.example/"}`, `{"url":"https://other.example/"}`} {
		_, e = tools.Run(context.Background(), "research.fetch", json.RawMessage(raw))
		require.Error(t, e)
	}
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "100.64.0.1", "169.254.169.254", "192.168.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "64:ff9b::a00:1", "2002:7f00:1::"} {
		require.False(t, publicAddress(netip.MustParseAddr(address)), address)
	}
	require.True(t, publicAddress(netip.MustParseAddr("1.1.1.1")))
	require.True(t, publicAddress(netip.MustParseAddr("2606:4700:4700::1111")))
}
func TestSourceAndRequestLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.txt")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("x", maxSourceBytes+1)), 0600))
	tools, e := New(Config{Sources: map[string]string{"large": path}})
	require.NoError(t, e)
	_, e = tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"large"}`))
	require.Error(t, e)
	_, e = New(Config{ResearchHosts: []string{"*.example.com"}})
	require.Error(t, e)
}

func TestResearchBoundsDecompressionAndRedirects(t *testing.T) {
	var requests int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/gzip":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write([]byte(strings.Repeat("x", maxHTTPBytes+1)))
			_ = gz.Close()
		case "/loop":
			http.Redirect(w, r, "https://docs.example/loop", http.StatusFound)
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0, 1, 2})
		default:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("文", maxOutputBytes)))
		}
	}))
	defer server.Close()
	tools, e := New(Config{ResearchHosts: []string{"docs.example"}})
	require.NoError(t, e)
	tools.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	tools.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	tools.tls = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tools.tls.ServerName = server.Certificate().DNSNames[0]
	for _, path := range []string{"gzip", "loop", "binary"} {
		raw, _ := json.Marshal(map[string]string{"url": "https://docs.example/" + path})
		_, e = tools.Run(context.Background(), "research.fetch", raw)
		require.Error(t, e)
	}
	require.LessOrEqual(t, requests, 6)
	out, e := tools.Run(context.Background(), "research.fetch", json.RawMessage(`{"url":"https://docs.example/text"}`))
	require.NoError(t, e)
	require.LessOrEqual(t, len(out.Text), maxOutputBytes)
	require.True(t, utf8.ValidString(out.Text))
	require.Contains(t, string(out.Data), `"truncated":true`)
	tools.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	_, e = tools.Run(context.Background(), "research.fetch", json.RawMessage(`{"url":"https://docs.example/text"}`))
	require.Error(t, e)
}
func TestCSVExtractionAndCorruptOfficeRejection(t *testing.T) {
	dir := t.TempDir()
	csv := filepath.Join(dir, "table.csv")
	bad := filepath.Join(dir, "bad.docx")
	require.NoError(t, os.WriteFile(csv, []byte("name,amount\nSynthetic,12.50\n"), 0600))
	require.NoError(t, os.WriteFile(bad, []byte("PK\\x03\\x04malformed"), 0600))
	tools, e := New(Config{Sources: map[string]string{"table": csv, "bad": bad}})
	require.NoError(t, e)
	out, e := tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"table"}`))
	require.NoError(t, e)
	require.Contains(t, out.Text, "12.50")
	require.Contains(t, string(out.Data), `"record":2`)
	_, e = tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"bad"}`))
	require.Error(t, e)
}
func TestLivePublicGitHubResearch(t *testing.T) {
	if os.Getenv("ATRIUM_AGENT_LIVE_RESEARCH") != "1" {
		t.Skip("explicit public network verification")
	}
	cfg := Config{ResearchHosts: []string{"raw.githubusercontent.com"}}
	if pin := os.Getenv("ATRIUM_AGENT_LIVE_RESEARCH_IP"); pin != "" {
		cfg.ResearchIPs = map[string][]string{"raw.githubusercontent.com": {pin}}
	}
	tools, e := New(cfg)
	require.NoError(t, e)
	out, e := tools.Run(context.Background(), "research.fetch", json.RawMessage(`{"url":"https://raw.githubusercontent.com/modelcontextprotocol/go-sdk/main/README.md"}`))
	require.NoError(t, e)
	require.Contains(t, out.Text, "Model Context Protocol")
	require.Contains(t, string(out.Data), `"truncated":false`)
}

func TestOperatorPinsMustBePublicAndAllowlisted(t *testing.T) {
	for _, pins := range []map[string][]string{{"docs.example": {"127.0.0.1"}}, {"other.example": {"1.1.1.1"}}, {"docs.example": {}}, {"docs.example": {"not-an-ip"}}} {
		_, e := New(Config{ResearchHosts: []string{"docs.example"}, ResearchIPs: pins})
		require.Error(t, e)
	}
	tools, e := New(Config{ResearchHosts: []string{"docs.example"}, ResearchIPs: map[string][]string{"docs.example": {"1.1.1.1"}}})
	require.NoError(t, e)
	tools.lookup = func(context.Context, string) ([]netip.Addr, error) {
		t.Fatal("pinned host must not invoke intercepted DNS")
		return nil, nil
	}
	called := false
	tools.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		called = true
		require.Equal(t, "1.1.1.1:443", address)
		return nil, ErrUnavailable
	}
	_, e = tools.Run(context.Background(), "research.fetch", json.RawMessage(`{"url":"https://docs.example/reference"}`))
	require.Error(t, e)
	require.True(t, called)
}

func TestLiveNativePDFExtraction(t *testing.T) {
	helper := os.Getenv("ATRIUM_AGENT_TEST_NATIVE_PARSER")
	if helper == "" {
		t.Skip("explicit native helper integration")
	}
	source, e := filepath.Abs("../../adapters/macos-archive-parser/evidence/geometry.pdf")
	require.NoError(t, e)
	tools, e := New(Config{Sources: map[string]string{"synthetic-pdf": source}, NativeParserPath: helper})
	require.NoError(t, e)
	out, e := tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"synthetic-pdf"}`))
	require.NoError(t, e)
	require.Contains(t, out.Summary, "pdf")
	require.Contains(t, out.Text, "requires review")
	require.Contains(t, string(out.Data), `"parser_version":"archive-native/1/`)
	require.Greater(t, len(out.Text), len("# Extracted document: synthetic-pdf\n\n"))
}
func TestPartialDocumentCoverageRemainsExplicit(t *testing.T) {
	source, e := filepath.Abs("../../testdata/archive/partial.docx")
	require.NoError(t, e)
	tools, e := New(Config{Sources: map[string]string{"partial": source}})
	require.NoError(t, e)
	out, e := tools.Run(context.Background(), "document.extract", json.RawMessage(`{"source_id":"partial"}`))
	require.NoError(t, e)
	require.Contains(t, out.Summary, "partial")
	require.Contains(t, string(out.Data), `"complete":false`)
	require.Contains(t, string(out.Data), "external_relationship")
}
