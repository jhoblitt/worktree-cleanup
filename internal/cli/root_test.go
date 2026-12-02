package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cli"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("Run", func() {
	It("asks for repositories or --root when given neither and the working directory holds none", func(ctx SpecContext) {
		dir := tempDir()
		Expect(os.Mkdir(filepath.Join(dir, "notes"), 0o755)).To(Succeed())
		GinkgoT().Chdir(dir)
		var stdout, stderr bytes.Buffer

		err := cli.Run(ctx, []string{}, nil, &stdout, &stderr)

		Expect(err).To(MatchError("no repositories found in " + dir + ": name them as arguments or set --root"))
		Expect(stdout.String()).To(BeEmpty())
	})
})

var _ = Describe("RunWith", func() {
	var w *world

	BeforeEach(func() {
		w = newWorld()
	})

	Describe("configuration", func() {
		DescribeTable("takes --min-idle from the flag, then the environment, then the config file, then the default",
			func(ctx SpecContext, flag, env, config, reason string) {
				args := []string{newRepo(tempDir(), "app")}
				if flag != "" {
					args = append(args, "--min-idle", flag)
				}
				if env != "" {
					GinkgoT().Setenv("WORKTREE_CLEANUP_MIN_IDLE", env)
				}
				if config != "" {
					args = append(args, "--config", writeConfig("min-idle: "+config+"\n"))
				}

				Expect(w.run(ctx, args...)).To(Succeed(), "stderr: %s", w.stderr.String())
				Expect(w.stdout.String()).To(HavePrefix("keep\t" + reason + "\t"))
			},
			Entry("the default 24h passes a worktree idle for two days", "", "", "", "no forge remote"),
			Entry("the config file overrides the default", "", "", "72h", "active 48h0m ago"),
			Entry("the environment overrides the config file", "", "1h", "72h", "no forge remote"),
			Entry("the flag overrides the environment", "72h", "1h", "1h", "active 48h0m ago"),
		)

		DescribeTable("takes --root from the flag, then the environment, then the config file",
			func(ctx SpecContext, flag []string, env string, config, want []string) {
				base := tempDir()
				GinkgoT().Setenv("HOME", base)
				for _, root := range []string{"r1", "r2", "r3"} {
					newRepo(filepath.Join(base, root), "app")
				}
				// A name under ~ is left for the command to expand.
				at := func(name string) string {
					if strings.HasPrefix(name, "~") {
						return name
					}
					return filepath.Join(base, name)
				}
				var args []string
				for _, root := range flag {
					args = append(args, "--root", at(root))
				}
				if env != "" {
					var roots []string
					for root := range strings.FieldsSeq(env) {
						roots = append(roots, at(root))
					}
					GinkgoT().Setenv("WORKTREE_CLEANUP_ROOT", strings.Join(roots, " "))
				}
				if config != nil {
					var roots []string
					for _, root := range config {
						roots = append(roots, at(root))
					}
					args = append(args, "--config", writeConfig("root:\n"+yamlList(roots)))
				}

				Expect(w.run(ctx, args...)).To(Succeed(), "stderr: %s", w.stderr.String())
				var repos []string
				for _, root := range want {
					repos = append(repos, filepath.Join(base, root, "app"))
				}
				Expect(w.scanned()).To(ConsistOf(repos))
			},
			Entry("the config file alone", nil, "", []string{"r1"}, []string{"r1"}),
			Entry("the environment over the config file", nil, "r2", []string{"r1"}, []string{"r2"}),
			Entry("the flag over the environment", []string{"r3"}, "r2", []string{"r1"}, []string{"r3"}),
			Entry("space-separated roots in the environment", nil, "r1 r2", nil, []string{"r1", "r2"}),
			Entry("the flag repeated", []string{"r1", "r3"}, "", nil, []string{"r1", "r3"}),
			Entry("a root under ~ in the config file", nil, "", []string{"~/r2"}, []string{"r2"}),
		)

		DescribeTable("rejects a setting it cannot use before scanning anything",
			func(ctx SpecContext, env string, args []string, want string) {
				if name, value, ok := strings.Cut(env, "="); ok {
					GinkgoT().Setenv(name, value)
				}

				err := w.run(ctx, append(args, newRepo(tempDir(), "app"))...)

				Expect(err).To(MatchError(ContainSubstring(want)))
				Expect(w.git.WorktreesCallCount()).To(BeZero())
			},
			Entry("--concurrency 0", "", []string{"--concurrency", "0"},
				"--concurrency must be at least 1, got 0"),
			Entry("a concurrency that is not a number", "WORKTREE_CLEANUP_CONCURRENCY=four", nil,
				`parsing --concurrency: strconv.Atoi: parsing "four"`),
			Entry("a min-idle that is not a duration", "WORKTREE_CLEANUP_MIN_IDLE=soon", nil,
				`parsing --min-idle: time: invalid duration "soon"`),
			Entry("a negative --min-idle", "", []string{"--min-idle=-1h"},
				"--min-idle must not be negative, got -1h0m0s"),
			Entry("an unknown --format", "", []string{"--format", "yaml"},
				`unknown --format "yaml": want text or json`),
			Entry("a malformed --disposable pattern", "", []string{"--disposable", "[a-"},
				`invalid disposable pattern "[a-"`),
		)

		It("rejects a malformed --disposable pattern before looking for repositories", func(ctx SpecContext) {
			err := w.run(ctx, "--disposable", "[a-")

			Expect(err).To(MatchError(`invalid disposable pattern "[a-"`))
		})

		DescribeTable("lets a removable worktree hold only the ignored files the disposable list names",
			func(ctx SpecContext, args []string, want string) {
				w.git.InspectStub = func(context.Context, string) (gitrepo.LocalState, error) {
					state := idleState()
					state.Ignored = []string{"_output/", "notes.log"}
					return state, nil
				}
				repo := newRepo(tempDir(), "app")

				Expect(w.run(ctx, append(args, repo)...)).To(Succeed())
				Expect(w.stdout.String()).To(HavePrefix(fmt.Sprintf(want, repo+"-feature")))
			},
			Entry("the default list", nil,
				"keep\tignored files not disposable\t%s\tfeature\t"+head+"\t\n  blocking: notes.log\n"),
			Entry("a list from --disposable", []string{"--disposable", "_output/,*.log"},
				"keep\tno forge remote\t%s\tfeature\t"+head+"\t\n"),
		)
	})

	Describe("discovery", func() {
		It("scans each repository under a root once, by its main worktree, in sorted order", func(ctx SpecContext) {
			root := tempDir()
			beta := newRepo(root, "beta")
			alpha := newRepo(root, "alpha")
			Expect(os.Mkdir(filepath.Join(root, "notes"), 0o755)).To(Succeed())
			// Named to sort before its repository, so alpha is not chosen
			// for coming first.
			git(alpha, "worktree", "add", "-q", filepath.Join(root, "a-feature"))

			Expect(w.run(ctx, "--root", root, "--concurrency", "1")).To(Succeed())
			Expect(w.scanned()).To(Equal([]string{alpha, beta}))
		})

		DescribeTable("scans the working directory when given no repositories and no root",
			func(ctx SpecContext, layout func(dir string) []string) {
				dir := tempDir()
				want := layout(dir)
				GinkgoT().Chdir(dir)

				Expect(w.run(ctx)).To(Succeed(), "stderr: %s", w.stderr.String())
				Expect(w.scanned()).To(ConsistOf(want))
			},
			Entry("for the repositories directly inside it", func(dir string) []string {
				alpha, beta := newRepo(dir, "alpha"), newRepo(dir, "beta")
				newRepo(filepath.Join(dir, "deeper"), "gamma")
				return []string{alpha, beta}
			}),
			Entry("as a repository itself", func(dir string) []string {
				git(dir, "init", "-q", "-b", "main")
				git(dir, "commit", "-q", "--allow-empty", "-m", "initial")
				return []string{dir, newRepo(dir, "nested")}
			}),
		)

		It("scans a root that is itself a repository", func(ctx SpecContext) {
			root := newRepo(tempDir(), "work")
			nested := newRepo(root, "nested")

			Expect(w.run(ctx, "--root", root, "--concurrency", "1")).To(Succeed())
			Expect(w.scanned()).To(Equal([]string{root, nested}))
		})

		It("skips, with a warning, a directory under a root whose repository is gone", func(ctx SpecContext) {
			root := tempDir()
			app := newRepo(root, "app")
			stale := filepath.Join(root, "stale")
			Expect(os.Mkdir(stale, 0o755)).To(Succeed())
			gitFile := "gitdir: " + filepath.Join(root, "gone", ".git", "worktrees", "stale") + "\n"
			Expect(os.WriteFile(filepath.Join(stale, ".git"), []byte(gitFile), 0o600)).To(Succeed())

			Expect(w.run(ctx, "--root", root)).To(Succeed())
			Expect(w.scanned()).To(Equal([]string{app}))
			Expect(w.stderr.String()).To(SatisfyAll(
				ContainSubstring(`"msg":"skipping directory"`), ContainSubstring(`"dir":"`+stale+`"`)))
		})

		It("rejects a root it cannot read", func(ctx SpecContext) {
			missing := filepath.Join(tempDir(), "missing")

			err := w.run(ctx, "--root", missing)

			Expect(err).To(MatchError(ContainSubstring("reading root: open " + missing)))
		})

		It("scans the repositories named as arguments instead of the roots", func(ctx SpecContext) {
			base := tempDir()
			named := newRepo(base, "named")
			newRepo(filepath.Join(base, "root"), "other")

			Expect(w.run(ctx, "--root", filepath.Join(base, "root"), named)).To(Succeed())
			Expect(w.scanned()).To(Equal([]string{named}))
		})

		It("scans a linked worktree named as an argument by its main worktree", func(ctx SpecContext) {
			base := tempDir()
			app := newRepo(base, "app")
			linked := filepath.Join(base, "linked")
			git(app, "worktree", "add", "-q", linked)

			Expect(w.run(ctx, linked, app)).To(Succeed())
			Expect(w.scanned()).To(Equal([]string{app}))
		})

		It("rejects an argument that is not a repository", func(ctx SpecContext) {
			dir := tempDir()

			err := w.run(ctx, newRepo(tempDir(), "app"), dir)

			Expect(err).To(MatchError(dir + " is not a git repository"))
			Expect(w.git.WorktreesCallCount()).To(BeZero())
		})
	})

	Describe("scanning", func() {
		It("prints a text row per worktree as it is decided, then the summary, and fails on error rows", func(ctx SpecContext) {
			repo := newRepo(tempDir(), "app")
			dirty, merged, broken := repo+"-dirty", repo+"-merged", repo+"-broken"
			w.git.WorktreesStub = func(context.Context, string) ([]gitrepo.Worktree, error) {
				return []gitrepo.Worktree{
					{Path: repo, Head: moved, Branch: "main", Main: true},
					{Path: dirty, Head: head, Branch: "dirty"},
					{Path: merged, Head: head, Detached: true},
					{Path: broken, Head: head, Branch: "broken"},
				}, nil
			}
			w.git.InspectStub = func(_ context.Context, path string) (gitrepo.LocalState, error) {
				state := idleState()
				switch path {
				case dirty:
					state.Untracked = []string{"notes.txt", "scratch/a.txt"}
				case broken:
					return gitrepo.LocalState{}, errors.New("inspecting worktree " + broken + ": exit status 128")
				}
				return state, nil
			}
			w.mergedPR()

			// One at a time, so the rows come in listing order.
			err := w.run(ctx, "--concurrency", "1", repo)

			Expect(err).To(MatchError("1 worktrees had errors"))
			Expect(w.stdout.String()).To(Equal(
				"keep\tuntracked files\t" + dirty + "\tdirty\t" + head + "\t\n" +
					"  blocking: notes.txt, scratch/a.txt\n" +
					"would-remove\tmerged PR #12\t" + merged + "\t\t" + head + "\t" + prURL + "\n" +
					"error\tinspecting worktree " + broken + ": exit status 128\t" + broken + "\tbroken\t" + head + "\t\n" +
					"summary: removed=0 would-remove=1 keep=1 error=1\n"))
			Expect(w.git.RemoveWorktreeCallCount()).To(BeZero())
		})

		It("removes a removable worktree with --prune", func(ctx SpecContext) {
			repo := newRepo(tempDir(), "app")
			w.mergedPR()
			w.git.BranchTipReturns(head, nil)

			Expect(w.run(ctx, "--prune", repo)).To(Succeed())
			Expect(w.stdout.String()).To(Equal(
				"removed\tmerged PR #12\t" + repo + "-feature\tfeature\t" + head + "\t" + prURL + "\n" +
					"summary: removed=1 would-remove=0 keep=0 error=0\n"))
			Expect(w.git.RemoveWorktreeCallCount()).To(Equal(1))
			_, inRepo, path := w.git.RemoveWorktreeArgsForCall(0)
			Expect([]string{inRepo, path}).To(Equal([]string{repo, repo + "-feature"}))
		})

		It("keeps the worktree it runs from, even with --prune", func(ctx SpecContext) {
			repo := newRepo(tempDir(), "app")
			from := filepath.Join(repo+"-feature", "cmd")
			Expect(os.MkdirAll(from, 0o755)).To(Succeed())
			GinkgoT().Chdir(from)
			w.mergedPR()
			w.git.BranchTipReturns(head, nil)

			Expect(w.run(ctx, "--prune", repo)).To(Succeed())
			Expect(w.stdout.String()).To(Equal(
				"keep\tcurrent directory\t" + repo + "-feature\tfeature\t" + head + "\t\n" +
					"summary: removed=0 would-remove=0 keep=1 error=0\n"))
			Expect(w.git.RemoveWorktreeCallCount()).To(BeZero())
		})

		It("fails when stdout cannot be written", func(ctx SpecContext) {
			repo := newRepo(tempDir(), "app")
			var stderr bytes.Buffer

			err := cli.RunWith(ctx, cli.Deps{
				Git:      w.git,
				Forge:    w.forge,
				Projects: func([]gitrepo.Remote) []forge.Project { return nil },
				Now:      func() time.Time { return now },
			}, []string{repo}, &failingWriter{failOn: "summary: "}, &stderr)

			Expect(err).To(MatchError("writing output: write 2: disk full"))
		})

		It("prints JSON rows on stdout and leaves its logs to stderr", func(ctx SpecContext) {
			repo := newRepo(tempDir(), "app")

			Expect(w.run(ctx, "--format", "json", "--log-level", "debug", repo)).To(Succeed())

			lines := strings.Split(strings.TrimSuffix(w.stdout.String(), "\n"), "\n")
			Expect(lines).To(HaveLen(2), "stdout: %s", w.stdout.String())
			Expect(lines[0]).To(MatchJSON(mustJSON(map[string]any{
				"action": "keep", "reason": "no forge remote", "repo": repo,
				"path": repo + "-feature", "branch": "feature", "head": head,
			})))
			Expect(lines[1]).To(Equal(`{"summary":{"removed":0,"would_remove":0,"keep":1,"error":0}}`))
			Expect(w.stderr.String()).To(ContainSubstring(`"msg":"scanning repository"`))
		})

		It("reports a repository it cannot scan as an error row and scans the rest", func(ctx SpecContext) {
			root := tempDir()
			broken := newRepo(root, "broken")
			fine := newRepo(root, "fine")
			w.git.WorktreesStub = func(_ context.Context, repo string) ([]gitrepo.Worktree, error) {
				if repo == broken {
					return nil, errors.New("listing worktrees of " + broken + ": exit status 128")
				}
				return worktreesOf(repo), nil
			}

			err := w.run(ctx, "--root", root)

			Expect(err).To(MatchError("1 worktrees had errors"))
			const summary = "summary: removed=0 would-remove=0 keep=1 error=1\n"
			Expect(w.stdout.String()).To(HaveSuffix(summary))
			Expect(strings.SplitAfter(strings.TrimSuffix(w.stdout.String(), summary), "\n")).To(ConsistOf(
				"error\tlisting worktrees of "+broken+": exit status 128\t"+broken+"\t\t\t\n",
				"keep\tno forge remote\t"+fine+"-feature\tfeature\t"+head+"\t\n",
				""))
		})

		It("stops deciding at a cancellation, keeping the rows already printed, and returns the context's error",
			func(specCtx SpecContext) {
				root := tempDir()
				first := newRepo(root, "first")
				second := newRepo(root, "second")
				ctx, cancel := context.WithCancel(specCtx)
				defer cancel()
				w.git.InspectStub = func(context.Context, string) (gitrepo.LocalState, error) {
					cancel()
					return idleState(), nil
				}

				err := w.run(ctx, "--root", root, "--concurrency", "1")

				Expect(err).To(MatchError(context.Canceled))
				Expect(w.git.InspectCallCount()).To(Equal(1), "no worktree decided after the cancellation")
				// Both repositories may be listed before either's worktree is
				// decided; whichever was decided is the one row.
				printed := func(repo string) string {
					return "keep\tno forge remote\t" + repo + "-feature\tfeature\t" + head + "\t\n" +
						"summary: removed=0 would-remove=0 keep=1 error=0\n"
				}
				Expect(w.stdout.String()).To(Or(Equal(printed(first)), Equal(printed(second))))
			})

		It("returns the context's error alone when canceled before scanning", func(specCtx SpecContext) {
			repo := newRepo(tempDir(), "app")
			ctx, cancel := context.WithCancel(specCtx)
			cancel()

			err := w.run(ctx, repo)

			Expect(err).To(BeIdenticalTo(context.Canceled))
			Expect(w.git.WorktreesCallCount()).To(BeZero())
			Expect(w.stdout.String()).To(BeEmpty())
		})

		It("decides at most --concurrency worktrees at once, across repositories", func(ctx SpecContext) {
			root := tempDir()
			for _, name := range []string{"a", "b", "c"} {
				newRepo(root, name)
			}
			w.git.WorktreesStub = func(_ context.Context, repo string) ([]gitrepo.Worktree, error) {
				return append(worktreesOf(repo), gitrepo.Worktree{Path: repo + "-fix", Head: head, Branch: "fix"}), nil
			}
			var inFlight, peak atomic.Int32
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			DeferCleanup(unblock)
			w.git.InspectStub = func(inspectCtx context.Context, _ string) (gitrepo.LocalState, error) {
				n := inFlight.Add(1)
				defer inFlight.Add(-1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				select {
				case <-release:
					return idleState(), nil
				case <-inspectCtx.Done():
					return gitrepo.LocalState{}, inspectCtx.Err()
				}
			}
			done := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				done <- w.run(ctx, "--root", root, "--concurrency", "4")
			}()

			Eventually(inFlight.Load).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(BeEquivalentTo(4))
			Consistently(inFlight.Load).WithTimeout(200 * time.Millisecond).WithPolling(10 * time.Millisecond).Should(BeEquivalentTo(4))
			unblock()
			var err error
			Eventually(done).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(&err))
			Expect(err).NotTo(HaveOccurred())
			Expect(peak.Load()).To(BeEquivalentTo(4))
			Expect(w.git.InspectCallCount()).To(Equal(6))
		})

		It("writes each row whole while repositories are scanned concurrently", func(ctx SpecContext) {
			root := tempDir()
			var want []string
			for i := range 6 {
				repo := newRepo(root, fmt.Sprintf("repo%d", i))
				for j := range 5 {
					path := fmt.Sprintf("%s-wt%d", repo, j)
					want = append(want, fmt.Sprintf("keep\tuntracked files\t%s\twt%d\t%s\t\n  blocking: %s.txt\n",
						path, j, head, filepath.Base(path)))
				}
			}
			w.git.WorktreesStub = func(_ context.Context, repo string) ([]gitrepo.Worktree, error) {
				worktrees := []gitrepo.Worktree{{Path: repo, Head: moved, Branch: "main", Main: true}}
				for j := range 5 {
					worktrees = append(worktrees, gitrepo.Worktree{
						Path: fmt.Sprintf("%s-wt%d", repo, j), Head: head, Branch: fmt.Sprintf("wt%d", j),
					})
				}
				return worktrees, nil
			}
			w.git.InspectStub = func(_ context.Context, path string) (gitrepo.LocalState, error) {
				state := idleState()
				state.Untracked = []string{filepath.Base(path) + ".txt"}
				return state, nil
			}

			Expect(w.run(ctx, "--root", root, "--concurrency", "3")).To(Succeed())

			const summary = "summary: removed=0 would-remove=0 keep=30 error=0\n"
			Expect(w.stdout.String()).To(HaveSuffix(summary))
			lines := strings.SplitAfter(strings.TrimSuffix(w.stdout.String(), summary), "\n")
			var rows []string
			for i := 0; i+1 < len(lines); i += 2 {
				rows = append(rows, lines[i]+lines[i+1])
			}
			Expect(rows).To(ConsistOf(want))
		})
	})
})

func mustJSON(v any) string {
	GinkgoHelper()
	b, err := json.Marshal(v)
	Expect(err).NotTo(HaveOccurred())
	return string(b)
}
