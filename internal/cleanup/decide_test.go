package cleanup_test

import (
	"bytes"
	"errors"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("deciding a linked worktree", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
	})

	DescribeTable("in a dry run",
		func(ctx SpecContext, setup func(*fixture), want outcome) {
			setup(f)
			rows, err := f.run(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(rowsAt(rows, linkedPath)).To(Equal([]cleanup.Row{f.row(want)}))
			Expect(f.calls).To(BeEmpty(), "a dry run removes nothing")
		},

		// Rules that read the worktree listing.
		Entry("locked without a reason",
			func(f *fixture) { f.linked.Locked = true },
			keep("locked")),
		Entry("locked with a reason",
			func(f *fixture) { f.linked.Locked, f.linked.LockReason = true, "agent at work" },
			keep("locked: agent at work")),
		Entry("prunable",
			func(f *fixture) {
				f.linked.Prunable, f.linked.PrunableReason = true, "gitdir file points to non-existent location"
			},
			keep("prunable: run git worktree prune if intended")),
		Entry("holding the working directory at its root, ahead of holding another worktree",
			func(f *fixture) {
				f.opts.WorkDir = linkedPath
				f.extra = []gitrepo.Worktree{{Path: linkedPath + "/vendor/nested", Head: head, Detached: true}}
			},
			keep("current directory")),
		Entry("holding the working directory below its root",
			func(f *fixture) { f.opts.WorkDir = linkedPath + "/cmd/tool" },
			keep("current directory")),
		Entry("prunable, ahead of holding the working directory",
			func(f *fixture) {
				f.linked.Prunable = true
				f.opts.WorkDir = linkedPath
			},
			keep("prunable: run git worktree prune if intended")),
		Entry("beside a working directory its path prefixes without containing",
			func(f *fixture) { f.opts.WorkDir = linkedPath + "-v2" },
			wouldRemove("on main", "")),
		Entry("holding another worktree",
			func(f *fixture) {
				f.extra = []gitrepo.Worktree{{Path: linkedPath + "/vendor/nested", Head: head, Detached: true}}
			},
			keep("contains worktree "+linkedPath+"/vendor/nested")),
		Entry("beside a worktree whose path it prefixes without containing",
			func(f *fixture) { f.extra = []gitrepo.Worktree{{Path: linkedPath + "-v2", Head: head, Branch: "v2"}} },
			wouldRemove("on main", "")),

		// Rules that read the worktree's state.
		Entry("tracked changes, listing ten of them, ahead of untracked files",
			func(f *fixture) { f.state.Tracked, f.state.Untracked = paths(12), []string{"notes.txt"} },
			keep("uncommitted changes", paths(10)...)),
		Entry("untracked files",
			func(f *fixture) { f.state.Untracked = []string{"notes.txt", "tmp/scratch.go"} },
			keep("untracked files", "notes.txt", "tmp/scratch.go")),
		Entry("assume-unchanged or skip-worktree paths",
			func(f *fixture) { f.state.SkipFlagged = []string{"config/local.yaml"} },
			keep("assume-unchanged/skip-worktree paths", "config/local.yaml")),
		Entry("submodules, ahead of an operation in progress",
			func(f *fixture) { f.state.HasSubmodules, f.state.OperationInProgress = true, true },
			keep("has submodules")),
		Entry("an operation in progress, ahead of ignored files",
			func(f *fixture) {
				f.state.OperationInProgress = true
				f.state.Ignored = []string{".superpowers/"}
			},
			keep("operation in progress")),
		Entry("ignored entries the disposable list does not cover",
			func(f *fixture) {
				f.state.Ignored = []string{"bin/", ".superpowers/", "pkg/x.test", ".claude/settings.local.json"}
			},
			keep("ignored files not disposable", ".superpowers/", ".claude/settings.local.json")),
		Entry("activity within the idle window",
			func(f *fixture) { f.state.LastActivity = now.Add(-(64*time.Minute + 40*time.Second)) },
			keep("active 1h5m ago")),
		Entry("no forge remote",
			func(f *fixture) { f.projects = nil },
			keep("no forge remote")),

		// The forge stage, once the live projects are known.
		Entry("on the default branch, in a bare repository's linked worktree, despite a merged PR containing HEAD",
			func(f *fixture) {
				f.main = gitrepo.Worktree{Path: repoDir, Bare: true, Main: true}
				f.linked.Branch = "main"
				f.mergedPR()
			},
			keep("default branch main")),
		Entry("on a default branch named other than main",
			func(f *fixture) {
				f.linked.Branch = "trunk"
				f.remote.defaultBranch[upstream] = "trunk"
				f.mergedPR()
			},
			keep("default branch trunk")),
		Entry("on the default branch of a second project only",
			func(f *fixture) {
				f.projects = []forge.Project{upstream, fork}
				f.linked.Branch = "develop"
				f.remote.defaultBranch[fork] = "develop"
				f.mergedPR()
			},
			keep("default branch develop")),
		Entry("on a branch named main where the default branch is another",
			func(f *fixture) {
				f.linked.Branch = "main"
				f.remote.defaultBranch[upstream] = "trunk"
				f.mergedPR()
			},
			wouldRemove("merged PR #12", prURL(12))),

		// The forge stage.
		Entry("an open PR",
			func(f *fixture) {
				f.remote.holding[upstream] = []forge.Change{{Number: 7, State: forge.Open, Head: prHead, URL: prURL(7)}}
			},
			keepFor("open PR #7", prURL(7))),
		Entry("an open MR",
			func(f *fixture) {
				f.projects = []forge.Project{gitlabProject}
				f.remote.holding[gitlabProject] = []forge.Change{{Number: 7, State: forge.Open, Head: prHead, URL: mrURL(7)}}
			},
			keepFor("open MR !7", mrURL(7))),
		Entry("an open PR beside a merged one containing HEAD",
			func(f *fixture) {
				f.mergedPR()
				f.remote.holding[upstream] = append(f.remote.holding[upstream],
					forge.Change{Number: 7, State: forge.Open, Head: moved, URL: prURL(7)})
			},
			keepFor("open PR #7", prURL(7))),
		Entry("an open PR in a second project beside a merged one in the first",
			func(f *fixture) {
				f.projects = []forge.Project{fork, upstream}
				f.remote.holding[fork] = []forge.Change{{Number: 5, State: forge.Merged, Head: prHead, URL: "https://github.example.com/someone/app/pull/5"}}
				f.remote.contains[revision{fork, prHead}] = true
				f.remote.holding[upstream] = []forge.Change{{Number: 7, State: forge.Open, Head: moved, URL: prURL(7)}}
			},
			keepFor("open PR #7", prURL(7))),
		Entry("a merged PR whose head contains HEAD",
			func(f *fixture) { f.mergedPR() },
			wouldRemove("merged PR #12", prURL(12))),
		Entry("a closed MR whose head contains HEAD",
			func(f *fixture) {
				f.projects = []forge.Project{gitlabProject}
				f.remote.holding[gitlabProject] = []forge.Change{{Number: 12, State: forge.Closed, Head: prHead, URL: mrURL(12)}}
				f.remote.contains[revision{gitlabProject, prHead}] = true
			},
			wouldRemove("closed MR !12", mrURL(12))),
		Entry("HEAD on the default branch",
			func(*fixture) {},
			wouldRemove("on main", "")),
		Entry("a merged PR whose head does not contain HEAD, as with commits on top or a merge-commit tip",
			func(f *fixture) {
				f.mergedPR()
				f.remote.contains[revision{upstream, prHead}] = false
				f.remote.contains[revision{upstream, "main"}] = false
			},
			keep("no merged/closed change contains HEAD")),
		Entry("a merged PR whose head the forge no longer holds",
			func(f *fixture) {
				f.mergedPR()
				f.remote.unknown[revision{upstream, prHead}] = true
				f.remote.contains[revision{upstream, "main"}] = false
			},
			keep("no merged/closed change contains HEAD")),

		// The last resort: changes only ClosedChanges finds.
		Entry("a closed PR only the search finds, whose head contains HEAD",
			func(f *fixture) {
				f.closedPR()
				f.remote.contains[revision{upstream, "main"}] = false
			},
			wouldRemove("closed PR #17", prURL(17))),
		Entry("HEAD on the default branch as well as in a closed PR only the search finds",
			func(f *fixture) { f.closedPR() },
			wouldRemove("on main", "")),
		Entry("an open PR only the search finds, beside a closed one containing HEAD",
			func(f *fixture) {
				f.closedPR()
				f.remote.contains[revision{upstream, "main"}] = false
				f.remote.closed[upstream] = append(f.remote.closed[upstream],
					forge.Change{Number: 7, State: forge.Open, Head: moved, URL: prURL(7)})
			},
			keepFor("open PR #7", prURL(7))),
		Entry("a closed PR only the search finds, whose head does not contain HEAD",
			func(f *fixture) {
				f.closedPR()
				f.remote.contains[revision{upstream, "main"}] = false
				f.remote.contains[revision{upstream, prHead}] = false
			},
			keep("no merged/closed change contains HEAD")),
		Entry("a search that fails",
			func(f *fixture) {
				f.remote.contains[revision{upstream, "main"}] = false
				f.remote.closedErr = errors.New("searching pull requests: 422 Validation Failed")
			},
			failed("searching pull requests: 422 Validation Failed")),
		Entry("HEAD unknown to every project",
			func(f *fixture) {
				f.projects = []forge.Project{fork, upstream}
				delete(f.remote.holding, upstream)
			},
			keep("HEAD not on forge (never pushed?)")),
		Entry("a missing project dropped while another proves containment",
			func(f *fixture) {
				f.projects = []forge.Project{fork, upstream}
				f.remote.missing[fork] = true
				f.mergedPR()
			},
			wouldRemove("merged PR #12", prURL(12))),
		Entry("every project missing",
			func(f *fixture) { f.remote.missing[upstream] = true },
			keep("no reachable forge project")),
		Entry("a project check that fails",
			func(f *fixture) {
				f.remote.existsErr[upstream] = errors.New("getting project github.example.com/acme/app: 503 Service Unavailable")
			},
			failed("getting project github.example.com/acme/app: 503 Service Unavailable")),
		Entry("a change listing that fails",
			func(f *fixture) { f.remote.changesErr[upstream] = errors.New("listing pull requests: 403 Forbidden") },
			failed("listing pull requests: 403 Forbidden")),
		Entry("a change listing that fails beside a merged PR containing HEAD",
			func(f *fixture) {
				f.projects = []forge.Project{upstream, gitlabProject}
				f.mergedPR()
				f.remote.changesErr[gitlabProject] = errors.New("listing merge requests: 502 Bad Gateway")
			},
			failed("listing merge requests: 502 Bad Gateway")),
		Entry("a containment check that fails",
			func(f *fixture) {
				f.mergedPR()
				f.remote.containsErr[revision{upstream, prHead}] = errors.New("comparing commits: 500 Internal Server Error")
			},
			failed("comparing commits: 500 Internal Server Error")),
		Entry("a default branch lookup that fails",
			func(f *fixture) { f.remote.defaultErr = errors.New("getting project: connection reset by peer") },
			failed("getting project: connection reset by peer")),
		Entry("a change in an unknown state",
			func(f *fixture) {
				f.remote.holding[upstream] = []forge.Change{{Number: 9, Head: prHead, URL: prURL(9)}}
			},
			failed("PR #9 in github.example.com/acme/app has unknown state State(0)")),
	)

	It("makes no forge call for a worktree a local rule keeps", func(ctx SpecContext) {
		f.state.Untracked = []string{"notes.txt"}

		_, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.forge.Invocations()).To(BeEmpty())
	})

	It("passes over a merged change with no recorded head, without asking about an empty revision", func(ctx SpecContext) {
		f.remote.holding[upstream] = []forge.Change{{Number: 12, State: forge.Merged, URL: prURL(12)}}

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(wouldRemove("on main", ""))}))
		var descendants []string
		for i := range f.forge.ContainsCallCount() {
			_, _, _, descendant := f.forge.ContainsArgsForCall(i)
			descendants = append(descendants, descendant)
		}
		Expect(descendants).To(Equal([]string{"main"}))
	})

	It("asks nothing further once no project holds HEAD", func(ctx SpecContext) {
		delete(f.remote.holding, upstream)

		_, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.forge.ChangesCallCount()).To(Equal(1))
		Expect(f.forge.ContainsCallCount()).To(BeZero())
		Expect(f.forge.DefaultBranchCallCount()).To(Equal(1), "the default-branch check alone")
		Expect(f.forge.ClosedChangesCallCount()).To(BeZero())
	})

	DescribeTable("does not search once a listed change or the default branch proves HEAD preserved",
		func(ctx SpecContext, setup func(*fixture)) {
			f.closedPR()
			setup(f)

			_, err := f.run(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(f.forge.ClosedChangesCallCount()).To(BeZero())
		},
		Entry("a merged PR whose head contains HEAD", func(f *fixture) { f.mergedPR() }),
		Entry("HEAD on the default branch", func(*fixture) {}),
	)

	It("searches once, asking about the projects that hold HEAD, when nothing else proves it preserved",
		func(ctx SpecContext) {
			f.projects = []forge.Project{fork, upstream, gitlabProject}
			f.remote.holding[gitlabProject] = nil
			f.remote.contains[revision{upstream, "main"}] = false

			_, err := f.run(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(f.forge.ClosedChangesCallCount()).To(Equal(1))
			_, projects, sha := f.forge.ClosedChangesArgsForCall(0)
			Expect(projects).To(Equal([]forge.Project{upstream, gitlabProject}))
			Expect(sha).To(Equal(head))
		})

	It("asks no project for a default branch on behalf of a detached worktree", func(ctx SpecContext) {
		f.linked.Branch, f.linked.Detached = "", true
		delete(f.remote.holding, upstream)

		_, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.forge.DefaultBranchCallCount()).To(BeZero())
	})

	It("warns about a project the forge reports missing", func(ctx SpecContext) {
		var logs bytes.Buffer
		DeferCleanup(slog.SetDefault, slog.Default())
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
		f.projects = []forge.Project{fork, upstream}
		f.remote.missing[fork] = true

		_, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(logs.String()).To(SatisfyAll(
			ContainSubstring(`level=WARN msg="ignoring missing forge project"`),
			ContainSubstring("project="+fork.String()),
		))
	})

	It("never asks a missing project about HEAD", func(ctx SpecContext) {
		f.projects = []forge.Project{fork, upstream}
		f.remote.missing[fork] = true

		_, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.forge.ChangesCallCount()).To(Equal(1))
		_, asked, _ := f.forge.ChangesArgsForCall(0)
		Expect(asked).To(Equal(upstream))
	})
})
