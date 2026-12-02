package gitrepo

import (
	"context"
	"fmt"
	"strings"
)

// Worktree is one entry of `git worktree list`.
type Worktree struct {
	// Path is the worktree's absolute directory.
	Path string
	// Head is the full SHA of the checked-out commit; empty for a bare
	// repository.
	Head string
	// Branch is the checked-out branch's short name; empty when detached or
	// bare.
	Branch string
	// Main marks the repository's main worktree, which git lists first.
	Main     bool
	Bare     bool
	Detached bool
	// Locked is set by `git worktree lock`, with or without a reason.
	Locked bool
	// Prunable means git considers the worktree gone, typically because
	// its directory was deleted.
	Prunable       bool
	LockReason     string
	PrunableReason string
}

// Worktrees lists the worktrees of repo, main worktree first.
func (g Git) Worktrees(ctx context.Context, repo string) ([]Worktree, error) {
	out, err := g.run(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("listing worktrees of %s: %w", repo, err)
	}
	wts, err := parseWorktrees(out)
	if err != nil {
		return nil, fmt.Errorf("listing worktrees of %s: %w", repo, err)
	}
	return wts, nil
}

// parseWorktrees reads `worktree list --porcelain -z`: each attribute is a
// NUL-terminated "label[ value]" and an empty field ends a worktree. With -z
// a lock or prunable reason is written raw, so it may hold spaces or
// newlines.
func parseWorktrees(out []byte) ([]Worktree, error) {
	var wts []Worktree
	open := false
	for field := range strings.SplitSeq(string(out), "\x00") {
		if field == "" {
			open = false
			continue
		}
		label, value, _ := strings.Cut(field, " ")
		if label == "worktree" {
			wts = append(wts, Worktree{Path: value})
			open = true
			continue
		}
		if !open {
			return nil, fmt.Errorf("parsing worktree list: %q outside a worktree entry", label)
		}
		wt := &wts[len(wts)-1]
		switch label {
		case "HEAD":
			wt.Head = value
		case "branch":
			wt.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "bare":
			wt.Bare = true
		case "detached":
			wt.Detached = true
		case "locked":
			wt.Locked = true
			wt.LockReason = value
		case "prunable":
			wt.Prunable = true
			wt.PrunableReason = value
		}
	}
	if len(wts) > 0 {
		wts[0].Main = true
	}
	return wts, nil
}

// RemoveWorktree runs `git worktree remove` without --force. git refuses a
// locked worktree, one holding a populated submodule, and one where git
// status reports staged changes, unstaged changes to tracked files, or
// untracked files, even with status.showUntrackedFiles=no configured; the
// refusal is returned as the error. Whatever git status does not report is
// deleted without complaint: ignored files, and changes to paths marked
// skip-worktree or assume-unchanged.
func (g Git) RemoveWorktree(ctx context.Context, repo, path string) error {
	// worktree remove judges cleanliness by running git status, which
	// honors status.showUntrackedFiles; -c reaches that inner command.
	if _, err := g.run(ctx, repo, "-c", "status.showUntrackedFiles=normal",
		"worktree", "remove", "--", path); err != nil {
		return fmt.Errorf("removing worktree %s: %w", path, err)
	}
	return nil
}
