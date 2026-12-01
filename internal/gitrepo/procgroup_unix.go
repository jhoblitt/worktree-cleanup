//go:build unix

package gitrepo

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup starts cmd in a process group of its own. A terminal's
// Ctrl-C signals its whole foreground process group; outside it, git is not
// interrupted halfway through removing a worktree or deleting a branch, and
// only worktree-cleanup hears the signal and decides what to stop.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
