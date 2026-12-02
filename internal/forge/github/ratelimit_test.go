package github_test

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/time/rate"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/github"
)

const secondaryLimitMessage = "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."

var _ = Describe("rate limiting", func() {
	var (
		fake   *fakeGitHub
		client *github.Client
	)

	BeforeEach(func() {
		fake = newFakeGitHub()
		client = fake.client()
	})

	Context("with each wait recorded instead of taken", func() {
		var waits []time.Duration

		BeforeEach(func() {
			waits = nil
			DeferCleanup(github.SetSleep(func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				return nil
			}))
		})

		It("honors Retry-After on a 403, then succeeds", func(ctx SpecContext) {
			var calls atomic.Int32
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", "30")
					writeError(w, http.StatusForbidden, secondaryLimitMessage)
					return
				}
				writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
			})

			Expect(client.Exists(ctx, project)).To(Succeed())
			Expect(waits).To(Equal([]time.Duration{30 * time.Second}))
			Expect(fake.hits(repoAPIPath)).To(Equal(2))
		})

		It("waits for X-RateLimit-Reset on a 429 with no requests remaining", func(ctx SpecContext) {
			reset := time.Now().Add(45 * time.Second).Unix()
			var calls atomic.Int32
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("X-RateLimit-Limit", "5000")
					w.Header().Set("X-RateLimit-Remaining", "0")
					w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset, 10))
					writeError(w, http.StatusTooManyRequests, "API rate limit exceeded")
					return
				}
				writeJSON(w, http.StatusOK, repoFixture(testHost, "trunk"))
			})

			Expect(client.Exists(ctx, project)).To(Succeed())
			Expect(waits).To(HaveExactElements(BeNumerically("~", 45*time.Second, 2*time.Second)))
		})

		It("fails at once when Retry-After is beyond the wait limit", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "61")
				writeError(w, http.StatusForbidden, secondaryLimitMessage)
			})

			err := client.Exists(ctx, project)

			Expect(statusOf(err)).To(Equal(http.StatusForbidden))
			Expect(err).To(MatchError(ContainSubstring("github rate limit on " + testHost)))
			Expect(err).To(MatchError(ContainSubstring("1m1s away")))
			Expect(fake.hits(repoAPIPath)).To(Equal(1))
			Expect(waits).To(BeEmpty())
		})

		It("fails at once when X-RateLimit-Reset is beyond the wait limit", func(ctx SpecContext) {
			reset := time.Now().Add(10 * time.Minute).Unix()
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset, 10))
				writeError(w, http.StatusTooManyRequests, "API rate limit exceeded")
			})

			err := client.Exists(ctx, project)

			Expect(statusOf(err)).To(Equal(http.StatusTooManyRequests))
			Expect(err).To(MatchError(ContainSubstring(
				"github rate limit on " + testHost + " resets at " + time.Unix(reset, 0).Format(time.RFC3339))))
			Expect(fake.hits(repoAPIPath)).To(Equal(1))
			Expect(waits).To(BeEmpty())
		})

		It("returns the rate-limit error after three attempts", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "1")
				writeError(w, http.StatusForbidden, secondaryLimitMessage)
			})

			err := client.Exists(ctx, project)

			Expect(statusOf(err)).To(Equal(http.StatusForbidden))
			Expect(fake.hits(repoAPIPath)).To(Equal(3))
			Expect(waits).To(HaveLen(2))
		})

		It("does not retry a 403 that is not a rate limit", func(ctx SpecContext) {
			fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-RateLimit-Remaining", "4999")
				writeError(w, http.StatusForbidden, "Resource not accessible by integration")
			})

			err := client.Exists(ctx, project)

			Expect(statusOf(err)).To(Equal(http.StatusForbidden))
			Expect(fake.hits(repoAPIPath)).To(Equal(1))
			Expect(waits).To(BeEmpty())
		})
	})

	It("returns promptly when the context is canceled during a rate-limit wait", func(ctx SpecContext) {
		// At the wait limit, so the client really waits rather than failing.
		fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusForbidden, secondaryLimitMessage)
		})
		waitCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- client.Exists(waitCtx, project) }()

		Eventually(func() int { return fake.hits(repoAPIPath) }).
			WithTimeout(time.Second).WithPolling(10 * time.Millisecond).Should(Equal(1))
		Consistently(done).WithTimeout(100 * time.Millisecond).WithPolling(10 * time.Millisecond).ShouldNot(Receive())
		cancel()

		Eventually(done).WithTimeout(time.Second).WithPolling(10 * time.Millisecond).
			Should(Receive(MatchError(context.Canceled)))
	})

	It("paces the searches of every client through one limiter", func(ctx SpecContext) {
		DeferCleanup(github.SetSearchLimiter(rate.NewLimiter(rate.Every(time.Hour), 1)))
		fake.handle(repoAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, repoFixture(testHost, "main"))
		})
		fake.handle(searchAPIPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, searchFixture())
		})
		projects := []forge.Project{project}
		Expect(client.ClosedChanges(ctx, projects, commitSHA)).To(BeEmpty())

		other := fake.client()
		waitCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := other.ClosedChanges(waitCtx, projects, commitSHA)
			done <- err
		}()

		// The other client looks the project up before it searches.
		Eventually(func() int { return fake.hits(repoAPIPath) }).
			WithTimeout(time.Second).WithPolling(10 * time.Millisecond).Should(Equal(2))
		Consistently(done).WithTimeout(100 * time.Millisecond).WithPolling(10 * time.Millisecond).ShouldNot(Receive())
		cancel()

		Eventually(done).WithTimeout(time.Second).WithPolling(10 * time.Millisecond).
			Should(Receive(MatchError(context.Canceled)))
		Expect(fake.hits(searchAPIPath)).To(Equal(1))
	})
})
