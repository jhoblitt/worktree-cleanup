package cleanup_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("removing a worktree", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
		f.opts.Prune = true
		f.mergedPR()
	})

	It("removes the worktree, then deletes its branch where HEAD left it", func(ctx SpecContext) {
		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(removed("merged PR #12", prURL(12)))}))
		Expect(f.calls).To(Equal([]string{
			"remove-worktree " + repoDir + " " + linkedPath,
			"delete-branch " + repoDir + " feature " + head,
		}))
	})

	It("removes a detached worktree without deleting any branch", func(ctx SpecContext) {
		f.linked.Branch, f.linked.Detached = "", true

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(removed("merged PR #12", prURL(12)))}))
		Expect(f.calls).To(Equal([]string{"remove-worktree " + repoDir + " " + linkedPath}))
		Expect(f.git.BranchTipCallCount()).To(BeZero())
	})

	It("reports a removal git refused as an error and leaves the branch", func(ctx SpecContext) {
		f.removeErr = errors.New("removing worktree " + linkedPath + ": git worktree remove: exit status 128: fatal: contains modified or untracked files")

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		want := f.row(failed(f.removeErr.Error()))
		want.ChangeURL = prURL(12)
		Expect(rows).To(Equal([]cleanup.Row{want}))
		Expect(f.git.DeleteBranchCallCount()).To(BeZero())
	})

	It("reports the branch kept when it moved after the removal check", func(ctx SpecContext) {
		f.deleteErr = fmt.Errorf("deleting branch feature: at %s, expected %s: %w", moved, head, gitrepo.ErrBranchMoved)

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(removed(
			"merged PR #12; branch kept: deleting branch feature: at "+moved+", expected "+head+": branch moved",
			prURL(12)))}))
	})

	It("never deletes a branch a forge named as its default, even one named after the default-branch check",
		func(ctx SpecContext) {
			f.remote.holding[upstream] = nil
			names := []string{"main", "feature"}
			f.forge.DefaultBranchStub = func(context.Context, forge.Project) (string, error) {
				name := names[0]
				names = names[1:]
				return name, nil
			}
			f.remote.contains[revision{upstream, "feature"}] = true

			rows, err := f.run(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(rows).To(Equal([]cleanup.Row{f.row(removed("on feature; branch kept: default branch feature", ""))}))
			Expect(f.calls).To(Equal([]string{"remove-worktree " + repoDir + " " + linkedPath}))
		})

	It("touches nothing in a dry run", func(ctx SpecContext) {
		f.opts.Prune = false

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(wouldRemove("merged PR #12", prURL(12)))}))
		Expect(f.git.RemoveWorktreeCallCount()).To(BeZero())
		Expect(f.git.DeleteBranchCallCount()).To(BeZero())
		Expect(f.git.WorktreesCallCount()).To(Equal(1), "no re-check without a removal to guard")
	})

	DescribeTable("aborts when the worktree changed after it was scanned",
		func(ctx SpecContext, change func(*fixture), want outcome) {
			expected := f.row(want)
			expected.ChangeURL = prURL(12)
			f.duringForge = func() { change(f) }

			rows, err := f.run(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(rows).To(Equal([]cleanup.Row{expected}))
			Expect(f.calls).To(BeEmpty())
		},
		Entry("HEAD moved, as the listing shows",
			func(f *fixture) { f.linked.Head = moved },
			keep("changed since scan: HEAD now "+moved)),
		Entry("HEAD moved, as inspection shows",
			func(f *fixture) { f.state.Head = strings.Repeat("d", 40) },
			keep("changed since scan: HEAD now "+strings.Repeat("d", 40))),
		Entry("another branch checked out",
			func(f *fixture) { f.linked.Branch = "other" },
			keep("changed since scan: on branch other")),
		Entry("HEAD detached",
			func(f *fixture) { f.linked.Branch, f.linked.Detached = "", true },
			keep("changed since scan: HEAD detached")),
		Entry("the branch tip moved",
			func(f *fixture) { f.tip = moved },
			keep("changed since scan: branch tip now "+moved)),
		Entry("the branch deleted",
			func(f *fixture) { f.tip = "" },
			keep("changed since scan: branch feature deleted")),
		Entry("locked",
			func(f *fixture) { f.linked.Locked = true },
			keep("changed since scan: locked")),
		Entry("a worktree added inside it",
			func(f *fixture) {
				f.extra = []gitrepo.Worktree{{Path: linkedPath + "/nested", Head: head, Detached: true}}
			},
			keep("changed since scan: contains worktree "+linkedPath+"/nested")),
		Entry("an untracked file",
			func(f *fixture) { f.state.Untracked = []string{"new.go"} },
			keep("changed since scan: untracked files", "new.go")),
		Entry("an operation started",
			func(f *fixture) { f.state.OperationInProgress = true },
			keep("changed since scan: operation in progress")),
		Entry("no longer listed",
			func(f *fixture) { f.gone = true },
			keep("changed since scan: no longer a worktree")),
		Entry("listing worktrees failing",
			func(f *fixture) {
				f.listErr = errors.New("listing worktrees of /src/app: git worktree list: exit status 128")
			},
			failed("listing worktrees of /src/app: git worktree list: exit status 128")),
		Entry("reading the branch tip failing",
			func(f *fixture) { f.tipErr = errors.New("reading branch feature: git rev-parse: signal: killed") },
			failed("reading branch feature: git rev-parse: signal: killed")),
		Entry("inspecting failing",
			func(f *fixture) {
				f.inspectErr[linkedPath] = errors.New("inspecting worktree " + linkedPath + ": git status: exit status 128")
			},
			failed("inspecting worktree "+linkedPath+": git status: exit status 128")),
	)

	It("finishes an in-flight removal when canceled and stops before the next worktree", func(spec SpecContext) {
		ctx, cancel := context.WithCancel(spec)
		defer cancel()
		second := gitrepo.Worktree{Path: "/src/worktrees/second", Head: head, Branch: "second"}
		f.extra = []gitrepo.Worktree{second}
		var removeCtxErr, deleteCtxErr error
		f.onRemove = func(ctx context.Context) {
			cancel()
			removeCtxErr = ctx.Err()
		}
		f.onDelete = func(ctx context.Context) { deleteCtxErr = ctx.Err() }

		rows, err := f.run(ctx)
		Expect(err).To(MatchError(context.Canceled))
		Expect(rows).To(Equal([]cleanup.Row{f.row(removed("merged PR #12", prURL(12)))}))
		Expect(f.calls).To(Equal([]string{
			"remove-worktree " + repoDir + " " + linkedPath,
			"delete-branch " + repoDir + " feature " + head,
		}))
		Expect(removeCtxErr).NotTo(HaveOccurred(), "git worktree remove runs uncanceled")
		Expect(deleteCtxErr).NotTo(HaveOccurred(), "git branch -D runs uncanceled")
		Expect(f.inspected).NotTo(ContainElement(second.Path))
	})

	It("reports a removal git refused while the run was being canceled, then returns the context's error",
		func(spec SpecContext) {
			ctx, cancel := context.WithCancel(spec)
			defer cancel()
			f.removeErr = errors.New("removing worktree " + linkedPath + ": git worktree remove: exit status 128: " +
				"fatal: '" + linkedPath + "' contains modified or untracked files, use --force to delete it")
			f.onRemove = func(context.Context) { cancel() }

			rows, err := f.run(ctx)
			Expect(err).To(MatchError(context.Canceled))
			want := f.row(failed(f.removeErr.Error()))
			want.ChangeURL = prURL(12)
			Expect(rows).To(Equal([]cleanup.Row{want}))
			Expect(f.git.DeleteBranchCallCount()).To(BeZero())
		})

	It("reports no row for a worktree whose decision cancellation cut short", func(spec SpecContext) {
		ctx, cancel := context.WithCancel(spec)
		defer cancel()
		f.duringForge = cancel

		rows, err := f.run(ctx)
		Expect(err).To(MatchError(context.Canceled))
		Expect(rows).To(BeEmpty())
		Expect(f.calls).To(BeEmpty())
	})
})
