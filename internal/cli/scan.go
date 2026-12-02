package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
	"github.com/jhoblitt/worktree-cleanup/internal/remote"
)

// deps are the engine's collaborators.
type deps struct {
	git      cleanup.Git
	forge    cleanup.Forge
	projects cleanup.Projects
	// now is the engine's clock; nil means time.Now.
	now func() time.Time
}

// wire connects the engine to the git binary and to the GitHub and GitLab
// APIs, with the forge hosts gh and glab are configured for.
func wire() deps {
	classifier := remote.Classifier{GitHubHosts: github.KnownHosts(), GitLabHosts: gitlab.KnownHosts()}
	return deps{
		git:      gitrepo.Git{},
		forge:    router{github: github.New(github.Options{}), gitlab: gitlab.New(gitlab.Options{})},
		projects: projectsOf(classifier),
		now:      time.Now,
	}
}

// run finds the repositories args or s.roots name, or those in the working
// directory, scans them, and writes a row per linked worktree and then the
// summary to stdout. It returns ctx.Err() when canceled, and an error when
// any row is an error.
func run(ctx context.Context, s settings, args []string, wire func() deps, stdout io.Writer) error {
	workDir, err := workingDir()
	if err != nil {
		return err
	}
	repos, err := discover(ctx, gitrepo.Git{}, args, s.roots, workDir, s.concurrency)
	if err != nil {
		// A git command killed by the cancellation fails with its signal,
		// not with the context's error.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	d := wire()
	engine, err := cleanup.New(d.git, d.forge, d.projects, cleanup.Options{
		Prune:       s.prune,
		MinIdle:     s.minIdle,
		Disposable:  s.disposable,
		WorkDir:     workDir,
		Concurrency: s.concurrency,
		Now:         d.now,
	})
	if err != nil {
		return err
	}

	p := newPrinter(stdout, s.format)
	scanErr := engine.Scan(ctx, repos, p.row)
	errorRows, printErr := p.summarize()
	switch {
	case scanErr != nil:
		return scanErr
	case printErr != nil:
		return printErr
	case errorRows > 0:
		return fmt.Errorf("%d worktrees had errors", errorRows)
	}
	return nil
}

// workingDir returns the process's working directory, symlink-resolved like
// the worktree paths git reports, so the engine can keep the worktree it is
// in. A directory that cannot be found is an error rather than a guess.
func workingDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("finding the working directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(wd)
	if err != nil {
		return "", fmt.Errorf("resolving the working directory: %w", err)
	}
	return resolved, nil
}
