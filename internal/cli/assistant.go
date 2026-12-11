package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/homemcp"
	"github.com/DituLin/Atrium/internal/integration"
	"github.com/spf13/cobra"
)

const assistantPrefix = "/api/v1/integrations/"

var assistantID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,256}$`)
var assistantRequestID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type assistantFlags struct{ profile string }

func (f assistantFlags) connect() (*Client, error) {
	profile := f.profile
	if profile == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, errors.New("cannot locate the Atrium assistant profile")
		}
		profile = filepath.Join(home, ".config", "atrium", "assistant.yaml")
	}
	if !filepath.IsAbs(profile) {
		return nil, errors.New("assistant profile path must be absolute")
	}
	config, err := homemcp.LoadConfig(profile)
	if err != nil {
		return nil, fmt.Errorf("assistant profile: %w", err)
	}
	u, err := url.Parse(config.CoreURL)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, errors.New("assistant Core must use an HTTPS loopback IP")
	}
	if !filepath.IsAbs(config.CAFile) || !filepath.IsAbs(config.TokenFile) {
		return nil, errors.New("assistant credential and CA paths must be absolute")
	}
	client, token, err := config.Connect()
	if err != nil {
		return nil, err
	}
	if !auth.ValidToken(token, auth.IntegrationPrefix) {
		return nil, errors.New("assistant profile requires a scoped integration credential")
	}
	return &Client{baseURL: strings.TrimSuffix(config.CoreURL, "/"), token: token, http: client}, nil
}

func (f assistantFlags) request(cmd *cobra.Command, method, path string, values url.Values, body any) error {
	client, err := f.connect()
	if err != nil {
		return err
	}
	defer client.http.CloseIdleConnections()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	endpoint := client.baseURL + assistantPrefix + path
	if query := values.Encode(); query != "" {
		endpoint += "?" + query
	}
	req, err := http.NewRequestWithContext(cmd.Context(), method, endpoint, reader)
	if err != nil {
		return errors.New("invalid assistant request")
	}
	req.Header.Set("Authorization", "Bearer "+client.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.http.Do(req)
	if err != nil {
		return errors.New("could not securely reach Atrium Core")
	}
	defer func() { _ = resp.Body.Close() }()
	const maxSize = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(raw) > maxSize {
		return errors.New("response from Atrium exceeded its limit or could not be read")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		var problem struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.Unmarshal(raw, &problem)
		if assistantID.MatchString(problem.Error.Code) {
			return fmt.Errorf("request to Atrium failed (%d %s)", resp.StatusCode, problem.Error.Code)
		}
		return fmt.Errorf("request to Atrium failed (%d)", resp.StatusCode)
	}
	var envelope integration.Response[map[string]json.RawMessage]
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.SchemaVersion != integration.SchemaVersion || envelope.Data == nil {
		return errors.New("unrecognized Atrium response")
	}
	envelope.Data["schema_version"] = json.RawMessage("1")
	if !envelope.ObservedAt.IsZero() {
		envelope.Data["queried_at"], _ = json.Marshal(envelope.ObservedAt)
	}
	if id := resp.Header.Get("X-Request-Id"); assistantRequestID.MatchString(id) {
		envelope.Data["core_request_id"], _ = json.Marshal(id)
	}
	return printJSON(cmd.OutOrStdout(), envelope.Data)
}

// These read-only commands encode only named filters and exact resource IDs.
func (f *assistantFlags) read(use, description, endpoint string, id bool, filters ...string) *cobra.Command {
	args := cobra.NoArgs
	if id {
		args = cobra.ExactArgs(1)
	}
	cmd := &cobra.Command{Use: use, Short: description, Args: args}
	values := make([]string, len(filters))
	for i, key := range filters {
		flag := strings.ReplaceAll(key, "_", "-")
		if key == "member_id" {
			flag = "member"
		}
		cmd.Flags().StringVar(&values[i], flag, "", "filter by "+flag)
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		path := endpoint
		if id {
			if !assistantID.MatchString(args[0]) {
				return errors.New("invalid resource ID")
			}
			path = strings.ReplaceAll(path, "{id}", url.PathEscape(args[0]))
		}
		query := url.Values{}
		for i, key := range filters {
			if values[i] != "" {
				query.Set(key, values[i])
			}
		}
		return f.request(cmd, http.MethodGet, path, query, nil)
	}
	return cmd
}

func newAssistantCommands() []*cobra.Command {
	group := func(use, desc string) (*cobra.Command, *assistantFlags) {
		flags := &assistantFlags{}
		cmd := &cobra.Command{Use: use, Short: desc}
		cmd.PersistentFlags().StringVar(&flags.profile, "profile", "", "absolute assistant profile path (default ~/.config/atrium/assistant.yaml)")
		// JSON is the default so a command pasted without the switch still has a stable output format.
		cmd.PersistentFlags().Bool("json", true, "emit the machine-readable JSON result")
		return cmd, flags
	}
	readings, r := group("readings", "Discover and read authorized home observations")
	readings.AddCommand(r.read("list", "List authorized readings", "readings", false, "room", "device", "metric"),
		r.read("get <reading-id>", "Read the latest saved observation", "readings/{id}", true))
	members, m := group("members", "Find authorized record owners")
	members.AddCommand(m.read("list", "Find members by ID or display name", "members", false, "query"))
	feedings, f := group("feedings", "Read scoped feeding records and totals")
	feedings.AddCommand(f.read("list", "List feeding events by occurrence time", "feedings", false, "member_id", "date", "kind", "order", "limit", "cursor"),
		f.read("summary", "Summarize recorded amounts in a household day", "feedings/summary", false, "member_id", "date", "kind"))
	archives, a := group("archives", "Search for authorized member archives and evidence")
	archives.AddCommand(a.read("search", "Search archive summaries", "assistant-archives/search", false, "member_id", "query", "date_from", "date_to", "domain", "document_type", "limit", "cursor"),
		a.read("evidence <document-id>", "Read a bounded evidence page", "assistant-archives/documents/{id}/evidence", true, "member_id", "limit", "cursor"))
	actions, ac := group("actions", "Discover and invoke authorized device actions")
	actions.AddCommand(ac.read("list", "List granted actions and their parameter requirements", "actions", false, "device", "room"),
		ac.read("status <operation-id>", "Read an existing operation receipt", "actions/operations/{id}", true), ac.runAction())
	return []*cobra.Command{readings, members, feedings, archives, actions}
}

func (f *assistantFlags) runAction() *cobra.Command {
	var value, requestID string
	cmd := &cobra.Command{Use: "run <action-id>", Short: "Request one explicit device state", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&value, "value", "", "true, false, or a whole number from the action contract")
	cmd.Flags().StringVar(&requestID, "request-id", "", "stable request ID; use the same ID on a retry")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !assistantID.MatchString(args[0]) || !assistantRequestID.MatchString(requestID) {
			return errors.New("valid action ID and --request-id are required")
		}
		var state any
		switch value {
		case "true", "false":
			state = value == "true"
		default:
			n, err := strconv.Atoi(value)
			if err != nil {
				return errors.New("--value must be true, false, or an integer")
			}
			state = n
		}
		return f.request(cmd, http.MethodPost, "actions/"+url.PathEscape(args[0]), nil, map[string]any{"request_id": requestID, "value": state})
	}
	return cmd
}
