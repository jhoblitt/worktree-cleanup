package cleanup

import (
	"context"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

//go:generate go tool counterfeiter -generate

// Git reads a repository's worktrees and removes them and their branches.
// gitrepo.Git implements it.
//
//counterfeiter:generate . Git
type Git interface {
	Worktrees(ctx context.Context, repo string) ([]gitrepo.Worktree, error)
	Remotes(ctx context.Context, repo string) ([]gitrepo.Remote, error)
	Inspect(ctx context.Context, path string) (gitrepo.LocalState, error)
	BranchTip(ctx context.Context, repo, branch string) (string, error)
	RemoveWorktree(ctx context.Context, repo, path string) error
	DeleteBranch(ctx context.Context, repo, branch, expectSHA string) error
}

var _ Git = gitrepo.Git{}

// Forge answers, for one project, whether it exists, which changes contain a
// commit, and whether one commit contains another.
//
// Exists returns an error wrapping forge.ErrProjectNotFound for a project
// that is gone or invisible. Changes and Contains return an error wrapping
// forge.ErrCommitUnknown when the project does not hold a commit they were
// asked about; Contains reports commits sharing no history as (false, nil).
//
// ClosedChanges returns, by project, the changes containing a commit that
// Changes may omit: on GitHub, pull requests closed without merging. It is
// the costliest question, asked once for several projects together.
//
//counterfeiter:generate . Forge
type Forge interface {
	Exists(ctx context.Context, p forge.Project) error
	Changes(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error)
	ClosedChanges(ctx context.Context, projects []forge.Project, sha string) (map[forge.Project][]forge.Change, error)
	Contains(ctx context.Context, p forge.Project, ancestor, descendant string) (bool, error)
	DefaultBranch(ctx context.Context, p forge.Project) (string, error)
}

// Projects returns the forge projects a repository's remotes name, skipping
// remotes on hosts that are not a known forge.
type Projects func(remotes []gitrepo.Remote) []forge.Project
