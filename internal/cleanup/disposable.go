package cleanup

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// pattern is one disposable pattern. As in gitignore, a trailing slash
// restricts it to directories, a slash anywhere else anchors it to the
// worktree root, and an unanchored pattern matches an entry's last path
// segment at any depth. Unlike gitignore, a pattern without a trailing slash
// matches only files: git status lists an ignored directory as one entry and
// none of its contents, so a pattern meant for files, such as *.out, must not
// pass a directory that could hold anything.
type pattern struct {
	glob     string
	dirOnly  bool
	anchored bool
}

// ValidateDisposable returns the error New would return for the
// disposable patterns raw, or nil when every one is well formed.
func ValidateDisposable(raw []string) error {
	_, err := parsePatterns(raw)
	return err
}

func parsePatterns(raw []string) ([]pattern, error) {
	patterns := make([]pattern, 0, len(raw))
	for _, r := range raw {
		glob, dirOnly := strings.CutSuffix(r, "/")
		glob, rooted := strings.CutPrefix(glob, "/")
		if glob == "" || !doublestar.ValidatePattern(glob) {
			return nil, fmt.Errorf("invalid disposable pattern %q", r)
		}
		patterns = append(patterns, pattern{
			glob:     glob,
			dirOnly:  dirOnly,
			anchored: rooted || strings.Contains(glob, "/"),
		})
	}
	return patterns, nil
}

// matches reports whether entry, a path from git status relative to the
// worktree root, matches p. git status marks a directory entry with a
// trailing slash.
func (p pattern) matches(entry string) bool {
	name, isDir := strings.CutSuffix(entry, "/")
	if p.dirOnly != isDir {
		return false
	}
	if !p.anchored {
		name = path.Base(name)
	}
	return doublestar.MatchUnvalidated(p.glob, name)
}

// notDisposable returns the entries no disposable pattern matches.
func (e *Engine) notDisposable(entries []string) []string {
	var kept []string
	for _, entry := range entries {
		if !slices.ContainsFunc(e.disposable, func(p pattern) bool { return p.matches(entry) }) {
			kept = append(kept, entry)
		}
	}
	return kept
}
