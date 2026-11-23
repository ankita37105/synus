// Package pool load-balances model calls across a user's keys (LiteLLM-router
// style): strategies pick a member, in-memory health puts failing members in
// cooldown, per-member RPM/TPM buckets throttle, and Client (an llm.Client)
// fails over to the next member as long as nothing was delivered yet.
package pool

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/synus/hub/internal/llm"
)

// Health limits.
const (
	MaxRetryAfter  = 10 * time.Minute // longest cooldown a Retry-After can cause
	AuthDisableFor = time.Hour        // 401/403 take a member out for this long
	maxWait        = 2 * time.Second  // longest wait for a throttled/cooling pool
	ewmaAlpha      = 0.3

	// A provider that stayed silent (Outcome.Stale) is skipped for StaleCooldown;
	// StaleStrikes strikes within StaleWindow make it StaleLongCooldown.
	StaleCooldown     = 20 * time.Minute
	StaleLongCooldown = 60 * time.Minute
	StaleStrikes      = 3
	StaleWindow       = time.Hour
)

// Deployment is one (key, model) a pool can call.
type Deployment struct {
	SecretID string
	Model    string
}

// Key is the health key of the deployment.
func (d Deployment) Key() string { return d.SecretID + "|" + d.Model }

// Outcome is the result of one attempt on a deployment.
type Outcome struct {
	Kind       llm.ErrKind   // reply-failure kind (KindEmpty...), KindNone otherwise
	Status     int           // HTTP status when known (0 = none)
	Failed     bool          // transport/network failure with no status
	RetryAfter time.Duration // provider Retry-After, when known
	Latency    time.Duration // time to first output (or total) of a successful attempt
	Tokens     int           // tokens used (charged to the TPM bucket)
	// Quota marks a provider plan/daily quota that is used up (a 429 or 402
	// whose text says so, llm.IsQuotaError). It applies to the whole key: every
	// model on it shares the plan, so the key cools until the quota resets.
	Quota bool
	// Stale marks an attempt the hub gave up on because the provider produced no
	// meaningful output in time (no response headers, or no real SSE event).
	// It cools this (key, model) only, not the whole key: StaleCooldown, or
	// StaleLongCooldown after StaleStrikes strikes within StaleWindow.
	Stale bool
}

// OK reports whether the attempt succeeded.
func (o Outcome) OK() bool {
	return !o.Failed && o.Kind == llm.KindNone && (o.Status == 0 || o.Status < 400)
}

// OutcomeOf turns a Stream error (nil = success) into an Outcome.
func OutcomeOf(err error, latency time.Duration, u llm.Usage) Outcome {
	o := Outcome{Latency: latency, Tokens: u.InputTokens + u.OutputTokens}
	if err == nil {
		return o
	}
	var le *llm.Error
	if errors.As(err, &le) {
		o.Kind, o.Status = le.Kind, le.Status
		if o.Status == 0 && o.Kind == llm.KindNone {
			o.Failed = true
		}
		o.Quota = llm.IsQuotaError(le.Status, le.Message)
		return o
	}
	o.Failed = true
	return o
}

// State is the exported health snapshot of one deployment.
type State struct {
	Deployment
	Fails         int       `json:"fails"`
	CooldownUntil time.Time `json:"cooldown_until,omitempty"`
	DisabledUntil time.Time `json:"disabled_until,omitempty"`
	AuthFailed    bool      `json:"auth_failed,omitempty"`
	InFlight      int       `json:"in_flight"`
	LatencyMS     float64   `json:"latency_ms,omitempty"`
	Successes     int64     `json:"successes"`
	Failures      int64     `json:"failures"`
	LastError     string    `json:"last_error,omitempty"`
}

type bucket struct {
	level float64
	cap   float64
	rate  float64 // per second
	at    time.Time
}

func (b *bucket) refill(now time.Time) {
	if dt := now.Sub(b.at).Seconds(); dt > 0 {
		b.level += dt * b.rate
		if b.level > b.cap {
			b.level = b.cap
		}
	}
	b.at = now
}

// wait is how long until the bucket holds at least n (0 = now).
func (b *bucket) wait(now time.Time, n float64) time.Duration {
	b.refill(now)
	if b.level >= n {
		return 0
	}
	return time.Duration((n - b.level) / b.rate * float64(time.Second))
}

type memberHealth struct {
	fails      int
	cooldown   time.Time
	disabled   time.Time
	authFailed bool
	inflight   int
	ewma       float64 // seconds; 0 = no sample
	ok, bad    int64
	lastErr    string
	lastPick   uint64
	stale      []time.Time // recent stale strikes (within StaleWindow)
	rpm, tpm   *bucket
}

// Health tracks member health for one hub process. It is safe for concurrent use.
type Health struct {
	mu   sync.Mutex
	now  func() time.Time
	m    map[string]*memberHealth
	pick uint64
	// keys holds key-wide cooldowns (secret id -> until): a used-up plan quota
	// takes every model of the key out (Outcome.Quota).
	keys map[string]time.Time
}

// NewHealth returns an empty Health. now may be nil (time.Now).
func NewHealth(now func() time.Time) *Health {
	if now == nil {
		now = time.Now
	}
	return &Health{now: now, m: map[string]*memberHealth{}, keys: map[string]time.Time{}}
}

func (h *Health) get(k string) *memberHealth {
	mh := h.m[k]
	if mh == nil {
		mh = &memberHealth{}
		h.m[k] = mh
	}
	return mh
}

// Forget drops everything known about a deployment key prefix match on secret id.
func (h *Health) ForgetSecret(secretID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.keys, secretID)
	for k := range h.m {
		if len(k) > len(secretID) && k[:len(secretID)] == secretID && k[len(secretID)] == '|' {
			delete(h.m, k)
		}
	}
}

// Begin counts one in-flight request; call the returned func when it ends.
func (h *Health) Begin(d Deployment) func() {
	h.mu.Lock()
	h.get(d.Key()).inflight++
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			if mh := h.m[d.Key()]; mh != nil && mh.inflight > 0 {
				mh.inflight--
			}
			h.mu.Unlock()
		})
	}
}

// Report records the outcome of one attempt. cooldown and allowedFails come
// from the pool (cooldown_s, allowed_fails).
func (h *Health) Report(d Deployment, o Outcome, cooldown time.Duration, allowedFails int) {
	if allowedFails <= 0 {
		allowedFails = 1
	}
	if cooldown <= 0 {
		cooldown = time.Minute
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	mh := h.get(d.Key())
	now := h.now()
	if o.Tokens > 0 && mh.tpm != nil {
		mh.tpm.refill(now)
		mh.tpm.level -= float64(o.Tokens) // may go negative: the next call waits it out
	}
	switch {
	case o.OK():
		mh.ok++
		mh.fails = 0
		mh.lastErr = ""
		if o.Latency > 0 {
			s := o.Latency.Seconds()
			if mh.ewma == 0 {
				mh.ewma = s
			} else {
				mh.ewma = ewmaAlpha*s + (1-ewmaAlpha)*mh.ewma
			}
		}
		if mh.authFailed && !mh.disabled.After(now) {
			mh.authFailed = false
		}
	case o.Stale:
		// The provider did not answer in time: this model is out for a while
		// (the key's other models may still work), longer when it keeps happening.
		kept := mh.stale[:0]
		for _, at := range mh.stale {
			if now.Sub(at) < StaleWindow {
				kept = append(kept, at)
			}
		}
		mh.stale = append(kept, now)
		dur := StaleCooldown
		if len(mh.stale) >= StaleStrikes {
			dur = StaleLongCooldown
		}
		if until := now.Add(dur); until.After(mh.cooldown) {
			mh.cooldown = until
		}
		mh.bad++
		mh.lastErr = "provider unresponsive"
	case o.Kind == llm.KindRefused:
		// The model declined this prompt: not the member's fault.
	case o.Status == 401 || o.Status == 403:
		mh.bad++
		mh.authFailed = true
		mh.disabled = now.Add(AuthDisableFor)
		mh.lastErr = "authentication failed"
	case o.Quota:
		// The key's plan quota is used up: every model on it is out until the
		// quota resets (QuotaReset; a longer Retry-After wins).
		until := QuotaReset(now)
		if o.RetryAfter > 0 && now.Add(o.RetryAfter).After(until) {
			until = now.Add(o.RetryAfter)
		}
		if h.keys == nil {
			h.keys = map[string]time.Time{}
		}
		if until.After(h.keys[d.SecretID]) {
			h.keys[d.SecretID] = until
		}
		if until.After(mh.cooldown) {
			mh.cooldown = until
		}
		mh.lastErr = "plan quota used up"
	case o.Status == 429:
		// Rate limited: back off, but it is not a failure.
		d := o.RetryAfter
		if d <= 0 {
			d = cooldown
		}
		if d > MaxRetryAfter {
			d = MaxRetryAfter
		}
		if until := now.Add(d); until.After(mh.cooldown) {
			mh.cooldown = until
		}
		mh.lastErr = "rate limited"
	case o.Failed || o.Status >= 500 || o.Status == 408 || o.Kind == llm.KindEmpty || o.Kind == llm.KindFiltered || o.Kind == llm.KindTruncatedReasoning:
		mh.bad++
		mh.fails++
		mh.lastErr = failLabel(o)
		if mh.fails >= allowedFails {
			mh.cooldown = now.Add(cooldown)
			mh.fails = 0
		}
	default:
		// Other 4xx: the request was bad, not the member.
	}
}

func failLabel(o Outcome) string {
	switch {
	case o.Kind != llm.KindNone:
		return o.Kind.String()
	case o.Status != 0:
		return "http " + itoa(o.Status)
	}
	return "network error"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// Cooling reports whether d is currently skipped (cooldown or disabled).
func (h *Health) Cooling(d Deployment) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if h.keys[d.SecretID].After(now) {
		return true
	}
	mh := h.m[d.Key()]
	if mh == nil {
		return false
	}
	return mh.cooldown.After(now) || mh.disabled.After(now)
}

// KeyCooling reports whether the whole key is out (its plan quota is used up)
// and until when.
func (h *Health) KeyCooling(secretID string) (time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	until := h.keys[secretID]
	return until, until.After(h.now())
}

// QuotaReset is when a used-up daily quota is assumed to come back: the next
// 00:00 UTC, but at least quotaMinCooldown from now (so a quota hit just
// before midnight is not retried in a tight loop).
func QuotaReset(now time.Time) time.Time {
	u := now.UTC()
	next := time.Date(u.Year(), u.Month(), u.Day()+1, 0, 0, 0, 0, time.UTC)
	if next.Sub(now) < quotaMinCooldown {
		next = now.Add(quotaMinCooldown)
	}
	return next
}

// quotaMinCooldown is the shortest key-wide cooldown after a quota error.
const quotaMinCooldown = 5 * time.Minute

// Snapshot returns the state of d.
func (h *Health) Snapshot(d Deployment) State {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := State{Deployment: d}
	mh := h.m[d.Key()]
	if mh == nil {
		return st
	}
	now := h.now()
	st.Fails, st.InFlight, st.Successes, st.Failures, st.LastError = mh.fails, mh.inflight, mh.ok, mh.bad, mh.lastErr
	st.LatencyMS = mh.ewma * 1000
	if mh.cooldown.After(now) {
		st.CooldownUntil = mh.cooldown
	}
	if k := h.keys[d.SecretID]; k.After(now) && k.After(st.CooldownUntil) {
		st.CooldownUntil = k
	}
	if mh.disabled.After(now) {
		st.DisabledUntil = mh.disabled
		st.AuthFailed = mh.authFailed
	}
	return st
}

// Reset clears cooldown, disabled state and failure counts of d (a manual re-enable).
func (h *Health) Reset(d Deployment) {
	h.mu.Lock()
	if mh := h.m[d.Key()]; mh != nil {
		mh.fails, mh.cooldown, mh.disabled, mh.authFailed, mh.stale = 0, time.Time{}, time.Time{}, false, nil
	}
	h.mu.Unlock()
}

// sleepCtx waits d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
