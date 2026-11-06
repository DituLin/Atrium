package agentdevelopment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var repoID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var contentHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
var pathPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
var deviceName = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\..*)?$`)
var protectedComponents = map[string]bool{".git": true, ".github": true, ".gitlab": true, ".circleci": true, ".buildkite": true, ".husky": true, ".vscode": true, ".idea": true, "deploy": true, "deployment": true, "release": true, "releases": true, "secrets": true, "credentials": true, "node_modules": true, "vendor": true, "permissions": true, "policies": true}
var protectedNames = map[string]bool{"agents.md": true, "claude.md": true, "skill.md": true, "package.json": true, "package-lock.json": true, "npm-shrinkwrap.json": true, "pnpm-lock.yaml": true, "pnpm-workspace.yaml": true, "yarn.lock": true, "bun.lock": true, "bun.lockb": true, "go.mod": true, "go.sum": true, "cargo.toml": true, "cargo.lock": true, "pyproject.toml": true, "poetry.lock": true, "uv.lock": true, "pipfile": true, "pipfile.lock": true, "gemfile": true, "gemfile.lock": true, "composer.json": true, "composer.lock": true, "pom.xml": true, "build.gradle": true, "build.gradle.kts": true, "gradlew": true, "makefile": true, "gnumakefile": true, "cmakelists.txt": true, "dockerfile": true, "jenkinsfile": true, "azure-pipelines.yml": true, "azure-pipelines.yaml": true, "credentials.json": true, "secrets.json": true, "auth.json": true, "token.json": true, ".gitlab-ci.yml": true}
var protectedSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".tfvars", ".lock", ".sh", ".command", ".ps1", ".bat", ".cmd", ".exe", ".dll", ".so", ".dylib", ".png", ".jpg", ".jpeg", ".pdf", ".zip", ".tar", ".gz"}

func validatePath(path string) error {
	if len(path) == 0 || len(path) > 240 || strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\\\x00\r\n") {
		return ErrPath
	}
	parts := strings.Split(path, "/")
	for _, part := range parts {
		lower := strings.ToLower(part)
		if protectedComponents[lower] || protectedNames[lower] || strings.HasPrefix(lower, ".env") || strings.HasPrefix(lower, "id_rsa") || strings.HasPrefix(lower, "id_ed25519") || strings.HasPrefix(lower, "requirements") || strings.HasPrefix(lower, "docker-compose") {
			return ErrProtectedPath
		}
		if len(part) > 100 || !pathPart.MatchString(part) || strings.HasSuffix(part, ".") || deviceName.MatchString(part) {
			return ErrPath
		}
	}
	base := strings.ToLower(parts[len(parts)-1])
	for _, suffix := range protectedSuffixes {
		if strings.HasSuffix(base, suffix) {
			return ErrProtectedPath
		}
	}
	return nil
}

type namespace struct {
	names map[string]string
	files map[string]bool
}

func newNamespace() *namespace {
	return &namespace{names: map[string]string{}, files: map[string]bool{}}
}
func (n *namespace) add(path string) error {
	if err := validatePath(path); err != nil {
		return err
	}
	parts := strings.Split(path, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		folded := strings.ToLower(prefix)
		previous, exists := n.names[folded]
		if exists && (previous != prefix || n.files[folded] || i == len(parts)-1) {
			return ErrCollision
		}
		n.names[folded] = prefix
	}
	n.files[strings.ToLower(path)] = true
	return nil
}
func validateText(text string) error {
	if len(text) > MaxFileBytes {
		return ErrLimit
	}
	if !utf8.ValidString(text) {
		return ErrInvalid
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return ErrInvalid
		}
	}
	return nil
}
func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
func hashJSON(value any) string { raw, _ := json.Marshal(value); return hashText(string(raw)) }
func record(file File) FileRecord {
	return FileRecord{Path: file.Path, SHA256: hashText(file.Content), Bytes: len(file.Content)}
}
