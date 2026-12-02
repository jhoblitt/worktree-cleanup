// Package gitrepo drives the git binary to list a repository's worktrees,
// inspect a worktree for anything its removal would lose, and remove
// worktrees and branches.
package gitrepo

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Git runs the git binary. The zero value runs "git" from PATH. A Git holds
// no state between calls, so one value serves concurrent calls on different
// repositories.
type Git struct {
	// Binary is the git executable; empty means "git" looked up in PATH.
	Binary string
}

// redirectVars point git at a repository, work tree, index, or object store
// other than the one -C names. A git hook or `git rebase --exec` exports
// them; inherited, they would make status describe, and removal act on, the
// wrong repository.
var redirectVars = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_COMMON_DIR",
	"GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
}

// run executes git -C dir args and returns its stdout. A failure carries the
// subcommand and git's trimmed stderr, and wraps the *exec.ExitError so a
// caller can read the exit status.
func (g Git) run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	sub := subcommand(args)
	if dir == "" {
		// git -C "" leaves the working directory unchanged, so the command
		// would act on whatever repository the process happens to be in.
		return nil, fmt.Errorf("git %s: empty directory", sub)
	}
	cmd := g.command(ctx, dir, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", sub, err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", sub, err)
	}
	return stdout.Bytes(), nil
}

func (g Git) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	argv := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, cmp.Or(g.Binary, "git"), argv...) //nolint:gosec // G204: argv is handed to git directly, never to a shell
	cmd.Env = append(slices.DeleteFunc(os.Environ(), isRedirectVar),
		"GIT_TERMINAL_PROMPT=0",
		// Without this, status refreshes the index and rewrites it, which
		// takes index.lock in a worktree the user may be using and bumps the
		// index mtime that LastActivity reads.
		"GIT_OPTIONAL_LOCKS=0",
	)
	ownProcessGroup(cmd)
	return cmd
}

func isRedirectVar(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	return slices.Contains(redirectVars, name)
}

// subcommand returns the leading non-option words of args, such as
// "worktree remove", to name a failed command without its operands. Leading
// "-c name=value" global options are skipped.
func subcommand(args []string) string {
	for len(args) >= 2 && args[0] == "-c" {
		args = args[2:]
	}
	end := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") })
	if end < 0 {
		end = len(args)
	}
	return strings.Join(args[:end], " ")
}

// exitCode returns the exit status carried by an error from run, or -1 when
// git did not run to completion.
func exitCode(err error) int {
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	return -1
}

// splitNUL splits NUL-terminated output into its fields.
func splitNUL(out []byte) []string {
	s := strings.TrimSuffix(string(out), "\x00")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x00")
}

// line returns single-line output without its newline. Paths may end in
// spaces, so only the newline is removed.
func line(out []byte) string {
	return strings.TrimSuffix(string(out), "\n")
}
