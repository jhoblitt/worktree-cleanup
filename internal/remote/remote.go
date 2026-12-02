// Package remote turns git remote URLs into forge projects.
package remote

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// ErrNotForgeURL is returned for remotes that do not name a repository on a
// network host: local paths, file URLs, unsupported schemes, and paths with
// fewer than two segments.
var ErrNotForgeURL = errors.New("remote is not a forge repository URL")

// Parse extracts the lowercased host and the repository path from a git remote
// URL in scp-like, ssh, git, http or https form. Port and userinfo are
// dropped, as are a leading slash, a trailing slash and a ".git" suffix.
// Errors never include the input, which may carry credentials.
func Parse(raw string) (host, path string, err error) {
	if strings.Contains(raw, "://") {
		host, path, err = parseURL(raw)
	} else {
		host, path, err = parseSCP(raw)
	}
	if err != nil {
		return "", "", err
	}

	path = strings.TrimSuffix(strings.TrimRight(strings.TrimLeft(path, "/"), "/"), ".git")
	path = strings.Trim(path, "/")
	if host == "" || len(strings.Split(path, "/")) < 2 || strings.Contains(path, "//") {
		return "", "", fmt.Errorf("%w: no host or owner/repo path", ErrNotForgeURL)
	}
	return strings.ToLower(host), path, nil
}

func parseURL(raw string) (host, path string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		// url.Error embeds the input, so its text is deliberately dropped.
		return "", "", fmt.Errorf("%w: malformed URL", ErrNotForgeURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "ssh", "git+ssh", "git", "http", "https":
	default:
		return "", "", fmt.Errorf("%w: unsupported scheme %q", ErrNotForgeURL, u.Scheme)
	}
	return u.Hostname(), u.Path, nil
}

func parseSCP(raw string) (host, path string, err error) {
	colon := strings.IndexByte(raw, ':')
	if colon < 0 || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, ".") ||
		(strings.IndexByte(raw, '/') >= 0 && strings.IndexByte(raw, '/') < colon) {
		return "", "", fmt.Errorf("%w: local path", ErrNotForgeURL)
	}
	host = raw[:colon]
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		host = host[at+1:]
	}
	return host, raw[colon+1:], nil
}

// Classifier decides which forge a host belongs to.
type Classifier struct {
	// GitHubHosts lists GitHub Enterprise Server hosts; github.com is implicit.
	GitHubHosts []string
	// GitLabHosts lists GitLab hosts, including gitlab.com if wanted.
	GitLabHosts []string
}

// Project parses raw and classifies its host. GitHub wins when a host is in
// both lists. An unknown host yields ok == false and a nil error; a parse
// failure yields ok == false and the error.
func (c Classifier) Project(raw string) (project forge.Project, ok bool, err error) {
	host, path, err := Parse(raw)
	if err != nil {
		return forge.Project{}, false, err
	}
	switch {
	case host == "github.com" || containsFold(c.GitHubHosts, host):
		return forge.Project{Kind: forge.GitHub, Host: host, Path: path}, true, nil
	case containsFold(c.GitLabHosts, host):
		return forge.Project{Kind: forge.GitLab, Host: host, Path: path}, true, nil
	default:
		return forge.Project{}, false, nil
	}
}

func containsFold(hosts []string, host string) bool {
	return slices.ContainsFunc(hosts, func(h string) bool { return strings.EqualFold(h, host) })
}
