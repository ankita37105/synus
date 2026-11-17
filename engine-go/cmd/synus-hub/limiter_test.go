package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/synus/hub/internal/ratelimit"
)

type failingLimiter struct{}

func (failingLimiter) Allow(context.Context, string) (ratelimit.Result, error) {
	return ratelimit.Result{}, errors.New("valkey down")
}
func (failingLimiter) Reset(context.Context, string) error { return errors.New("valkey down") }

func TestValkeyLimitersNilClient(t *testing.T) {
	if valkeyLimiters(nil) != nil {
		t.Fatal("nil Valkey client must yield nil factory (in-process limiters)")
	}
}

func TestLimiterAdapterFailsOverToLocal(t *testing.T) {
	a := limiterAdapter{l: failingLimiter{}, local: ratelimit.NewMemory(2, time.Minute)}
	if !a.Allow("ip:1", "acct:a") || !a.Allow("ip:1", "acct:a") {
		t.Fatal("backend error must not lock users out within the local budget")
	}
	if a.Allow("ip:1", "acct:a") {
		t.Fatal("local limiter should still enforce the limit during an outage")
	}
	if !a.Allow("ip:2") {
		t.Fatal("other keys unaffected")
	}
}

func TestLimiterAdapterMultiKey(t *testing.T) {
	m := ratelimit.NewMemory(1, time.Minute)
	a := limiterAdapter{l: m}
	if !a.Allow("a", "b") {
		t.Fatal("first allowed")
	}
	if a.Allow("a", "c") {
		t.Fatal("second charge on key a must be denied")
	}
}
