package github_test

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

var _ = Describe("project lookup", func() {
	var (
		fake   *fakeGitHub
		client *github.Client
	)

	BeforeEach(func() {
		fake = newFakeGitHub()
		client = fake.client()
	})

	Describe("Exists", func() {
		It("succeeds for a project GitHub returns", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
			})

			Expect(client.Exists(ctx, project)).To(Succeed())
		})

		It("wraps ErrProjectNotFound when GitHub answers 404", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusNotFound, "Not Found")
			})

			Expect(client.Exists(ctx, project)).To(MatchError(forge.ErrProjectNotFound))
		})

		It("answers a repeated not-found lookup from its cache", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusNotFound, "Not Found")
			})

			Expect(client.Exists(ctx, project)).To(MatchError(forge.ErrProjectNotFound))
			Expect(client.Exists(ctx, project)).To(MatchError(forge.ErrProjectNotFound))
			Expect(fake.hits(repoAPIPath)).To(Equal(1))
		})

		It("neither classifies nor caches a server error", func(ctx SpecContext) {
			var calls atomic.Int32
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					writeError(w, http.StatusInternalServerError, "Server Error")
					return
				}
				writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
			})

			err := client.Exists(ctx, project)
			Expect(err).To(HaveOccurred())
			Expect(err).NotTo(MatchError(forge.ErrProjectNotFound))
			Expect(client.Exists(ctx, project)).To(Succeed())
			Expect(fake.hits(repoAPIPath)).To(Equal(2))
		})
	})

	Describe("DefaultBranch", func() {
		It("reads default_branch from the lookup Exists made", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
			})

			Expect(client.Exists(ctx, project)).To(Succeed())
			Expect(client.DefaultBranch(ctx, project)).To(Equal("trunk"))
			Expect(fake.hits(repoAPIPath)).To(Equal(1))
		})
	})

	DescribeTable("refuses a project it cannot address, sending nothing",
		func(ctx SpecContext, p forge.Project, want string) {
			Expect(client.Exists(ctx, p)).To(MatchError(ContainSubstring(want)))
			Expect(fake.recorded()).To(BeEmpty())
		},
		Entry("a GitLab project", forge.Project{Kind: forge.GitLab, Host: testHost, Path: testPath}, "not github"),
		Entry("a path with a third segment", forge.Project{Kind: forge.GitHub, Host: testHost, Path: "octo/widget/issues"}, "not owner/repo"),
		Entry("a dot-dot segment", forge.Project{Kind: forge.GitHub, Host: testHost, Path: "octo/.."}, "not owner/repo"),
	)

	It("keeps each host's projects apart under concurrent callers", func(ctx SpecContext) {
		branchFor := map[string]string{testHost: "trunk", "ghe.example.com": "main"}
		fake.handle("repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, repoFixture(r.Host, branchFor[r.Host]))
		})
		var projects []forge.Project
		var want []string
		for _, host := range []string{testHost, "ghe.example.com"} {
			for _, path := range []string{testPath, "octo/gadget", "octo/gizmo"} {
				projects = append(projects, forge.Project{Kind: forge.GitHub, Host: host, Path: path})
				want = append(want, branchFor[host])
			}
		}

		branches := make([]string, len(projects))
		errs := make([]error, len(projects))
		var wg sync.WaitGroup
		for i, p := range projects {
			wg.Go(func() {
				if errs[i] = client.Exists(ctx, p); errs[i] == nil {
					branches[i], errs[i] = client.DefaultBranch(ctx, p)
				}
			})
		}
		wg.Wait()

		Expect(errors.Join(errs...)).To(Succeed())
		Expect(branches).To(Equal(want))
		Expect(fake.recorded()).To(HaveLen(len(projects)), "one lookup per project")
	})
})

var _ = Describe("KnownHosts", func() {
	It("includes the host GH_HOST names", func() {
		// A host gh's config does not list, so only GH_HOST can add it.
		const host = "gh-host-only.example.com"
		GinkgoT().Setenv("GH_HOST", "")
		Expect(github.KnownHosts()).NotTo(ContainElement(host))

		GinkgoT().Setenv("GH_HOST", host)

		Expect(github.KnownHosts()).To(ContainElement(host))
	})
})
