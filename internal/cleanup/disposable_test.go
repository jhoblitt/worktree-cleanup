package cleanup_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
)

var _ = Describe("disposable patterns", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
	})

	DescribeTable("matching an ignored entry",
		func(ctx SpecContext, pattern, entry string, disposable bool) {
			f.opts.Disposable = []string{pattern}
			f.state.Ignored = []string{entry}

			rows, err := f.run(ctx)
			Expect(err).NotTo(HaveOccurred())
			want := f.row(keep("ignored files not disposable", entry))
			if disposable {
				want = f.row(wouldRemove("on main", ""))
			}
			Expect(rows).To(Equal([]cleanup.Row{want}))
		},
		Entry("a directory pattern, against a directory at depth", "bin/", "cmd/tool/bin/", true),
		Entry("a directory pattern, against a file of that name", "bin/", "scripts/bin", false),
		Entry("a directory pattern, against a file inside such a directory",
			".ruff_cache/", ".ruff_cache/CACHEDIR.TAG", true),
		Entry("a directory pattern, against a directory inside such a directory",
			".ruff_cache/", ".ruff_cache/0.15.3/", true),
		Entry("a directory pattern, against a hidden directory inside such a directory",
			".claude/", ".claude/.cc-writes/", true),
		Entry("a directory pattern, against a file inside such a directory at depth",
			".ruff_cache/", "sub/.ruff_cache/x", true),
		Entry("a directory pattern, against a file nested below such a directory",
			"node_modules/", "web/node_modules/left-pad/index.js", true),
		Entry("a directory pattern, against a directory whose name ends with it", "bin/", "cabin/", false),
		Entry("a directory pattern, against a file inside a directory whose name ends with it",
			"bin/", "cabin/x", false),
		Entry("a directory glob", ".build*/", ".build-release/", true),
		Entry("a name glob, against a file at depth", "*.test", "pkg/x.test", true),
		Entry("a name glob, against a directory it names", "*.out", "sim.out/", false),
		Entry("a name glob, against a file inside a directory it names", "*.out", "sim.out/data", false),
		Entry("an anchored path, at the root", "web/dist/", "web/dist/", true),
		Entry("an anchored path without a trailing slash, against the directory", "web/dist", "web/dist/", false),
		Entry("an anchored path, below the root", "web/dist/", "app/web/dist/", false),
		Entry("an anchored path, against a file inside it", "web/dist/", "web/dist/a.js", true),
		Entry("an anchored path, against a file inside it below the root", "web/dist/", "other/web/dist/a.js", false),
		Entry("an anchored doublestar glob", "docs/**/*.pdf", "docs/guide/print/manual.pdf", true),
		Entry("a leading slash, at the root", "/out/", "out/", true),
		Entry("a leading slash, below the root", "/out/", "src/out/", false),
		Entry("a name glob that does not match", "*.pyc", "notes.txt", false),
	)

	It("covers build output and caches by default", func(ctx SpecContext) {
		f.state.Ignored = []string{
			"_output/", "web/.cache/", "tools/__pycache__/", "gen/x.pyc", "pkg/server/server.test",
			"cover.out", "web/node_modules/", "bin/", "dist/", ".build-debug/", "rust/target/",
		}

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(wouldRemove("on main", ""))}))
	})

	It("accepts the default list", func() {
		Expect(cleanup.ValidateDisposable(cleanup.DefaultDisposable)).To(Succeed())
	})

	It("treats an empty list as nothing disposable", func(ctx SpecContext) {
		f.opts.Disposable = nil
		f.state.Ignored = []string{"bin/"}

		rows, err := f.run(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]cleanup.Row{f.row(keep("ignored files not disposable", "bin/"))}))
	})

	DescribeTable("rejecting a malformed pattern",
		func(pattern string) {
			want := `invalid disposable pattern "` + pattern + `"`
			_, err := cleanup.New(f.git, f.forge, nil, cleanup.Options{Disposable: []string{"bin/", pattern}})
			Expect(err).To(MatchError(want))
			Expect(cleanup.ValidateDisposable([]string{"bin/", pattern})).To(MatchError(want))
		},
		Entry("an unclosed bracket", "[a-z"),
		Entry("an empty pattern", ""),
		Entry("a bare slash", "/"),
	)
})
