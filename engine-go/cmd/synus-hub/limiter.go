package main

import (
	"context"
	"time"

	"github.com/synus/hub/internal/httpapi"
	"github.com/synus/hub/internal/ratelimit"
	"github.com/valkey-io/valkey-go"
)

// valkeyLimiters returns a Deps.NewLimiter factory backed by Valkey, so
// brute-force budgets are shared across hub replicas and survive restarts.
// It returns nil (in-process limiters) when Valkey is not configured.
func valkeyLimiters(c valkey.Client) func(name string, limit int, window time.Duration) httpapi.Limiter {
	if c == nil {
		return nil
	}
	return func(name string, limit int, window time.Duration) httpapi.Limiter {
		return limiterAdapter{
			l: ratelimit.NewValkey(c, limit, window,
				ratelimit.WithPrefix("synus:rl:"+name+":"),
				ratelimit.WithFallback(ratelimit.NewMemory(limit, window))),
			local: ratelimit.NewMemory(limit, window),
		}
	}
}

// limiterAdapter maps the multi-key httpapi.Limiter onto ratelimit.Limiter:
// every key is charged, and the request is allowed only if all keys are within
// budget. If the backend returns an error (Valkey down and no fallback), the
// attempt is charged to a local in-process limiter instead, so an outage
// degrades to per-replica limits and never locks everyone out.
type limiterAdapter struct {
	l     ratelimit.Limiter
	local ratelimit.Limiter // used only when l errors
}

func (a limiterAdapter) Allow(keys ...string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ok := true
	for _, k := range keys {
		r, err := a.l.Allow(ctx, k)
		if err != nil && a.local != nil {
			r, err = a.local.Allow(ctx, k)
		}
		if err == nil && !r.Allowed {
			ok = false
		}
	}
	return ok
}
