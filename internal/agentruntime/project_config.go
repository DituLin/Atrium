package agentruntime

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentproject"
)

type ProjectSource struct {
	ID    string   `json:"id"`
	Paths []string `json:"paths"`
}

// Credentials never become task input, model context or public API data.
type ProjectCompanionCredentials struct {
	CompanionID string `json:"companion_id"`
	ProjectID   string `json:"project_id"`
	Token       string `json:"token"`
}

func (c Config) ProjectScopeSpecs() ([]agentcore.ProjectScopeSpec, error) {
	if len(c.ProjectSources) > 1 {
		return nil, errors.New("project_configuration_invalid")
	}
	specs := make([]agentcore.ProjectScopeSpec, 0, len(c.ProjectSources))
	for _, source := range c.ProjectSources {
		selection, err := agentproject.NewSelection(source.Paths)
		if err != nil {
			return nil, errors.New("project_configuration_invalid")
		}
		spec, err := agentcore.NormalizeProjectScopeSpec(agentcore.ProjectScopeSpec{ID: source.ID, Profile: agentproject.Profile, SelectionDigest: selection.Digest})
		if err != nil {
			return nil, errors.New("project_configuration_invalid")
		}
		specs = append(specs, spec)
	}
	return specs, nil
}
func (c Config) ReadProjectCompanion() (ProjectCompanionCredentials, error) {
	var out ProjectCompanionCredentials
	invalid := errors.New("project_companion_credentials_invalid")
	if !filepath.IsAbs(c.ProjectCompanionFile) {
		return out, invalid
	}
	info, err := os.Lstat(c.ProjectCompanionFile)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 4096 {
		return out, invalid
	}
	f, err := os.OpenFile(c.ProjectCompanionFile, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return out, invalid
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(info, after) || after.Mode().Perm() != 0600 {
		return out, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 {
		return out, invalid
	}
	// This flat secret document rejects duplicate keys, nulls and extra fields.
	d := json.NewDecoder(bytes.NewReader(raw))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return out, invalid
	}
	fields := map[string]string{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return out, invalid
		}
		name, ok := key.(string)
		if !ok {
			return out, invalid
		}
		if _, exists := fields[name]; exists {
			return out, invalid
		}
		value, err := d.Token()
		if err != nil {
			return out, invalid
		}
		text, ok := value.(string)
		if !ok {
			return out, invalid
		}
		fields[name] = text
	}
	last, err := d.Token()
	if err != nil || last != json.Delim('}') || d.Decode(new(any)) != io.EOF || len(fields) != 3 {
		return out, invalid
	}
	out = ProjectCompanionCredentials{CompanionID: fields["companion_id"], ProjectID: fields["project_id"], Token: fields["token"]}
	if !agentproject.ValidID(out.CompanionID) || !agentproject.ValidID(out.ProjectID) || !agentproject.ValidDigest(out.Token) {
		return ProjectCompanionCredentials{}, invalid
	}
	if decoded, err := hex.DecodeString(out.Token); err != nil || len(decoded) != 32 {
		return ProjectCompanionCredentials{}, invalid
	}
	return out, nil
}
func (c *Config) validateProjects() error {
	specs, err := c.ProjectScopeSpecs()
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		if c.ProjectCompanionFile != "" || c.ProjectListen != "" {
			return errors.New("project_configuration_invalid")
		}
		c.ProjectPolicy = ""
		return nil
	}
	for _, address := range []string{c.Listen, c.ProjectListen} {
		host, port, listenErr := net.SplitHostPort(address)
		number, portErr := strconv.Atoi(port)
		if listenErr != nil || host != "127.0.0.1" || portErr != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
			return errors.New("project_requires_ipv4_loopback")
		}
	}
	if c.ProjectListen == c.Listen {
		return errors.New("project_requires_distinct_listener")
	}
	peer, err := c.ReadProjectCompanion()
	if err != nil {
		return err
	}
	if peer.ProjectID != specs[0].ID {
		return errors.New("project_configuration_invalid")
	}
	// Include peer rotation without retaining its raw secret in capability metadata.
	b, _ := json.Marshal(struct {
		Specs                    []agentcore.ProjectScopeSpec
		PeerID, CredentialDigest string
	}{specs, peer.CompanionID, digest(peer.Token)})
	c.ProjectPolicy = digest(string(b))
	return nil
}
