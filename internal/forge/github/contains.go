package github

import (
	"context"
	"fmt"
	"net/http"

	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// Contains reports whether descendant includes ancestor in its history in
// p; two commits with no common ancestor answer false. An error wrapping
// forge.ErrCommitUnknown means p does not hold one of the two. GitHub
// answers a missing project with a 404 too, so the caller establishes p
// exists with Exists first.
func (c *Client) Contains(ctx context.Context, p forge.Project, ancestor, descendant string) (bool, error) {
	rc, repo, err := c.repoAPI(p)
	if err != nil {
		return false, err
	}
	op := fmt.Sprintf("comparing %s...%s in %s", ancestor, descendant, p)
	var comparison struct {
		Status string `json:"status"`
	}
	path := repo + "/compare/" + escapePath(ancestor) + "..." + escapePath(descendant) + "?per_page=1"
	_, err = get(ctx, rc, nil, path, &comparison)
	switch {
	case hasStatus(err, http.StatusNotFound):
		// GitHub answers 404 both for a commit it does not hold and for two
		// commits with no common ancestor; only looking each one up tells
		// them apart, and its 422 is the one sure sign of an unknown commit.
		lookupErr := lookupCommits(ctx, rc, repo, ancestor, descendant)
		switch {
		case hasStatus(lookupErr, http.StatusUnprocessableEntity):
			return false, fmt.Errorf("%s: %w: %w", op, forge.ErrCommitUnknown, lookupErr)
		case lookupErr != nil:
			return false, fmt.Errorf("%s: %w", op, lookupErr)
		}
		return false, nil
	case err != nil:
		return false, fmt.Errorf("%s: %w", op, err)
	}

	switch comparison.Status {
	case "identical", "ahead":
		return true, nil
	case "behind", "diverged":
		return false, nil
	default:
		return false, fmt.Errorf("%s: unrecognized status %q", op, comparison.Status)
	}
}

// lookupCommits fetches each ref's commit in turn, stopping at the first
// failure.
func lookupCommits(ctx context.Context, rc *api.RESTClient, repo string, refs ...string) error {
	for _, ref := range refs {
		var commit struct{}
		if _, err := get(ctx, rc, nil, repo+"/commits/"+escapePath(ref), &commit); err != nil {
			return fmt.Errorf("looking up commit %s: %w", ref, err)
		}
	}
	return nil
}
