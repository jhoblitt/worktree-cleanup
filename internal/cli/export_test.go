package cli

import (
	"context"
	"io"
	"time"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/remote"
)

// Deps replaces the engine's collaborators for RunWith.
type Deps struct {
	Git      cleanup.Git
	Forge    cleanup.Forge
	Projects cleanup.Projects
	Now      func() time.Time
}

// RunWith is Run with the engine wired to d instead of the git binary and
// the forge APIs. Discovery still runs git.
func RunWith(ctx context.Context, d Deps, args []string, stdout, stderr io.Writer) error {
	cmd := newRootCmd(nil, stdout, stderr, func() deps {
		return deps{git: d.Git, forge: d.Forge, projects: d.Projects, now: d.Now}
	})
	// cobra parses the test binary's own flags when args is nil.
	if args == nil {
		args = []string{}
	}
	cmd.SetArgs(args)
	return cmd.ExecuteContext(ctx)
}

// NewRouter returns the cleanup.Forge Run uses, over the given clients.
func NewRouter(github, gitlab cleanup.Forge) cleanup.Forge {
	return router{github: github, gitlab: gitlab}
}

// ProjectsOf returns the cleanup.Projects Run uses, over c.
func ProjectsOf(c remote.Classifier) cleanup.Projects {
	return projectsOf(c)
}

// WriteRows writes rows and then the summary in format as Run does, and
// returns the number of error rows.
func WriteRows(w io.Writer, format string, rows []cleanup.Row) (int, error) {
	p := newPrinter(w, format)
	for _, r := range rows {
		p.row(r)
	}
	return p.summarize()
}
