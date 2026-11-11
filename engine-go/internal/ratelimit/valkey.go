package ratelimit

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

// incrScript atomically counts an attempt and makes sure the key expires, so a
// crash between INCR and PEXPIRE can never leave a key that blocks forever.
// Returns {count, ttl_ms}.
var incrScript = valkey.NewLuaScript(`
local c = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if c == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {c, ttl}
`)

// Valkey is a Limiter whose counters live in Valkey, so every hub replica sees
// the same counts.
type Valkey struct {
	c        valkey.Client
	prefix   string
	limit    int
	window   time.Duration
	fallback Limiter
}

// ValkeyOption customises NewValkey.
type ValkeyOption func(*Valkey)

// WithFallback makes the limiter degrade to l (typically a Memory limiter)
// when Valkey is unreachable, instead of returning the error. Counts are then
// per replica until Valkey recovers.
func WithFallback(l Limiter) ValkeyOption { return func(v *Valkey) { v.fallback = l } }

// WithPrefix overrides the key prefix (default "synus:rl:").
func WithPrefix(p string) ValkeyOption { return func(v *Valkey) { v.prefix = p } }

// NewValkey allows limit attempts per key per window using client c. The
// caller owns closing c.
func NewValkey(c valkey.Client, limit int, window time.Duration, opts ...ValkeyOption) *Valkey {
	if limit < 1 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	v := &Valkey{c: c, prefix: "synus:rl:", limit: limit, window: window}
	for _, o := range opts {
		o(v)
	}
	return v
}

// Allow implements Limiter.
func (v *Valkey) Allow(ctx context.Context, key string) (Result, error) {
	arr, err := incrScript.Exec(ctx, v.c, []string{v.prefix + key},
		[]string{strconv.FormatInt(v.window.Milliseconds(), 10)}).ToArray()
	if err == nil && len(arr) != 2 {
		err = valkey.Nil
	}
	var count, ttlMs int64
	if err == nil {
		if count, err = arr[0].AsInt64(); err == nil {
			ttlMs, err = arr[1].AsInt64()
		}
	}
	if err != nil {
		if v.fallback != nil {
			log.Printf("ratelimit: valkey unavailable, using fallback: %v", err)
			return v.fallback.Allow(ctx, key)
		}
		return Result{}, err
	}
	return result(int(count), v.limit, time.Duration(ttlMs)*time.Millisecond), nil
}

// Reset implements Limiter.
func (v *Valkey) Reset(ctx context.Context, key string) error {
	err := v.c.Do(ctx, v.c.B().Del().Key(v.prefix+key).Build()).Error()
	if err != nil && v.fallback != nil {
		return v.fallback.Reset(ctx, key)
	}
	return err
}

// New is the constructor the hub should use: with a Valkey client the counters
// are shared across replicas (degrading to a per-replica Memory limiter if
// Valkey becomes unreachable); with a nil client it is a plain Memory limiter.
func New(c valkey.Client, limit int, window time.Duration) Limiter {
	if c == nil {
		return NewMemory(limit, window)
	}
	return NewValkey(c, limit, window, WithFallback(NewMemory(limit, window)))
}
