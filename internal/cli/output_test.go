package cli_test

import (
	"bytes"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/cli"
)

const mrURL = "https://gitlab.example.com/acme/app/-/merge_requests/7"

// rows returns one row of each action, with and without a branch, change URL,
// and blocking paths.
func rows() []cleanup.Row {
	return []cleanup.Row{
		{
			Action: cleanup.ActionRemoved, Reason: "merged PR #12", Repo: "/src/app", Path: "/src/app-merged",
			Branch: "merged", Head: head, ChangeURL: prURL,
		},
		{
			Action: cleanup.ActionWouldRemove, Reason: "closed MR !7", Repo: "/src/app", Path: "/src/app-review",
			Head: head, ChangeURL: mrURL,
		},
		{
			Action: cleanup.ActionKeep, Reason: "ignored files not disposable", Repo: "/src/app", Path: "/src/app-notes",
			Branch: "notes", Head: head, Blocking: []string{".superpowers/", "pkg/x.log"},
		},
		{
			Action: cleanup.ActionKeep, Reason: "active 5m ago", Repo: "/src/app", Path: "/src/app-wip",
			Branch: "wip", Head: head,
		},
		{
			Action: cleanup.ActionError, Reason: "listing worktrees of /src/lib: exit status 128",
			Repo: "/src/lib", Path: "/src/lib",
		},
	}
}

var _ = Describe("WriteRows", func() {
	It("writes text rows of six tab-separated fields, empty ones kept, with blocking paths indented beneath, "+
		"then the summary", func() {
		var out bytes.Buffer

		errorRows, err := cli.WriteRows(&out, "text", rows())

		Expect(err).NotTo(HaveOccurred())
		Expect(errorRows).To(Equal(1))
		Expect(out.String()).To(Equal(
			"removed\tmerged PR #12\t/src/app-merged\tmerged\t" + head + "\t" + prURL + "\n" +
				"would-remove\tclosed MR !7\t/src/app-review\t\t" + head + "\t" + mrURL + "\n" +
				"keep\tignored files not disposable\t/src/app-notes\tnotes\t" + head + "\t\n" +
				"  blocking: .superpowers/, pkg/x.log\n" +
				"keep\tactive 5m ago\t/src/app-wip\twip\t" + head + "\t\n" +
				"error\tlisting worktrees of /src/lib: exit status 128\t/src/lib\t\t\t\n" +
				"summary: removed=1 would-remove=1 keep=2 error=1\n"))
		for line := range strings.Lines(out.String()) {
			if !strings.HasPrefix(line, "  blocking: ") && !strings.HasPrefix(line, "summary: ") {
				Expect(strings.Split(line, "\t")).To(HaveLen(6), "row %q", line)
			}
		}
	})

	It("writes one JSON object per row and per summary, each on its own line", func() {
		var out bytes.Buffer

		errorRows, err := cli.WriteRows(&out, "json", rows())

		Expect(err).NotTo(HaveOccurred())
		Expect(errorRows).To(Equal(1))
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		Expect(lines).To(HaveLen(6), "output: %s", out.String())
		Expect(lines[0]).To(MatchJSON(mustJSON(map[string]any{
			"action": "removed", "reason": "merged PR #12", "repo": "/src/app", "path": "/src/app-merged",
			"branch": "merged", "head": head, "change_url": prURL,
		})))
		Expect(lines[1]).To(MatchJSON(mustJSON(map[string]any{
			"action": "would-remove", "reason": "closed MR !7", "repo": "/src/app", "path": "/src/app-review",
			"branch": "", "head": head, "change_url": mrURL,
		})))
		Expect(lines[2]).To(MatchJSON(mustJSON(map[string]any{
			"action": "keep", "reason": "ignored files not disposable", "repo": "/src/app", "path": "/src/app-notes",
			"branch": "notes", "head": head, "blocking": []string{".superpowers/", "pkg/x.log"},
		})))
		Expect(lines[3]).To(MatchJSON(mustJSON(map[string]any{
			"action": "keep", "reason": "active 5m ago", "repo": "/src/app", "path": "/src/app-wip",
			"branch": "wip", "head": head,
		})))
		Expect(lines[4]).To(MatchJSON(mustJSON(map[string]any{
			"action": "error", "reason": "listing worktrees of /src/lib: exit status 128", "repo": "/src/lib",
			"path": "/src/lib", "branch": "", "head": "",
		})))
		Expect(lines[5]).To(Equal(`{"summary":{"removed":1,"would_remove":1,"keep":2,"error":1}}`))
	})

	It("escapes control characters in text rows, so each row keeps its shape and cannot drive the terminal", func() {
		var out bytes.Buffer

		_, err := cli.WriteRows(&out, "text", []cleanup.Row{{
			Action: cleanup.ActionKeep, Reason: "locked: moved to\nthe\tother disk\x1b[2J",
			Path: "/src/odd\tname", Branch: "locked", Blocking: []string{"line\nbreak.txt"},
		}})

		Expect(err).NotTo(HaveOccurred())
		Expect(out.String()).To(Equal(
			`keep` + "\t" + `locked: moved to\nthe\tother disk\x1b[2J` + "\t" + `/src/odd\tname` + "\t" + "locked\t\t\n" +
				`  blocking: line\nbreak.txt` + "\n" +
				"summary: removed=0 would-remove=0 keep=1 error=0\n"))
	})
})

var _ = Describe("WriteRows to a failing writer", func() {
	DescribeTable("returns the first write error, still counting every row",
		func(format, failOn, want string) {
			w := &failingWriter{failOn: failOn}

			errorRows, err := cli.WriteRows(w, format, rows())

			Expect(err).To(MatchError(want))
			Expect(errorRows).To(Equal(1))
			Expect(w.writes).To(Equal(len(rows())+1), "every row and the summary are attempted")
		},
		Entry("text, failing every write", "text", "", "writing output: write 1: disk full"),
		Entry("text, failing only the summary", "text", "summary: ", "writing output: write 6: disk full"),
		Entry("json, failing every write", "json", "", "writing output: write 1: disk full"),
		Entry("json, failing only the summary", "json", `{"summary"`, "writing output: write 6: disk full"),
	)
})

// failingWriter fails every write that starts with failOn, which is every
// write when failOn is empty, naming the write by its number.
type failingWriter struct {
	failOn string
	writes int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.writes++
	if strings.HasPrefix(string(p), w.failOn) {
		return 0, fmt.Errorf("write %d: disk full", w.writes)
	}
	return len(p), nil
}
