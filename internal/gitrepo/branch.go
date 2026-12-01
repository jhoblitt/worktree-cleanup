package gitrepo

import (
	"context"
	"errors"
	"fmt"
)

// ErrBranchMoved reports that a branch no longer points at the commit the
// caller decided to delete it for, or no longer exists.
var ErrBranchMoved = errors.New("branch moved")

// BranchTip returns the full SHA of the commit local branch points at, or ""
// with a nil error when there is no such branch. The branch is read by its
// full refname, so a tag of the same name is never read in its place.
func (g Git) BranchTip(ctx context.Context, repo, branch string) (string, error) {
	out, err := g.run(ctx, repo, "rev-parse", "--verify", "-q", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		// rev-parse --verify -q exits 1, silently, for a name that does
		// not resolve.
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", fmt.Errorf("reading branch %s: %w", branch, err)
	}
	return line(out), nil
}

// DeleteBranch deletes local branch if it still points at expectSHA, and
// otherwise returns an error wrapping ErrBranchMoved without deleting it.
// git refuses to delete a branch checked out in any worktree; that refusal
// is returned as the error.
func (g Git) DeleteBranch(ctx context.Context, repo, branch, expectSHA string) error {
	tip, err := g.BranchTip(ctx, repo, branch)
	if err != nil {
		return fmt.Errorf("deleting branch %s: %w", branch, err)
	}
	if tip == "" {
		return fmt.Errorf("deleting branch %s: no longer exists, expected it at %s: %w", branch, expectSHA, ErrBranchMoved)
	}
	if tip != expectSHA {
		return fmt.Errorf("deleting branch %s: at %s, expected %s: %w", branch, tip, expectSHA, ErrBranchMoved)
	}
	// -D because a branch merged by squash or rebase is not an ancestor of
	// anything local, so -d would refuse it; the tip check above is what
	// guards the deletion.
	if _, err := g.run(ctx, repo, "branch", "-D", "--", branch); err != nil {
		return fmt.Errorf("deleting branch %s: %w", branch, err)
	}
	return nil
}
