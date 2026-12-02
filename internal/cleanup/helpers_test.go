package cleanup_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/cleanup/cleanupfakes"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

const (
	repoDir    = "/src/app"
	linkedPath = "/src/worktrees/feature"
)

var (
	head   = strings.Repeat("a", 40)
	moved  = strings.Repeat("b", 40)
	prHead = strings.Repeat("c", 40)
	now    = time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

	upstream      = forge.Project{Kind: forge.GitHub, Host: "github.example.com", Path: "acme/app"}
	fork          = forge.Project{Kind: forge.GitHub, Host: "github.example.com", Path: "someone/app"}
	gitlabProject = forge.Project{Kind: forge.GitLab, Host: "gitlab.example.com", Path: "acme/app"}
)

func prURL(n int) string {
	return fmt.Sprintf("https://github.example.com/acme/app/pull/%d", n)
}

func mrURL(n int) string {
	return fmt.Sprintf("https://gitlab.example.com/acme/app/-/merge_requests/%d", n)
}

// paths returns n distinct file names.
func paths(n int) []string {
	out := make([]string, n)
	for i := range n {
		out[i] = fmt.Sprintf("file%02d.go", i)
	}
	return out
}

// revision is a commit or ref as one project knows it.
type revision struct {
	project forge.Project
	rev     string
}

// remoteState is what the fake forge knows about the commit head.
type remoteState struct {
	missing   map[forge.Project]bool
	existsErr map[forge.Project]error
	// holding maps each project that holds head to the changes containing
	// it; every other project does not know head.
	holding    map[forge.Project][]forge.Change
	changesErr map[forge.Project]error
	// closed maps a project to the changes containing head that only
	// ClosedChanges finds.
	closed    map[forge.Project][]forge.Change
	closedErr error
	// contains lists the revisions head is an ancestor of.
	contains    map[revision]bool
	unknown     map[revision]bool
	containsErr map[revision]error
	// defaultBranch maps a project to its default branch; "main" when
	// absent.
	defaultBranch map[forge.Project]string
	defaultErr    error
}

// fixture is a repository with a main worktree and one linked worktree at
// linkedPath that is clean, idle, and on the default branch of upstream,
// which holds head with no changes: removable as "on main".
type fixture struct {
	git      *cleanupfakes.FakeGit
	forge    *cleanupfakes.FakeForge
	opts     cleanup.Options
	projects []forge.Project

	main, linked gitrepo.Worktree
	extra        []gitrepo.Worktree
	// gone drops linked from the listing.
	gone       bool
	listErr    error
	state      gitrepo.LocalState
	inspectErr map[string]error
	inspected  []string
	tip        string
	tipErr     error
	remote     remoteState
	gotRemotes []gitrepo.Remote

	// duringForge runs at the first Changes call: the repository changing
	// while the forge is being asked about it.
	duringForge func()
	onRemove    func(ctx context.Context)
	onDelete    func(ctx context.Context)
	removeErr   error
	deleteErr   error
	// calls logs RemoveWorktree and DeleteBranch in order.
	calls []string

	// mu guards what the stubs record, which the engine's goroutines call
	// at once.
	mu sync.Mutex
}

func cleanState() gitrepo.LocalState {
	return gitrepo.LocalState{Head: head, LastActivity: now.Add(-48 * time.Hour)}
}

func newFixture() *fixture {
	f := &fixture{
		git:      &cleanupfakes.FakeGit{},
		forge:    &cleanupfakes.FakeForge{},
		projects: []forge.Project{upstream},
		opts: cleanup.Options{
			MinIdle:    24 * time.Hour,
			Disposable: cleanup.DefaultDisposable,
			Now:        func() time.Time { return now },
		},
		main:       gitrepo.Worktree{Path: repoDir, Head: moved, Branch: "main", Main: true},
		linked:     gitrepo.Worktree{Path: linkedPath, Head: head, Branch: "feature"},
		state:      cleanState(),
		inspectErr: map[string]error{},
		tip:        head,
		remote: remoteState{
			missing:       map[forge.Project]bool{},
			existsErr:     map[forge.Project]error{},
			holding:       map[forge.Project][]forge.Change{upstream: nil},
			changesErr:    map[forge.Project]error{},
			closed:        map[forge.Project][]forge.Change{},
			contains:      map[revision]bool{{upstream, "main"}: true},
			unknown:       map[revision]bool{},
			containsErr:   map[revision]error{},
			defaultBranch: map[forge.Project]string{},
		},
	}
	f.stubGit()
	f.stubForge()
	return f
}

func (f *fixture) stubGit() {
	f.git.WorktreesStub = func(context.Context, string) ([]gitrepo.Worktree, error) {
		if f.listErr != nil {
			return nil, f.listErr
		}
		listed := []gitrepo.Worktree{f.main}
		if !f.gone {
			listed = append(listed, f.linked)
		}
		return append(listed, f.extra...), nil
	}
	f.git.RemotesStub = func(context.Context, string) ([]gitrepo.Remote, error) {
		return []gitrepo.Remote{{Name: "origin", URL: "git@github.example.com:acme/app.git"}}, nil
	}
	f.git.InspectStub = func(_ context.Context, path string) (gitrepo.LocalState, error) {
		f.mu.Lock()
		f.inspected = append(f.inspected, path)
		f.mu.Unlock()
		if err := f.inspectErr[path]; err != nil {
			return gitrepo.LocalState{}, err
		}
		if path == f.linked.Path {
			return f.state, nil
		}
		return cleanState(), nil
	}
	f.git.BranchTipStub = func(context.Context, string, string) (string, error) {
		return f.tip, f.tipErr
	}
	f.git.RemoveWorktreeStub = func(ctx context.Context, repo, path string) error {
		f.record("remove-worktree " + repo + " " + path)
		if f.onRemove != nil {
			f.onRemove(ctx)
		}
		return f.removeErr
	}
	f.git.DeleteBranchStub = func(ctx context.Context, repo, branch, expectSHA string) error {
		f.record("delete-branch " + repo + " " + branch + " " + expectSHA)
		if f.onDelete != nil {
			f.onDelete(ctx)
		}
		return f.deleteErr
	}
}

func (f *fixture) stubForge() {
	r := &f.remote
	f.forge.ExistsStub = func(_ context.Context, p forge.Project) error {
		if r.missing[p] {
			return fmt.Errorf("getting project %s: %w", p, forge.ErrProjectNotFound)
		}
		return r.existsErr[p]
	}
	f.forge.ChangesStub = func(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
		f.mu.Lock()
		during := f.duringForge
		f.duringForge = nil
		f.mu.Unlock()
		if during != nil {
			during()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := r.changesErr[p]; err != nil {
			return nil, err
		}
		changes, ok := r.holding[p]
		if !ok || sha != head {
			return nil, fmt.Errorf("listing changes for %s in %s: %w", sha, p, forge.ErrCommitUnknown)
		}
		return changes, nil
	}
	f.forge.ClosedChangesStub = func(_ context.Context, projects []forge.Project, sha string) (map[forge.Project][]forge.Change, error) {
		if r.closedErr != nil {
			return nil, r.closedErr
		}
		found := make(map[forge.Project][]forge.Change)
		for _, p := range projects {
			if changes, ok := r.closed[p]; ok && sha == head {
				found[p] = changes
			}
		}
		return found, nil
	}
	f.forge.ContainsStub = func(_ context.Context, p forge.Project, ancestor, descendant string) (bool, error) {
		at := revision{p, descendant}
		if err := r.containsErr[at]; err != nil {
			return false, err
		}
		if r.unknown[at] {
			return false, fmt.Errorf("comparing in %s: %w", p, forge.ErrCommitUnknown)
		}
		return ancestor == head && r.contains[at], nil
	}
	f.forge.DefaultBranchStub = func(_ context.Context, p forge.Project) (string, error) {
		if r.defaultErr != nil {
			return "", r.defaultErr
		}
		if branch, ok := r.defaultBranch[p]; ok {
			return branch, nil
		}
		return "main", nil
	}
}

func (f *fixture) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// engine returns an Engine over the fixture.
func (f *fixture) engine() *cleanup.Engine {
	e, err := cleanup.New(f.git, f.forge, func(remotes []gitrepo.Remote) []forge.Project {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.gotRemotes = remotes
		return f.projects
	}, f.opts)
	Expect(err).NotTo(HaveOccurred())
	return e
}

// run processes repoDir and returns the rows emitted.
func (f *fixture) run(ctx context.Context) ([]cleanup.Row, error) {
	var rows rowLog
	err := f.engine().Repo(ctx, repoDir, rows.emit)
	return rows.all(), err
}

// scan processes repos with Scan and returns the rows emitted. Every
// repository has the worktrees and remotes of repoDir.
func (f *fixture) scan(ctx context.Context, repos ...string) ([]cleanup.Row, error) {
	var rows rowLog
	err := f.engine().Scan(ctx, repos, rows.emit)
	return rows.all(), err
}

// rowLog collects the rows an engine emits, from any goroutine.
type rowLog struct {
	mu   sync.Mutex
	rows []cleanup.Row
}

func (l *rowLog) emit(r cleanup.Row) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, r)
}

func (l *rowLog) all() []cleanup.Row {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.rows)
}

// siblings returns n linked worktrees beside linkedPath, each on a branch of
// its own at head.
func siblings(n int) []gitrepo.Worktree {
	out := make([]gitrepo.Worktree, n)
	for i := range n {
		name := fmt.Sprintf("sibling%d", i)
		out[i] = gitrepo.Worktree{Path: "/src/worktrees/" + name, Head: head, Branch: name}
	}
	return out
}

// outcome is the part of a row a spec chooses.
type outcome struct {
	action, reason, url string
	blocking            []string
}

func keep(reason string, blocking ...string) outcome {
	return outcome{action: cleanup.ActionKeep, reason: reason, blocking: blocking}
}

func keepFor(reason, url string) outcome {
	return outcome{action: cleanup.ActionKeep, reason: reason, url: url}
}

func wouldRemove(reason, url string) outcome {
	return outcome{action: cleanup.ActionWouldRemove, reason: reason, url: url}
}

func removed(reason, url string) outcome {
	return outcome{action: cleanup.ActionRemoved, reason: reason, url: url}
}

func failed(reason string) outcome {
	return outcome{action: cleanup.ActionError, reason: reason}
}

// row is the row expected for the linked worktree as it is now.
func (f *fixture) row(o outcome) cleanup.Row {
	return rowFor(f.linked, o)
}

func rowFor(wt gitrepo.Worktree, o outcome) cleanup.Row {
	return cleanup.Row{
		Action:    o.action,
		Reason:    o.reason,
		Repo:      repoDir,
		Path:      wt.Path,
		Branch:    wt.Branch,
		Head:      head,
		ChangeURL: o.url,
		Blocking:  o.blocking,
	}
}

// rowsAt returns the rows for the worktree at path.
func rowsAt(rows []cleanup.Row, path string) []cleanup.Row {
	var out []cleanup.Row
	for _, r := range rows {
		if r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// mergedPR makes upstream hold head in merged PR #12, whose head contains it.
func (f *fixture) mergedPR() {
	f.remote.holding[upstream] = []forge.Change{{Number: 12, State: forge.Merged, Head: prHead, URL: prURL(12)}}
	f.remote.contains[revision{upstream, prHead}] = true
}

// closedPR makes upstream hold head in PR #17, closed without merging, whose
// head contains it and which only ClosedChanges finds.
func (f *fixture) closedPR() {
	f.remote.closed[upstream] = []forge.Change{{Number: 17, State: forge.Closed, Head: prHead, URL: prURL(17)}}
	f.remote.contains[revision{upstream, prHead}] = true
}
