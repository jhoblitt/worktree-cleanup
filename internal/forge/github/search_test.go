package github_test

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

var _ = Describe("ClosedChanges", func() {
	var (
		fake   *fakeGitHub
		client *github.Client
		fork   forge.Project
	)

	BeforeEach(func() {
		fake = newFakeGitHub()
		client = fake.client()
		fork = forge.Project{Kind: forge.GitHub, Host: testHost, Path: "contributor/widget"}
	})

	// serveRepos answers every repository lookup with the repository under
	// the name renamed gives it, or under its own.
	serveRepos := func(renamed map[string]string) {
		fake.handle("repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
			name := r.PathValue("owner") + "/" + r.PathValue("repo")
			repo := repoFixture(r.Host, "main")
			repo["full_name"] = cmp.Or(renamed[name], name)
			writeJSON(w, http.StatusOK, repo)
		})
	}

	// servePulls answers every pull request fetch with a pull request closed
	// without merging, whose head is the one heads gives its repository.
	servePulls := func(heads map[string]string) {
		fake.handle("repos/{owner}/{repo}/pulls/{number}", func(w http.ResponseWriter, r *http.Request) {
			n, err := strconv.Atoi(r.PathValue("number"))
			Expect(err).NotTo(HaveOccurred())
			writeJSON(w, http.StatusOK, pullFixture(n, "closed", "", testPath, heads[r.PathValue("owner")+"/"+r.PathValue("repo")]))
		})
	}

	// terms returns the space-separated terms of each search's q.
	terms := func() [][]string {
		var out [][]string
		for _, q := range fake.queries(searchAPIPath) {
			out = append(out, strings.Fields(q.Get("q")))
		}
		return out
	}

	It("searches every project on a host in one query and fetches each hit from its own project", func(ctx SpecContext) {
		serveRepos(nil)
		servePulls(map[string]string{testPath: headSHA, fork.Path: forkHeadSHA})
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, searchFixture(searchHit{testPath, 17}, searchHit{fork.Path, 4}))
		})

		found, err := client.ClosedChanges(ctx, []forge.Project{project, fork}, commitSHA)

		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(Equal(map[forge.Project][]forge.Change{
			project: {{Number: 17, State: forge.Closed, Head: headSHA, URL: pullURL(17)}},
			fork:    {{Number: 4, State: forge.Closed, Head: forkHeadSHA, URL: pullURL(4)}},
		}))
		Expect(terms()).To(HaveExactElements(
			ConsistOf("is:pr", "hash:"+commitSHA, "repo:"+testPath, "repo:"+fork.Path)))
	})

	It("names a renamed repository as GitHub does now and files its hits under the project its remote names",
		func(ctx SpecContext) {
			renamed := forge.Project{Kind: forge.GitHub, Host: testHost, Path: "octo/old-widget"}
			serveRepos(map[string]string{renamed.Path: testPath})
			servePulls(map[string]string{renamed.Path: headSHA})
			fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, searchFixture(searchHit{"Octo/Widget", 17}))
			})

			found, err := client.ClosedChanges(ctx, []forge.Project{renamed}, commitSHA)

			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(HaveKeyWithValue(renamed, ConsistOf(HaveField("Number", 17))))
			Expect(terms()).To(HaveExactElements(ConsistOf("is:pr", "hash:"+commitSHA, "repo:"+testPath)))
			Expect(fake.hits("repos/" + renamed.Path + "/pulls/17")).To(Equal(1))
		})

	It("splits the search where one more repository would take its query past 256 characters", func(ctx SpecContext) {
		serveRepos(nil)
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, searchFixture())
		})
		// "is:pr hash:<sha>" is 51 characters and " repo:o/<60>" 68, so
		// three repositories fit in a query and a fourth does not.
		var projects []forge.Project
		var repos []string
		for i := range 5 {
			path := fmt.Sprintf("o/%c%s", 'a'+i, strings.Repeat("x", 59))
			projects = append(projects, forge.Project{Kind: forge.GitHub, Host: testHost, Path: path})
			repos = append(repos, "repo:"+path)
		}

		Expect(client.ClosedChanges(ctx, projects, commitSHA)).To(BeEmpty())

		queries := fake.queries(searchAPIPath)
		Expect(queries).To(HaveLen(2))
		Expect(queries[0].Get("q")).To(HaveLen(255))
		Expect(terms()).To(HaveExactElements(
			HaveExactElements(append([]string{"is:pr", "hash:" + commitSHA}, repos[:3]...)),
			HaveExactElements(append([]string{"is:pr", "hash:" + commitSHA}, repos[3:]...)),
		))
	})

	It("searches each host on its own", func(ctx SpecContext) {
		serveRepos(nil)
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, searchFixture())
		})
		elsewhere := forge.Project{Kind: forge.GitHub, Host: otherHost, Path: fork.Path}

		Expect(client.ClosedChanges(ctx, []forge.Project{project, elsewhere, fork}, commitSHA)).To(BeEmpty())

		var searched []string
		for _, r := range fake.recorded() {
			if r.Path == apiRoot+searchAPIPath {
				q, err := url.ParseQuery(r.Query)
				Expect(err).NotTo(HaveOccurred())
				searched = append(searched, r.Host+" "+q.Get("q"))
			}
		}
		Expect(searched).To(ConsistOf(
			testHost+" is:pr hash:"+commitSHA+" repo:"+testPath+" repo:"+fork.Path,
			otherHost+" is:pr hash:"+commitSHA+" repo:"+fork.Path,
		))
	})

	It("fetches each pull request a search returns once, across pages", func(ctx SpecContext) {
		serveRepos(nil)
		servePulls(map[string]string{testPath: headSHA})
		fake.handle(searchAPIPath, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				writeJSON(w, http.StatusOK, searchFixture(searchHit{testPath, 17}, searchHit{testPath, 18}))
				return
			}
			setNextPage(w, r, r.URL.RawQuery+"&page=2")
			writeJSON(w, http.StatusOK, searchFixture(searchHit{testPath, 17}))
		})

		found, err := client.ClosedChanges(ctx, []forge.Project{project}, commitSHA)

		Expect(err).NotTo(HaveOccurred())
		Expect(found[project]).To(HaveExactElements(HaveField("Number", 17), HaveField("Number", 18)))
		Expect(fake.hits(searchAPIPath)).To(Equal(2))
		Expect(fake.hits(repoAPIPath + "/pulls/17")).To(Equal(1))
	})

	It("fails on a hit in a repository it did not search, fetching nothing", func(ctx SpecContext) {
		serveRepos(nil)
		servePulls(map[string]string{testPath: headSHA})
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, searchFixture(searchHit{"someone/else", 9}))
		})

		_, err := client.ClosedChanges(ctx, []forge.Project{project}, commitSHA)

		Expect(err).To(MatchError(ContainSubstring(
			"pull request #9 is in https://" + testHost + apiRoot + "repos/someone/else, which was not searched")))
		Expect(fake.hits("repos/someone/else/pulls/9")).To(BeZero())
	})

	It("returns a failed search's error, its status visible", func(ctx SpecContext) {
		serveRepos(nil)
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		})

		_, err := client.ClosedChanges(ctx, []forge.Project{project}, commitSHA)

		Expect(statusOf(err)).To(Equal(http.StatusUnprocessableEntity))
		Expect(err).To(MatchError(ContainSubstring("searching pull requests for " + commitSHA + " on " + testHost)))
		Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
	})

	It("asks nothing about no projects", func(ctx SpecContext) {
		Expect(client.ClosedChanges(ctx, nil, commitSHA)).To(BeEmpty())
		Expect(fake.recorded()).To(BeEmpty())
	})
})
