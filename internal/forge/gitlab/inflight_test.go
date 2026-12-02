package gitlab_test

import (
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
)

var _ = Describe("requests in flight", func() {
	BeforeEach(func() {
		isolateEnv()
	})

	It("holds a host's requests in flight to the cap, leaving other hosts' alone", func(ctx SpecContext) {
		fake := newFakeGitLab("main")
		client := fake.client()
		var inFlight, peak atomic.Int32
		release := make(chan struct{})
		open := sync.OnceFunc(func() { close(release) })
		DeferCleanup(open)
		fake.handle("GET /api/v4/projects/{id}/repository/commits/{sha}/merge_requests",
			func(w http.ResponseWriter, r *http.Request) {
				n := inFlight.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
				// Counted out before answering, so the client's next request
				// cannot arrive while this one still counts.
				inFlight.Add(-1)
				writeJSON(w, http.StatusOK, "[]")
			})

		const callers = 3 * gitlab.MaxInFlight
		errs := make(chan error, callers)
		for range callers {
			go func() {
				_, err := client.Changes(ctx, testProject, headSHA)
				errs <- err
			}()
		}

		Eventually(inFlight.Load).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).
			Should(BeEquivalentTo(gitlab.MaxInFlight))
		Consistently(inFlight.Load).WithTimeout(200 * time.Millisecond).WithPolling(10 * time.Millisecond).
			Should(BeEquivalentTo(gitlab.MaxInFlight))
		Expect(client.Exists(ctx, forge.Project{Kind: forge.GitLab, Host: "other.example.com", Path: projectPath})).
			To(Succeed(), "another host's request is not held")
		open()
		for range callers {
			Eventually(errs).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(BeNil()))
		}
		Expect(peak.Load()).To(BeEquivalentTo(gitlab.MaxInFlight))
	})
})
