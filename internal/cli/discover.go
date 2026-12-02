package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

// discover returns the repositories a run scans: those named in args or,
// when args is empty, each root that is a repository and each of its
// immediate subdirectories that is one.
//
// A repository is returned once however many of its worktrees were found,
// as the path of its main worktree, and the result is sorted. The main
// worktree is the one path that removing a linked worktree cannot make
// disappear, and the engine runs git there for the whole repository.
func discover(ctx context.Context, g gitrepo.Git, args, roots []string) ([]string, error) {
	if len(args) > 0 {
		for _, dir := range args {
			if !g.IsRepo(dir) {
				return nil, fmt.Errorf("%s is not a git repository", dir)
			}
		}
		return mainWorktrees(ctx, g, args, true)
	}
	if len(roots) == 0 {
		return nil, errors.New("no repositories to scan: name them as arguments or set --root")
	}
	var dirs []string
	for _, root := range roots {
		found, err := reposUnder(g, root)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, found...)
	}
	return mainWorktrees(ctx, g, dirs, false)
}

// reposUnder returns root, when it is a repository, and each immediate
// subdirectory of root that is one.
func reposUnder(g gitrepo.Git, root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("reading root: %w", err)
	}
	var dirs []string
	if g.IsRepo(root) {
		dirs = append(dirs, root)
	}
	for _, entry := range entries {
		if dir := filepath.Join(root, entry.Name()); g.IsRepo(dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

// mainWorktrees returns the main worktree of each distinct repository among
// dirs, sorted, with repositories told apart by their common git directory.
//
// A directory git cannot resolve fails the call when strict. Otherwise it is
// skipped with a warning: a root can hold what is left of a worktree whose
// repository is gone, and that must not stop the scan of everything else.
func mainWorktrees(ctx context.Context, g gitrepo.Git, dirs []string, strict bool) ([]string, error) {
	seen := make(map[string]bool)
	var repos []string
	for _, dir := range dirs {
		common, main, err := identify(ctx, g, dir)
		if err != nil {
			if strict || ctx.Err() != nil {
				return nil, err
			}
			slog.WarnContext(ctx, "skipping directory", slog.String("dir", dir), slog.Any("error", err))
			continue
		}
		if !seen[common] {
			seen[common] = true
			repos = append(repos, main)
		}
	}
	slices.Sort(repos)
	return repos, nil
}

// identify returns the common git directory of the repository dir belongs
// to and the path of its main worktree, which git lists first.
func identify(ctx context.Context, g gitrepo.Git, dir string) (common, main string, err error) {
	common, err = g.CommonDir(ctx, dir)
	if err != nil {
		return "", "", err
	}
	worktrees, err := g.Worktrees(ctx, dir)
	if err != nil {
		return "", "", err
	}
	if len(worktrees) == 0 || !worktrees[0].Main {
		return "", "", fmt.Errorf("listing worktrees of %s: no main worktree", dir)
	}
	return common, worktrees[0].Path, nil
}
