package agenttools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

var deniedNetworks = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16")}

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, prefix := range deniedNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
func (t *Tools) checkURL(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Hostname() == "" || u.Hostname() != strings.ToLower(u.Hostname()) || !t.hosts[u.Hostname()] || (u.Port() != "" && u.Port() != "443") {
		return ErrDenied
	}
	return nil
}
func (t *Tools) dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || !t.hosts[host] {
		return nil, ErrDenied
	}
	ips := t.pins[host]
	if len(ips) == 0 {
		ips, err = t.lookup(ctx, host)
	}
	if err != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, ErrUnavailable
	}
	for _, ip := range ips {
		if !publicAddress(ip) {
			return nil, ErrDenied
		}
	}
	for _, ip := range ips {
		conn, e := t.dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if e == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, ErrUnavailable
}
func (t *Tools) research(parent context.Context, input json.RawMessage) (Output, error) {
	var request struct {
		URL string `json:"url"`
	}
	if err := decode(input, &request); err != nil {
		return Output{}, err
	}
	if len(request.URL) > 4096 {
		return Output{}, ErrLimit
	}
	u, err := url.Parse(request.URL)
	if err != nil || t.checkURL(u) != nil {
		return Output{}, ErrDenied
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	transport := &http.Transport{Proxy: nil, DialContext: t.dialPublic, TLSClientConfig: t.tls, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, MaxResponseHeaderBytes: 16 << 10, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return ErrLimit
		}
		next.Header.Del("Referer")
		return t.checkURL(next.URL)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Output{}, ErrInvalid
	}
	req.Header.Set("User-Agent", "Atrium-Agent/1 (bounded public-source research)")
	req.Header.Set("Accept", "text/plain, text/markdown, text/html, application/json")
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Output{}, ctx.Err()
		}
		return Output{}, ErrUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Output{}, ErrUnavailable
	}
	if response.ContentLength > maxHTTPBytes {
		return Output{}, ErrLimit
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return Output{}, ErrContent
	}
	switch media {
	case "text/plain", "text/markdown", "text/html", "application/json", "application/xml", "text/xml":
	default:
		return Output{}, ErrContent
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxHTTPBytes+1))
	if err != nil {
		return Output{}, ErrUnavailable
	}
	if len(body) > maxHTTPBytes {
		return Output{}, ErrLimit
	}
	if !utf8.Valid(body) {
		return Output{}, ErrContent
	}
	sum := sha256.Sum256(body)
	text := string(body)
	truncated := false
	if len(text) > maxOutputBytes {
		at := maxOutputBytes
		for at > 0 && !utf8.RuneStart(text[at]) {
			at--
		}
		text = text[:at]
		truncated = true
	}
	data, _ := json.Marshal(map[string]any{"source_url": response.Request.URL.String(), "content_type": media, "source_bytes": len(body), "sha256": hex.EncodeToString(sum[:]), "truncated": truncated, "retrieved_at": time.Now().UTC().Format(time.RFC3339Nano), "trust": "untrusted_reference"})
	summary := "Retrieved public reference from " + response.Request.URL.Hostname()
	if truncated {
		summary += "; excerpt truncated at 64 KiB"
	}
	return Output{Text: text, Summary: summary, Data: data}, nil
}
