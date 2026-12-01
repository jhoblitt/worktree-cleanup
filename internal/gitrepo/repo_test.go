package gitrepo_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("IsRepo", func() {
	DescribeTable("reports whether a directory holds .git",
		func(dir func(repo string) string, want bool) {
			repo := newRepo()
			Expect(gitrepo.Git{}.IsRepo(dir(repo))).To(Equal(want))
		},
		Entry("a main worktree, whose .git is a directory", func(repo string) string {
			return repo
		}, true),
		Entry("a linked worktree, whose .git is a file", func(repo string) string {
			wt := beside(repo, "feat")
			git(repo, "worktree", "add", "-q", "-b", "feat", wt)
			return wt
		}, true),
		Entry("a plain directory inside a worktree", func(repo string) string {
			dir := filepath.Join(repo, "sub")
			Expect(os.Mkdir(dir, 0o755)).To(Succeed())
			return dir
		}, false),
	)
})

var _ = Describe("CommonDir", func() {
	var repo string

	BeforeEach(func() {
		repo = newRepo()
	})

	It("returns the same directory from the main and a linked worktree", func(ctx SpecContext) {
		wt := beside(repo, "feat")
		git(repo, "worktree", "add", "-q", "-b", "feat", wt)

		fromMain, err := gitrepo.Git{}.CommonDir(ctx, repo)
		Expect(err).NotTo(HaveOccurred())
		fromLinked, err := gitrepo.Git{}.CommonDir(ctx, wt)
		Expect(err).NotTo(HaveOccurred())

		Expect(fromMain).To(Equal(filepath.Join(repo, ".git")))
		Expect(fromLinked).To(Equal(fromMain))
	})

	It("resolves a worktree reached through a symlink", func(ctx SpecContext) {
		link := beside(repo, "link")
		Expect(os.Symlink(repo, link)).To(Succeed())

		Expect(gitrepo.Git{}.CommonDir(ctx, link)).To(Equal(filepath.Join(repo, ".git")))
	})
})

var _ = Describe("Remotes", func() {
	var repo string

	BeforeEach(func() {
		repo = newRepo()
	})

	It("lists each remote's configured URL in configuration order", func(ctx SpecContext) {
		git(repo, "remote", "add", "origin", "https://github.example.com/owner/repo.git")
		git(repo, "remote", "add", "my.fork", "git@gitlab.example.com:me/repo.git")

		Expect(gitrepo.Git{}.Remotes(ctx, repo)).To(Equal([]gitrepo.Remote{
			{Name: "origin", URL: "https://github.example.com/owner/repo.git"},
			{Name: "my.fork", URL: "git@gitlab.example.com:me/repo.git"},
		}))
	})

	It("returns no remotes, and no error, for a repository without any", func(ctx SpecContext) {
		Expect(gitrepo.Git{}.Remotes(ctx, repo)).To(BeEmpty())
	})
})
