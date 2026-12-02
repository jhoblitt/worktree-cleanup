package github

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

type pullRequest struct {
	Number   int        `json:"number"`
	State    string     `json:"state"`
	MergedAt *time.Time `json:"merged_at"`
	HTMLURL  string     `json:"html_url"`
	Head     struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

func (pr pullRequest) change() (forge.Change, error) {
	ch := forge.Change{Number: pr.Number, Head: pr.Head.SHA, URL: pr.HTMLURL}
	switch {
	case pr.State == "open":
		ch.State = forge.Open
	case pr.State == "closed" && pr.MergedAt != nil:
		ch.State = forge.Merged
	case pr.State == "closed":
		ch.State = forge.Closed
	default:
		return forge.Change{}, fmt.Errorf("pull request #%d has unrecognized state %q", pr.Number, pr.State)
	}
	return ch, nil
}

// Changes returns the pull requests in p that contain commit sha, as GitHub
// lists them for the commit. That list omits pull requests closed without
// merging, which ClosedChanges finds. An error wrapping
// forge.ErrCommitUnknown means p does not hold sha.
func (c *Client) Changes(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
	rc, repo, err := c.repoAPI(p)
	if err != nil {
		return nil, err
	}
	prs, err := commitPulls(ctx, rc, repo, sha)
	switch {
	case hasStatus(err, http.StatusUnprocessableEntity):
		return nil, fmt.Errorf("listing pull requests for %s in %s: %w: %w", sha, p, forge.ErrCommitUnknown, err)
	case err != nil:
		return nil, fmt.Errorf("listing pull requests for %s in %s: %w", sha, p, err)
	}

	changes := make([]forge.Change, 0, len(prs))
	for _, pr := range prs {
		ch, err := pr.change()
		if err != nil {
			return nil, fmt.Errorf("listing pull requests for %s in %s: %w", sha, p, err)
		}
		changes = append(changes, ch)
	}
	return changes, nil
}

func commitPulls(ctx context.Context, rc *api.RESTClient, repo, sha string) ([]pullRequest, error) {
	var all []pullRequest
	for page := repo + "/commits/" + escapePath(sha) + "/pulls?per_page=100"; page != ""; {
		var prs []pullRequest
		next, err := get(ctx, rc, nil, page, &prs)
		if err != nil {
			return nil, err
		}
		all = append(all, prs...)
		page = next
	}
	return all, nil
}
