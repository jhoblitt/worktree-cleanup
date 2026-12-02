package gitlab

import (
	"context"
	"fmt"
	"net/http"

	gl "gitlab.com/gitlab-org/api/client-go/v2"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// Exists reports whether p is visible to the client's credentials; a missing
// or invisible project yields an error wrapping forge.ErrProjectNotFound.
func (c *Client) Exists(ctx context.Context, p forge.Project) error {
	_, _, err := c.project(ctx, p)
	return err
}

// DefaultBranch returns p's default branch.
func (c *Client) DefaultBranch(ctx context.Context, p forge.Project) (string, error) {
	_, project, err := c.project(ctx, p)
	if err != nil {
		return "", err
	}
	// An empty repository has no default branch; "" is no ref to compare with.
	if project.DefaultBranch == "" {
		return "", fmt.Errorf("gitlab project %s has no default branch", p)
	}

	return project.DefaultBranch, nil
}

// project returns p's API client and project, fetching the project on first
// use. Found and not-found answers are cached; any other failure is retried
// by the next call.
func (c *Client) project(ctx context.Context, p forge.Project) (*gl.Client, *gl.Project, error) {
	api, err := c.api(p.Host)
	if err != nil {
		return nil, nil, err
	}

	c.mu.Lock()
	cached, ok := c.projects[p]
	c.mu.Unlock()
	if ok {
		return api, cached.project, cached.err
	}

	project, _, err := api.Projects.GetProject(p.Path, nil, gl.WithContext(ctx))
	switch {
	case statusCode(err) == http.StatusNotFound:
		cached = projectLookup{err: fmt.Errorf("getting gitlab project %s: %w", p, forge.ErrProjectNotFound)}
	case err != nil:
		return nil, nil, fmt.Errorf("getting gitlab project %s: %w", p, err)
	// A 200 whose body is JSON null decodes to no project at all.
	case project == nil:
		return nil, nil, fmt.Errorf("getting gitlab project %s: empty response", p)
	default:
		cached = projectLookup{project: project}
	}

	c.mu.Lock()
	c.projects[p] = cached
	c.mu.Unlock()

	return api, cached.project, cached.err
}
