// Package agenttools implements bounded capabilities with operator-owned sources
// and network destinations. Task data never selects a local path or executable.
package agenttools

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	maxSourceBytes   = 8 << 20
	maxOutputBytes   = 64 << 10
	maxMetadataBytes = 128 << 10
	maxHTTPBytes     = 1 << 20
)

var (
	ErrInvalid     = errors.New("invalid tool input")
	ErrDenied      = errors.New("tool access denied")
	ErrUnavailable = errors.New("tool unavailable")
	ErrLimit       = errors.New("tool resource limit exceeded")
	ErrContent     = errors.New("unsupported or invalid document")
)

type Config struct {
	ResearchIPs      map[string][]string `json:"research_ips,omitempty"`
	Sources          map[string]string   `json:"sources"`
	ResearchHosts    []string            `json:"research_hosts"`
	NativeParserPath string              `json:"native_parser_path,omitempty"`
}
type Output struct {
	Text    string          `json:"text"`
	Summary string          `json:"summary"`
	Data    json.RawMessage `json:"data"`
}
type Tools struct {
	config Config
	pins   map[string][]netip.Addr
	hosts  map[string]bool
	lookup func(context.Context, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
	tls    *tls.Config
}

var sourceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
var hostName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$`)

func New(config Config) (*Tools, error) {
	if len(config.Sources) > 64 || len(config.ResearchHosts) > 32 {
		return nil, ErrInvalid
	}
	copyConfig := Config{Sources: map[string]string{}, ResearchHosts: append([]string(nil), config.ResearchHosts...), NativeParserPath: config.NativeParserPath}
	for id, path := range config.Sources {
		if !sourceID.MatchString(id) || !filepath.IsAbs(path) {
			return nil, ErrInvalid
		}
		copyConfig.Sources[id] = path
	}
	if config.NativeParserPath != "" && !filepath.IsAbs(config.NativeParserPath) {
		return nil, ErrInvalid
	}
	hosts := map[string]bool{}
	for _, host := range config.ResearchHosts {
		if host != strings.ToLower(host) || len(host) > 253 || !hostName.MatchString(host) || net.ParseIP(host) != nil {
			return nil, ErrInvalid
		}
		hosts[host] = true
	}
	pins := map[string][]netip.Addr{}
	for host, values := range config.ResearchIPs {
		if !hosts[host] || len(values) < 1 || len(values) > 8 {
			return nil, ErrInvalid
		}
		for _, value := range values {
			ip, e := netip.ParseAddr(value)
			if e != nil || !publicAddress(ip) {
				return nil, ErrInvalid
			}
			pins[host] = append(pins[host], ip)
		}
	}
	return &Tools{config: copyConfig, hosts: hosts, pins: pins, lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}, dial: (&net.Dialer{}).DialContext}, nil
}
func decode(raw json.RawMessage, value any) error {
	if len(raw) > 8192 {
		return ErrLimit
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(value) != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}
func (t *Tools) Run(ctx context.Context, kind string, input json.RawMessage) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	switch kind {
	case "research.fetch":
		return t.research(ctx, input)
	case "document.extract":
		return t.document(ctx, input)
	default:
		return Output{}, ErrInvalid
	}
}
