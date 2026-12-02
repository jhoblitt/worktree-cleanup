package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	gl "gitlab.com/gitlab-org/api/client-go/v2"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// Changes returns every merge request in p that contains the commit sha,
// whatever its state. A commit p does not hold yields an error wrapping
// forge.ErrCommitUnknown; a missing project, forge.ErrProjectNotFound.
func (c *Client) Changes(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
	// Resolving the project first is what lets a 404 from the by-commit
	// endpoint, whose body client-go discards, mean the commit and not the
	// project.
	api, _, err := c.project(ctx, p)
	if err != nil {
		return nil, err
	}

	mrs, err := gl.ScanAndCollect(func(page gl.PaginationOptionFunc) ([]*gl.BasicMergeRequest, *gl.Response, error) {
		return api.Commits.ListMergeRequestsByCommit(p.Path, sha, gl.WithContext(ctx), page)
	})
	switch {
	case statusCode(err) == http.StatusNotFound:
		return nil, fmt.Errorf("listing merge requests for commit %s in %s: %w", sha, p, forge.ErrCommitUnknown)
	case err != nil:
		return nil, fmt.Errorf("listing merge requests for commit %s in %s: %w", sha, p, err)
	}

	changes := make([]forge.Change, 0, len(mrs))
	for _, mr := range mrs {
		// A JSON null in the list decodes to no merge request at all.
		if mr == nil {
			return nil, fmt.Errorf("listing merge requests for commit %s in %s: empty merge request in response", sha, p)
		}
		state, err := mrState(mr.State)
		if err != nil {
			return nil, fmt.Errorf("merge request %s!%d: %w", p, mr.IID, err)
		}
		changes = append(changes, forge.Change{
			Number: int(mr.IID),
			State:  state,
			Head:   mr.SHA,
			URL:    mr.WebURL,
		})
	}

	return changes, nil
}

// ClosedChanges finds nothing and asks GitLab nothing: Changes already lists
// the merge requests closed without merging.
func (c *Client) ClosedChanges(context.Context, []forge.Project, string) (map[forge.Project][]forge.Change, error) {
	return nil, nil
}

// Contains reports whether ancestor, a full commit SHA, is an ancestor of (or
// equal to) descendant, a SHA or ref, in p; commits sharing no history are not.
// Either side unknown to p yields an error wrapping forge.ErrCommitUnknown; a
// missing project, forge.ErrProjectNotFound.
func (c *Client) Contains(ctx context.Context, p forge.Project, ancestor, descendant string) (bool, error) {
	// As in Changes: with the project confirmed, a 404 cannot mean the project.
	api, _, err := c.project(ctx, p)
	if err != nil {
		return false, err
	}

	refs := []string{ancestor, descendant}
	base, _, err := api.Repositories.MergeBase(p.Path, &gl.MergeBaseOptions{Ref: &refs}, gl.WithContext(ctx))
	switch code := statusCode(err); {
	// GitLab answers an unknown ref with 400 "Could not find refs".
	case code == http.StatusBadRequest:
		return false, fmt.Errorf("merge base of %s and %s in %s: %w", ancestor, descendant, p, forge.ErrCommitUnknown)
	// The project is confirmed, so this is 404 "Merge Base Not Found": both
	// refs resolved but share no common ancestor.
	case code == http.StatusNotFound:
		return false, nil
	case err != nil:
		return false, fmt.Errorf("merge base of %s and %s in %s: %w", ancestor, descendant, p, err)
	// A 200 whose body is JSON null decodes to no commit at all.
	case base == nil:
		return false, fmt.Errorf("merge base of %s and %s in %s: empty response", ancestor, descendant, p)
	}

	return strings.EqualFold(base.ID, ancestor), nil
}

func mrState(state string) (forge.State, error) {
	switch state {
	case "opened", "locked":
		return forge.Open, nil
	case "merged":
		return forge.Merged, nil
	case "closed":
		return forge.Closed, nil
	default:
		return 0, fmt.Errorf("unknown merge request state %q", state)
	}
}
