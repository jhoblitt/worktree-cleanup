package github_test

import (
	"fmt"
	"net/http"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

const mergedAt = "2026-10-03T09:30:00Z"

var _ = Describe("Changes", func() {
	var (
		fake   *fakeGitHub
		client *github.Client
	)

	BeforeEach(func() {
		fake = newFakeGitHub()
		client = fake.client()
	})

	DescribeTable("maps a pull request's state",
		func(ctx SpecContext, pr map[string]any, want forge.Change) {
			fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, []any{pr})
			})

			Expect(client.Changes(ctx, project, commitSHA)).To(Equal([]forge.Change{want}))
		},
		Entry("open",
			pullFixture(3, "open", "", testPath, headSHA),
			forge.Change{Number: 3, State: forge.Open, Head: headSHA, URL: pullURL(3)}),
		Entry("merged from a fork's head",
			pullFixture(5, "closed", mergedAt, "contributor/widget", forkHeadSHA),
			forge.Change{Number: 5, State: forge.Merged, Head: forkHeadSHA, URL: pullURL(5)}),
		Entry("closed without merging",
			pullFixture(8, "closed", "", testPath, headSHA),
			forge.Change{Number: 8, State: forge.Closed, Head: headSHA, URL: pullURL(8)}),
	)

	It("collects pull requests across pages, authenticated on each", func(ctx SpecContext) {
		fake.handle(pullsAPIPath, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				writeJSON(w, http.StatusOK, []any{pullFixture(2, "closed", mergedAt, testPath, headSHA)})
				return
			}
			setNextPage(w, r, "per_page=100&page=2")
			writeJSON(w, http.StatusOK, []any{pullFixture(1, "open", "", testPath, headSHA)})
		})

		changes, err := client.Changes(ctx, project, commitSHA)

		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(HaveExactElements(HaveField("Number", 1), HaveField("Number", 2)))
		auth := "token " + testToken
		Expect(fake.recorded()).To(HaveExactElements(
			recordedRequest{Host: testHost, Path: apiRoot + pullsAPIPath, Query: "per_page=100", Authorization: auth},
			recordedRequest{Host: testHost, Path: apiRoot + pullsAPIPath, Query: "per_page=100&page=2", Authorization: auth},
		))
	})

	DescribeTable("refuses a next-page link that leaves the request's scheme or host",
		func(ctx SpecContext, scheme, host string) {
			next := scheme + "://" + host + apiRoot + pullsAPIPath + "?per_page=100&page=2"
			fake.handle(pullsAPIPath, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("page") == "" {
					w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="next"`, next))
				}
				writeJSON(w, http.StatusOK, []any{pullFixture(1, "open", "", testPath, headSHA)})
			})

			_, err := client.Changes(ctx, project, commitSHA)

			Expect(err).To(MatchError(ContainSubstring("refusing next page link to " + next)))
			Expect(fake.recorded()).To(HaveLen(1), "only the first page was requested")
		},
		Entry("plain http on the same host", "http", testHost),
		Entry("https on another host", "https", rogueHost),
	)

	It("wraps ErrCommitUnknown on a 422, without searching", func(ctx SpecContext) {
		fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusUnprocessableEntity, "No commit found for SHA: "+commitSHA)
		})

		_, err := client.Changes(ctx, project, commitSHA)

		Expect(err).To(MatchError(forge.ErrCommitUnknown))
		Expect(fake.hits(searchAPIPath)).To(BeZero())
	})

	DescribeTable("passes any other failure through, its status visible and no sentinel wrapped",
		func(ctx SpecContext, status int, message string) {
			fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, status, message)
			})

			_, err := client.Changes(ctx, project, commitSHA)

			Expect(statusOf(err)).To(Equal(status))
			Expect(err).To(MatchError(ContainSubstring(strconv.Itoa(status))))
			Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
			Expect(fake.hits(searchAPIPath)).To(BeZero())
		},
		Entry("404", http.StatusNotFound, "Not Found"),
		Entry("500", http.StatusInternalServerError, "Server Error"),
	)

	It("finds a pull request closed without merging through search", func(ctx SpecContext) {
		fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, []any{})
		})
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, searchFixture(17))
		})
		fake.handle(repoAPIPath+"/pulls/17", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, pullFixture(17, "closed", "", testPath, headSHA))
		})

		Expect(client.Changes(ctx, project, commitSHA)).To(Equal([]forge.Change{
			{Number: 17, State: forge.Closed, Head: headSHA, URL: pullURL(17)},
		}))
		Expect(fake.queries(searchAPIPath)).To(HaveExactElements(
			HaveKeyWithValue("q", ConsistOf("is:pr repo:"+testPath+" hash:"+commitSHA)),
		))
	})

	It("fetches each pull request a search returns once, across pages", func(ctx SpecContext) {
		fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, []any{})
		})
		fake.handle(searchAPIPath, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				writeJSON(w, http.StatusOK, searchFixture(17, 18))
				return
			}
			setNextPage(w, r, r.URL.RawQuery+"&page=2")
			writeJSON(w, http.StatusOK, searchFixture(17))
		})
		fake.handle(repoAPIPath+"/pulls/{number}", func(w http.ResponseWriter, r *http.Request) {
			n, err := strconv.Atoi(r.PathValue("number"))
			Expect(err).NotTo(HaveOccurred())
			writeJSON(w, http.StatusOK, pullFixture(n, "closed", "", testPath, headSHA))
		})

		changes, err := client.Changes(ctx, project, commitSHA)

		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(HaveExactElements(HaveField("Number", 17), HaveField("Number", 18)))
		Expect(fake.hits(searchAPIPath)).To(Equal(2))
		Expect(fake.hits(repoAPIPath + "/pulls/17")).To(Equal(1))
	})

	It("does not search when the commit's pull requests are found", func(ctx SpecContext) {
		fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, []any{pullFixture(5, "closed", mergedAt, testPath, headSHA)})
		})

		Expect(client.Changes(ctx, project, commitSHA)).To(HaveLen(1))
		Expect(fake.hits(searchAPIPath)).To(BeZero())
	})

	It("rejects a pull request in a state it does not recognize", func(ctx SpecContext) {
		fake.handle(pullsAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, []any{pullFixture(9, "draft", "", testPath, headSHA)})
		})

		_, err := client.Changes(ctx, project, commitSHA)

		Expect(err).To(MatchError(ContainSubstring(`unrecognized state "draft"`)))
	})
})
