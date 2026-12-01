package gitlab_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
)

const (
	testHost    = "gitlab.example.com"
	testToken   = "glpat-test-token-value"
	projectPath = "group/subgroup/project"
	// escapedProjectPath is how projectPath must appear in a request path.
	escapedProjectPath = "group%2Fsubgroup%2Fproject"
)

var testProject = forge.Project{Kind: forge.GitLab, Host: testHost, Path: projectPath}

// isolateEnv clears every variable Credentials reads and points HOME at an
// empty directory, so a developer's real glab config or token never reaches
// a spec. It returns that home directory.
func isolateEnv() string {
	home := GinkgoT().TempDir()
	GinkgoT().Setenv("HOME", home)
	for _, key := range []string{"GLAB_CONFIG_DIR", "XDG_CONFIG_HOME", "GITLAB_TOKEN", "GITLAB_HOST"} {
		GinkgoT().Setenv(key, "")
	}

	return home
}

// writeConfig writes content as dir/config.yml.
func writeConfig(dir, content string) {
	GinkgoHelper()
	Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "config.yml"), []byte(content), 0o600)).To(Succeed())
}

// fakeGitLab is a GitLab API serving one project, projectPath; each spec
// registers the repository endpoints it exercises with handle.
type fakeGitLab struct {
	server *httptest.Server
	mux    *http.ServeMux

	mu          sync.Mutex
	projectGets int
	projectURLs []string
	tokens      []string
	// projectAnswer, when set, answers project requests in place of the
	// project the fake serves.
	projectAnswer http.HandlerFunc
}

func newFakeGitLab(defaultBranch string) *fakeGitLab {
	f := &fakeGitLab{mux: http.NewServeMux()}
	f.mux.HandleFunc("GET /api/v4/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.projectGets++
		f.projectURLs = append(f.projectURLs, r.URL.EscapedPath())
		f.tokens = append(f.tokens, r.Header.Get("PRIVATE-TOKEN"))
		answer := f.projectAnswer
		f.mu.Unlock()

		if answer != nil {
			answer(w, r)
			return
		}
		if r.PathValue("id") != projectPath {
			writeJSON(w, http.StatusNotFound, `{"message":"404 Project Not Found"}`)
			return
		}
		writeJSON(w, http.StatusOK, fmt.Sprintf(
			`{"id":42,"path_with_namespace":%q,"default_branch":%q}`, projectPath, defaultBranch))
	})
	f.server = httptest.NewServer(f.mux)
	DeferCleanup(f.server.Close)

	return f
}

func (f *fakeGitLab) handle(pattern string, handler http.HandlerFunc) {
	f.mux.HandleFunc(pattern, handler)
}

// answerProject has handler answer every project request from now on.
func (f *fakeGitLab) answerProject(handler http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.projectAnswer = handler
}

// client returns a Client aimed at the fake, bypassing Credentials.
func (f *fakeGitLab) client() *gitlab.Client {
	return gitlab.New(gitlab.Options{
		BaseURL:    f.server.URL + "/api/v4",
		Token:      testToken,
		HTTPClient: f.server.Client(),
	})
}

func (f *fakeGitLab) projectRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.projectGets
}

func (f *fakeGitLab) projectRequestPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.projectURLs)
}

func (f *fakeGitLab) receivedTokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.tokens)
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprint(w, body)
}
