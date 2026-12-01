//go:build unix

package gitrepo_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/gitrepo"
)

var _ = Describe("a git command", func() {
	It("starts in its own process group, out of reach of the terminal's Ctrl-C", func(ctx SpecContext) {
		cmd := gitrepo.Command(ctx, gitrepo.Git{}, "/src/app", "worktree", "remove", "--", "/src/app-feature")

		Expect(cmd.SysProcAttr).NotTo(BeNil())
		Expect(cmd.SysProcAttr.Setpgid).To(BeTrue())
		Expect(cmd.Args).To(Equal([]string{"git", "-C", "/src/app", "worktree", "remove", "--", "/src/app-feature"}))
	})
})
