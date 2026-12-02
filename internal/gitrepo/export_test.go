package gitrepo

import (
	"context"
	"os/exec"
)

// Command returns the command g runs for git -C dir args, unstarted.
func Command(ctx context.Context, g Git, dir string, args ...string) *exec.Cmd {
	return g.command(ctx, dir, args...)
}
