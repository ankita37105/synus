package link

import (
	"math/rand/v2"
	"time"
)

// Backoff computes jittered exponential reconnect delays.
type Backoff struct {
	Min, Max time.Duration
	// Rand returns a float in [0,1); defaults to math/rand/v2.
	Rand func() float64
}

// DefaultBackoff is 1s doubling up to 60s.
func DefaultBackoff() *Backoff { return &Backoff{Min: time.Second, Max: time.Minute} }

// Delay returns the wait before reconnect attempt n (0-based): the exponential
// ceiling min*2^n capped at Max, then "equal jitter" between ceiling/2 and ceiling.
func (b *Backoff) Delay(attempt int) time.Duration {
	ceil := b.Min
	for i := 0; i < attempt && ceil < b.Max; i++ {
		ceil *= 2
	}
	if ceil > b.Max {
		ceil = b.Max
	}
	r := rand.Float64
	if b.Rand != nil {
		r = b.Rand
	}
	half := ceil / 2
	return half + time.Duration(r()*float64(ceil-half))
}
