// Package github answers the cleanup engine's forge questions against the
// GitHub REST API: whether a project exists, its default branch, which pull
// requests contain a commit, and whether one commit contains another.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/auth"
	"golang.org/x/time/rate"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// Options configures a Client. Production passes the zero value, and go-gh's
// auth package resolves each host's token from the environment, gh's
// config, or the keyring.
type Options struct {
	// Transport, when set, carries every request in place of the default
	// transport.
	Transport http.RoundTripper
	// AuthToken, when set, authenticates every host in place of go-gh's
	// per-host token lookup.
	AuthToken string
}

// Client queries the GitHub REST API on any host a project names. It is
// safe for concurrent use.
type Client struct {
	opts Options

	hostsMu sync.Mutex
	hosts   map[string]*api.RESTClient

	reposMu sync.Mutex
	repos   map[forge.Project]repoLookup
}

// New returns a Client configured by opts.
func New(opts Options) *Client {
	return &Client{
		opts:  opts,
		hosts: make(map[string]*api.RESTClient),
		repos: make(map[forge.Project]repoLookup),
	}
}

// KnownHosts returns the hosts gh is configured for: GH_HOST, github.com
// when the environment holds a token for it, and every host in gh's config.
func KnownHosts() []string {
	return auth.KnownHosts()
}

// repoAPI returns the REST client for p's host and p's API path,
// repos/{owner}/{repo}.
func (c *Client) repoAPI(p forge.Project) (*api.RESTClient, string, error) {
	if p.Kind != forge.GitHub {
		return nil, "", fmt.Errorf("project %s is on %s, not github", p, p.Kind)
	}
	// The path comes from a git remote; a "." or ".." segment, or an extra
	// one, would steer an authenticated request to a different endpoint.
	segments := strings.Split(p.Path, "/")
	if len(segments) != 2 || slices.ContainsFunc(segments, func(s string) bool {
		return s == "" || s == "." || s == ".."
	}) {
		return nil, "", fmt.Errorf("project %s: path is not owner/repo", p)
	}
	rc, err := c.restClient(p.Host)
	if err != nil {
		return nil, "", err
	}
	return rc, "repos/" + escapePath(p.Path), nil
}

func (c *Client) restClient(host string) (*api.RESTClient, error) {
	// Held across construction, which may run `gh auth token`, so each host
	// resolves its token once.
	c.hostsMu.Lock()
	defer c.hostsMu.Unlock()
	if rc, ok := c.hosts[host]; ok {
		return rc, nil
	}
	// Resolved here rather than left to NewRESTClient, whose missing-token
	// error carries no sentinel to recognize and no remedy to show.
	token := c.opts.AuthToken
	if token == "" {
		if token, _ = auth.TokenForHost(host); token == "" {
			envVar := "GH_TOKEN"
			if auth.IsEnterprise(host) {
				envVar = "GH_ENTERPRISE_TOKEN"
			}
			return nil, fmt.Errorf("no github token for %s: run `gh auth login --hostname %s` or set %s", host, host, envVar)
		}
	}
	rc, err := api.NewRESTClient(c.restOptions(host, token))
	if err != nil {
		return nil, fmt.Errorf("creating github client for %s: %w", host, err)
	}
	c.hosts[host] = rc
	return rc, nil
}

// httpTimeout bounds each request, so a host that stops answering fails the
// worktrees waiting on it rather than stalling the run.
const httpTimeout = 60 * time.Second

func (c *Client) restOptions(host, token string) api.ClientOptions {
	return api.ClientOptions{
		Host:          host,
		AuthToken:     token,
		Transport:     c.opts.Transport,
		Timeout:       httpTimeout,
		CheckRedirect: sameOriginRedirect,
	}
}

// sameOriginRedirect follows a redirect only within the scheme and host of
// the original request. go-gh attaches the token to every request for the
// host or any of its subdomains, an http:// one included, so a redirect
// elsewhere would carry it there.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	from := via[0].URL
	if req.URL.Scheme != from.Scheme || !strings.EqualFold(req.URL.Host, from.Host) {
		return fmt.Errorf("refusing redirect from %s://%s to %s://%s",
			from.Scheme, from.Host, req.URL.Scheme, req.URL.Host)
	}
	// The limit net/http applies when no policy is set.
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// get GETs path, relative to the host's API root or an absolute pagination
// URL, and decodes the JSON body into v. It returns the next page's URL,
// empty on the last page. A non-nil limiter is waited on before every
// attempt, retries included.
func get(ctx context.Context, rc *api.RESTClient, limiter *rate.Limiter, path string, v any) (string, error) {
	for attempt := 1; ; attempt++ {
		if limiter != nil {
			if err := limiter.Wait(ctx); err != nil {
				return "", fmt.Errorf("waiting for search rate limit: %w", err)
			}
		}
		resp, err := rc.RequestWithContext(ctx, http.MethodGet, path, nil)
		if err == nil {
			return decode(resp, v)
		}
		httpErr, ok := errors.AsType[*api.HTTPError](err)
		if !ok {
			return "", err
		}
		now := time.Now()
		wait, limited := rateLimitWait(httpErr, now)
		switch {
		case !limited:
			return "", err
		case wait > maxRateLimitWait:
			return "", fmt.Errorf("github rate limit on %s resets at %s, %s away, beyond the %s wait limit: %w",
				httpErr.RequestURL.Hostname(), now.Add(wait).Format(time.RFC3339),
				wait.Round(time.Second), maxRateLimitWait, err)
		case attempt == maxAttempts:
			return "", err
		}
		slog.InfoContext(ctx, "waiting for github rate limit",
			slog.String("path", path), slog.Duration("wait", wait), slog.Int("attempt", attempt))
		if err := sleep(ctx, wait); err != nil {
			return "", fmt.Errorf("waiting %s for github rate limit: %w", wait, err)
		}
	}
}

func decode(resp *http.Response, v any) (string, error) {
	body, err := io.ReadAll(resp.Body)
	if err = errors.Join(err, resp.Body.Close()); err != nil {
		return "", fmt.Errorf("reading %s: %w", resp.Request.URL, err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return "", fmt.Errorf("decoding %s: %w", resp.Request.URL, err)
	}
	return nextPage(resp.Header.Get("Link")), nil
}

// nextPage returns the rel="next" target of a Link header, as GitHub sends
// it for paginated responses.
func nextPage(link string) string {
	for entry := range strings.SplitSeq(link, ",") {
		target, params, ok := strings.Cut(entry, ";")
		if !ok {
			continue
		}
		for param := range strings.SplitSeq(params, ";") {
			if strings.TrimSpace(param) == `rel="next"` {
				return strings.Trim(strings.TrimSpace(target), "<>")
			}
		}
	}
	return ""
}

func hasStatus(err error, code int) bool {
	httpErr, ok := errors.AsType[*api.HTTPError](err)
	return ok && httpErr.StatusCode == code
}

// escapePath escapes each "/"-separated segment of s for a URL path,
// keeping the separators.
func escapePath(s string) string {
	segments := strings.Split(s, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	return strings.Join(segments, "/")
}
