package gitlab_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
)

var _ = Describe("Client redirects", func() {
	var fake *fakeGitLab

	BeforeEach(func() {
		isolateEnv()
		fake = newFakeGitLab("main")
	})

	It("refuses one to another host, which receives nothing", func(ctx SpecContext) {
		var mu sync.Mutex
		var elsewhereTokens []string
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			elsewhereTokens = append(elsewhereTokens, r.Header.Get("PRIVATE-TOKEN"))
			mu.Unlock()
			writeJSON(w, http.StatusOK, `{"id":42,"default_branch":"main"}`)
		}))
		DeferCleanup(elsewhere.Close)
		fake.answerProject(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+r.URL.EscapedPath(), http.StatusFound)
		})

		err := fake.client().Exists(ctx, testProject)

		Expect(err).To(MatchError(ContainSubstring("302")))
		Expect(err).NotTo(MatchError(forge.ErrProjectNotFound))
		Expect(fake.projectRequests()).To(Equal(1), "a refused redirect is not retried")
		mu.Lock()
		defer mu.Unlock()
		Expect(elsewhereTokens).To(BeEmpty())
	})

	It("refuses one from https to http on the same host", func(ctx SpecContext) {
		var mu sync.Mutex
		var requests int
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			requests++
			mu.Unlock()
			http.Redirect(w, r, "http://"+r.Host+r.URL.EscapedPath(), http.StatusFound)
		}))
		DeferCleanup(srv.Close)
		client := gitlab.New(gitlab.Options{BaseURL: srv.URL + "/api/v4", Token: testToken, HTTPClient: srv.Client()})

		err := client.Exists(ctx, testProject)

		Expect(err).To(MatchError(ContainSubstring("302")))
		mu.Lock()
		defer mu.Unlock()
		Expect(requests).To(Equal(1))
	})

	It("follows one within the host", func(ctx SpecContext) {
		fake.answerProject(func(w http.ResponseWriter, r *http.Request) {
			if r.PathValue("id") == "42" {
				writeJSON(w, http.StatusOK, `{"id":42,"path_with_namespace":"`+projectPath+`","default_branch":"trunk"}`)
				return
			}
			http.Redirect(w, r, "/api/v4/projects/42", http.StatusMovedPermanently)
		})

		Expect(fake.client().DefaultBranch(ctx, testProject)).To(Equal("trunk"))
		Expect(fake.projectRequestPaths()).To(Equal([]string{
			"/api/v4/projects/" + escapedProjectPath, "/api/v4/projects/42",
		}))
		Expect(fake.receivedTokens()).To(Equal([]string{testToken, testToken}))
	})

	It("still applies an injected client's own redirect policy within the host", func(ctx SpecContext) {
		fake.answerProject(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/api/v4/projects/42", http.StatusMovedPermanently)
		})
		injected := fake.server.Client()
		injected.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client := gitlab.New(gitlab.Options{BaseURL: fake.server.URL + "/api/v4", Token: testToken, HTTPClient: injected})

		Expect(client.Exists(ctx, testProject)).To(MatchError(ContainSubstring("301")))
		Expect(fake.projectRequests()).To(Equal(1))
	})
})

var _ = Describe("Client HTTP settings", func() {
	BeforeEach(func() {
		isolateEnv()
	})

	It("gives its own client a 60 second timeout and the redirect policy", func() {
		GinkgoT().Setenv("GITLAB_HOST", testHost)
		GinkgoT().Setenv("GITLAB_TOKEN", testToken)

		hc, err := gitlab.New(gitlab.Options{}).HTTPClientFor(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(hc.Timeout).To(Equal(60 * time.Second))
		Expect(hc.CheckRedirect).NotTo(BeNil())
	})

	It("gives a copy of an injected client without a timeout one, leaving the injected client alone", func() {
		injected := &http.Client{}

		hc, err := gitlab.New(gitlab.Options{BaseURL: "https://gitlab.example.com/api/v4", Token: testToken, HTTPClient: injected}).
			HTTPClientFor(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(hc.Timeout).To(Equal(60 * time.Second))
		Expect(hc.CheckRedirect).NotTo(BeNil())
		Expect(injected.Timeout).To(BeZero())
		Expect(injected.CheckRedirect).To(BeNil())
	})

	It("keeps an injected client's own timeout", func() {
		hc, err := gitlab.New(gitlab.Options{
			BaseURL: "https://gitlab.example.com/api/v4", Token: testToken, HTTPClient: &http.Client{Timeout: 5 * time.Second},
		}).HTTPClientFor(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(hc.Timeout).To(Equal(5 * time.Second))
	})
})
