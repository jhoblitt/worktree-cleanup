package cleanup_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

// otherRepo is a second repository, listed as repoDir is.
const otherRepo = "/src/other"

// gauge counts the calls in flight and the most there have been at once.
type gauge struct {
	inFlight, peak atomic.Int32
}

// enter counts a call in and returns the func that counts it out.
func (g *gauge) enter() (leave func()) {
	n := g.inFlight.Add(1)
	for {
		p := g.peak.Load()
		if n <= p || g.peak.CompareAndSwap(p, n) {
			break
		}
	}
	return func() { g.inFlight.Add(-1) }
}

// gate holds calls until it opens. It opens at the spec's end, so no call
// outlives the spec.
type gate struct {
	ch   chan struct{}
	open func()
}

func newGate() *gate {
	g := &gate{ch: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.ch) })
	DeferCleanup(g.open)
	return g
}

type result struct {
	rows []cleanup.Row
	err  error
}

// inBackground runs scan and delivers its result on the returned channel.
func inBackground(scan func() ([]cleanup.Row, error)) <-chan result {
	done := make(chan result, 1)
	go func() {
		defer GinkgoRecover()
		rows, err := scan()
		done <- result{rows, err}
	}()
	return done
}

// rowIn is the row expected for wt in repo.
func rowIn(repo string, wt gitrepo.Worktree, o outcome) cleanup.Row {
	r := rowFor(wt, o)
	r.Repo = repo
	return r
}

var _ = Describe("deciding worktrees concurrently", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
	})

	It("decides worktrees of every repository at once, never more than Concurrency", func(ctx SpecContext) {
		f.opts.Concurrency = 3
		f.extra = siblings(3)
		var inspecting gauge
		held := newGate()
		f.git.InspectStub = func(inspectCtx context.Context, _ string) (gitrepo.LocalState, error) {
			defer inspecting.enter()()
			select {
			case <-held.ch:
				return cleanState(), nil
			case <-inspectCtx.Done():
				return gitrepo.LocalState{}, inspectCtx.Err()
			}
		}

		done := inBackground(func() ([]cleanup.Row, error) { return f.scan(ctx, repoDir, otherRepo) })

		Eventually(inspecting.inFlight.Load).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
			Should(BeEquivalentTo(3))
		Consistently(inspecting.inFlight.Load).WithTimeout(200 * time.Millisecond).WithPolling(10 * time.Millisecond).
			Should(BeEquivalentTo(3))
		held.open()
		var got result
		Eventually(done).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(&got))
		Expect(got.err).NotTo(HaveOccurred())
		Expect(got.rows).To(HaveLen(8))
		Expect(inspecting.peak.Load()).To(BeEquivalentTo(3))
	})

	It("asks the forge each question once, across worktrees and repositories", func(ctx SpecContext) {
		f.extra = siblings(2)
		f.projects = []forge.Project{upstream, fork}
		f.remote.holding[fork] = nil
		f.remote.contains[revision{upstream, "main"}] = false
		f.closedPR()

		rows, err := f.scan(ctx, repoDir, otherRepo)

		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(HaveLen(6))
		Expect(rows).To(HaveEach(HaveField("Reason", "closed PR #17")))
		Expect(f.forge.ChangesCallCount()).To(Equal(2), "one per project")
		Expect(f.forge.ContainsCallCount()).To(Equal(3), "each default branch, then the closed PR's head")
		Expect(f.forge.ClosedChangesCallCount()).To(Equal(1))
	})

	It("shares one forge call among the worktrees asking the same question at once", func(ctx SpecContext) {
		f.opts.Concurrency = 4
		f.extra = siblings(3)
		held := newGate()
		answer := f.forge.ChangesStub
		f.forge.ChangesStub = func(changesCtx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
			select {
			case <-held.ch:
				return answer(changesCtx, p, sha)
			case <-changesCtx.Done():
				return nil, changesCtx.Err()
			}
		}

		done := inBackground(func() ([]cleanup.Row, error) { return f.run(ctx) })

		Eventually(f.git.InspectCallCount).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
			Should(Equal(4))
		Consistently(f.forge.ChangesCallCount).WithTimeout(200 * time.Millisecond).WithPolling(10 * time.Millisecond).
			Should(Equal(1))
		held.open()
		var got result
		Eventually(done).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(&got))
		Expect(got.err).NotTo(HaveOccurred())
		Expect(got.rows).To(HaveEach(HaveField("Reason", "on main")))
		Expect(got.rows).To(HaveLen(4))
		Expect(f.forge.ChangesCallCount()).To(Equal(1))
	})

	It("asks again for a worktree whose shared call was cut short by another caller's cancellation",
		func(spec SpecContext) {
			f.opts.Concurrency = 2
			answer := f.forge.ChangesStub
			var calls atomic.Int32
			f.forge.ChangesStub = func(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
				if calls.Add(1) == 1 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return answer(ctx, p, sha)
			}
			e := f.engine()
			canceled, cancel := context.WithCancel(spec)
			defer cancel()
			var first, second rowLog
			firstDone := make(chan error, 1)
			go func() { firstDone <- e.Repo(canceled, repoDir, first.emit) }()
			Eventually(f.forge.ChangesCallCount).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				Should(Equal(1))

			secondDone := make(chan error, 1)
			go func() { secondDone <- e.Repo(spec, otherRepo, second.emit) }()
			Eventually(f.git.InspectCallCount).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				Should(Equal(2))
			Consistently(f.forge.ChangesCallCount).WithTimeout(100*time.Millisecond).WithPolling(10*time.Millisecond).
				Should(Equal(1), "the second repository's worktree waits on the first's call")
			cancel()

			Eventually(firstDone).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				Should(Receive(MatchError(context.Canceled)))
			Eventually(secondDone).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				Should(Receive(BeNil()))
			Expect(first.all()).To(BeEmpty())
			Expect(second.all()).To(Equal([]cleanup.Row{rowIn(otherRepo, f.linked, wouldRemove("on main", ""))}))
			Expect(f.forge.ChangesCallCount()).To(Equal(2))
		})

	Context("when pruning", func() {
		var removing gauge

		BeforeEach(func() {
			f.opts.Prune = true
			removing = gauge{}
		})

		It("never removes two worktrees of one repository at once", func(ctx SpecContext) {
			f.opts.Concurrency = 4
			f.extra = siblings(3)
			held := newGate()
			f.git.RemoveWorktreeStub = func(context.Context, string, string) error {
				defer removing.enter()()
				<-held.ch
				return nil
			}

			done := inBackground(func() ([]cleanup.Row, error) { return f.run(ctx) })

			// Four decisions and the recheck of the one removal under way;
			// the other removable worktrees wait for it to finish.
			Eventually(f.git.InspectCallCount).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				Should(Equal(5))
			Consistently(removing.inFlight.Load).WithTimeout(200 * time.Millisecond).WithPolling(10 * time.Millisecond).
				Should(BeEquivalentTo(1))
			held.open()
			var got result
			Eventually(done).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(&got))
			Expect(got.err).NotTo(HaveOccurred())
			Expect(got.rows).To(HaveLen(4))
			Expect(got.rows).To(HaveEach(HaveField("Action", cleanup.ActionRemoved)))
			Expect(removing.peak.Load()).To(BeEquivalentTo(1))
		})

		It("removes worktrees of different repositories at once", func(ctx SpecContext) {
			f.opts.Concurrency = 2
			held := newGate()
			f.git.RemoveWorktreeStub = func(context.Context, string, string) error {
				defer removing.enter()()
				<-held.ch
				return nil
			}

			done := inBackground(func() ([]cleanup.Row, error) { return f.scan(ctx, repoDir, otherRepo) })

			Eventually(removing.inFlight.Load).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
				Should(BeEquivalentTo(2))
			held.open()
			var got result
			Eventually(done).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(&got))
			Expect(got.err).NotTo(HaveOccurred())
			Expect(got.rows).To(ConsistOf(
				rowIn(repoDir, f.linked, removed("on main", "")),
				rowIn(otherRepo, f.linked, removed("on main", "")),
			))
		})
	})
})
