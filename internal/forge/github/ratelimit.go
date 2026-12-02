package github

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"golang.org/x/time/rate"
)

const (
	// maxAttempts bounds how many times one request is sent when GitHub
	// keeps answering it with a rate-limit response.
	maxAttempts = 3
	// maxRateLimitWait is the longest rate-limit wait a request sits out. A
	// later reset fails the request at once, so an exhausted budget costs
	// the run one error per worktree rather than stalling it.
	maxRateLimitWait = time.Minute
)

// searchLimiter paces search requests across every Client in the process:
// GitHub allows a user 30 search requests a minute, a budget all of the
// process's goroutines draw on together.
var searchLimiter = rate.NewLimiter(rate.Every(2*time.Second), 1)

// sleep waits for d or until ctx is done. It is a variable so specs can
// observe a wait without taking it.
var sleep = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// rateLimitWait reports how long to wait before retrying a request GitHub
// answered with httpErr, and false when httpErr is not a rate-limit response
// that says when to retry.
func rateLimitWait(httpErr *api.HTTPError, now time.Time) (time.Duration, bool) {
	if httpErr.StatusCode != http.StatusForbidden && httpErr.StatusCode != http.StatusTooManyRequests {
		return 0, false
	}
	if secs, parseErr := strconv.Atoi(httpErr.Headers.Get("Retry-After")); parseErr == nil && secs >= 0 {
		return time.Duration(secs) * time.Second, true
	}
	if httpErr.Headers.Get("X-RateLimit-Remaining") != "0" {
		return 0, false
	}
	reset, parseErr := strconv.ParseInt(httpErr.Headers.Get("X-RateLimit-Reset"), 10, 64)
	if parseErr != nil {
		return 0, false
	}
	return max(time.Unix(reset, 0).Sub(now), 0), true
}
