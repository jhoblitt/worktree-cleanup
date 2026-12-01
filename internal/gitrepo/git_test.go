package gitrepo_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("Git", func() {
	var repo string

	BeforeEach(func() {
		repo = newRepo()
	})

	It("acts on the directory it is given even when GIT_DIR names another repository", func(ctx SpecContext) {
		other := beside(repo, "other")
		git(filepath.Dir(repo), "init", "-q", "-b", "main", other)
		GinkgoT().Setenv("GIT_DIR", filepath.Join(other, ".git"))
		GinkgoT().Setenv("GIT_WORK_TREE", other)

		wts, err := gitrepo.Git{}.Worktrees(ctx, repo)
		Expect(err).NotTo(HaveOccurred())
		Expect(wts).To(HaveExactElements(HaveField("Path", repo)))
	})

	It("refuses an empty directory instead of running where the process is", func(ctx SpecContext) {
		_, err := gitrepo.Git{}.Worktrees(ctx, "")
		Expect(err).To(MatchError(ContainSubstring("empty directory")))
	})

	It("runs the configured binary", func(ctx SpecContext) {
		missing := filepath.Join(GinkgoT().TempDir(), "no-such-git")

		_, err := gitrepo.Git{Binary: missing}.Worktrees(ctx, repo)
		Expect(err).To(MatchError(ContainSubstring(missing)))
	})
})
