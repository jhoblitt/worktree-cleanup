package gitrepo_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("Worktrees", func() {
	var repo, head string

	BeforeEach(func() {
		repo = newRepo()
		head = git(repo, "rev-parse", "HEAD")
	})

	It("lists the main worktree first, then branch and detached worktrees", func(ctx SpecContext) {
		feat := beside(repo, "feat")
		git(repo, "worktree", "add", "-q", "-b", "feat", feat)
		det := beside(repo, "det")
		git(repo, "worktree", "add", "-q", "--detach", det)

		wts, err := gitrepo.Git{}.Worktrees(ctx, repo)
		Expect(err).NotTo(HaveOccurred())
		Expect(wts).To(HaveLen(3))
		Expect(wts[0]).To(Equal(gitrepo.Worktree{Path: repo, Head: head, Branch: "main", Main: true}))
		Expect(wts[1:]).To(ConsistOf(
			gitrepo.Worktree{Path: feat, Head: head, Branch: "feat"},
			gitrepo.Worktree{Path: det, Head: head, Detached: true},
		))
	})

	It("keeps a lock reason containing spaces whole", func(ctx SpecContext) {
		wt := beside(repo, "usb")
		git(repo, "worktree", "add", "-q", "-b", "usb", wt)
		git(repo, "worktree", "lock", "--reason", "on a removable disk, do not prune", wt)

		Expect(gitrepo.Git{}.Worktrees(ctx, repo)).To(ContainElement(gitrepo.Worktree{
			Path: wt, Head: head, Branch: "usb",
			Locked: true, LockReason: "on a removable disk, do not prune",
		}))
	})

	It("reports a lock given no reason", func(ctx SpecContext) {
		wt := beside(repo, "held")
		git(repo, "worktree", "add", "-q", "-b", "held", wt)
		git(repo, "worktree", "lock", wt)

		Expect(gitrepo.Git{}.Worktrees(ctx, repo)).To(ContainElement(gitrepo.Worktree{
			Path: wt, Head: head, Branch: "held", Locked: true,
		}))
	})

	It("reports a worktree whose directory was deleted as prunable", func(ctx SpecContext) {
		wt := beside(repo, "gone")
		git(repo, "worktree", "add", "-q", "-b", "gone", wt)
		Expect(os.RemoveAll(wt)).To(Succeed())

		Expect(gitrepo.Git{}.Worktrees(ctx, repo)).To(ContainElement(gitrepo.Worktree{
			Path: wt, Head: head, Branch: "gone",
			Prunable: true, PrunableReason: "gitdir file points to non-existent location",
		}))
	})

	It("lists a bare repository as its main entry, without a commit", func(ctx SpecContext) {
		bare := beside(repo, "bare.git")
		git(filepath.Dir(repo), "clone", "-q", "--bare", repo, bare)
		wt := beside(repo, "from-bare")
		git(bare, "worktree", "add", "-q", "-b", "feat", wt)

		Expect(gitrepo.Git{}.Worktrees(ctx, bare)).To(Equal([]gitrepo.Worktree{
			{Path: bare, Main: true, Bare: true},
			{Path: wt, Head: head, Branch: "feat"},
		}))
	})
})

var _ = Describe("RemoveWorktree", func() {
	var repo, wt string

	BeforeEach(func() {
		repo = newRepo()
		wt = beside(repo, "feat")
		git(repo, "worktree", "add", "-q", "-b", "feat", wt)
	})

	It("returns git's refusal for a worktree holding an untracked file", func(ctx SpecContext) {
		writeFile(wt, "notes.txt", "keep me\n")

		err := gitrepo.Git{}.RemoveWorktree(ctx, repo, wt)
		Expect(err).To(MatchError(And(
			ContainSubstring("git worktree remove"),
			ContainSubstring("contains modified or untracked files"),
		)))
		Expect(filepath.Join(wt, "notes.txt")).To(BeAnExistingFile())
	})

	It("returns git's refusal for an untracked file despite status.showUntrackedFiles=no", func(ctx SpecContext) {
		git(wt, "config", "status.showUntrackedFiles", "no")
		writeFile(wt, "newdir/u.txt", "keep me\n")

		err := gitrepo.Git{}.RemoveWorktree(ctx, repo, wt)
		Expect(err).To(MatchError(ContainSubstring("contains modified or untracked files")))
		Expect(filepath.Join(wt, "newdir", "u.txt")).To(BeAnExistingFile())
	})

	It("removes a clean worktree", func(ctx SpecContext) {
		Expect(gitrepo.Git{}.RemoveWorktree(ctx, repo, wt)).To(Succeed())

		Expect(wt).NotTo(BeAnExistingFile())
		Expect(git(repo, "worktree", "list", "--porcelain")).NotTo(ContainSubstring(wt))
	})
})
