package pool

import (
	"testing"
	"time"
)

func TestQuotaCoolsWholeKeyUntilReset(t *testing.T) {
	now := time.Date(2026, 11, 23, 11, 0, 0, 0, time.UTC)
	h := NewHealth(func() time.Time { return now })
	h.Report(Deployment{SecretID: "k", Model: "m1"}, Outcome{Status: 429, Quota: true}, time.Minute, 1)
	for _, m := range []string{"m1", "m2"} {
		if !h.Cooling(Deployment{SecretID: "k", Model: m}) {
			t.Fatalf("%s on the used-up key should cool", m)
		}
	}
	if h.Cooling(Deployment{SecretID: "other", Model: "m1"}) {
		t.Fatal("another key must not cool")
	}
	until, ok := h.KeyCooling("k")
	if !ok || !until.Equal(time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("key cools until %v (%v), want next 00:00 UTC", until, ok)
	}
	now = until.Add(time.Second)
	if h.Cooling(Deployment{SecretID: "k", Model: "m2"}) {
		t.Fatal("the key should be back after the reset")
	}
	h.Report(Deployment{SecretID: "k", Model: "m1"}, Outcome{Status: 429, Quota: true}, time.Minute, 1)
	h.ForgetSecret("k")
	if _, ok := h.KeyCooling("k"); ok {
		t.Fatal("ForgetSecret must clear the key cooldown")
	}
}

func TestQuotaResetMinimum(t *testing.T) {
	now := time.Date(2026, 11, 23, 23, 59, 0, 0, time.UTC)
	if got := QuotaReset(now); got.Sub(now) != quotaMinCooldown {
		t.Fatalf("QuotaReset just before midnight = %v", got)
	}
}
