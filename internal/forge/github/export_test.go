package github

import (
	"context"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"golang.org/x/time/rate"
)

// MaxInFlight caps the requests in flight to one host.
const MaxInFlight = maxInFlight

// RESTOptions returns the options c builds a host's REST client with.
func (c *Client) RESTOptions(host string) api.ClientOptions {
	return c.restOptions(host, "")
}

// SetSleep replaces the wait taken before retrying a rate-limited request
// and returns a func restoring the original.
func SetSleep(f func(context.Context, time.Duration) error) (restore func()) {
	orig := sleep
	sleep = f
	return func() { sleep = orig }
}

// SetTokenForHost replaces the per-host token lookup and returns a func
// restoring the original.
func SetTokenForHost(f func(host string) (token, source string)) (restore func()) {
	orig := tokenForHost
	tokenForHost = f
	return func() { tokenForHost = orig }
}

// SetSearchLimiter replaces the process-wide search limiter and returns a
// func restoring the original.
func SetSearchLimiter(l *rate.Limiter) (restore func()) {
	orig := searchLimiter
	searchLimiter = l
	return func() { searchLimiter = orig }
}
