package github_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

const (
	compareAPIPath          = repoAPIPath + "/compare/main..." + commitSHA
	ancestorCommitAPIPath   = repoAPIPath + "/commits/main"
	descendantCommitAPIPath = repoAPIPath + "/commits/" + commitSHA
)

var _ = Describe("Contains", func() {
	var (
		fake   *fakeGitHub
		client *github.Client
	)

	BeforeEach(func() {
		fake = newFakeGitHub()
		client = fake.client()
	})

	DescribeTable("answers from the comparison's status",
		func(ctx SpecContext, status string, want bool) {
			fake.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, compareFixture(status))
			})

			Expect(client.Contains(ctx, project, "main", commitSHA)).To(Equal(want))
			Expect(fake.queries(compareAPIPath)).To(HaveExactElements(HaveKeyWithValue("per_page", ConsistOf("1"))))
		},
		Entry("identical commits", "identical", true),
		Entry("descendant ahead of ancestor", "ahead", true),
		Entry("descendant behind ancestor", "behind", false),
		Entry("diverged histories", "diverged", false),
	)

	Context("when the comparison answers 404", func() {
		It("answers false for two commits with no common ancestor", func(ctx SpecContext) {
			fake.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusNotFound, "No common ancestor between main and "+commitSHA+".")
			})
			fake.handle(ancestorCommitAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, commitFixture(baseSHA))
			})
			fake.handle(descendantCommitAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, commitFixture(commitSHA))
			})

			Expect(client.Contains(ctx, project, "main", commitSHA)).To(BeFalse())
			Expect(fake.hits(ancestorCommitAPIPath)).To(Equal(1))
			Expect(fake.hits(descendantCommitAPIPath)).To(Equal(1))
		})

		It("wraps ErrCommitUnknown when the ancestor is unknown, without looking up the descendant", func(ctx SpecContext) {
			fake.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusNotFound, "Not Found")
			})
			fake.handle(ancestorCommitAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusUnprocessableEntity, "No commit found for SHA: main")
			})

			_, err := client.Contains(ctx, project, "main", commitSHA)

			Expect(err).To(MatchError(forge.ErrCommitUnknown))
			Expect(fake.hits(descendantCommitAPIPath)).To(BeZero())
		})

		It("wraps ErrCommitUnknown when the descendant is unknown", func(ctx SpecContext) {
			fake.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusNotFound, "Not Found")
			})
			fake.handle(ancestorCommitAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, commitFixture(baseSHA))
			})
			fake.handle(descendantCommitAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusUnprocessableEntity, "No commit found for SHA: "+commitSHA)
			})

			_, err := client.Contains(ctx, project, "main", commitSHA)

			Expect(err).To(MatchError(forge.ErrCommitUnknown))
		})

		It("returns a failed commit lookup unclassified", func(ctx SpecContext) {
			fake.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusNotFound, "Not Found")
			})
			fake.handle(ancestorCommitAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				writeError(w, http.StatusInternalServerError, "Server Error")
			})

			_, err := client.Contains(ctx, project, "main", commitSHA)

			Expect(statusOf(err)).To(Equal(http.StatusInternalServerError))
			Expect(err).NotTo(MatchError(forge.ErrCommitUnknown))
		})
	})

	It("rejects a status it does not recognize rather than answering", func(ctx SpecContext) {
		fake.handle(compareAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, compareFixture("unrelated"))
		})

		_, err := client.Contains(ctx, project, "main", commitSHA)

		Expect(err).To(MatchError(ContainSubstring(`unrecognized status "unrelated"`)))
	})

	It("keeps a branch name's slashes in the compare path", func(ctx SpecContext) {
		fake.handle(repoAPIPath+"/compare/release/2.x..."+commitSHA, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, compareFixture("ahead"))
		})

		Expect(client.Contains(ctx, project, "release/2.x", commitSHA)).To(BeTrue())
	})
})
