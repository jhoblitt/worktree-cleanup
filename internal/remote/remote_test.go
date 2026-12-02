package remote_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
	"github.com/jhoblitt/worktree-cleanup/internal/remote"
)

var _ = Describe("Parse", func() {
	DescribeTable("accepted forms",
		func(raw, wantHost, wantPath string) {
			host, path, err := remote.Parse(raw)
			Expect(err).NotTo(HaveOccurred())
			Expect(host).To(Equal(wantHost))
			Expect(path).To(Equal(wantPath))
		},
		Entry("scp-like with user", "git@example.com:owner/repo.git", "example.com", "owner/repo"),
		Entry("scp-like without user", "example.com:owner/repo", "example.com", "owner/repo"),
		Entry("ssh with port", "ssh://git@example.com:2222/owner/repo", "example.com", "owner/repo"),
		Entry("git+ssh scheme", "git+ssh://git@example.com/owner/repo", "example.com", "owner/repo"),
		Entry("git protocol with port", "git://example.com:9418/owner/repo", "example.com", "owner/repo"),
		Entry("https with port", "https://example.com:8443/owner/repo", "example.com", "owner/repo"),
		Entry("http scheme", "http://example.com/owner/repo", "example.com", "owner/repo"),
		Entry("dot-git suffix and trailing slash", "https://example.com/owner/repo.git/", "example.com", "owner/repo"),
		Entry("nested groups stay whole", "git@example.com:a/b/c/repo.git", "example.com", "a/b/c/repo"),
		Entry("uppercase host is lowercased", "https://GitHub.Example.COM/Owner/Repo", "github.example.com", "Owner/Repo"),
	)

	It("drops embedded credentials from outputs", func() {
		host, path, err := remote.Parse("https://user:s3cretpw@example.com/owner/repo.git")
		Expect(err).NotTo(HaveOccurred())
		Expect(host).To(Equal("example.com"))
		Expect(path).To(Equal("owner/repo"))
		Expect(host + path).NotTo(ContainSubstring("s3cretpw"))
	})

	DescribeTable("rejected remotes",
		func(raw string) {
			_, _, err := remote.Parse(raw)
			Expect(err).To(MatchError(remote.ErrNotForgeURL))
			Expect(err.Error()).NotTo(ContainSubstring("s3cretpw"))
		},
		Entry("absolute path", "/srv/git/owner/repo.git"),
		Entry("dot-relative path", "./owner/repo"),
		Entry("parent-relative path", "../owner/repo"),
		Entry("file URL", "file:///srv/git/owner/repo"),
		Entry("single path segment", "git@example.com:repo.git"),
		Entry("single segment over https", "https://example.com/repo"),
		Entry("bare word without colon", "origin"),
		Entry("credentials in an unparsable URL stay out of the error", "https://user:s3cretpw@exa mple.com/owner/repo"),
		Entry("credentials in a rejected URL stay out of the error", "ftp://user:s3cretpw@example.com/owner/repo"),
	)
})

var _ = Describe("Classifier.Project", func() {
	var classifier remote.Classifier

	BeforeEach(func() {
		classifier = remote.Classifier{
			GitHubHosts: []string{"github.example.com", "both.example.com"},
			GitLabHosts: []string{"GitLab.Example.com", "both.example.com"},
		}
	})

	DescribeTable("classification",
		func(raw string, wantOK bool, want forge.Project) {
			project, ok, err := classifier.Project(raw)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(Equal(wantOK))
			Expect(project).To(Equal(want))
		},
		Entry("github.com without being listed", "git@github.com:owner/repo.git", true,
			forge.Project{Kind: forge.GitHub, Host: "github.com", Path: "owner/repo"}),
		Entry("listed GitHub host", "https://github.example.com/owner/repo", true,
			forge.Project{Kind: forge.GitHub, Host: "github.example.com", Path: "owner/repo"}),
		Entry("listed GitLab host matched case-insensitively", "git@gitlab.example.com:a/b/repo.git", true,
			forge.Project{Kind: forge.GitLab, Host: "gitlab.example.com", Path: "a/b/repo"}),
		Entry("unknown host", "https://example.com/owner/repo", false, forge.Project{}),
		Entry("host in both lists is GitHub", "https://both.example.com/owner/repo", true,
			forge.Project{Kind: forge.GitHub, Host: "both.example.com", Path: "owner/repo"}),
	)

	It("returns the parse error for a local path", func() {
		_, ok, err := classifier.Project("/srv/git/repo")
		Expect(ok).To(BeFalse())
		Expect(err).To(MatchError(remote.ErrNotForgeURL))
	})
})
