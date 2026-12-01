package gitlab_test

import (
	"bytes"
	"log/slog"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/forge/gitlab"
)

// leakCanary is a token-shaped value that canaryConfig puts where glab's
// config expects a map; yaml.v3 quotes the start of such a value in its error.
const (
	leakCanary   = "glpat-LEAKCANARYxyz"
	canaryConfig = "hosts: " + leakCanary + "\n"
)

var _ = Describe("Credentials", func() {
	const (
		fileToken  = "glpat-from-config-file"
		envToken   = "glpat-from-environment"
		otherToken = "glpat-other-host"
	)

	var home, configDir string

	BeforeEach(func() {
		home = isolateEnv()
		configDir = GinkgoT().TempDir()
		GinkgoT().Setenv("GLAB_CONFIG_DIR", configDir)
		writeConfig(configDir, `
hosts:
  gitlab.example.com:
    token: `+fileToken+`
    git_protocol: ssh
  other.example.com:
    token: `+otherToken+`
  notoken.example.com:
    git_protocol: ssh
`)
	})

	// expectNoToken fails if err's text carries any token the specs set.
	expectNoToken := func(err error) {
		GinkgoHelper()
		for _, token := range []string{fileToken, envToken, otherToken} {
			Expect(err.Error()).NotTo(ContainSubstring(token))
		}
	}

	It("reads the token from glab's config and defaults the API root to https on the host", func() {
		token, baseURL, err := gitlab.Credentials(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(fileToken))
		Expect(baseURL).To(Equal("https://gitlab.example.com/api/v4"))
	})

	It("applies GITLAB_TOKEN to gitlab.com when GITLAB_HOST is unset", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)

		token, baseURL, err := gitlab.Credentials("gitlab.com")
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(envToken))
		Expect(baseURL).To(Equal("https://gitlab.com/api/v4"))
	})

	It("uses a self-managed host's config token, not GITLAB_TOKEN, when GITLAB_HOST is unset", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)

		token, _, err := gitlab.Credentials(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(fileToken))
	})

	It("refuses a configured host with no token rather than send it GITLAB_TOKEN", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)

		_, _, err := gitlab.Credentials("notoken.example.com")
		Expect(err).To(MatchError(And(
			ContainSubstring("no gitlab token for notoken.example.com"),
			ContainSubstring("glab auth login --hostname notoken.example.com"),
			ContainSubstring("GITLAB_HOST=notoken.example.com and GITLAB_TOKEN"),
		)))
		expectNoToken(err)
	})

	It("applies GITLAB_TOKEN only to the host GITLAB_HOST names, whatever its scheme or case", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)
		GinkgoT().Setenv("GITLAB_HOST", "https://GitLab.Example.com/")

		token, _, err := gitlab.Credentials(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(envToken))

		token, _, err = gitlab.Credentials("other.example.com")
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(otherToken))

		_, _, err = gitlab.Credentials("gitlab.com")
		Expect(err).To(MatchError(ContainSubstring("gitlab host gitlab.com is not in glab's config")))
		expectNoToken(err)
	})

	It("applies GITLAB_TOKEN to no host when GITLAB_HOST is unparsable", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)
		GinkgoT().Setenv("GITLAB_HOST", "https://[unterminated")

		token, _, err := gitlab.Credentials(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(fileToken))

		_, _, err = gitlab.Credentials("gitlab.com")
		Expect(err).To(MatchError(ContainSubstring("not in glab's config")))
	})

	It("builds the API root from api_protocol and api_host", func() {
		writeConfig(configDir, `
hosts:
  gitlab.example.com:
    token: `+fileToken+`
    api_host: api.gitlab.example.com:8080
    api_protocol: http
`)

		_, baseURL, err := gitlab.Credentials(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(baseURL).To(Equal("http://api.gitlab.example.com:8080/api/v4"))
	})

	DescribeTable("takes the API root from GITLAB_HOST when its token is in use and the config names no API host or protocol",
		func(gitlabHost, host, want string) {
			GinkgoT().Setenv("GITLAB_TOKEN", envToken)
			GinkgoT().Setenv("GITLAB_HOST", gitlabHost)

			_, baseURL, err := gitlab.Credentials(host)
			Expect(err).NotTo(HaveOccurred())
			Expect(baseURL).To(Equal(want))
		},
		Entry("a scheme and a port", "http://gl.example.com:8080", "gl.example.com", "http://gl.example.com:8080/api/v4"),
		Entry("a port without a scheme", "gl.example.com:8443", "gl.example.com", "https://gl.example.com:8443/api/v4"),
		Entry("not for a host whose config token is in use",
			"http://gl.example.com:8080", "other.example.com", "https://other.example.com/api/v4"),
	)

	It("prefers the API host and protocol glab's config names over GITLAB_HOST", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)
		GinkgoT().Setenv("GITLAB_HOST", "http://gitlab.example.com:8080")
		writeConfig(configDir, `
hosts:
  gitlab.example.com:
    api_host: api.gitlab.example.com
    api_protocol: https
`)

		token, baseURL, err := gitlab.Credentials(testHost)
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(envToken))
		Expect(baseURL).To(Equal("https://api.gitlab.example.com/api/v4"))
	})

	It("matches a config host key that differs only in case", func() {
		token, _, err := gitlab.Credentials("GITLAB.example.com")
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(fileToken))
	})

	It("refuses a host absent from KnownHosts, naming it and the fix but no token", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", envToken)

		_, _, err := gitlab.Credentials("unknown.example.com")
		Expect(err).To(MatchError(And(
			ContainSubstring("gitlab host unknown.example.com is not in glab's config or GITLAB_HOST"),
			ContainSubstring("glab auth login --hostname unknown.example.com"),
		)))
		expectNoToken(err)
	})

	It("reports a malformed config by path alone, quoting none of its values", func() {
		writeConfig(configDir, canaryConfig)

		_, _, err := gitlab.Credentials(testHost)
		Expect(err).To(MatchError("parsing glab config " + filepath.Join(configDir, "config.yml") + ": invalid YAML"))
		Expect(err.Error()).NotTo(ContainSubstring("glpat"))
	})

	DescribeTable("finds config.yml in glab's lookup order",
		func(useGlabConfigDir, useXDGConfigHome bool, want string) {
			xdg := GinkgoT().TempDir()
			writeConfig(filepath.Join(xdg, "glab-cli"), "hosts:\n  gitlab.example.com:\n    token: from-xdg\n")
			writeConfig(filepath.Join(home, ".config", "glab-cli"), "hosts:\n  gitlab.example.com:\n    token: from-home\n")
			if !useGlabConfigDir {
				GinkgoT().Setenv("GLAB_CONFIG_DIR", "")
			}
			if useXDGConfigHome {
				GinkgoT().Setenv("XDG_CONFIG_HOME", xdg)
			}

			token, _, err := gitlab.Credentials(testHost)
			Expect(err).NotTo(HaveOccurred())
			Expect(token).To(Equal(want))
		},
		Entry("GLAB_CONFIG_DIR beats XDG_CONFIG_HOME", true, true, fileToken),
		Entry("XDG_CONFIG_HOME beats the home directory", false, true, "from-xdg"),
		Entry("the home directory is the fallback", false, false, "from-home"),
	)
})

var _ = Describe("KnownHosts", func() {
	var configDir string

	BeforeEach(func() {
		isolateEnv()
		configDir = GinkgoT().TempDir()
		GinkgoT().Setenv("GLAB_CONFIG_DIR", configDir)
	})

	It("merges the config's hosts with GITLAB_HOST, lowercased and deduplicated", func() {
		writeConfig(configDir, `
hosts:
  gitlab.example.com:
    token: glpat-a
  Other.Example.com:
    token: glpat-b
`)
		GinkgoT().Setenv("GITLAB_HOST", "https://GITLAB.example.com")

		Expect(gitlab.KnownHosts()).To(Equal([]string{"gitlab.example.com", "other.example.com"}))
	})

	It("adds a GITLAB_HOST the config does not list, without its port", func() {
		writeConfig(configDir, "hosts:\n  gitlab.example.com:\n    token: glpat-a\n")
		GinkgoT().Setenv("GITLAB_HOST", "self.example.com:8443")

		Expect(gitlab.KnownHosts()).To(Equal([]string{"gitlab.example.com", "self.example.com"}))
	})

	It("returns only GITLAB_HOST when there is no config file", func() {
		GinkgoT().Setenv("GITLAB_HOST", "gitlab.example.com")

		Expect(gitlab.KnownHosts()).To(Equal([]string{"gitlab.example.com"}))
	})

	It("adds gitlab.com when GITLAB_TOKEN is set without GITLAB_HOST", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", "glpat-env")

		Expect(gitlab.KnownHosts()).To(Equal([]string{"gitlab.com"}))
	})

	It("adds only GITLAB_HOST, not gitlab.com, when GITLAB_TOKEN is set with it", func() {
		GinkgoT().Setenv("GITLAB_TOKEN", "glpat-env")
		GinkgoT().Setenv("GITLAB_HOST", "gitlab.example.com")

		Expect(gitlab.KnownHosts()).To(Equal([]string{"gitlab.example.com"}))
	})

	It("returns nothing when neither source names a host", func() {
		Expect(gitlab.KnownHosts()).To(BeEmpty())
	})

	It("warns about a malformed config, quoting none of its values, and still returns GITLAB_HOST", func() {
		var logs bytes.Buffer
		DeferCleanup(slog.SetDefault, slog.Default())
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		writeConfig(configDir, canaryConfig)
		GinkgoT().Setenv("GITLAB_HOST", "gitlab.example.com")

		Expect(gitlab.KnownHosts()).To(Equal([]string{"gitlab.example.com"}))
		Expect(logs.String()).To(ContainSubstring("ignoring unreadable glab config"))
		Expect(logs.String()).NotTo(ContainSubstring("glpat"))
	})
})
