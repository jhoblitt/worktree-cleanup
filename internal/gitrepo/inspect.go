package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocalState is what a worktree holds that its commit does not. Paths are
// relative to the worktree root.
type LocalState struct {
	// Head is the full SHA of the checked-out commit.
	Head string
	// Tracked lists paths with staged or unstaged changes, including
	// unmerged paths and modified submodules. A rename or copy is listed
	// once, under its new path.
	Tracked []string
	// Untracked lists every untracked file individually; a directory
	// appears, with a trailing slash, only when it is a nested repository.
	Untracked []string
	// Ignored lists ignored paths. A directory an ignore pattern matches
	// appears once with a trailing slash and its contents are not listed;
	// an ignored file in a directory that is not itself ignored appears by
	// its own path.
	Ignored []string
	// SkipFlagged lists index entries marked assume-unchanged or
	// skip-worktree, whose changes git status does not report.
	SkipFlagged []string
	// HasSubmodules reports a .gitmodules file at the worktree root.
	HasSubmodules bool
	// OperationInProgress reports a rebase, merge, cherry-pick, revert, or
	// bisect under way in the worktree.
	OperationInProgress bool
	// LastActivity is the newest modification time among the HEAD, index,
	// and logs/HEAD files of the worktree's own git directory; zero when
	// none exists.
	LastActivity time.Time
}

// Inspect reports the local state of the worktree rooted at path. A path
// that is not a worktree root is an error rather than a report on whichever
// worktree contains it, and so is a HEAD that names no commit, such as an
// unborn branch.
func (g Git) Inspect(ctx context.Context, path string) (LocalState, error) {
	state, err := g.inspect(ctx, path)
	if err != nil {
		return LocalState{}, fmt.Errorf("inspecting worktree %s: %w", path, err)
	}
	return state, nil
}

func (g Git) inspect(ctx context.Context, path string) (LocalState, error) {
	// Without --verify, an unborn HEAD beside a file named HEAD is taken
	// for that path and echoed back as the literal "HEAD".
	out, err := g.run(ctx, path, "rev-parse", "--show-toplevel", "--absolute-git-dir",
		"--verify", "-q", "HEAD^{commit}")
	if err != nil {
		// --verify -q exits 1, silently, when HEAD does not resolve.
		if exitCode(err) == 1 {
			return LocalState{}, fmt.Errorf("HEAD does not name a commit: %w", err)
		}
		return LocalState{}, err
	}
	fields := strings.Split(line(out), "\n")
	if len(fields) != 3 {
		return LocalState{}, fmt.Errorf("unexpected rev-parse output %q", out)
	}
	top, gitDir, head := fields[0], fields[1], fields[2]
	err = sameDir(top, path)
	if err != nil {
		return LocalState{}, err
	}

	state := LocalState{Head: head}
	// -uall lists files inside untracked directories and overrides
	// status.showUntrackedFiles=no. Under --ignored=matching it yields the
	// same ignored entries as -unormal, so one call fills all three lists
	// from a single snapshot.
	out, err = g.run(ctx, path, "status", "--porcelain=v1", "-z",
		"--untracked-files=all", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return LocalState{}, err
	}
	err = state.parseStatus(out)
	if err != nil {
		return LocalState{}, err
	}

	out, err = g.run(ctx, path, "ls-files", "-v", "-z")
	if err != nil {
		return LocalState{}, err
	}
	if state.SkipFlagged, err = skipFlagged(out); err != nil {
		return LocalState{}, err
	}

	_, err = os.Lstat(filepath.Join(top, ".gitmodules"))
	switch {
	case err == nil:
		state.HasSubmodules = true
	case !errors.Is(err, fs.ErrNotExist):
		return LocalState{}, err
	}

	if state.OperationInProgress, err = operationInProgress(gitDir); err != nil {
		return LocalState{}, err
	}
	if state.LastActivity, err = lastActivity(gitDir); err != nil {
		return LocalState{}, err
	}
	return state, nil
}

// sameDir fails unless git's worktree root top is path itself. git -C on a
// plain directory inside a worktree climbs to the enclosing one, so without
// this check a deleted worktree's leftover directory nested in another
// worktree would be reported as that worktree.
func sameDir(top, path string) error {
	want, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	want, err = filepath.EvalSymlinks(want)
	if err != nil {
		return err
	}
	got, err := filepath.EvalSymlinks(top)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("not a worktree root: inside the worktree at %s", top)
	}
	return nil
}

// parseStatus sorts `status --porcelain=v1 -z` entries into Tracked,
// Untracked, and Ignored. Each entry is "XY path"; a rename or copy is
// followed by a second NUL-terminated field holding the original path.
func (s *LocalState) parseStatus(out []byte) error {
	fields := splitNUL(out)
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 || entry[2] != ' ' {
			return fmt.Errorf("parsing git status: malformed entry %q", entry)
		}
		xy, path := entry[:2], entry[3:]
		switch xy {
		case "??":
			s.Untracked = append(s.Untracked, path)
		case "!!":
			s.Ignored = append(s.Ignored, path)
		default:
			s.Tracked = append(s.Tracked, path)
			if strings.ContainsAny(xy, "RC") {
				i++ // past the original path
				if i == len(fields) {
					return fmt.Errorf("parsing git status: %q lacks its original path", entry)
				}
			}
		}
	}
	return nil
}

// skipFlagged picks from `ls-files -v -z` the entries whose tag is
// lowercase (assume-unchanged) or S (skip-worktree).
func skipFlagged(out []byte) ([]string, error) {
	var paths []string
	for _, entry := range splitNUL(out) {
		if len(entry) < 3 || entry[1] != ' ' {
			return nil, fmt.Errorf("parsing git ls-files: malformed entry %q", entry)
		}
		if tag := entry[0]; tag == 'S' || ('a' <= tag && tag <= 'z') {
			paths = append(paths, entry[2:])
		}
	}
	return paths, nil
}

// operationMarkers are what git keeps in a worktree's own git directory
// while a rebase, merge, cherry-pick, revert, or bisect is under way.
var operationMarkers = []string{
	"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG",
}

func operationInProgress(gitDir string) (bool, error) {
	for _, name := range operationMarkers {
		_, err := os.Lstat(filepath.Join(gitDir, name))
		switch {
		case err == nil:
			return true, nil
		case !errors.Is(err, fs.ErrNotExist):
			return false, fmt.Errorf("checking for an operation in progress: %w", err)
		}
	}
	return false, nil
}

// lastActivity returns the newest modification time among gitDir's HEAD,
// index, and logs/HEAD, skipping any that does not exist.
func lastActivity(gitDir string) (time.Time, error) {
	var newest time.Time
	for _, name := range []string{"HEAD", "index", filepath.Join("logs", "HEAD")} {
		info, err := os.Stat(filepath.Join(gitDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return time.Time{}, fmt.Errorf("reading last activity: %w", err)
		}
		if mtime := info.ModTime(); mtime.After(newest) {
			newest = mtime
		}
	}
	return newest, nil
}
