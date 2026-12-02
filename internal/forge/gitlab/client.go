// Package gitlab answers the cleanup engine's forge questions — does a
// project exist, which merge requests contain a commit, does one commit
// contain another — against the GitLab REST API, with credentials taken from
// the environment or glab's config file.
package gitlab

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go/v2"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// Options configures a Client. The zero value resolves each host's token and
// API root through Credentials.
type Options struct {
	// BaseURL, when set, is the API root every host is served from, and
	// Token is the token sent to it; Credentials, and with it the
	// KnownHosts check, is then never consulted.
	BaseURL string
	Token   string
	// HTTPClient carries every request; nil selects net/http's default
	// transport. Either way the Client follows no redirect that changes
	// scheme or host, and gives a client without a Timeout one of 60
	// seconds; HTTPClient itself is not modified.
	HTTPClient *http.Client
}

// httpTimeout bounds each request, so a host that stops answering fails the
// worktrees waiting on it rather than stalling the run.
const httpTimeout = 60 * time.Second

// Client queries GitLab hosts. It is safe for concurrent use and keeps one
// API client per host and one project lookup per project for its lifetime.
type Client struct {
	opts Options

	mu       sync.Mutex
	apis     map[string]*gl.Client
	projects map[forge.Project]projectLookup
}

// projectLookup is a cached answer to "get project": either the project or
// the wrapped forge.ErrProjectNotFound.
type projectLookup struct {
	project *gl.Project
	err     error
}

// New returns a Client configured by opts.
func New(opts Options) *Client {
	return &Client{
		opts:     opts,
		apis:     make(map[string]*gl.Client),
		projects: make(map[forge.Project]projectLookup),
	}
}

// api returns the API client for host, building it on first use.
func (c *Client) api(host string) (*gl.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if api, ok := c.apis[host]; ok {
		return api, nil
	}

	token, baseURL := c.opts.Token, c.opts.BaseURL
	if baseURL == "" {
		var err error
		if token, baseURL, err = Credentials(host); err != nil {
			return nil, err
		}
	}

	api, err := gl.NewClient(token, gl.WithBaseURL(baseURL), gl.WithHTTPClient(c.httpClient()))
	if err != nil {
		return nil, fmt.Errorf("creating gitlab client for %s: %w", host, err)
	}
	c.apis[host] = api

	return api, nil
}

// httpClient returns a copy of Options.HTTPClient, or a new client, with
// the timeout, the redirect policy, and the cap on requests in flight
// applied. Each call returns a client with a cap of its own.
func (c *Client) httpClient() *http.Client {
	hc := &http.Client{}
	if c.opts.HTTPClient != nil {
		injected := *c.opts.HTTPClient
		hc = &injected
	}
	if hc.Timeout == 0 {
		hc.Timeout = httpTimeout
	}
	hc.Transport = &capped{next: hc.Transport, slots: make(chan struct{}, maxInFlight)}
	next := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// client-go sends PRIVATE-TOKEN as an ordinary header, which net/http
		// carries across a redirect to any host.
		from := via[0].URL
		if req.URL.Scheme != from.Scheme || !strings.EqualFold(req.URL.Host, from.Host) {
			slog.WarnContext(req.Context(), "refusing gitlab redirect",
				slog.String("from", from.Scheme+"://"+from.Host),
				slog.String("to", req.URL.Scheme+"://"+req.URL.Host))
			// The redirect response becomes the API error. An error here
			// would instead have client-go retry the request five times.
			return http.ErrUseLastResponse
		}
		if next != nil {
			return next(req, via)
		}
		// The limit net/http applies when no policy is set.
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return hc
}

// maxInFlight caps the requests in flight to one host, however many
// callers ask at once.
const maxInFlight = 16

// capped holds one host's requests in flight to maxInFlight, each until its
// response arrives.
type capped struct {
	// next carries the requests; nil means http.DefaultTransport.
	next  http.RoundTripper
	slots chan struct{}
}

// RoundTrip implements http.RoundTripper.
func (c *capped) RoundTrip(req *http.Request) (*http.Response, error) {
	select {
	case c.slots <- struct{}{}:
	case <-req.Context().Done():
		err := req.Context().Err()
		// A RoundTripper closes the request body, whatever the outcome.
		if req.Body != nil {
			err = errors.Join(err, req.Body.Close())
		}
		return nil, err
	}
	defer func() { <-c.slots }()
	next := c.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(req)
}

// statusCode returns the HTTP status of a GitLab API error, or 0 when err
// did not come from an API response.
func statusCode(err error) int {
	if resp, ok := errors.AsType[*gl.ErrorResponse](err); ok {
		return resp.StatusCode
	}

	return 0
}
