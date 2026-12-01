package gitrepo_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("Inspect", func() {
	var repo, wt string

	BeforeEach(func() {
		repo = newRepo()
		wt = beside(repo, "feat")
		git(repo, "worktree", "add", "-q", "-b", "feat", wt)
	})

	It("reports a clean worktree as its HEAD and nothing else", func(ctx SpecContext) {
		state := inspect(ctx, wt)

		Expect(state.Head).To(Equal(git(wt, "rev-parse", "HEAD")))
		Expect(state.Tracked).To(BeEmpty())
		Expect(state.Untracked).To(BeEmpty())
		Expect(state.Ignored).To(BeEmpty())
		Expect(state.SkipFlagged).To(BeEmpty())
		Expect(state.HasSubmodules).To(BeFalse())
		Expect(state.OperationInProgress).To(BeFalse())
	})

	It("reports a modified tracked file", func(ctx SpecContext) {
		writeFile(wt, "a.txt", "changed\n")

		Expect(inspect(ctx, wt).Tracked).To(Equal([]string{"a.txt"}))
	})

	It("reports a staged rename once, under its new path", func(ctx SpecContext) {
		git(wt, "mv", "a.txt", "renamed a.txt")

		state := inspect(ctx, wt)
		Expect(state.Tracked).To(Equal([]string{"renamed a.txt"}))
		Expect(state.Untracked).To(BeEmpty())
	})

	It("reports an untracked file in a subdirectory despite status.showUntrackedFiles=no", func(ctx SpecContext) {
		git(wt, "config", "status.showUntrackedFiles", "no")
		writeFile(wt, "newdir/sub/u.txt", "u\n")

		Expect(inspect(ctx, wt).Untracked).To(Equal([]string{"newdir/sub/u.txt"}))
	})

	It("reports a pattern-matched ignored directory once and an ignored file by its path", func(ctx SpecContext) {
		commitFile(wt, ".gitignore", "_output/\n*.test\n")
		commitFile(wt, "pkg/p.go", "package pkg\n")
		writeFile(wt, "_output/bin/tool", "binary\n")
		writeFile(wt, "_output/build.log", "log\n")
		writeFile(wt, "pkg/x.test", "binary\n")

		state := inspect(ctx, wt)
		Expect(state.Ignored).To(ConsistOf("_output/", "pkg/x.test"))
		Expect(state.Untracked).To(BeEmpty())
	})

	It("reports skip-worktree and assume-unchanged paths that status hides", func(ctx SpecContext) {
		commitFile(wt, "skipped.txt", "s\n")
		commitFile(wt, "assumed.txt", "a\n")
		git(wt, "update-index", "--skip-worktree", "skipped.txt")
		git(wt, "update-index", "--assume-unchanged", "assumed.txt")
		writeFile(wt, "skipped.txt", "changed\n")
		writeFile(wt, "assumed.txt", "changed\n")

		state := inspect(ctx, wt)
		Expect(state.SkipFlagged).To(ConsistOf("skipped.txt", "assumed.txt"))
		Expect(state.Tracked).To(BeEmpty())
	})

	It("reports a modified submodule despite diff.ignoreSubmodules=all", func(ctx SpecContext) {
		lib := newRepo()
		git(wt, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
		git(wt, "commit", "-q", "-m", "add lib")
		git(wt, "config", "diff.ignoreSubmodules", "all")
		writeFile(wt, "lib/a.txt", "changed\n")

		Expect(inspect(ctx, wt).Tracked).To(Equal([]string{"lib"}))
	})

	It("reports a .gitmodules file at the root as submodules", func(ctx SpecContext) {
		writeFile(wt, ".gitmodules", "")

		Expect(inspect(ctx, wt).HasSubmodules).To(BeTrue())
	})

	DescribeTable("reports an operation in progress",
		func(ctx SpecContext, start func(wt string)) {
			start(wt)

			state := inspect(ctx, wt)
			Expect(state.OperationInProgress).To(BeTrue())
			Expect(state.Tracked).To(BeEmpty(), "no other rule would keep the worktree")
		},
		Entry("an interactive rebase stopped at a break", func(wt string) {
			git(wt, "commit", "-q", "--allow-empty", "-m", "second")
			git(wt, "-c", `sequence.editor=printf 'break\n' >`, "rebase", "-q", "-i", "HEAD~1")
		}),
		Entry("a merge stopped before its commit", func(wt string) {
			git(wt, "switch", "-q", "-c", "side")
			git(wt, "commit", "-q", "--allow-empty", "-m", "side")
			git(wt, "switch", "-q", "feat")
			git(wt, "merge", "-q", "--no-ff", "--no-commit", "side")
		}),
		Entry("a bisect", func(wt string) { git(wt, "bisect", "start") }),
		Entry("an am or apply-based rebase, by its rebase-apply directory", func(wt string) {
			Expect(os.Mkdir(filepath.Join(gitDirOf(wt), "rebase-apply"), 0o755)).To(Succeed())
		}),
		Entry("a cherry-pick, by its CHERRY_PICK_HEAD", func(wt string) {
			writeFile(gitDirOf(wt), "CHERRY_PICK_HEAD", git(wt, "rev-parse", "HEAD")+"\n")
		}),
		Entry("a revert, by its REVERT_HEAD", func(wt string) {
			writeFile(gitDirOf(wt), "REVERT_HEAD", git(wt, "rev-parse", "HEAD")+"\n")
		}),
	)

	It("ignores an operation in progress in another worktree", func(ctx SpecContext) {
		git(repo, "bisect", "start")

		Expect(inspect(ctx, wt).OperationInProgress).To(BeFalse())
	})

	It("refuses a directory below the worktree root", func(ctx SpecContext) {
		sub := filepath.Join(wt, "sub")
		Expect(os.Mkdir(sub, 0o755)).To(Succeed())

		_, err := gitrepo.Git{}.Inspect(ctx, sub)
		Expect(err).To(MatchError(ContainSubstring("not a worktree root")))
	})

	It("refuses an unborn branch, even beside a file named HEAD", func(ctx SpecContext) {
		git(wt, "switch", "-q", "--orphan", "unborn")
		writeFile(wt, "HEAD", "not a ref\n")

		_, err := gitrepo.Git{}.Inspect(ctx, wt)
		Expect(err).To(MatchError(ContainSubstring("HEAD does not name a commit")))
	})

	Describe("LastActivity", func() {
		var gitDir string

		BeforeEach(func() {
			gitDir = git(wt, "rev-parse", "--absolute-git-dir")
			for _, name := range []string{"HEAD", "index", "logs/HEAD"} {
				setMtime(filepath.Join(gitDir, name), base)
			}
		})

		// The index is now older than every file it records, so a status
		// allowed to refresh the index would rewrite it and move its mtime
		// to the present: these specs also pin GIT_OPTIONAL_LOCKS=0.
		DescribeTable("is the newest of the worktree's HEAD, index, and logs/HEAD",
			func(ctx SpecContext, newest string) {
				setMtime(filepath.Join(gitDir, newest), base.Add(time.Hour))

				Expect(inspect(ctx, wt).LastActivity).To(BeTemporally("==", base.Add(time.Hour)))
			},
			Entry("HEAD", "HEAD"),
			Entry("index", "index"),
			Entry("logs/HEAD", "logs/HEAD"),
		)

		It("skips a missing file", func(ctx SpecContext) {
			Expect(os.Remove(filepath.Join(gitDir, "logs", "HEAD"))).To(Succeed())

			Expect(inspect(ctx, wt).LastActivity).To(BeTemporally("==", base))
		})

		It("moves forward after a commit in the worktree", func(ctx SpecContext) {
			before := inspect(ctx, wt).LastActivity
			commitFile(wt, "b.txt", "b\n")

			Expect(inspect(ctx, wt).LastActivity).To(BeTemporally(">", before))
		})
	})
})

// base is an mtime older than any file a spec creates.
var base = time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)

func inspect(ctx context.Context, wt string) gitrepo.LocalState {
	GinkgoHelper()
	state, err := gitrepo.Git{}.Inspect(ctx, wt)
	Expect(err).NotTo(HaveOccurred())
	return state
}

// gitDirOf returns the worktree's own git directory.
func gitDirOf(wt string) string {
	GinkgoHelper()
	return git(wt, "rev-parse", "--absolute-git-dir")
}

func setMtime(path string, mtime time.Time) {
	GinkgoHelper()
	Expect(os.Chtimes(path, mtime, mtime)).To(Succeed())
}
