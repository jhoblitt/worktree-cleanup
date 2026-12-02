package gitrepo_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// hermeticEnv keeps the user's and the system's git configuration away from
// both the fixture commands and the Git under test, and gives commits an
// identity.
var hermeticEnv = map[string]string{
	"GIT_CONFIG_GLOBAL":   os.DevNull,
	"GIT_CONFIG_NOSYSTEM": "1",
	"GIT_AUTHOR_NAME":     "Test Author",
	"GIT_AUTHOR_EMAIL":    "author@example.com",
	"GIT_COMMITTER_NAME":  "Test Committer",
	"GIT_COMMITTER_EMAIL": "committer@example.com",
}

// The Git under test reads the process environment.
var _ = BeforeEach(func() {
	for name, value := range hermeticEnv {
		GinkgoT().Setenv(name, value)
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

// newRepo creates a repository whose main branch holds one commit of a.txt
// and returns its symlink-resolved path, the form git reports paths in.
// Linked worktrees and other repositories go beside it in the same
// temporary directory.
func newRepo() string {
	GinkgoHelper()
	root, err := filepath.EvalSymlinks(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	repo := filepath.Join(root, "repo")
	git(root, "init", "-q", "-b", "main", repo)
	writeFile(repo, "a.txt", "a\n")
	git(repo, "add", "a.txt")
	git(repo, "commit", "-q", "-m", "initial")
	return repo
}

// beside returns a path next to repo for another worktree or repository.
func beside(repo, name string) string {
	return filepath.Join(filepath.Dir(repo), name)
}

// writeFile writes content to dir/name, creating parent directories.
func writeFile(dir, name, content string) {
	GinkgoHelper()
	path := filepath.Join(dir, name)
	Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
	Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
}

func commitFile(dir, name, content string) {
	GinkgoHelper()
	writeFile(dir, name, content)
	git(dir, "add", "--", name)
	git(dir, "commit", "-q", "-m", "add "+name)
}
