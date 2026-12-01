package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup/cleanupfakes"
	"github.com/jhoblitt/worktree-cleanup/internal/cli"
	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var (
	head   = strings.Repeat("a", 40)
	moved  = strings.Repeat("b", 40)
	prHead = strings.Repeat("c", 40)
	now    = time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

	upstream = forge.Project{Kind: forge.GitHub, Host: "github.example.com", Path: "acme/app"}
	prURL    = "https://github.example.com/acme/app/pull/12"
)

// hermeticEnv keeps the user's and the system's git configuration away from
// the fixture commands and from discovery, and gives commits an identity.
var hermeticEnv = map[string]string{
	"GIT_CONFIG_GLOBAL":   os.DevNull,
	"GIT_CONFIG_NOSYSTEM": "1",
	"GIT_AUTHOR_NAME":     "Test Author",
	"GIT_AUTHOR_EMAIL":    "author@example.com",
	"GIT_COMMITTER_NAME":  "Test Committer",
	"GIT_COMMITTER_EMAIL": "committer@example.com",
}

// Discovery runs git, and viper reads WORKTREE_CLEANUP_* from the process
// environment, where a developer's own roots or config would steer every
// spec. An empty variable is unset as far as viper is concerned.
var _ = BeforeEach(func() {
	for name, value := range hermeticEnv {
		GinkgoT().Setenv(name, value)
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "WORKTREE_CLEANUP_") {
			GinkgoT().Setenv(name, "")
		}
	}
})

// git runs a fixture command in dir and returns its stdout without the final
// newline. Every inherited GIT_* variable is dropped, so a run from inside a
// git hook cannot reach the repository that hook belongs to.
func git(dir string, args ...string) string {
	GinkgoHelper()
	cmd := exec.CommandContext(GinkgoT().Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	for name, value := range hermeticEnv {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	Expect(cmd.Run()).To(Succeed(), "git %s: %s", strings.Join(args, " "), stderr.String())
	return strings.TrimSuffix(stdout.String(), "\n")
}

// tempDir returns a new temporary directory by its symlink-resolved path,
// the form git reports paths in.
func tempDir() string {
	GinkgoHelper()
	dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	return dir
}

// newRepo creates parent/name, and any missing parent, as a repository with
// one commit on main, and returns its path.
func newRepo(parent, name string) string {
	GinkgoHelper()
	Expect(os.MkdirAll(parent, 0o755)).To(Succeed())
	repo := filepath.Join(parent, name)
	git(parent, "init", "-q", "-b", "main", repo)
	git(repo, "commit", "-q", "--allow-empty", "-m", "initial")
	return repo
}

// writeConfig writes a YAML config file and returns its path.
func writeConfig(yaml string) string {
	GinkgoHelper()
	path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
	Expect(os.WriteFile(path, []byte(yaml), 0o600)).To(Succeed())
	return path
}

// yamlList renders values as a YAML block sequence.
func yamlList(values []string) string {
	var b strings.Builder
	for _, v := range values {
		fmt.Fprintf(&b, "  - %s\n", strconv.Quote(v))
	}
	return b.String()
}

// world is what the engine sees of the repositories a spec scans. Discovery
// runs git on real repositories; the engine's git is a fake under which
// every repository holds one linked worktree, <repo>-feature on branch
// feature, clean and last active two days before now, with no forge
// remote.
type world struct {
	git      *cleanupfakes.FakeGit
	forge    *cleanupfakes.FakeForge
	projects []forge.Project

	stdout, stderr bytes.Buffer
}

func newWorld() *world {
	w := &world{git: &cleanupfakes.FakeGit{}, forge: &cleanupfakes.FakeForge{}}
	w.git.WorktreesStub = func(_ context.Context, repo string) ([]gitrepo.Worktree, error) {
		return worktreesOf(repo), nil
	}
	w.git.InspectStub = func(context.Context, string) (gitrepo.LocalState, error) {
		return idleState(), nil
	}
	return w
}

func worktreesOf(repo string) []gitrepo.Worktree {
	return []gitrepo.Worktree{
		{Path: repo, Head: moved, Branch: "main", Main: true},
		{Path: repo + "-feature", Head: head, Branch: "feature"},
	}
}

func idleState() gitrepo.LocalState {
	return gitrepo.LocalState{Head: head, LastActivity: now.Add(-48 * time.Hour)}
}

// mergedPR puts every repository on upstream, where head is in merged PR #12.
func (w *world) mergedPR() {
	w.projects = []forge.Project{upstream}
	w.forge.ChangesReturns([]forge.Change{{Number: 12, State: forge.Merged, Head: prHead, URL: prURL}}, nil)
	w.forge.ContainsReturns(true, nil)
}

func (w *world) run(ctx context.Context, args ...string) error {
	return cli.RunWith(ctx, cli.Deps{
		Git:      w.git,
		Forge:    w.forge,
		Projects: func([]gitrepo.Remote) []forge.Project { return w.projects },
		Now:      func() time.Time { return now },
	}, args, &w.stdout, &w.stderr)
}

// scanned returns the repositories the engine listed the worktrees of, in
// the order it did.
func (w *world) scanned() []string {
	var repos []string
	for i := range w.git.WorktreesCallCount() {
		_, repo := w.git.WorktreesArgsForCall(i)
		repos = append(repos, repo)
	}
	return repos
}
