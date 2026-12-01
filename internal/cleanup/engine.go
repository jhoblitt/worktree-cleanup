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
	"slices"
	"time"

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

// Engine decides and removes worktrees. It is safe for concurrent use on
// different repositories when its Git and Forge are.
type Engine struct {
	git        Git
	forge      Forge
	projects   Projects
	opts       Options
	disposable []pattern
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
	return &Engine{git: git, forge: f, projects: projects, opts: opts, disposable: disposable}, nil
}

// Repo processes the linked worktrees of repo one at a time, calling emit
// with each worktree's row as soon as it is decided or acted on. It returns
// an error when the repository's worktrees or remotes cannot be listed, and
// ctx.Err() when ctx is canceled; a removal already under way finishes
// first, and its row is emitted whatever the outcome.
func (e *Engine) Repo(ctx context.Context, repo string, emit func(Row)) error {
	worktrees, err := e.git.Worktrees(ctx, repo)
	if err != nil {
		return err
	}
	remotes, err := e.git.Remotes(ctx, repo)
	if err != nil {
		return err
	}
	s := &scan{e: e, repo: repo, worktrees: worktrees, projects: dedupe(e.projects(remotes))}

	for _, wt := range worktrees {
		if err := ctx.Err(); err != nil {
			return err
		}
		if wt.Main {
			continue
		}
		row := s.decide(ctx, wt)
		attempted := false
		if row.Action == ActionWouldRemove && e.opts.Prune {
			row, attempted = s.remove(ctx, row, wt)
		}
		// A decision or recheck cut short by cancellation is no decision, so
		// it is not reported as one. Once git was asked to remove the
		// worktree, its outcome is reported whatever it was.
		if row.Action == ActionError && !attempted && ctx.Err() != nil {
			return ctx.Err()
		}
		emit(row)
	}
	return ctx.Err()
}

// scan is one pass over a repository. Whether its forge projects exist is
// asked once, by the first worktree to reach the forge stage, and the answer
// holds for the rest of the pass.
type scan struct {
	e         *Engine
	repo      string
	worktrees []gitrepo.Worktree
	projects  []forge.Project

	probed   bool
	live     []forge.Project
	probeErr error
	// defaultBranches are the default branch names the forge has reported
	// during the pass.
	defaultBranches []string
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
