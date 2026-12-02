package cli

import (
	"context"
	"fmt"
	"log/slog"
	"maps"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
	"github.com/jhoblitt/worktree-cleanup/internal/remote"
)

// router is the engine's cleanup.Forge: it hands each call to the client for
// the forge the project is on.
type router struct {
	github cleanup.Forge
	gitlab cleanup.Forge
}

var _ cleanup.Forge = router{}

func (r router) client(p forge.Project) (cleanup.Forge, error) {
	switch p.Kind {
	case forge.GitHub:
		return r.github, nil
	case forge.GitLab:
		return r.gitlab, nil
	default:
		return nil, noClient(p)
	}
}

func noClient(p forge.Project) error {
	return fmt.Errorf("project %s: no client for forge %s", p, p.Kind)
}

// Exists implements cleanup.Forge.
func (r router) Exists(ctx context.Context, p forge.Project) error {
	c, err := r.client(p)
	if err != nil {
		return err
	}
	return c.Exists(ctx, p)
}

// Changes implements cleanup.Forge.
func (r router) Changes(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
	c, err := r.client(p)
	if err != nil {
		return nil, err
	}
	return c.Changes(ctx, p, sha)
}

// ClosedChanges implements cleanup.Forge, asking each forge's client once,
// about its own projects.
func (r router) ClosedChanges(ctx context.Context, projects []forge.Project, sha string) (map[forge.Project][]forge.Change, error) {
	var github, gitlab []forge.Project
	for _, p := range projects {
		switch p.Kind {
		case forge.GitHub:
			github = append(github, p)
		case forge.GitLab:
			gitlab = append(gitlab, p)
		default:
			return nil, noClient(p)
		}
	}
	found := make(map[forge.Project][]forge.Change)
	for _, ask := range []struct {
		client   cleanup.Forge
		projects []forge.Project
	}{{r.github, github}, {r.gitlab, gitlab}} {
		if len(ask.projects) == 0 {
			continue
		}
		changes, err := ask.client.ClosedChanges(ctx, ask.projects, sha)
		if err != nil {
			return nil, err
		}
		maps.Copy(found, changes)
	}
	return found, nil
}

// Contains implements cleanup.Forge.
func (r router) Contains(ctx context.Context, p forge.Project, ancestor, descendant string) (bool, error) {
	c, err := r.client(p)
	if err != nil {
		return false, err
	}
	return c.Contains(ctx, p, ancestor, descendant)
}

// DefaultBranch implements cleanup.Forge.
func (r router) DefaultBranch(ctx context.Context, p forge.Project) (string, error) {
	c, err := r.client(p)
	if err != nil {
		return "", err
	}
	return c.DefaultBranch(ctx, p)
}

// projectsOf returns the engine's cleanup.Projects: the forge project each
// remote's URL names, for the remotes on a host c knows.
func projectsOf(c remote.Classifier) cleanup.Projects {
	return func(remotes []gitrepo.Remote) []forge.Project {
		var projects []forge.Project
		for _, r := range remotes {
			p, ok, err := c.Project(r.URL)
			if err != nil || !ok {
				// The URL is left out: it may carry a credential.
				slog.Debug("skipping remote",
					slog.String("remote", r.Name), slog.Any("error", err))
				continue
			}
			projects = append(projects, p)
		}
		return projects
	}
}
