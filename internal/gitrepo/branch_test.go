package gitrepo_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("BranchTip", func() {
	var repo string

	BeforeEach(func() {
		repo = newRepo()
	})

	It("reads the branch, not a tag of the same name pointing elsewhere", func(ctx SpecContext) {
		git(repo, "tag", "feat")
		git(repo, "commit", "-q", "--allow-empty", "-m", "second")
		git(repo, "branch", "feat")
		tip := git(repo, "rev-parse", "HEAD")
		Expect(git(repo, "rev-parse", "refs/tags/feat")).NotTo(Equal(tip))

		Expect(gitrepo.Git{}.BranchTip(ctx, repo, "feat")).To(Equal(tip))
	})

	It("returns an empty tip, and no error, for an absent branch", func(ctx SpecContext) {
		Expect(gitrepo.Git{}.BranchTip(ctx, repo, "absent")).To(BeEmpty())
	})
})

var _ = Describe("DeleteBranch", func() {
	var repo, first, tip string

	BeforeEach(func() {
		repo = newRepo()
		first = git(repo, "rev-parse", "HEAD")
		git(repo, "commit", "-q", "--allow-empty", "-m", "second")
		git(repo, "branch", "feat")
		tip = git(repo, "rev-parse", "HEAD")
	})

	It("refuses with ErrBranchMoved when the branch is not at the expected commit", func(ctx SpecContext) {
		err := gitrepo.Git{}.DeleteBranch(ctx, repo, "feat", first)

		Expect(err).To(MatchError(gitrepo.ErrBranchMoved))
		Expect(git(repo, "rev-parse", "refs/heads/feat")).To(Equal(tip))
	})

	It("refuses with ErrBranchMoved when the branch no longer exists", func(ctx SpecContext) {
		git(repo, "branch", "-D", "feat")

		err := gitrepo.Git{}.DeleteBranch(ctx, repo, "feat", tip)
		Expect(err).To(MatchError(gitrepo.ErrBranchMoved))
		Expect(err).To(MatchError(ContainSubstring("no longer exists")))
	})

	It("deletes the branch when it is at the expected commit", func(ctx SpecContext) {
		Expect(gitrepo.Git{}.DeleteBranch(ctx, repo, "feat", tip)).To(Succeed())

		Expect(git(repo, "for-each-ref", "refs/heads/feat")).To(BeEmpty())
	})

	It("returns git's refusal for a branch checked out in a worktree", func(ctx SpecContext) {
		git(repo, "worktree", "add", "-q", beside(repo, "feat"), "feat")

		err := gitrepo.Git{}.DeleteBranch(ctx, repo, "feat", tip)
		Expect(err).To(MatchError(ContainSubstring("used by worktree")))
		Expect(err).NotTo(MatchError(gitrepo.ErrBranchMoved))
		Expect(git(repo, "rev-parse", "refs/heads/feat")).To(Equal(tip))
	})
})
