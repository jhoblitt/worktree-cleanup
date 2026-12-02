package github_test

import (
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

// elsewhereHost is a host other than the one a redirect starts from; the
// fake answers it, as it does every example.com host.
const elsewhereHost = "elsewhere.example.com"

var _ = Describe("redirects", func() {
	var fake *fakeGitHub

	BeforeEach(func() {
		fake = newFakeGitHub()
	})

	DescribeTable("refuses one that leaves the scheme and host of the request, sending nothing on",
		func(ctx SpecContext, location, want string) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, location, http.StatusFound)
			})

			err := fake.client().Exists(ctx, project)

			Expect(err).To(MatchError(ContainSubstring(want)))
			Expect(err.Error()).NotTo(ContainSubstring(testToken))
			Expect(fake.recorded()).To(HaveExactElements(HaveField("Host", testHost)))
		},
		Entry("to another host",
			"https://"+elsewhereHost+apiRoot+repoAPIPath,
			"refusing redirect from https://"+testHost+" to https://"+elsewhereHost),
		Entry("to a subdomain, which go-gh would send the token to",
			"https://evil."+testHost+apiRoot+repoAPIPath,
			"refusing redirect from https://"+testHost+" to https://evil."+testHost),
		Entry("to http on the same host",
			"http://"+testHost+apiRoot+repoAPIPath,
			"refusing redirect from https://"+testHost+" to http://"+testHost),
	)

	It("follows one within the host, as for a renamed repository", func(ctx SpecContext) {
		fake.handle(repoAPIPath, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://"+testHost+apiRoot+"repositories/4242", http.StatusMovedPermanently)
		})
		fake.handle("repositories/4242", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
		})

		Expect(fake.client().DefaultBranch(ctx, project)).To(Equal("trunk"))
		Expect(fake.recorded()).To(HaveExactElements(
			HaveField("Path", apiRoot+repoAPIPath),
			HaveField("Path", apiRoot+"repositories/4242"),
		))
	})
})

var _ = Describe("a host's REST client", func() {
	It("gives each request 60 seconds and refuses redirects off the host", func() {
		opts := github.New(github.Options{}).RESTOptions(testHost)

		Expect(opts.Timeout).To(Equal(60 * time.Second))
		Expect(opts.CheckRedirect).NotTo(BeNil())
	})
})
