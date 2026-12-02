package github_test

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

var _ = Describe("the token", func() {
	DescribeTable("never appears in an error string",
		func(ctx SpecContext, arrange func(*fakeGitHub), call func(context.Context, *github.Client) error) {
			fake := newFakeGitHub()
			client := fake.client()
			DeferCleanup(github.SetSleep(func(context.Context, time.Duration) error { return nil }))
			arrange(fake)

			err := call(ctx, client)

			Expect(err).To(HaveOccurred())
			Expect(err.Error()).NotTo(ContainSubstring(testToken))
			for _, r := range fake.recorded() {
				Expect(r.Authorization).To(Equal("token "+testToken), "the token was in play for %s", r.Path)
			}
		},
		Entry("when the project is not found",
			func(f *fakeGitHub) {
				f.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
					writeError(w, http.StatusNotFound, "Not Found")
				})
			},
			func(ctx context.Context, c *github.Client) error { return c.Exists(ctx, project) }),
		Entry("when the commit is unknown",
			func(f *fakeGitHub) {
				f.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
					writeError(w, http.StatusUnprocessableEntity, "No commit found for SHA: "+commitSHA)
				})
			},
			func(ctx context.Context, c *github.Client) error {
				_, err := c.Changes(ctx, project, commitSHA)
				return err
			}),
		Entry("when the server fails",
			func(f *fakeGitHub) {
				f.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
					writeError(w, http.StatusInternalServerError, "Server Error")
				})
			},
			func(ctx context.Context, c *github.Client) error {
				_, err := c.Contains(ctx, project, "main", commitSHA)
				return err
			}),
		Entry("when rate limiting outlasts the retries",
			func(f *fakeGitHub) {
				f.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Retry-After", "0")
					writeError(w, http.StatusForbidden, secondaryLimitMessage)
				})
			},
			func(ctx context.Context, c *github.Client) error { return c.Exists(ctx, project) }),
		Entry("when the rate limit resets beyond the wait limit",
			func(f *fakeGitHub) {
				f.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("X-RateLimit-Remaining", "0")
					w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10))
					writeError(w, http.StatusTooManyRequests, "API rate limit exceeded")
				})
			},
			func(ctx context.Context, c *github.Client) error { return c.Exists(ctx, project) }),
		Entry("when the server cannot be reached",
			func(f *fakeGitHub) { f.srv.Close() },
			func(ctx context.Context, c *github.Client) error { return c.Exists(ctx, project) }),
	)

	Context("when Options carries none", func() {
		var fake *fakeGitHub

		BeforeEach(func() {
			fake = newFakeGitHub()
			// Keep go-gh from finding a token anywhere but the variables a
			// spec sets: gh's config lists the fake's hosts but holds no
			// token, and GH_PATH names no binary, so it cannot ask gh's
			// keyring.
			GinkgoT().Setenv("GH_PATH", filepath.Join(GinkgoT().TempDir(), "gh"))
			GinkgoT().Setenv("GH_ENTERPRISE_TOKEN", "")
			GinkgoT().Setenv("GITHUB_ENTERPRISE_TOKEN", "")
		})

		It("uses the token the environment holds for the host", func(ctx SpecContext) {
			GinkgoT().Setenv("GH_ENTERPRISE_TOKEN", testToken)
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
			})
			client := github.New(github.Options{Transport: fake.transport()})

			Expect(client.Exists(ctx, project)).To(Succeed())
			Expect(fake.recorded()).To(HaveExactElements(HaveField("Authorization", "token "+testToken)))
		})

		It("tells the user how to authenticate a host it has no token for", func(ctx SpecContext) {
			client := github.New(github.Options{Transport: fake.transport()})

			err := client.Exists(ctx, project)

			Expect(err).To(MatchError(ContainSubstring(
				"no github token for " + testHost + ": run `gh auth login --hostname " + testHost + "` or set GH_ENTERPRISE_TOKEN")))
			Expect(fake.recorded()).To(BeEmpty())
		})
	})
})
