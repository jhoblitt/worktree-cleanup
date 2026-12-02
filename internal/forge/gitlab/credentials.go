package gitlab

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// glabConfig is the subset of glab's config.yml this package reads.
type glabConfig struct {
	Hosts map[string]glabHost `yaml:"hosts"`
}

type glabHost struct {
	Token       string `yaml:"token"`
	APIHost     string `yaml:"api_host"`
	APIProtocol string `yaml:"api_protocol"`
}

// defaultHost is the host GITLAB_TOKEN belongs to when GITLAB_HOST is unset.
const defaultHost = "gitlab.com"

// Credentials returns the token and API root ("<protocol>://<api host>/api/v4")
// for a GitLab host, which must be one of KnownHosts. GITLAB_TOKEN applies
// only to its own host — GITLAB_HOST's hostname, else gitlab.com — and wins
// there; every other token comes from glab's config file, which also supplies
// the API host and protocol. Where GITLAB_TOKEN is in use and the config
// names neither for the host, GITLAB_HOST's scheme and host[:port] do. The
// glab binary and the system keyring are never consulted, so a token glab
// keeps in the keyring is not found.
func Credentials(host string) (token, baseURL string, err error) {
	cfg, err := readGlabConfig()
	if err != nil {
		return "", "", err
	}

	// Redundant with the token rules below by construction; kept so that no
	// future rule can attach a token to a host the user never configured.
	if !slices.ContainsFunc(knownHosts(cfg), func(h string) bool { return strings.EqualFold(h, host) }) {
		return "", "", fmt.Errorf("gitlab host %s is not in glab's config or GITLAB_HOST: %s",
			host, credentialsHint(host))
	}

	entry := cfg.lookup(host)
	envToken := envTokenFor(host)
	token = cmp.Or(envToken, entry.Token)
	if token == "" {
		return "", "", fmt.Errorf("no gitlab token for %s: %s", host, credentialsHint(host))
	}

	baseURL = cmp.Or(entry.APIProtocol, "https") + "://" + cmp.Or(entry.APIHost, host) + "/api/v4"
	// glab documents GITLAB_HOST as a URL, so a self-managed host on http or
	// on another port is named there rather than in the config.
	if u := envHostURL(); envToken != "" && u != nil && entry.APIHost == "" && entry.APIProtocol == "" {
		baseURL = cmp.Or(u.Scheme, "https") + "://" + u.Host + "/api/v4"
	}

	return token, baseURL, nil
}

// KnownHosts returns the hosts glab's config file lists, GITLAB_HOST's
// hostname, and gitlab.com when GITLAB_TOKEN is set without GITLAB_HOST —
// lowercased, deduplicated and sorted. A config file that exists but cannot be
// read or parsed contributes no hosts and is reported as a warning.
func KnownHosts() []string {
	cfg, err := readGlabConfig()
	if err != nil {
		slog.Warn("ignoring unreadable glab config", slog.Any("error", err))
	}

	return knownHosts(cfg)
}

func knownHosts(cfg glabConfig) []string {
	hosts := make(map[string]struct{})
	for h := range cfg.Hosts {
		hosts[strings.ToLower(h)] = struct{}{}
	}
	if h := envHostname(); h != "" {
		hosts[h] = struct{}{}
	}
	if h := envTokenHost(); h != "" && os.Getenv("GITLAB_TOKEN") != "" {
		hosts[h] = struct{}{}
	}

	return slices.Sorted(maps.Keys(hosts))
}

func credentialsHint(host string) string {
	return fmt.Sprintf("run `glab auth login --hostname %s`, or set GITLAB_HOST=%s and GITLAB_TOKEN", host, host)
}

// lookup returns the entry for host, preferring an exact key over one that
// differs only in case.
func (c glabConfig) lookup(host string) glabHost {
	if entry, ok := c.Hosts[host]; ok {
		return entry
	}
	for key, entry := range c.Hosts {
		if strings.EqualFold(key, host) {
			return entry
		}
	}

	return glabHost{}
}

// readGlabConfig reads glab's config file; a missing file is an empty config.
func readGlabConfig() (glabConfig, error) {
	path, err := glabConfigPath()
	if err != nil {
		return glabConfig{}, err
	}

	data, err := os.ReadFile(path) //nolint:gosec // G304: the path is glab's config location, set by the user's own environment
	if errors.Is(err, fs.ErrNotExist) {
		return glabConfig{}, nil
	}
	if err != nil {
		return glabConfig{}, fmt.Errorf("reading glab config: %w", err)
	}

	var cfg glabConfig
	// The YAML error is dropped, not wrapped: its text can quote the
	// offending value, and in this file that value may be a token.
	if yaml.Unmarshal(data, &cfg) != nil {
		return glabConfig{}, fmt.Errorf("parsing glab config %s: invalid YAML", path)
	}

	return cfg, nil
}

func glabConfigPath() (string, error) {
	if dir := os.Getenv("GLAB_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "config.yml"), nil
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "glab-cli", "config.yml"), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating glab config: %w", err)
	}

	return filepath.Join(home, ".config", "glab-cli", "config.yml"), nil
}

// envTokenFor returns GITLAB_TOKEN when host is the one host it belongs to.
func envTokenFor(host string) string {
	if h := envTokenHost(); h != "" && strings.EqualFold(h, host) {
		return os.Getenv("GITLAB_TOKEN")
	}

	return ""
}

// envTokenHost returns the one host GITLAB_TOKEN belongs to: GITLAB_HOST's
// hostname, else gitlab.com. A GITLAB_HOST whose hostname cannot be parsed
// yields "", so the token then belongs to no host at all.
func envTokenHost() string {
	if os.Getenv("GITLAB_HOST") == "" {
		return defaultHost
	}

	return envHostname()
}

// envHostname returns GITLAB_HOST's lowercased hostname, or "" when it is
// unset or unparsable.
func envHostname() string {
	u := envHostURL()
	if u == nil {
		return ""
	}

	return strings.ToLower(u.Hostname())
}

// envHostURL parses GITLAB_HOST, which may be given with or without a scheme
// and port; nil when it is unset or unparsable.
func envHostURL() *url.URL {
	raw := os.Getenv("GITLAB_HOST")
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "://") {
		raw = "//" + raw
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}

	return u
}
