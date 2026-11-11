package link

import (
	"testing"
	"time"
)

func TestBackoffGrowsAndCaps(t *testing.T) {
	lo := &Backoff{Min: time.Second, Max: 30 * time.Second, Rand: func() float64 { return 0 }}
	hi := &Backoff{Min: time.Second, Max: 30 * time.Second, Rand: func() float64 { return 0.999999 }}
	wantCeil := []time.Duration{1, 2, 4, 8, 16, 30, 30, 30}
	for i, c := range wantCeil {
		ceil := c * time.Second
		if got := lo.Delay(i); got != ceil/2 {
			t.Errorf("attempt %d low: %v want %v", i, got, ceil/2)
		}
		if got := hi.Delay(i); got > ceil || got < ceil-time.Millisecond*5 && ceil > 2*time.Second {
			t.Errorf("attempt %d high: %v ceil %v", i, got, ceil)
		}
	}
	if d := lo.Delay(1000); d != 15*time.Second {
		t.Errorf("huge attempt: %v", d)
	}
}

func TestBackoffJitterBounds(t *testing.T) {
	b := DefaultBackoff()
	for i := 0; i < 200; i++ {
		d := b.Delay(3)
		if d < 4*time.Second || d > 8*time.Second {
			t.Fatalf("out of bounds: %v", d)
		}
	}
}
