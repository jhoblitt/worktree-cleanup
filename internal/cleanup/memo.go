package cleanup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/jhoblitt/worktree-cleanup/internal/forge"
)

// memo is a Forge that asks the Forge it wraps each question about changes
// and containment once for the engine's lifetime: concurrent callers asking
// the same question share one call, and its answer serves every later
// caller. A failure is kept only when it is an answer, a forge sentinel;
// any other is asked again by the next caller. Exists and DefaultBranch
// pass through, the forge clients caching those themselves.
type memo struct {
	Forge

	changes  flights[changesKey, []forge.Change]
	closed   flights[closedKey, map[forge.Project][]forge.Change]
	contains flights[containsKey, bool]
}

type changesKey struct {
	project forge.Project
	sha     string
}

type closedKey struct {
	// projects identifies the set of projects asked about, whatever their
	// order.
	projects string
	sha      string
}

type containsKey struct {
	project              forge.Project
	ancestor, descendant string
}

// Changes implements Forge.
func (m *memo) Changes(ctx context.Context, p forge.Project, sha string) ([]forge.Change, error) {
	return m.changes.do(ctx, changesKey{p, sha}, func() ([]forge.Change, error) {
		return m.Forge.Changes(ctx, p, sha)
	})
}

// ClosedChanges implements Forge.
func (m *memo) ClosedChanges(ctx context.Context, projects []forge.Project, sha string) (map[forge.Project][]forge.Change, error) {
	return m.closed.do(ctx, closedKey{projectSet(projects), sha}, func() (map[forge.Project][]forge.Change, error) {
		return m.Forge.ClosedChanges(ctx, projects, sha)
	})
}

// Contains implements Forge.
func (m *memo) Contains(ctx context.Context, p forge.Project, ancestor, descendant string) (bool, error) {
	return m.contains.do(ctx, containsKey{p, ancestor, descendant}, func() (bool, error) {
		return m.Forge.Contains(ctx, p, ancestor, descendant)
	})
}

func projectSet(projects []forge.Project) string {
	keys := make([]string, len(projects))
	for i, p := range projects {
		keys[i] = p.Kind.String() + "\x00" + p.Host + "\x00" + p.Path
	}
	slices.Sort(keys)
	return strings.Join(keys, "\x01")
}

// isAnswer reports whether err answers the question rather than failing to.
func isAnswer(err error) bool {
	return err == nil || errors.Is(err, forge.ErrCommitUnknown) || errors.Is(err, forge.ErrProjectNotFound)
}

// flights holds, for each question, the call in flight or the one whose
// answer is kept.
type flights[K comparable, V any] struct {
	mu    sync.Mutex
	calls map[K]*flight[V]
}

type flight[V any] struct {
	done chan struct{}
	val  V
	err  error
	// abandoned reports that the call failed because its caller was
	// canceled, which answers nothing for a caller that was not.
	abandoned bool
}

// do returns the answer to the question key names: ask's, when no caller
// has asked, or else the answer of the caller who did, waited for while ctx
// allows. A caller whose question was abandoned by another's cancellation
// asks it again.
func (f *flights[K, V]) do(ctx context.Context, key K, ask func() (V, error)) (V, error) {
	for {
		f.mu.Lock()
		c, asked := f.calls[key]
		if !asked {
			if f.calls == nil {
				f.calls = make(map[K]*flight[V])
			}
			c = &flight[V]{done: make(chan struct{})}
			f.calls[key] = c
		}
		f.mu.Unlock()

		if !asked {
			c.val, c.err = ask()
			if !isAnswer(c.err) {
				c.abandoned = ctx.Err() != nil
				f.mu.Lock()
				delete(f.calls, key)
				f.mu.Unlock()
			}
			close(c.done)
			return c.val, c.err
		}

		select {
		case <-c.done:
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err()
		}
		if !c.abandoned {
			return c.val, c.err
		}
		if err := ctx.Err(); err != nil {
			var zero V
			return zero, err
		}
	}
}
