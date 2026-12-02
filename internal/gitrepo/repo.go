package gitrepo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// IsRepo reports whether dir/.git exists, as the directory of a main
// worktree or the file of a linked one.
func (Git) IsRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// CommonDir returns the absolute, symlink-resolved git directory shared by
// every worktree of the repository dir belongs to, so two worktrees of one
// repository return the same value.
func (g Git) CommonDir(ctx context.Context, dir string) (string, error) {
	out, err := g.run(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("finding the common git directory of %s: %w", dir, err)
	}
	common := line(out)
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	common, err = filepath.Abs(common)
	if err != nil {
		return "", fmt.Errorf("finding the common git directory of %s: %w", dir, err)
	}
	// EvalSymlinks also cleans the path.
	resolved, err := filepath.EvalSymlinks(common)
	if err != nil {
		return "", fmt.Errorf("resolving the common git directory of %s: %w", dir, err)
	}
	return resolved, nil
}

// Remote is one configured remote.<name>.url value.
type Remote struct {
	Name string
	URL  string
}

// Remotes returns the repository's configured remote URLs in configuration
// order, one entry per remote.<name>.url value, as written rather than as
// rewritten by url.<base>.insteadOf.
func (g Git) Remotes(ctx context.Context, repo string) ([]Remote, error) {
	out, err := g.run(ctx, repo, "config", "-z", "--get-regexp", `^remote\..+\.url$`)
	if err != nil {
		// git config exits 1 when no key matches.
		if exitCode(err) == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("listing remotes of %s: %w", repo, err)
	}
	var remotes []Remote
	for _, entry := range splitNUL(out) {
		key, url, _ := strings.Cut(entry, "\n")
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		remotes = append(remotes, Remote{Name: name, URL: url})
	}
	return remotes, nil
}
