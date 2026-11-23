package pool

import (
	"testing"
	"time"
)

func TestStaleCoolsOnlyThatModelAndEscalates(t *testing.T) {
	now := time.Date(2026, 11, 23, 11, 0, 0, 0, time.UTC)
	h := NewHealth(func() time.Time { return now })
	d := Deployment{SecretID: "k", Model: "m1"}
	other := Deployment{SecretID: "k", Model: "m2"}
	stale := Outcome{Failed: true, Stale: true}

	h.Report(d, stale, time.Minute, 1)
	if !h.Cooling(d) || h.Cooling(other) {
		t.Fatal("a stale model cools, the key's other models do not")
	}
	if _, ok := h.KeyCooling("k"); ok {
		t.Fatal("stale must not cool the whole key")
	}
	if st := h.Snapshot(d); st.LastError != "provider unresponsive" || !st.CooldownUntil.Equal(now.Add(StaleCooldown)) {
		t.Fatalf("snapshot = %+v", st)
	}
	now = now.Add(StaleCooldown + time.Second)
	if h.Cooling(d) {
		t.Fatal("back after 20 minutes")
	}
	// Second and third strike within the hour: the third escalates to 60 minutes.
	h.Report(d, stale, time.Minute, 1)
	now = now.Add(StaleCooldown + time.Second)
	h.Report(d, stale, time.Minute, 1)
	if st := h.Snapshot(d); !st.CooldownUntil.Equal(now.Add(StaleLongCooldown)) {
		t.Fatalf("3rd strike cooldown until %v, want %v", st.CooldownUntil, now.Add(StaleLongCooldown))
	}
	// Old strikes age out of the window.
	now = now.Add(StaleLongCooldown + StaleWindow)
	h.Report(d, stale, time.Minute, 1)
	if st := h.Snapshot(d); !st.CooldownUntil.Equal(now.Add(StaleCooldown)) {
		t.Fatalf("after the window: until %v", st.CooldownUntil)
	}
}
