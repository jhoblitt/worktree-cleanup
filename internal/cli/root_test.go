package cli_test

import (
	"bytes"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cli"
)

var _ = Describe("Run", func() {
	It("greets the name given by --name on stdout", func(ctx context.Context) {
		var stdout, stderr bytes.Buffer

		err := cli.Run(ctx, []string{"--name", "gopher"}, nil, &stdout, &stderr)

		Expect(err).NotTo(HaveOccurred(), "stderr: %s", stderr.String())
		Expect(stdout.String()).To(Equal("hello, gopher\n"))
	})
})
