package github_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/cli/go-gh/v2/pkg/api"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/time/rate"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

const (
	testHost  = "github.example.com"
	testPath  = "octo/widget"
	testToken = "test-token-3c9e51d07a"

	commitSHA   = "4f1c2a9e8b7d6c5f4e3d2c1b0a9f8e7d6c5b4a39"
	headSHA     = "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b"
	forkHeadSHA = "c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2"
	baseSHA     = "0e1d2c3b4a5f6e7d8c9b0a1f2e3d4c5b6a7f8e9d"

	apiRoot       = "/api/v3/"
	repoAPIPath   = "repos/" + testPath
	pullsAPIPath  = repoAPIPath + "/commits/" + commitSHA + "/pulls"
	searchAPIPath = "search/issues"
)

var project = forge.Project{Kind: forge.GitHub, Host: testHost, Path: testPath}

// otherHost is a second configured host; rogueHost is one gh is not
// configured for. The fake answers both, as it does every example.com host.
const (
	otherHost = "ghe.example.com"
	rogueHost = "rogue.example.com"
)

// hostsConfig is gh's hosts.yml for the suite: the fake's hosts are
// configured, with no token, so every spec reaches them through the real
// known-host check.
const hostsConfig = `github.example.com:
    user: octo
    git_protocol: https
ghe.example.com:
    user: octo
    git_protocol: https
`

// go-gh reads gh's configuration once per process, for api_host overrides
// and known hosts; the suite points it at its own directory before the first
// read, so the developer's never leaks in.
var _ = BeforeSuite(func() {
	dir := GinkgoT().TempDir()
	Expect(os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte(hostsConfig), 0o600)).To(Succeed())
	GinkgoT().Setenv("GH_CONFIG_DIR", dir)
})

type recordedRequest struct {
	Host, Path, Query, Authorization string
}

// fakeGitHub serves the GitHub Enterprise REST API over TLS for every host
// under example.com, recording each request it receives.
type fakeGitHub struct {
	mux *http.ServeMux
	srv *httptest.Server

	mu       sync.Mutex
	requests []recordedRequest
}

// newFakeGitHub starts a fake for the current spec. Searches run unpaced and
// log output goes to GinkgoWriter unless the spec arranges otherwise.
func newFakeGitHub() *fakeGitHub {
	f := &fakeGitHub{mux: http.NewServeMux()}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	DeferCleanup(f.srv.Close)

	DeferCleanup(github.SetSearchLimiter(rate.NewLimiter(rate.Inf, 1)))

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(GinkgoWriter, nil)))
	DeferCleanup(func() { slog.SetDefault(prev) })
	return f
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	defer GinkgoRecover()
	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{
		Host:          r.Host,
		Path:          r.URL.Path,
		Query:         r.URL.RawQuery,
		Authorization: r.Header.Get("Authorization"),
	})
	f.mu.Unlock()
	f.mux.ServeHTTP(w, r)
}

// handle routes GETs of path, relative to the API root, to h. path may use
// http.ServeMux wildcards.
func (f *fakeGitHub) handle(path string, h http.HandlerFunc) {
	f.mux.HandleFunc("GET "+apiRoot+path, h)
}

func (f *fakeGitHub) recorded() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

// hits counts the requests received for path, relative to the API root.
func (f *fakeGitHub) hits(path string) int {
	return len(f.queries(path))
}

// queries returns the query of each request received for path, relative to
// the API root, in arrival order.
func (f *fakeGitHub) queries(path string) []url.Values {
	var qs []url.Values
	for _, r := range f.recorded() {
		if r.Path == apiRoot+path {
			q, err := url.ParseQuery(r.Query)
			Expect(err).NotTo(HaveOccurred())
			qs = append(qs, q)
		}
	}
	return qs
}

// statusOf returns the HTTP status of the GitHub response err carries, or 0.
func statusOf(err error) int {
	if httpErr, ok := errors.AsType[*api.HTTPError](err); ok {
		return httpErr.StatusCode
	}
	return 0
}

// client returns a Client authenticated with testToken that reaches the
// fake for every host.
func (f *fakeGitHub) client() *github.Client {
	return github.New(github.Options{Transport: f.transport(), AuthToken: testToken})
}

// transport dials the fake for every host. The fake's certificate names
// example.com and its subdomains; verifying every host against example.com
// lets github.com's API host reach the fake too.
func (f *fakeGitHub) transport() http.RoundTripper {
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	addr := f.srv.Listener.Addr().String()
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "example.com"},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	DeferCleanup(transport.CloseIdleConnections)
	return transport
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	b, err := json.Marshal(body)
	Expect(err).NotTo(HaveOccurred())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprint(w, string(b))
}

// writeError answers in the shape GitHub gives every REST error.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{
		"message":           message,
		"documentation_url": "https://docs.github.com/rest",
		"status":            strconv.Itoa(status),
	})
}

// setNextPage adds the Link header GitHub sends on every page but the last.
func setNextPage(w http.ResponseWriter, r *http.Request, query string) {
	next := "https://" + r.Host + r.URL.Path + "?" + query
	w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="next", <%s>; rel="last"`, next, next))
}

func pullURL(number int) string {
	return fmt.Sprintf("https://%s/%s/pull/%d", testHost, testPath, number)
}

func repoFixture(host, defaultBranch string) map[string]any {
	return map[string]any{
		"id":             4242,
		"node_id":        "R_kgDOexample",
		"name":           "widget",
		"full_name":      testPath,
		"private":        false,
		"owner":          map[string]any{"login": "octo", "type": "Organization"},
		"html_url":       "https://" + host + "/" + testPath,
		"fork":           false,
		"visibility":     "public",
		"default_branch": defaultBranch,
	}
}

// pullFixture is a pull request as GitHub returns it; mergedAt "" is a null
// merged_at. headRepo differs from the base repository for a fork head.
func pullFixture(number int, state, mergedAt, headRepo, head string) map[string]any {
	var closedAt, merged any
	if state == "closed" {
		closedAt = "2026-10-03T09:30:00Z"
	}
	if mergedAt != "" {
		merged = mergedAt
	}
	headOwner, _, _ := strings.Cut(headRepo, "/")
	return map[string]any{
		"url":        fmt.Sprintf("https://%s/api/v3/repos/%s/pulls/%d", testHost, testPath, number),
		"id":         900000 + number,
		"html_url":   pullURL(number),
		"number":     number,
		"state":      state,
		"locked":     false,
		"title":      fmt.Sprintf("Change %d", number),
		"user":       map[string]any{"login": headOwner},
		"created_at": "2026-10-01T12:00:00Z",
		"closed_at":  closedAt,
		"merged_at":  merged,
		"head": map[string]any{
			"label": headOwner + ":feature",
			"ref":   "feature",
			"sha":   head,
			"repo":  map[string]any{"full_name": headRepo},
		},
		"base": map[string]any{
			"label": "octo:main",
			"ref":   "main",
			"sha":   baseSHA,
			"repo":  map[string]any{"full_name": testPath},
		},
	}
}

// searchHit names a pull request a search returns: its repository, as
// owner/repo, and its number.
type searchHit struct {
	repo   string
	number int
}

// searchFixture is a search/issues response whose hits are the closed,
// unmerged pull requests named.
func searchFixture(hits ...searchHit) map[string]any {
	items := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		api := fmt.Sprintf("https://%s/api/v3/repos/%s", testHost, h.repo)
		web := fmt.Sprintf("https://%s/%s/pull/%d", testHost, h.repo, h.number)
		items = append(items, map[string]any{
			"url":            fmt.Sprintf("%s/issues/%d", api, h.number),
			"repository_url": api,
			"html_url":       web,
			"number":         h.number,
			"state":          "closed",
			"title":          fmt.Sprintf("Change %d", h.number),
			"pull_request": map[string]any{
				"url":       fmt.Sprintf("%s/pulls/%d", api, h.number),
				"html_url":  web,
				"merged_at": nil,
			},
		})
	}
	return map[string]any{
		"total_count":        len(hits),
		"incomplete_results": false,
		"items":              items,
	}
}

func compareFixture(status string) map[string]any {
	counts := map[string][2]int{
		"identical": {0, 0}, "ahead": {1, 0}, "behind": {0, 1}, "diverged": {1, 1},
	}[status]
	aheadBy, behindBy := counts[0], counts[1]
	return map[string]any{
		"url":           fmt.Sprintf("https://%s/api/v3/repos/%s/compare/main...%s", testHost, testPath, commitSHA),
		"html_url":      fmt.Sprintf("https://%s/%s/compare/main...%s", testHost, testPath, commitSHA),
		"status":        status,
		"ahead_by":      aheadBy,
		"behind_by":     behindBy,
		"total_commits": aheadBy,
		"commits":       []any{},
		"files":         []any{},
	}
}

// commitFixture is a GET repos/{path}/commits/{ref} response for ref.
func commitFixture(ref string) map[string]any {
	return map[string]any{
		"sha":      ref,
		"node_id":  "C_kwDOexample",
		"url":      fmt.Sprintf("https://%s/api/v3/repos/%s/commits/%s", testHost, testPath, ref),
		"html_url": fmt.Sprintf("https://%s/%s/commit/%s", testHost, testPath, ref),
		"commit": map[string]any{
			"message": "Change the widget",
			"author":  map[string]any{"name": "Contributor", "date": "2026-10-01T12:00:00Z"},
		},
		"parents": []any{map[string]any{"sha": baseSHA}},
		"stats":   map[string]any{"total": 2, "additions": 1, "deletions": 1},
		"files":   []any{},
	}
}
