package cleanup

import (
	"context"
	"slices"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

// remove re-verifies a would-remove row against the repository as it is
// now, then removes the worktree and, only once that succeeded, its branch,
// while no other removal in the repository is under way. attempted reports
// whether git was asked to remove the worktree.
func (s *scan) remove(ctx context.Context, row Row, wt gitrepo.Worktree) (out Row, attempted bool) {
	select {
	case s.removing <- struct{}{}:
	case <-ctx.Done():
		return row.fail(ctx.Err()), false
	}
	defer func() { <-s.removing }()

	what, blocking, err := s.recheck(ctx, wt, row.Head)
	if err != nil {
		return row.fail(err), false
	}
	if what != "" {
		return row.keep("changed since scan: "+what, blocking), false
	}

	// Cancellation must not interrupt git halfway through deleting a
	// worktree, nor strand the branch of one it already deleted.
	ctx = context.WithoutCancel(ctx)
	if err := s.e.git.RemoveWorktree(ctx, s.repo, wt.Path); err != nil {
		return row.fail(err), true
	}
	row.Action = ActionRemoved
	if wt.Branch == "" {
		return row, true
	}
	// decide keeps a worktree on a default branch, but a forge may name a
	// different default by the time HEAD is proven on it; no branch a forge
	// named as its default is deleted.
	if s.isDefaultBranch(wt.Branch) {
		row.Reason += "; branch kept: default branch " + wt.Branch
		return row, true
	}
	if err := s.e.git.DeleteBranch(ctx, s.repo, wt.Branch, row.Head); err != nil {
		row.Reason += "; branch kept: " + err.Error()
	}
	return row, true
}

// recheck reports what about wt no longer matches the scan that decided to
// remove it at head, or "" when nothing does: its HEAD, its branch and that
// branch's tip, and the local rules.
func (s *scan) recheck(ctx context.Context, wt gitrepo.Worktree, head string) (what string, blocking []string, err error) {
	worktrees, err := s.e.git.Worktrees(ctx, s.repo)
	if err != nil {
		return "", nil, err
	}
	i := slices.IndexFunc(worktrees, func(w gitrepo.Worktree) bool { return w.Path == wt.Path })
	if i < 0 {
		return "no longer a worktree", nil, nil
	}
	now := worktrees[i]
	switch {
	case now.Head != head:
		return "HEAD now " + now.Head, nil, nil
	case now.Branch != wt.Branch && now.Branch == "":
		return "HEAD detached", nil, nil
	case now.Branch != wt.Branch:
		return "on branch " + now.Branch, nil, nil
	}
	if reason := listedReason(now, worktrees, s.e.opts.WorkDir); reason != "" {
		return reason, nil, nil
	}

	if wt.Branch != "" {
		var tip string
		tip, err = s.e.git.BranchTip(ctx, s.repo, wt.Branch)
		switch {
		case err != nil:
			return "", nil, err
		case tip == "":
			return "branch " + wt.Branch + " deleted", nil, nil
		case tip != head:
			return "branch tip now " + tip, nil, nil
		}
	}

	state, err := s.e.git.Inspect(ctx, wt.Path)
	if err != nil {
		return "", nil, err
	}
	if state.Head != head {
		return "HEAD now " + state.Head, nil, nil
	}
	reason, blocking := s.e.localReason(state)
	return reason, blocking, nil
}
