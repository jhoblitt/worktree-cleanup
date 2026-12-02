package github

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

type repository struct {
	DefaultBranch string `json:"default_branch"`
	// FullName is owner/repo as GitHub names the repository now, which a
	// lookup by an older name also reports.
	FullName string `json:"full_name"`
}

// repoLookup is a cached answer to GET repos/{path}: the repository, or
// the not-found error.
type repoLookup struct {
	repo repository
	err  error
}

// Exists returns nil when p exists and the credentials in use can see it,
// and an error wrapping forge.ErrProjectNotFound when GitHub answers 404.
func (c *Client) Exists(ctx context.Context, p forge.Project) error {
	_, err := c.repository(ctx, p)
	return err
}

// DefaultBranch returns p's default branch, from the same cached lookup as
// Exists.
func (c *Client) DefaultBranch(ctx context.Context, p forge.Project) (string, error) {
	repo, err := c.repository(ctx, p)
	if err != nil {
		return "", err
	}
	if repo.DefaultBranch == "" {
		return "", fmt.Errorf("github project %s reports no default branch", p)
	}
	return repo.DefaultBranch, nil
}

// repository returns p's repository, fetching it on first use. Only the
// repository or GitHub's not-found answer is cached; after any other failure
// the next caller fetches again. Concurrent first callers may each fetch.
func (c *Client) repository(ctx context.Context, p forge.Project) (repository, error) {
	c.reposMu.Lock()
	cached, ok := c.repos[p]
	c.reposMu.Unlock()
	if ok {
		return cached.repo, cached.err
	}

	rc, path, err := c.repoAPI(p)
	if err != nil {
		return repository{}, err
	}
	var lookup repoLookup
	_, err = get(ctx, rc, nil, path, &lookup.repo)
	switch {
	case hasStatus(err, http.StatusNotFound):
		lookup = repoLookup{err: fmt.Errorf("looking up github project %s: %w: %w", p, forge.ErrProjectNotFound, err)}
	case err != nil:
		return repository{}, fmt.Errorf("looking up github project %s: %w", p, err)
	}

	c.reposMu.Lock()
	c.repos[p] = lookup
	c.reposMu.Unlock()
	return lookup.repo, lookup.err
}
