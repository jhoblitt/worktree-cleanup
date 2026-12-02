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
// config, or the keyring. Whatever the options, a Client only talks to
// github.com and the hosts KnownHosts lists.
type Options struct {
	// Transport, when set, carries every request in place of the default
	// transport.
	Transport http.RoundTripper
	// AuthToken, when set, authenticates every host in place of go-gh's
	// per-host token lookup.
	AuthToken string
}

// Client queries the GitHub REST API on github.com and the hosts gh is
// configured for. It is safe for concurrent use.
type Client struct {
	opts Options

	hostsMu sync.Mutex
	hosts   map[string]*hostClient

	reposMu sync.Mutex
	repos   map[forge.Project]repoLookup
}

// maxInFlight caps the requests in flight to one host, however many
// callers ask at once, below what trips GitHub's secondary rate limit on
// concurrent requests.
const maxInFlight = 16

// hostClient is the REST client for one GitHub host.
type hostClient struct {
	rc *api.RESTClient
	// slots holds a token for each of the host's requests in flight.
	slots chan struct{}
}

// New returns a Client configured by opts.
func New(opts Options) *Client {
	return &Client{
		opts:  opts,
		hosts: make(map[string]*hostClient),
		repos: make(map[forge.Project]repoLookup),
	}
}

// KnownHosts returns the hosts gh is configured for: GH_HOST, github.com
// when the environment holds a token for it, and every host in gh's config.
func KnownHosts() []string {
	return auth.KnownHosts()
}

// tokenForHost finds a host's token. It is a variable so specs can observe
// whether one was sought.
var tokenForHost = auth.TokenForHost

// repoAPI returns p's host and p's API path, repos/{owner}/{repo}.
func (c *Client) repoAPI(p forge.Project) (*hostClient, string, error) {
	// Checked first and never echoed: a host carrying userinfo would put a
	// credential in this error, and go-gh's errors print request URLs whole.
	if !isBareHostname(p.Host) {
		return nil, "", fmt.Errorf("github project %s: host is not a bare hostname", p.Path)
	}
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
	h, err := c.hostClient(p.Host)
	if err != nil {
		return nil, "", err
	}
	return h, "repos/" + escapePath(p.Path), nil
}

// isBareHostname reports whether host is a hostname alone: no scheme,
// userinfo, port, path, query, or fragment.
func isBareHostname(host string) bool {
	u, err := url.Parse("https://" + host + "/")
	return err == nil && host != "" && u.Host == host && u.Port() == "" && u.Path == "/" &&
		u.RawQuery == "" && u.Fragment == ""
}

// isConfiguredHost reports whether host is github.com or a host gh is
// configured for.
func isConfiguredHost(host string) bool {
	return strings.EqualFold(host, "github.com") ||
		slices.ContainsFunc(KnownHosts(), func(h string) bool { return strings.EqualFold(h, host) })
}

func (c *Client) hostClient(host string) (*hostClient, error) {
	// Held across construction, which may run `gh auth token`, so each host
	// resolves its token once.
	c.hostsMu.Lock()
	defer c.hostsMu.Unlock()
	if h, ok := c.hosts[host]; ok {
		return h, nil
	}
	// A remote can name any host, and go-gh hands GH_ENTERPRISE_TOKEN to
	// every host that is not github.com; only a host the user configured gh
	// for may have a token sought for it.
	if !isConfiguredHost(host) {
		return nil, fmt.Errorf("%s is not a configured github host: run `gh auth login --hostname %s`", host, host)
	}
	// Resolved here rather than left to NewRESTClient, whose missing-token
	// error carries no sentinel to recognize and no remedy to show.
	token := c.opts.AuthToken
	if token == "" {
		if token, _ = tokenForHost(host); token == "" {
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
	h := &hostClient{rc: rc, slots: make(chan struct{}, maxInFlight)}
	c.hosts[host] = h
	return h, nil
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
func get(ctx context.Context, h *hostClient, limiter *rate.Limiter, path string, v any) (string, error) {
	for attempt := 1; ; attempt++ {
		if limiter != nil {
			if err := limiter.Wait(ctx); err != nil {
				return "", fmt.Errorf("waiting for search rate limit: %w", err)
			}
		}
		resp, err := h.request(ctx, path)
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

// request GETs path once its turn among the host's requests in flight
// comes, holding the turn until the response arrives.
func (h *hostClient) request(ctx context.Context, path string) (*http.Response, error) {
	select {
	case h.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting to send a request: %w", ctx.Err())
	}
	defer func() { <-h.slots }()
	return h.rc.RequestWithContext(ctx, http.MethodGet, path, nil)
}

func decode(resp *http.Response, v any) (string, error) {
	body, err := io.ReadAll(resp.Body)
	if err = errors.Join(err, resp.Body.Close()); err != nil {
		return "", fmt.Errorf("reading %s: %w", resp.Request.URL, err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return "", fmt.Errorf("decoding %s: %w", resp.Request.URL, err)
	}
	return nextPage(resp)
}

// nextPage returns the rel="next" target of resp's Link header, empty on the
// last page. A target on another scheme or host is refused: go-gh would send
// the token to a same-host http:// link in cleartext.
func nextPage(resp *http.Response) (string, error) {
	next := nextLink(resp.Header.Get("Link"))
	if next == "" {
		return "", nil
	}
	from := resp.Request.URL
	u, err := url.Parse(next)
	if err != nil {
		return "", fmt.Errorf("parsing next page link from %s: %w", from, err)
	}
	if u.Scheme != from.Scheme || !strings.EqualFold(u.Host, from.Host) {
		return "", fmt.Errorf("refusing next page link to %s from %s: it leaves the host", u.Redacted(), from)
	}
	return next, nil
}

// nextLink returns the rel="next" target of a Link header, as GitHub sends
// it for paginated responses.
func nextLink(link string) string {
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
