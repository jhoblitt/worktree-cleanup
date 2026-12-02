package cleanup_test

import (
	"encoding/json"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ cleanup.Forge = (*gitlab.Client)(nil)

var _ = Describe("Engine.Repo", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
	})

	It("reports every linked worktree and never the main one", func(ctx SpecContext) {
		second := gitrepo.Worktree{Path: "/src/worktrees/second", Head: head, Detached: true, Locked: true}
		f.extra = []gitrepo.Worktree{second}

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{
			f.row(wouldRemove("on main", "")),
			rowFor(second, keep("locked")),
		}))
	})

	It("keeps a worktree it cannot inspect and goes on to the next", func(ctx SpecContext) {
		second := gitrepo.Worktree{Path: "/src/worktrees/second", Head: head, Branch: "second"}
		f.extra = []gitrepo.Worktree{second}
		f.inspectErr[linkedPath] = errors.New("inspecting worktree " + linkedPath + ": HEAD does not name a commit: exit status 1")

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{
			f.row(failed(f.inspectErr[linkedPath].Error())),
			rowFor(second, wouldRemove("on main", "")),
		}))
	})

	It("reports a failed project check for every worktree that reaches the forge", func(ctx SpecContext) {
		locked := gitrepo.Worktree{Path: "/src/worktrees/locked", Head: head, Branch: "locked", Locked: true}
		second := gitrepo.Worktree{Path: "/src/worktrees/second", Head: head, Branch: "second"}
		f.extra = []gitrepo.Worktree{locked, second}
		f.remote.existsErr[upstream] = errors.New("getting project github.example.com/acme/app: 429 Too Many Requests")

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{
			f.row(failed("getting project github.example.com/acme/app: 429 Too Many Requests")),
			rowFor(locked, keep("locked")),
			rowFor(second, failed("getting project github.example.com/acme/app: 429 Too Many Requests")),
		}))
		Expect(f.forge.ExistsCallCount()).To(Equal(1))
		Expect(f.forge.ChangesCallCount()).To(BeZero())
	})

	It("derives projects from the remotes and probes each distinct one once per repository", func(ctx SpecContext) {
		f.extra = []gitrepo.Worktree{{Path: "/src/worktrees/second", Head: head, Branch: "second"}}
		f.projects = []forge.Project{upstream, fork, upstream}
		f.remote.missing[fork] = true

		_, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.gotRemotes).To(Equal([]gitrepo.Remote{{Name: "origin", URL: "git@github.example.com:acme/app.git"}}))
		Expect(f.forge.ExistsCallCount()).To(Equal(2))
		_, first := f.forge.ExistsArgsForCall(0)
		_, then := f.forge.ExistsArgsForCall(1)
		Expect([]forge.Project{first, then}).To(Equal([]forge.Project{upstream, fork}))
		Expect(f.forge.ChangesCallCount()).To(Equal(1), "upstream only, about the HEAD both worktrees share")
	})

	It("returns the error when the worktrees cannot be listed", func(ctx SpecContext) {
		f.listErr = errors.New("listing worktrees of /src/app: git worktree list: exit status 128")

		rows, err := f.run(ctx)
		Expect(err).To(MatchError(f.listErr))
		Expect(rows).To(BeEmpty())
	})

	It("returns the error when the remotes cannot be listed", func(ctx SpecContext) {
		remotesErr := errors.New("listing remotes of /src/app: git config: exit status 3")
		f.git.RemotesReturns(nil, remotesErr)

		rows, err := f.run(ctx)
		Expect(err).To(MatchError(remotesErr))
		Expect(rows).To(BeEmpty())
	})
})

var _ = Describe("Row", func() {
	It("encodes with snake_case keys, omitting an empty change URL and blocking list", func() {
		bare, err := json.Marshal(cleanup.Row{Action: "keep", Reason: "locked", Repo: "/r", Path: "/w", Branch: "b", Head: "h"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(bare)).To(MatchJSON(`{"action":"keep","reason":"locked","repo":"/r","path":"/w","branch":"b","head":"h"}`))

		full, err := json.Marshal(cleanup.Row{Action: "keep", Reason: "r", ChangeURL: "u", Blocking: []string{"x"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(full)).To(MatchJSON(`{"action":"keep","reason":"r","repo":"","path":"","branch":"","head":"","change_url":"u","blocking":["x"]}`))
	})
})
