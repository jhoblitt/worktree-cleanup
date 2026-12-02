package gitlab_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

var (
	headSHA       = strings.Repeat("a", 40)
	unknownSHA    = strings.Repeat("f", 40)
	ancestorSHA   = strings.Repeat("1", 40)
	descendantSHA = strings.Repeat("2", 40)
)

func mrURL(iid int) string {
	return fmt.Sprintf("https://gitlab.example.com/%s/-/merge_requests/%d", projectPath, iid)
}

// mrJSON renders a merge request as the by-commit endpoint returns it.
func mrJSON(iid int, state, extra string) string {
	return fmt.Sprintf(`{"id":%d,"iid":%d,"state":%q,"sha":%q,"web_url":%q%s}`,
		1000+iid, iid, state, headSHA, mrURL(iid), extra)
}

var _ = Describe("Client.Changes", func() {
	const mrsRoute = "GET /api/v4/projects/{id}/repository/commits/{sha}/merge_requests"

	var fake *fakeGitLab

	BeforeEach(func() {
		isolateEnv()
		fake = newFakeGitLab("main")
	})

	It("maps every merge request state, including squash-merged and locked ones", func(ctx SpecContext) {
		fake.handle(mrsRoute, func(w http.ResponseWriter, r *http.Request) {
			if r.PathValue("id") != projectPath || r.PathValue("sha") != headSHA {
				writeJSON(w, http.StatusNotFound, `{"message":"404 Commit Not Found"}`)
				return
			}
			writeJSON(w, http.StatusOK, "["+strings.Join([]string{
				mrJSON(11, "merged", `,"merge_commit_sha":"`+strings.Repeat("b", 40)+`"`),
				mrJSON(12, "closed", ""),
				mrJSON(13, "merged", `,"squash":true,"squash_commit_sha":"`+strings.Repeat("c", 40)+`"`),
				mrJSON(14, "opened", ""),
				mrJSON(15, "locked", ""),
			}, ",")+"]")
		})

		changes, err := fake.client().Changes(ctx, testProject, headSHA)
		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(Equal([]forge.Change{
			{Number: 11, State: forge.Merged, Head: headSHA, URL: mrURL(11)},
			{Number: 12, State: forge.Closed, Head: headSHA, URL: mrURL(12)},
			{Number: 13, State: forge.Merged, Head: headSHA, URL: mrURL(13)},
			{Number: 14, State: forge.Open, Head: headSHA, URL: mrURL(14)},
			{Number: 15, State: forge.Open, Head: headSHA, URL: mrURL(15)},
		}))
	})

	It("follows pagination", func(ctx SpecContext) {
		fake.handle(mrsRoute, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				writeJSON(w, http.StatusOK, "["+mrJSON(22, "merged", "")+"]")
				return
			}
			w.Header().Set("X-Next-Page", "2")
			writeJSON(w, http.StatusOK, "["+mrJSON(21, "closed", "")+"]")
		})

		changes, err := fake.client().Changes(ctx, testProject, headSHA)
		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(HaveExactElements(
			HaveField("Number", 21),
			HaveField("Number", 22),
		))
	})

	It("returns no changes for a commit in no merge request", func(ctx SpecContext) {
		fake.handle(mrsRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, "[]")
		})

		Expect(fake.client().Changes(ctx, testProject, headSHA)).To(BeEmpty())
	})

	It("wraps ErrCommitUnknown for a commit the project does not hold", func(ctx SpecContext) {
		fake.handle(mrsRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, `{"message":"404 Commit Not Found"}`)
		})

		_, err := fake.client().Changes(ctx, testProject, unknownSHA)
		Expect(err).To(MatchError(forge.ErrCommitUnknown))
		Expect(err).NotTo(MatchError(forge.ErrProjectNotFound))
	})

	It("wraps ErrProjectNotFound, not ErrCommitUnknown, for a missing project", func(ctx SpecContext) {
		var mrRequests int
		var mu sync.Mutex
		fake.handle(mrsRoute, func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			mrRequests++
			mu.Unlock()
			writeJSON(w, http.StatusNotFound, `{"message":"404 Project Not Found"}`)
		})
		missing := forge.Project{Kind: forge.GitLab, Host: testHost, Path: "group/missing"}

		_, err := fake.client().Changes(ctx, missing, headSHA)
		Expect(err).To(MatchError(forge.ErrProjectNotFound))
		Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
		mu.Lock()
		defer mu.Unlock()
		Expect(mrRequests).To(BeZero())
	})

	It("passes any other API failure through without a sentinel or the token", func(ctx SpecContext) {
		fake.handle(mrsRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusForbidden, `{"message":"403 Forbidden"}`)
		})

		_, err := fake.client().Changes(ctx, testProject, headSHA)
		Expect(err).To(MatchError(ContainSubstring("403")))
		Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
		Expect(err).NotTo(MatchError(forge.ErrProjectNotFound))
		Expect(err.Error()).NotTo(ContainSubstring(testToken))
	})

	DescribeTable("reports a merge request list holding a JSON null as an error",
		func(ctx SpecContext, body string) {
			fake.handle(mrsRoute, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, body)
			})

			var err error
			Expect(func() { _, err = fake.client().Changes(ctx, testProject, headSHA) }).NotTo(Panic())
			Expect(err).To(MatchError(ContainSubstring("empty merge request")))
			Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
		},
		Entry("as its only element", "[null]"),
		Entry("after a valid merge request", "["+mrJSON(11, "merged", "")+",null]"),
	)

	It("rejects a merge request state it does not know", func(ctx SpecContext) {
		fake.handle(mrsRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, "["+mrJSON(31, "archived", "")+"]")
		})

		_, err := fake.client().Changes(ctx, testProject, headSHA)
		Expect(err).To(MatchError(ContainSubstring(`unknown merge request state "archived"`)))
	})
})

var _ = Describe("Client.ClosedChanges", func() {
	It("finds nothing and asks GitLab nothing, Changes having listed closed merge requests already", func(ctx SpecContext) {
		isolateEnv()
		fake := newFakeGitLab("main")
		var asked atomic.Int32
		fake.handle("/", func(http.ResponseWriter, *http.Request) { asked.Add(1) })

		Expect(fake.client().ClosedChanges(ctx, []forge.Project{testProject}, headSHA)).To(BeEmpty())
		Expect(fake.projectRequests()).To(BeZero())
		Expect(asked.Load()).To(BeZero())
	})
})

var _ = Describe("Client.Contains", func() {
	const mergeBaseRoute = "GET /api/v4/projects/{id}/repository/merge_base"

	var fake *fakeGitLab

	BeforeEach(func() {
		isolateEnv()
		fake = newFakeGitLab("main")
	})

	It("asks for the merge base of the ancestor and the descendant", func(ctx SpecContext) {
		var refs []string
		var mu sync.Mutex
		fake.handle(mergeBaseRoute, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			refs = r.URL.Query()["refs[]"]
			mu.Unlock()
			writeJSON(w, http.StatusOK, fmt.Sprintf(`{"id":%q}`, ancestorSHA))
		})

		_, err := fake.client().Contains(ctx, testProject, ancestorSHA, descendantSHA)
		Expect(err).NotTo(HaveOccurred())
		mu.Lock()
		defer mu.Unlock()
		Expect(refs).To(Equal([]string{ancestorSHA, descendantSHA}))
	})

	DescribeTable("answers whether the ancestor is contained",
		func(ctx SpecContext, status int, body string, want bool) {
			fake.handle(mergeBaseRoute, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, status, body)
			})

			Expect(fake.client().Contains(ctx, testProject, ancestorSHA, descendantSHA)).To(Equal(want))
		},
		Entry("merge base is the ancestor", http.StatusOK, `{"id":"`+ancestorSHA+`"}`, true),
		Entry("merge base is an older commit", http.StatusOK, `{"id":"`+strings.Repeat("3", 40)+`"}`, false),
		Entry("no common ancestor (404 Merge Base Not Found)",
			http.StatusNotFound, `{"message":"404 Merge Base Not Found"}`, false),
	)

	It("wraps ErrCommitUnknown for a ref GitLab cannot find (400 Could not find refs)", func(ctx SpecContext) {
		fake.handle(mergeBaseRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusBadRequest, `{"message":"Could not find refs: `+unknownSHA+`"}`)
		})

		_, err := fake.client().Contains(ctx, testProject, unknownSHA, descendantSHA)
		Expect(err).To(MatchError(forge.ErrCommitUnknown))
	})

	It("reports a merge base answered with a JSON null as an error", func(ctx SpecContext) {
		fake.handle(mergeBaseRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, "null")
		})

		_, err := fake.client().Contains(ctx, testProject, ancestorSHA, descendantSHA)
		Expect(err).To(MatchError(ContainSubstring("empty response")))
		Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
	})

	It("passes any other API failure through without a sentinel", func(ctx SpecContext) {
		fake.handle(mergeBaseRoute, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusUnauthorized, `{"message":"401 Unauthorized"}`)
		})

		_, err := fake.client().Contains(ctx, testProject, ancestorSHA, descendantSHA)
		Expect(err).To(MatchError(ContainSubstring("401")))
		Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
	})
})
