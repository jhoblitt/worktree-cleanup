// Package cleanup decides, for each linked worktree of a repository, whether
// it can be removed, and removes it when asked to.
//
// A worktree is removed only on positive proof from a forge that its HEAD
// commit is preserved there — contained in a merged or closed pull or merge
// request, or in a project's default branch — and only when it holds nothing
// local that removal would lose. Anything short of that proof, including a
// forge error, keeps the worktree.
package cleanup

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

// Row actions.
const (
	// ActionKeep leaves the worktree in place; the reason says why.
	ActionKeep = "keep"
	// ActionWouldRemove is a removable worktree in a dry run.
	ActionWouldRemove = "would-remove"
	// ActionRemoved means the worktree was removed.
	ActionRemoved = "removed"
	// ActionError means deciding or removing failed; the worktree is kept
	// and the reason holds the error.
	ActionError = "error"
)

// DefaultDisposable is the conservative default list of ignored paths a
// worktree may hold and still be removed: build output and caches only.
var DefaultDisposable = []string{
	"_output/", ".cache/", "__pycache__/", "*.pyc", "*.test", "*.out",
	"node_modules/", "bin/", "dist/", ".build*/", "target/",
}

// Options configures an Engine.
type Options struct {
	// Prune removes removable worktrees; without it the run is dry and
	// changes nothing.
	Prune bool
	// MinIdle keeps a worktree whose git directory changed more recently.
	MinIdle time.Duration
	// Disposable lists the gitignore-like patterns an ignored path must
	// match for its worktree to be removable. An empty list makes every
	// ignored path block removal.
	Disposable []string
	// WorkDir is the process's working directory, absolute and
	// symlink-resolved as git reports worktree paths; the worktree holding
	// it is kept. Empty keeps none for this reason.
	WorkDir string
	// Concurrency is the most worktree decisions, counting each
	// repository's listing as one, in flight at once across every
	// repository the engine processes. Below 1 means 1.
	Concurrency int
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Row reports the outcome for one worktree.
type Row struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
	Repo   string `json:"repo"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Head   string `json:"head"`
	// ChangeURL is the pull or merge request that kept or removed the
	// worktree.
	ChangeURL string `json:"change_url,omitempty"`
	// Blocking lists the paths that kept the worktree.
	Blocking []string `json:"blocking,omitempty"`
}

func (r Row) keep(reason string, blocking []string) Row {
	r.Action, r.Reason, r.Blocking = ActionKeep, reason, blocking
	return r
}

func (r Row) fail(err error) Row {
	r.Action, r.Reason, r.Blocking = ActionError, err.Error(), nil
	return r
}

// Engine decides and removes worktrees, many at once. It is safe for
// concurrent use when its Git and Forge are, and asks the forge each
// question about a commit once, however many worktrees and repositories
// need the answer.
type Engine struct {
	git        Git
	forge      Forge
	projects   Projects
	opts       Options
	disposable []pattern
	// slots holds the work in flight across every repository to
	// Options.Concurrency.
	slots *semaphore.Weighted
}

// New returns an Engine, or an error when a disposable pattern is malformed.
func New(git Git, f Forge, projects Projects, opts Options) (*Engine, error) {
	disposable, err := parsePatterns(opts.Disposable)
	if err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Engine{
		git:        git,
		forge:      &memo{Forge: f},
		projects:   projects,
		opts:       opts,
		disposable: disposable,
		slots:      semaphore.NewWeighted(int64(max(opts.Concurrency, 1))),
	}, nil
}

// Scan processes repos as Repo does, all of them at once within the one
// Options.Concurrency bound, starting them in order. A repository whose
// worktrees or remotes cannot be listed is reported as an error row. Scan
// returns ctx.Err() when ctx is canceled, once every removal under way has
// finished and been reported.
func (e *Engine) Scan(ctx context.Context, repos []string, emit func(Row)) error {
	var wg sync.WaitGroup
	for _, repo := range repos {
		if !e.acquire(ctx) {
			break
		}
		wg.Go(func() {
			// A git command killed by the cancellation fails with its signal
			// rather than with the context's error.
			if err := e.repo(ctx, repo, emit); err != nil && ctx.Err() == nil {
				emit(Row{Action: ActionError, Reason: err.Error(), Repo: repo, Path: repo})
			}
		})
	}
	wg.Wait()
	return ctx.Err()
}

// Repo processes the linked worktrees of repo, deciding as many at once as
// Options.Concurrency allows and calling emit, from any goroutine, with each
// worktree's row as soon as it is decided or acted on. Removals within repo
// run one at a time. Repo returns an error when the repository's worktrees
// or remotes cannot be listed, and ctx.Err() when ctx is canceled; it starts
// no decision after the cancellation, and a removal already under way
// finishes first, its row emitted whatever the outcome.
func (e *Engine) Repo(ctx context.Context, repo string, emit func(Row)) error {
	if !e.acquire(ctx) {
		return ctx.Err()
	}
	return e.repo(ctx, repo, emit)
}

// repo is Repo for a caller holding a slot, which repo releases once the
// repository is listed.
func (e *Engine) repo(ctx context.Context, repo string, emit func(Row)) error {
	slog.DebugContext(ctx, "scanning repository", slog.String("repo", repo))
	s, err := e.list(ctx, repo)
	e.slots.Release(1)
	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	for _, wt := range s.worktrees {
		if wt.Main {
			continue
		}
		if !e.acquire(ctx) {
			break
		}
		wg.Go(func() {
			defer e.slots.Release(1)
			if row, ok := s.process(ctx, wt); ok {
				emit(row)
			}
		})
	}
	wg.Wait()
	return ctx.Err()
}

// acquire takes a slot for one unit of work, reporting false, holding none,
// once ctx is canceled.
func (e *Engine) acquire(ctx context.Context) bool {
	if e.slots.Acquire(ctx, 1) != nil {
		return false
	}
	// Acquire may succeed on a canceled context when a slot is free.
	if ctx.Err() != nil {
		e.slots.Release(1)
		return false
	}
	return true
}

func (e *Engine) list(ctx context.Context, repo string) (*scan, error) {
	worktrees, err := e.git.Worktrees(ctx, repo)
	if err != nil {
		return nil, err
	}
	remotes, err := e.git.Remotes(ctx, repo)
	if err != nil {
		return nil, err
	}
	return &scan{
		e:         e,
		repo:      repo,
		worktrees: worktrees,
		projects:  dedupe(e.projects(remotes)),
		removing:  make(chan struct{}, 1),
	}, nil
}

// scan is one pass over a repository, whose worktrees are decided
// concurrently. Whether its forge projects exist is asked once, by the
// first worktree to reach the forge stage, and the answer holds for the
// rest of the pass.
type scan struct {
	e         *Engine
	repo      string
	worktrees []gitrepo.Worktree
	projects  []forge.Project
	// removing is held by the removal under way: concurrent git worktree
	// remove and git branch -D in one repository contend for its locks.
	removing chan struct{}

	// probe is held while the projects are probed, so the worktrees
	// arriving meanwhile wait for the one answer.
	probe    sync.Mutex
	probed   bool
	live     []forge.Project
	probeErr error

	branchesMu sync.Mutex
	// defaultBranches are the default branch names the forge has reported
	// during the pass.
	defaultBranches []string
}

// process decides wt and, when pruning, removes it. It returns ok false for
// a row not to report: a decision or recheck cut short by cancellation is
// no decision. Once git was asked to remove the worktree, its outcome is
// reported whatever it was.
func (s *scan) process(ctx context.Context, wt gitrepo.Worktree) (row Row, ok bool) {
	row = s.decide(ctx, wt)
	attempted := false
	if row.Action == ActionWouldRemove && s.e.opts.Prune {
		row, attempted = s.remove(ctx, row, wt)
	}
	if row.Action == ActionError && !attempted && ctx.Err() != nil {
		return row, false
	}
	return row, true
}

func dedupe(projects []forge.Project) []forge.Project {
	var out []forge.Project
	for _, p := range projects {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
