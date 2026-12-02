package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
)

// Row formats on stdout.
const (
	formatText = "text"
	formatJSON = "json"
)

// summary counts rows by action.
type summary struct {
	Removed     int `json:"removed"`
	WouldRemove int `json:"would_remove"`
	Keep        int `json:"keep"`
	Error       int `json:"error"`
}

// printer writes rows as the concurrent scans deliver them, each row in one
// write so no two rows' lines interleave, and counts them for the summary.
type printer struct {
	w      io.Writer
	format string

	mu     sync.Mutex
	counts summary
	// err is the first error met rendering or writing; output after it is
	// still attempted.
	err error
}

func newPrinter(w io.Writer, format string) *printer {
	return &printer{w: w, format: format}
}

// row counts r and writes it.
func (p *printer) row(r cleanup.Row) {
	out, err := p.render(r)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch r.Action {
	case cleanup.ActionRemoved:
		p.counts.Removed++
	case cleanup.ActionWouldRemove:
		p.counts.WouldRemove++
	case cleanup.ActionKeep:
		p.counts.Keep++
	case cleanup.ActionError:
		p.counts.Error++
	}
	if err != nil {
		p.fail(err)
		return
	}
	p.write(out)
}

func (p *printer) write(s string) {
	if _, err := io.WriteString(p.w, s); err != nil {
		p.fail(fmt.Errorf("writing output: %w", err))
	}
}

func (p *printer) fail(err error) {
	if p.err == nil {
		p.err = err
	}
}

func (p *printer) render(r cleanup.Row) (string, error) {
	if p.format == formatJSON {
		b, err := json.Marshal(r)
		if err != nil {
			return "", fmt.Errorf("encoding row for %s: %w", r.Path, err)
		}
		return string(b) + "\n", nil
	}
	// Every field is written, empty or not, so a column means the same
	// thing on every row.
	fields := []string{r.Action, r.Reason, r.Path, r.Branch, r.Head, r.ChangeURL}
	var b strings.Builder
	b.WriteString(joinPrintable(fields, "\t"))
	b.WriteString("\n")
	if len(r.Blocking) > 0 {
		b.WriteString("  blocking: ")
		b.WriteString(joinPrintable(r.Blocking, ", "))
		b.WriteString("\n")
	}
	return b.String(), nil
}

// summarize writes the summary and returns the number of error rows and the
// first error met rendering or writing a row or the summary.
func (p *printer) summarize() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.counts
	if p.format != formatJSON {
		p.write(fmt.Sprintf("summary: removed=%d would-remove=%d keep=%d error=%d\n",
			c.Removed, c.WouldRemove, c.Keep, c.Error))
		return c.Error, p.err
	}
	b, err := json.Marshal(struct {
		Summary summary `json:"summary"`
	}{c})
	if err != nil {
		p.fail(fmt.Errorf("encoding summary: %w", err))
		return c.Error, p.err
	}
	p.write(string(b) + "\n")
	return c.Error, p.err
}

// joinPrintable joins fields with sep after escaping their control
// characters, so a reason, path, or lock message holding a tab or newline
// keeps its row's shape, and one holding an escape sequence cannot drive the
// terminal.
func joinPrintable(fields []string, sep string) string {
	escaped := make([]string, len(fields))
	for i, f := range fields {
		escaped[i] = printable(f)
	}
	return strings.Join(escaped, sep)
}

func printable(s string) string {
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
