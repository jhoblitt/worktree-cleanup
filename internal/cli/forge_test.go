package cli_test

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/cleanup/cleanupfakes"
	"github.com/jhoblitt/worktree-cleanup/internal/cli"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
	"github.com/jhoblitt/worktree-cleanup/internal/remote"
)

var gitlabProject = forge.Project{Kind: forge.GitLab, Host: "gitlab.example.com", Path: "group/sub/app"}

var _ = Describe("the forge router", func() {
	var (
		github, gitlab *cleanupfakes.FakeForge
		router         cleanup.Forge
	)

	BeforeEach(func() {
		github, gitlab = &cleanupfakes.FakeForge{}, &cleanupfakes.FakeForge{}
		router = cli.NewRouter(github, gitlab)
	})

	DescribeTable("hands every call about a project to its forge's client and returns the client's answer",
		func(ctx SpecContext, p forge.Project, client func() (used, unused *cleanupfakes.FakeForge)) {
			used, unused := client()
			missing := errors.New("getting project " + p.String() + ": not found")
			used.ExistsReturns(missing)
			used.ChangesReturns([]forge.Change{{Number: 12, State: forge.Merged, Head: prHead}}, nil)
			used.ContainsReturns(true, nil)
			used.DefaultBranchReturns("trunk", nil)
			used.ClosedChangesReturns(map[forge.Project][]forge.Change{p: {{Number: 17, State: forge.Closed, Head: prHead}}}, nil)

			Expect(router.Exists(ctx, p)).To(MatchError(missing))
			changes, err := router.Changes(ctx, p, head)
			Expect(err).NotTo(HaveOccurred())
			Expect(changes).To(Equal([]forge.Change{{Number: 12, State: forge.Merged, Head: prHead}}))
			closed, err := router.ClosedChanges(ctx, []forge.Project{p}, head)
			Expect(err).NotTo(HaveOccurred())
			Expect(closed).To(Equal(map[forge.Project][]forge.Change{p: {{Number: 17, State: forge.Closed, Head: prHead}}}))
			contains, err := router.Contains(ctx, p, head, prHead)
			Expect(err).NotTo(HaveOccurred())
			Expect(contains).To(BeTrue())
			branch, err := router.DefaultBranch(ctx, p)
			Expect(err).NotTo(HaveOccurred())
			Expect(branch).To(Equal("trunk"))

			_, gotProject := used.ExistsArgsForCall(0)
			Expect(gotProject).To(Equal(p))
			_, gotProject, sha := used.ChangesArgsForCall(0)
			Expect([]any{gotProject, sha}).To(Equal([]any{p, head}))
			_, gotProjects, sha := used.ClosedChangesArgsForCall(0)
			Expect([]any{gotProjects, sha}).To(Equal([]any{[]forge.Project{p}, head}))
			_, gotProject, ancestor, descendant := used.ContainsArgsForCall(0)
			Expect([]any{gotProject, ancestor, descendant}).To(Equal([]any{p, head, prHead}))
			_, gotProject = used.DefaultBranchArgsForCall(0)
			Expect(gotProject).To(Equal(p))
			Expect(unused.Invocations()).To(BeEmpty())
		},
		Entry("a GitHub project", upstream, func() (used, unused *cleanupfakes.FakeForge) { return github, gitlab }),
		Entry("a GitLab project", gitlabProject, func() (used, unused *cleanupfakes.FakeForge) { return gitlab, github }),
	)

	It("refuses a project on a forge it has no client for", func(ctx SpecContext) {
		p := forge.Project{Kind: forge.Kind(9), Host: "example.com", Path: "acme/app"}
		const want = "project example.com/acme/app: no client for forge Kind(9)"

		Expect(router.Exists(ctx, p)).To(MatchError(want))
		_, err := router.Changes(ctx, p, head)
		Expect(err).To(MatchError(want))
		_, err = router.Contains(ctx, p, head, prHead)
		Expect(err).To(MatchError(want))
		_, err = router.DefaultBranch(ctx, p)
		Expect(err).To(MatchError(want))
		_, err = router.ClosedChanges(ctx, []forge.Project{upstream, p}, head)
		Expect(err).To(MatchError(want))
		Expect(github.Invocations()).To(BeEmpty())
		Expect(gitlab.Invocations()).To(BeEmpty())
	})

	It("asks each forge's client once about its own projects and merges their answers", func(ctx SpecContext) {
		fork := forge.Project{Kind: forge.GitHub, Host: "github.example.com", Path: "someone/app"}
		github.ClosedChangesReturns(map[forge.Project][]forge.Change{fork: {{Number: 17, State: forge.Closed}}}, nil)
		gitlab.ClosedChangesReturns(map[forge.Project][]forge.Change{gitlabProject: {{Number: 4, State: forge.Closed}}}, nil)

		closed, err := router.ClosedChanges(ctx, []forge.Project{upstream, gitlabProject, fork}, head)

		Expect(err).NotTo(HaveOccurred())
		Expect(closed).To(Equal(map[forge.Project][]forge.Change{
			fork:          {{Number: 17, State: forge.Closed}},
			gitlabProject: {{Number: 4, State: forge.Closed}},
		}))
		Expect(github.ClosedChangesCallCount()).To(Equal(1))
		_, asked, _ := github.ClosedChangesArgsForCall(0)
		Expect(asked).To(Equal([]forge.Project{upstream, fork}))
		Expect(gitlab.ClosedChangesCallCount()).To(Equal(1))
		_, asked, _ = gitlab.ClosedChangesArgsForCall(0)
		Expect(asked).To(Equal([]forge.Project{gitlabProject}))
	})

	It("returns a client's failure to find closed changes", func(ctx SpecContext) {
		failure := errors.New("searching pull requests: 422 Validation Failed")
		github.ClosedChangesReturns(nil, failure)

		_, err := router.ClosedChanges(ctx, []forge.Project{upstream, gitlabProject}, head)

		Expect(err).To(MatchError(failure))
	})
})

var _ = Describe("ProjectsOf", func() {
	It("returns the project of each remote on a known forge host, in order, and skips the rest", func() {
		projects := cli.ProjectsOf(remote.Classifier{
			GitHubHosts: []string{"github.example.com"},
			GitLabHosts: []string{"gitlab.example.com"},
		})

		Expect(projects([]gitrepo.Remote{
			{Name: "upstream", URL: "https://gitlab.example.com/group/sub/app.git"},
			{Name: "mirror", URL: "https://example.com/acme/app.git"},
			{Name: "local", URL: "../app.git"},
			{Name: "origin", URL: "git@github.example.com:acme/app.git"},
		})).To(Equal([]forge.Project{gitlabProject, upstream}))
	})
})
