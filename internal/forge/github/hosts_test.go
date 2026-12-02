package github_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

var _ = Describe("hosts", func() {
	var (
		fake   *fakeGitHub
		sought []string
	)

	BeforeEach(func() {
		fake = newFakeGitHub()
		sought = nil
		DeferCleanup(github.SetTokenForHost(func(host string) (string, string) {
			sought = append(sought, host)
			return testToken, "test"
		}))
		// Only gh's config, which lists the fake's hosts, makes a host known.
		GinkgoT().Setenv("GH_HOST", "")
		GinkgoT().Setenv("GH_TOKEN", "")
		GinkgoT().Setenv("GITHUB_TOKEN", "")
	})

	It("refuses a host gh is not configured for, seeking no token and sending nothing", func(ctx SpecContext) {
		client := github.New(github.Options{Transport: fake.transport()})

		err := client.Exists(ctx, forge.Project{Kind: forge.GitHub, Host: rogueHost, Path: testPath})

		Expect(err).To(MatchError(ContainSubstring(
			rogueHost + " is not a configured github host: run `gh auth login --hostname " + rogueHost + "`")))
		Expect(sought).To(BeEmpty())
		Expect(fake.recorded()).To(BeEmpty())
	})

	DescribeTable("admits a host and sends it the token found for it",
		func(ctx SpecContext, host, pattern string) {
			fake.mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, repoFixture(host, "trunk"))
			})
			client := github.New(github.Options{Transport: fake.transport()})

			Expect(client.Exists(ctx, forge.Project{Kind: forge.GitHub, Host: host, Path: testPath})).To(Succeed())
			Expect(sought).To(Equal([]string{host}))
			Expect(fake.recorded()).To(HaveExactElements(HaveField("Authorization", "token "+testToken)))
		},
		Entry("github.com, which needs no configuration",
			"github.com", "GET api.github.com/repos/"+testPath),
		Entry("an enterprise host gh's config lists",
			otherHost, "GET "+otherHost+apiRoot+"repos/"+testPath),
	)

	DescribeTable("refuses a host that is not a bare hostname, without echoing it",
		func(ctx SpecContext, host string) {
			client := fake.client()

			err := client.Exists(ctx, forge.Project{Kind: forge.GitHub, Host: host, Path: testPath})

			Expect(err).To(MatchError(ContainSubstring("host is not a bare hostname")))
			Expect(err.Error()).NotTo(ContainSubstring(host))
			Expect(err.Error()).NotTo(ContainSubstring("s3cret"))
			Expect(fake.recorded()).To(BeEmpty())
		},
		Entry("userinfo", "octo:s3cret@"+testHost),
		Entry("a port", testHost+":8443"),
		Entry("a scheme", "https://"+testHost),
		Entry("a path", testHost+"/api"),
	)
})
