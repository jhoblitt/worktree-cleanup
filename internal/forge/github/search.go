package github

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// maxQueryLength is the longest search query GitHub accepts.
const maxQueryLength = 256

type searchResult struct {
	Items []searchHit `json:"items"`
}

type searchHit struct {
	Number int `json:"number"`
	// RepositoryURL is the API URL of the repository the pull request is
	// in, ending in repos/{owner}/{repo}.
	RepositoryURL string `json:"repository_url"`
}

// searchTarget is a project as a search names it.
type searchTarget struct {
	project forge.Project
	rc      *api.RESTClient
	// repo is the project's API path, repos/{owner}/{repo}.
	repo string
	// name is the full name GitHub reports for the project, which differs
	// from the project's path when the remote predates a rename.
	name string
}

// ClosedChanges returns, by project, the pull requests in projects that
// contain commit sha as GitHub's search API finds them, among them the ones
// closed without merging that Changes omits. A project with none is absent
// from the result.
//
// The projects on one host are searched together, in as few queries as
// GitHub's query length allows, each paced process-wide to stay inside the
// search API's per-user rate limit.
func (c *Client) ClosedChanges(ctx context.Context, projects []forge.Project, sha string) (map[forge.Project][]forge.Change, error) {
	var hosts []string
	byHost := make(map[string][]searchTarget)
	for _, p := range projects {
		t, err := c.searchTarget(ctx, p)
		if err != nil {
			return nil, err
		}
		if _, ok := byHost[p.Host]; !ok {
			hosts = append(hosts, p.Host)
		}
		byHost[p.Host] = append(byHost[p.Host], t)
	}

	found := make(map[forge.Project][]forge.Change)
	for _, host := range hosts {
		if err := searchHost(ctx, byHost[host], sha, found); err != nil {
			return nil, fmt.Errorf("searching pull requests for %s on %s: %w", sha, host, err)
		}
	}
	return found, nil
}

func (c *Client) searchTarget(ctx context.Context, p forge.Project) (searchTarget, error) {
	rc, repo, err := c.repoAPI(p)
	if err != nil {
		return searchTarget{}, err
	}
	lookup, err := c.repository(ctx, p)
	if err != nil {
		return searchTarget{}, err
	}
	return searchTarget{project: p, rc: rc, repo: repo, name: cmp.Or(lookup.FullName, p.Path)}, nil
}

// searchHost searches the targets, all on one host, for sha and adds each
// pull request found to found under its target's project.
func searchHost(ctx context.Context, targets []searchTarget, sha string, found map[forge.Project][]forge.Change) error {
	var names []string
	for _, t := range targets {
		if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, t.name) }) {
			names = append(names, t.name)
		}
	}
	type pull struct {
		project forge.Project
		number  int
	}
	fetched := make(map[pull]bool)
	for _, q := range searchQueries(sha, names) {
		hits, err := search(ctx, targets[0].rc, q)
		if err != nil {
			return err
		}
		for _, hit := range hits {
			t, err := hitTarget(targets, hit)
			if err != nil {
				return err
			}
			if fetched[pull{t.project, hit.Number}] {
				continue
			}
			fetched[pull{t.project, hit.Number}] = true
			ch, err := fetchPull(ctx, t, hit.Number)
			if err != nil {
				return err
			}
			found[t.project] = append(found[t.project], ch)
		}
	}
	return nil
}

// fetchPull fetches pull request number from t's project, for the head SHA
// a search hit lacks.
func fetchPull(ctx context.Context, t searchTarget, number int) (forge.Change, error) {
	var pr pullRequest
	if _, err := get(ctx, t.rc, nil, t.repo+"/pulls/"+strconv.Itoa(number), &pr); err != nil {
		return forge.Change{}, fmt.Errorf("fetching pull request #%d in %s: %w", number, t.project, err)
	}
	ch, err := pr.change()
	if err != nil {
		return forge.Change{}, fmt.Errorf("%s: %w", t.project, err)
	}
	return ch, nil
}

// searchQueries returns the search queries for the pull requests that
// contain sha in the named repositories: one, unless naming them all would
// pass GitHub's query length limit. A query's repo: qualifiers match any of
// their repositories.
func searchQueries(sha string, names []string) []string {
	base := "is:pr hash:" + sha
	var queries []string
	q := base
	for _, name := range names {
		qualifier := " repo:" + name
		if q != base && len(q)+len(qualifier) > maxQueryLength {
			queries = append(queries, q)
			q = base
		}
		q += qualifier
	}
	if q == base {
		return queries
	}
	return append(queries, q)
}

func search(ctx context.Context, rc *api.RESTClient, q string) ([]searchHit, error) {
	query := url.Values{"q": {q}, "per_page": {"100"}}
	var hits []searchHit
	for page := "search/issues?" + query.Encode(); page != ""; {
		var result searchResult
		next, err := get(ctx, rc, searchLimiter, page, &result)
		if err != nil {
			return nil, err
		}
		hits = append(hits, result.Items...)
		page = next
	}
	return hits, nil
}

// hitTarget returns the target whose repository a search hit is in. A hit
// in a repository no target names is an error rather than skipped: it
// might be an open pull request.
func hitTarget(targets []searchTarget, hit searchHit) (searchTarget, error) {
	if u, err := url.Parse(hit.RepositoryURL); err == nil {
		if _, name, ok := strings.Cut(u.Path, "/repos/"); ok {
			for _, t := range targets {
				if strings.EqualFold(name, t.name) {
					return t, nil
				}
			}
		}
	}
	return searchTarget{}, fmt.Errorf("pull request #%d is in %s, which was not searched", hit.Number, hit.RepositoryURL)
}
