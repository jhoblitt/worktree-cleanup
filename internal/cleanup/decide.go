package cleanup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

// maxBlocking caps the paths a row lists for changes and flagged entries,
// which can run to thousands; a person needs only enough to recognize them.
const maxBlocking = 10

// decide returns a keep, would-remove, or error row for wt. It changes
// nothing. Local rules run first so that only a worktree with nothing local
// to lose costs forge calls.
func (s *scan) decide(ctx context.Context, wt gitrepo.Worktree) Row {
	row := Row{Repo: s.repo, Path: wt.Path, Branch: wt.Branch, Head: wt.Head}
	if reason := listedReason(wt, s.worktrees, s.e.opts.WorkDir); reason != "" {
		return row.keep(reason, nil)
	}
	state, err := s.e.git.Inspect(ctx, wt.Path)
	if err != nil {
		return row.fail(err)
	}
	row.Head = state.Head
	if reason, blocking := s.e.localReason(state); reason != "" {
		return row.keep(reason, blocking)
	}
	if idle := s.e.opts.Now().Sub(state.LastActivity); idle < s.e.opts.MinIdle {
		return row.keep("active "+roundedMinutes(idle)+" ago", nil)
	}
	if len(s.projects) == 0 {
		return row.keep("no forge remote", nil)
	}
	return s.forgeDecision(ctx, row)
}

// listedReason applies the rules that need only the worktree listing and
// the working directory: locked, prunable, holding workDir, and holding
// another worktree.
func listedReason(wt gitrepo.Worktree, all []gitrepo.Worktree, workDir string) string {
	switch {
	case wt.Locked && wt.LockReason != "":
		return "locked: " + wt.LockReason
	case wt.Locked:
		return "locked"
	case wt.Prunable:
		return "prunable: run git worktree prune if intended"
	case workDir != "" && (workDir == wt.Path || within(wt.Path, workDir)):
		return "current directory"
	}
	for _, other := range all {
		if within(wt.Path, other.Path) {
			return "contains worktree " + other.Path
		}
	}
	return ""
}

// within reports whether child lies strictly inside parent.
func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// localReason applies the rules that need the worktree's inspected state,
// returning the reason to keep it and the paths behind that reason, or ""
// when nothing local blocks removal.
func (e *Engine) localReason(state gitrepo.LocalState) (reason string, blocking []string) {
	switch {
	case len(state.Tracked) > 0:
		return "uncommitted changes", firstPaths(state.Tracked)
	case len(state.Untracked) > 0:
		return "untracked files", firstPaths(state.Untracked)
	case len(state.SkipFlagged) > 0:
		return "assume-unchanged/skip-worktree paths", firstPaths(state.SkipFlagged)
	case state.HasSubmodules:
		return "has submodules", nil
	case state.OperationInProgress:
		return "operation in progress", nil
	}
	if kept := e.notDisposable(state.Ignored); len(kept) > 0 {
		return "ignored files not disposable", kept
	}
	return "", nil
}

func firstPaths(paths []string) []string {
	return paths[:min(len(paths), maxBlocking)]
}

// roundedMinutes renders d to the minute, as "5m" or "1h5m".
func roundedMinutes(d time.Duration) string {
	s := d.Round(time.Minute).String()
	if trimmed, ok := strings.CutSuffix(s, "m0s"); ok {
		return trimmed + "m"
	}
	return "0m"
}

// projectChanges are the changes one project lists for a commit.
type projectChanges struct {
	project forge.Project
	changes []forge.Change
}

// forgeDecision asks the repository's forge projects whether row.Head is
// preserved. Removal needs one project to prove containment and none to
// report an open change; every other outcome keeps the worktree.
func (s *scan) forgeDecision(ctx context.Context, row Row) Row {
	head := row.Head
	live, err := s.liveProjects(ctx)
	if err != nil {
		return row.fail(err)
	}
	if len(live) == 0 {
		return row.keep("no reachable forge project", nil)
	}
	// Removal deletes the worktree's branch, and no proof that HEAD is
	// preserved makes deleting a project's default branch acceptable.
	if row.Branch != "" {
		for _, p := range live {
			branch, err := s.defaultBranch(ctx, p)
			if err != nil {
				return row.fail(err)
			}
			if branch == row.Branch {
				return row.keep("default branch "+branch, nil)
			}
		}
	}

	// holders are the projects that hold head; a project that does not
	// can neither list a change for it nor contain it in a branch.
	var holders []forge.Project
	var listed []projectChanges
	for i, answer := range s.changesOf(ctx, live, head) {
		p := live[i]
		if errors.Is(answer.err, forge.ErrCommitUnknown) {
			continue
		}
		if answer.err != nil {
			return row.fail(answer.err)
		}
		holders = append(holders, p)
		if decided, ok := openOrUnknown(row, p, answer.changes); ok {
			return decided
		}
		listed = append(listed, projectChanges{project: p, changes: answer.changes})
	}
	if decided, ok := s.containedIn(ctx, row, listed); ok {
		return decided
	}

	for _, p := range holders {
		branch, err := s.defaultBranch(ctx, p)
		if err != nil {
			return row.fail(err)
		}
		ok, err := s.contains(ctx, p, head, branch)
		if err != nil {
			return row.fail(err)
		}
		if ok {
			row.Action, row.Reason = ActionWouldRemove, "on "+branch
			return row
		}
	}

	if len(holders) == 0 {
		return row.keep("HEAD not on forge (never pushed?)", nil)
	}
	return s.closedDecision(ctx, row, holders)
}

type changesAnswer struct {
	changes []forge.Change
	err     error
}

// changesOf asks every project at once for the changes containing sha and
// returns their answers in projects' order.
func (s *scan) changesOf(ctx context.Context, projects []forge.Project, sha string) []changesAnswer {
	answers := make([]changesAnswer, len(projects))
	var wg sync.WaitGroup
	for i, p := range projects {
		wg.Go(func() {
			answers[i].changes, answers[i].err = s.e.forge.Changes(ctx, p, sha)
		})
	}
	wg.Wait()
	return answers
}

// closedDecision asks holders, the projects holding row.Head, for the
// changes containing it that Changes omits. Asking is the forge's costliest
// question, so it comes last in the forge stage, once for all of them.
func (s *scan) closedDecision(ctx context.Context, row Row, holders []forge.Project) Row {
	closed, err := s.e.forge.ClosedChanges(ctx, holders, row.Head)
	if err != nil {
		return row.fail(err)
	}
	var listed []projectChanges
	for _, p := range holders {
		if decided, ok := openOrUnknown(row, p, closed[p]); ok {
			return decided
		}
		listed = append(listed, projectChanges{project: p, changes: closed[p]})
	}
	if decided, ok := s.containedIn(ctx, row, listed); ok {
		return decided
	}
	return row.keep("no merged/closed change contains HEAD", nil)
}

// openOrUnknown returns the row a change of p's decides on its state alone:
// a keep for the first open one, or an error for one in a state the engine
// does not know. ok is false when every change is merged or closed.
func openOrUnknown(row Row, p forge.Project, changes []forge.Change) (decided Row, ok bool) {
	for _, c := range changes {
		switch c.State {
		case forge.Open:
			row.ChangeURL = c.URL
			return row.keep(describe(p, c), nil), true
		case forge.Merged, forge.Closed:
		default:
			return row.fail(fmt.Errorf("%s in %s has unknown state %s", changeRef(p, c), p, c.State)), true
		}
	}
	return row, false
}

// containedIn returns a would-remove row for the first of listed's changes,
// all merged or closed, whose head contains row.Head. ok is false when none
// does.
func (s *scan) containedIn(ctx context.Context, row Row, listed []projectChanges) (decided Row, ok bool) {
	for _, l := range listed {
		for _, c := range l.changes {
			contained, err := s.contains(ctx, l.project, row.Head, c.Head)
			if err != nil {
				return row.fail(err), true
			}
			if contained {
				row.Action, row.Reason, row.ChangeURL = ActionWouldRemove, describe(l.project, c), c.URL
				return row, true
			}
		}
	}
	return row, false
}

// contains asks p whether descendant contains ancestor. A commit p does not
// know, or a change with no recorded head, is no evidence either way.
func (s *scan) contains(ctx context.Context, p forge.Project, ancestor, descendant string) (bool, error) {
	if descendant == "" {
		return false, nil
	}
	ok, err := s.e.forge.Contains(ctx, p, ancestor, descendant)
	if errors.Is(err, forge.ErrCommitUnknown) {
		return false, nil
	}
	return ok, err
}

// defaultBranch returns p's default branch and records its name, so that
// remove can refuse to delete a branch by that name.
func (s *scan) defaultBranch(ctx context.Context, p forge.Project) (string, error) {
	branch, err := s.e.forge.DefaultBranch(ctx, p)
	if err != nil {
		return "", err
	}
	s.branchesMu.Lock()
	defer s.branchesMu.Unlock()
	if !slices.Contains(s.defaultBranches, branch) {
		s.defaultBranches = append(s.defaultBranches, branch)
	}
	return branch, nil
}

// isDefaultBranch reports whether the forge has named branch as a default
// branch during the pass.
func (s *scan) isDefaultBranch(branch string) bool {
	s.branchesMu.Lock()
	defer s.branchesMu.Unlock()
	return slices.Contains(s.defaultBranches, branch)
}

// liveProjects returns the scan's projects that exist, asking the forge on
// the first call only. A project that is gone is dropped; any other failure
// is returned for every worktree, because the project it hides might hold an
// open change.
func (s *scan) liveProjects(ctx context.Context) ([]forge.Project, error) {
	s.probe.Lock()
	defer s.probe.Unlock()
	if s.probed {
		return s.live, s.probeErr
	}
	s.probed = true
	for _, p := range s.projects {
		err := s.e.forge.Exists(ctx, p)
		switch {
		case errors.Is(err, forge.ErrProjectNotFound):
			slog.WarnContext(ctx, "ignoring missing forge project",
				slog.String("repo", s.repo), slog.String("project", p.String()))
		case err != nil:
			s.live, s.probeErr = nil, err
			return nil, err
		default:
			s.live = append(s.live, p)
		}
	}
	return s.live, nil
}

// describe renders a change for a row's reason: "merged PR #12" on GitHub,
// "open MR !7" on GitLab.
func describe(p forge.Project, c forge.Change) string {
	return c.State.String() + " " + changeRef(p, c)
}

func changeRef(p forge.Project, c forge.Change) string {
	if p.Kind == forge.GitLab {
		return fmt.Sprintf("MR !%d", c.Number)
	}
	return fmt.Sprintf("PR #%d", c.Number)
}
