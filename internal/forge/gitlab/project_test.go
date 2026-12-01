package gitlab_test

import (
	"net/http"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
)

var _ = Describe("Client project lookups", func() {
	var fake *fakeGitLab

	BeforeEach(func() {
		isolateEnv()
		fake = newFakeGitLab("main")
	})

	It("finds a nested-group project by its URL-escaped path, sending the token", func(ctx SpecContext) {
		Expect(fake.client().Exists(ctx, testProject)).To(Succeed())
		Expect(fake.projectRequestPaths()).To(Equal([]string{"/api/v4/projects/" + escapedProjectPath}))
		Expect(fake.receivedTokens()).To(Equal([]string{testToken}))
	})

	It("wraps ErrProjectNotFound for a project the API answers 404", func(ctx SpecContext) {
		missing := forge.Project{Kind: forge.GitLab, Host: testHost, Path: "group/missing"}

		err := fake.client().Exists(ctx, missing)
		Expect(err).To(MatchError(forge.ErrProjectNotFound))
		Expect(err).To(MatchError(ContainSubstring("gitlab.example.com/group/missing")))
	})

	It("serves Exists and DefaultBranch from one project request", func(ctx SpecContext) {
		client := fake.client()

		Expect(client.Exists(ctx, testProject)).To(Succeed())
		Expect(client.DefaultBranch(ctx, testProject)).To(Equal("main"))
		Expect(fake.projectRequests()).To(Equal(1))
	})

	It("caches a missing project too", func(ctx SpecContext) {
		client := fake.client()
		missing := forge.Project{Kind: forge.GitLab, Host: testHost, Path: "group/missing"}

		Expect(client.Exists(ctx, missing)).To(MatchError(forge.ErrProjectNotFound))
		_, err := client.DefaultBranch(ctx, missing)
		Expect(err).To(MatchError(forge.ErrProjectNotFound))
		Expect(fake.projectRequests()).To(Equal(1))
	})

	It("passes a 403 through, neither classified as not found nor cached", func(ctx SpecContext) {
		fake.answerProject(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusForbidden, `{"message":"403 Forbidden"}`)
		})
		client := fake.client()

		err := client.Exists(ctx, testProject)
		Expect(err).To(MatchError(ContainSubstring("403")))
		Expect(err).NotTo(MatchError(forge.ErrProjectNotFound))
		Expect(err.Error()).NotTo(ContainSubstring(testToken))
		Expect(client.Exists(ctx, testProject)).To(MatchError(ContainSubstring("403")))
		Expect(fake.projectRequests()).To(Equal(2))
	})

	It("reports a project answered with a JSON null as an error, and asks again next time", func(ctx SpecContext) {
		fake.answerProject(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, "null")
		})
		client := fake.client()

		err := client.Exists(ctx, testProject)
		Expect(err).To(MatchError("getting gitlab project gitlab.example.com/" + projectPath + ": empty response"))
		Expect(err).NotTo(MatchError(forge.ErrProjectNotFound))
		_, err = client.DefaultBranch(ctx, testProject)
		Expect(err).To(MatchError(ContainSubstring("empty response")))
		Expect(fake.projectRequests()).To(Equal(2))
	})

	It("refuses an empty default branch", func(ctx SpecContext) {
		fake = newFakeGitLab("")

		_, err := fake.client().DefaultBranch(ctx, testProject)
		Expect(err).To(MatchError(ContainSubstring("has no default branch")))
	})

	It("is safe for concurrent use", func(ctx SpecContext) {
		client := fake.client()
		errs := make(chan error, 16)

		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { errs <- client.Exists(ctx, testProject) })
			wg.Go(func() {
				_, err := client.DefaultBranch(ctx, testProject)
				errs <- err
			})
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			Expect(err).NotTo(HaveOccurred())
		}
	})
})

var _ = Describe("Client credentials", func() {
	BeforeEach(func() {
		isolateEnv()
	})

	It("resolves the token and API root through glab's config when no BaseURL is set", func(ctx SpecContext) {
		fake := newFakeGitLab("main")
		configDir := GinkgoT().TempDir()
		GinkgoT().Setenv("GLAB_CONFIG_DIR", configDir)
		writeConfig(configDir, `
hosts:
  gitlab.example.com:
    token: glpat-from-config-file
    api_host: `+strings.TrimPrefix(fake.server.URL, "http://")+`
    api_protocol: http
`)
		client := gitlab.New(gitlab.Options{HTTPClient: fake.server.Client()})

		Expect(client.Exists(ctx, testProject)).To(Succeed())
		Expect(fake.receivedTokens()).To(Equal([]string{"glpat-from-config-file"}))
	})

	It("refuses a host absent from KnownHosts even with GITLAB_TOKEN set", func(ctx SpecContext) {
		GinkgoT().Setenv("GITLAB_TOKEN", testToken)

		err := gitlab.New(gitlab.Options{}).Exists(ctx, testProject)
		Expect(err).To(MatchError(ContainSubstring("gitlab host gitlab.example.com is not in glab's config")))
		Expect(err.Error()).NotTo(ContainSubstring(testToken))
	})
})
