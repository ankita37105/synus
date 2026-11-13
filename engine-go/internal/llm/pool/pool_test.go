package pool

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type seqRand struct {
	f []float64
	i []int
	n int
	m int
}

func (r *seqRand) Float64() float64 {
	v := r.f[r.n%len(r.f)]
	r.n++
	return v
}
func (r *seqRand) Intn(n int) int {
	v := r.i[r.m%len(r.i)] % n
	r.m++
	return v
}

func members(keys ...string) []Member {
	var out []Member
	for i, k := range keys {
		out = append(out, Member{Deployment: Deployment{SecretID: k, Model: "m-" + k}, Weight: 1, Priority: i, Enabled: true})
	}
	return out
}

func pick(t *testing.T, p *Pool, ex map[string]bool) Member {
	t.Helper()
	m, _, ok := p.Pick(ex)
	if !ok {
		t.Fatal("no member")
	}
	return m
}

func TestPriorityAndCooldown(t *testing.T) {
	clk := newClock()
	h := NewHealth(clk.Now)
	ms := members("a", "b", "c")
	ms[0].Priority, ms[1].Priority, ms[2].Priority = 2, 0, 1
	p := New(Config{Strategy: contracts.PoolPriority, AllowedFails: 2, Cooldown: 30 * time.Second, Members: ms}, h, nil)
	if got := pick(t, p, nil).SecretID; got != "b" {
		t.Fatalf("got %s", got)
	}
	// one failure does not cool, two do
	fail := Outcome{Status: 500}
	p.Report(ms[1].Deployment, fail)
	if got := pick(t, p, nil).SecretID; got != "b" {
		t.Fatalf("after 1 fail got %s", got)
	}
	p.Report(ms[1].Deployment, fail)
	if got := pick(t, p, nil).SecretID; got != "c" {
		t.Fatalf("cooling b: got %s", got)
	}
	// recovery after the cooldown
	clk.Add(31 * time.Second)
	if got := pick(t, p, nil).SecretID; got != "b" {
		t.Fatalf("recovered: got %s", got)
	}
	// a success resets the failure streak
	p.Report(ms[1].Deployment, fail)
	p.Report(ms[1].Deployment, Outcome{Latency: time.Second})
	p.Report(ms[1].Deployment, fail)
	if got := pick(t, p, nil).SecretID; got != "b" {
		t.Fatalf("streak not reset: got %s", got)
	}
	// excluded members are skipped
	if got := pick(t, p, map[string]bool{ms[1].Key(): true}).SecretID; got != "c" {
		t.Fatalf("exclude: got %s", got)
	}
}

func TestRetryAfter429(t *testing.T) {
	clk := newClock()
	h := NewHealth(clk.Now)
	ms := members("a", "b")
	p := New(Config{Strategy: contracts.PoolPriority, AllowedFails: 1, Cooldown: 60 * time.Second, Members: ms}, h, nil)
	p.Report(ms[0].Deployment, Outcome{Status: 429, RetryAfter: 5 * time.Second})
	if pick(t, p, nil).SecretID != "b" {
		t.Fatal("429 should cool a")
	}
	if st := h.Snapshot(ms[0].Deployment); st.Failures != 0 || st.Fails != 0 {
		t.Fatalf("429 counted as failure: %+v", st)
	}
	clk.Add(6 * time.Second)
	if pick(t, p, nil).SecretID != "a" {
		t.Fatal("a should be back after Retry-After")
	}
	// no Retry-After: cooldown_s; huge Retry-After capped at 10 min
	p.Report(ms[0].Deployment, Outcome{Status: 429})
	clk.Add(59 * time.Second)
	if h.Cooling(ms[0].Deployment) != true {
		t.Fatal("still cooling at 59s")
	}
	clk.Add(2 * time.Second)
	if h.Cooling(ms[0].Deployment) {
		t.Fatal("cool at 61s")
	}
	p.Report(ms[0].Deployment, Outcome{Status: 429, RetryAfter: 24 * time.Hour})
	clk.Add(MaxRetryAfter - time.Second)
	if !h.Cooling(ms[0].Deployment) {
		t.Fatal("capped cooldown ended early")
	}
	clk.Add(2 * time.Second)
	if h.Cooling(ms[0].Deployment) {
		t.Fatal("cooldown exceeded the 10 minute cap")
	}
}

func TestAuthFailedDisables(t *testing.T) {
	clk := newClock()
	h := NewHealth(clk.Now)
	ms := members("a", "b")
	p := New(Config{Members: ms}, h, nil)
	p.Report(ms[0].Deployment, Outcome{Status: 401})
	st := h.Snapshot(ms[0].Deployment)
	if !st.AuthFailed || st.DisabledUntil.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	clk.Add(59 * time.Minute)
	if pick(t, p, nil).SecretID != "b" {
		t.Fatal("a must stay disabled")
	}
	clk.Add(2 * time.Minute)
	if pick(t, p, nil).SecretID != "a" {
		t.Fatal("a back after an hour")
	}
	h.Report(ms[1].Deployment, Outcome{Status: 403}, time.Minute, 3)
	h.Reset(ms[1].Deployment)
	if h.Cooling(ms[1].Deployment) {
		t.Fatal("Reset should re-enable")
	}
}

func TestRefusedNotAHealthFailure(t *testing.T) {
	h := NewHealth(newClock().Now)
	d := Deployment{SecretID: "a", Model: "m"}
	for i := 0; i < 10; i++ {
		h.Report(d, Outcome{Kind: llm.KindRefused}, time.Minute, 1)
	}
	if h.Cooling(d) {
		t.Fatal("refusals must not cool a member")
	}
	h.Report(d, Outcome{Kind: llm.KindEmpty}, time.Minute, 1)
	if !h.Cooling(d) {
		t.Fatal("empty replies count as failures")
	}
}

func TestWeightedSmooth(t *testing.T) {
	ms := members("a", "b", "c")
	ms[0].Weight, ms[1].Weight, ms[2].Weight = 5, 1, 1
	p := New(Config{Strategy: contracts.PoolWeighted, Members: ms}, NewHealth(newClock().Now), nil)
	got := ""
	count := map[string]int{}
	for i := 0; i < 7; i++ {
		s := pick(t, p, nil).SecretID
		got += s
		count[s]++
	}
	// nginx smooth WRR for 5/1/1: a a b a c a a
	if got != "aabacaa" {
		t.Fatalf("sequence = %s", got)
	}
	if count["a"] != 5 || count["b"] != 1 || count["c"] != 1 {
		t.Fatalf("counts = %v", count)
	}
}

func TestLeastBusy(t *testing.T) {
	h := NewHealth(newClock().Now)
	ms := members("a", "b", "c")
	p := New(Config{Strategy: contracts.PoolLeastBusy, Members: ms}, h, nil)
	ea := h.Begin(ms[0].Deployment)
	eb := h.Begin(ms[1].Deployment)
	if got := pick(t, p, nil).SecretID; got != "c" {
		t.Fatalf("got %s", got)
	}
	ea()
	eb()
	// all idle: rotates by least recently picked
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		seen[pick(t, p, nil).SecretID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("idle ties did not rotate: %v", seen)
	}
}

func TestLatencyStrategy(t *testing.T) {
	h := NewHealth(newClock().Now)
	ms := members("a", "b")
	rng := &seqRand{f: []float64{0.5}, i: []int{0}} // never explores
	p := New(Config{Strategy: contracts.PoolLatency, Members: ms}, h, rng)
	// unmeasured members are tried first
	first := pick(t, p, nil)
	p.Report(first.Deployment, Outcome{Latency: 2 * time.Second})
	second := pick(t, p, nil)
	if second.SecretID == first.SecretID {
		t.Fatal("unmeasured member should be explored")
	}
	p.Report(second.Deployment, Outcome{Latency: 500 * time.Millisecond})
	for i := 0; i < 5; i++ {
		if got := pick(t, p, nil); got.SecretID != second.SecretID {
			t.Fatalf("fastest not chosen: %s", got.SecretID)
		}
	}
	// EWMA follows a slowdown
	for i := 0; i < 10; i++ {
		p.Report(second.Deployment, Outcome{Latency: 10 * time.Second})
	}
	if got := pick(t, p, nil); got.SecretID != first.SecretID {
		t.Fatalf("EWMA did not move: %s", got.SecretID)
	}
	// epsilon exploration picks the (slower) other member
	rng2 := &seqRand{f: []float64{0.01}, i: []int{1}}
	p2 := New(Config{Strategy: contracts.PoolLatency, Members: ms}, h, rng2)
	if got := pick(t, p2, nil); got.SecretID != "b" {
		t.Fatalf("explore: %s", got.SecretID)
	}
}

func TestRPMBucketAndWait(t *testing.T) {
	clk := newClock()
	h := NewHealth(clk.Now)
	ms := members("a")
	ms[0].RPM = 2
	p := New(Config{Members: ms}, h, nil)
	pick(t, p, nil)
	pick(t, p, nil)
	_, wait, ok := p.Pick(nil)
	if ok || wait <= 0 || wait > 31*time.Second {
		t.Fatalf("third call: ok=%v wait=%v", ok, wait)
	}
	clk.Add(30 * time.Second)
	if _, _, ok := p.Pick(nil); !ok {
		t.Fatal("bucket should have refilled one token")
	}
}

func TestTPMBucket(t *testing.T) {
	clk := newClock()
	h := NewHealth(clk.Now)
	ms := members("a")
	ms[0].TPM = 600
	p := New(Config{Members: ms}, h, nil)
	pick(t, p, nil)
	p.Report(ms[0].Deployment, Outcome{Tokens: 900}) // 300 in debt
	if _, w, ok := p.Pick(nil); ok || w < 30*time.Second {
		t.Fatalf("in debt: ok=%v wait=%v", ok, w)
	}
	clk.Add(40 * time.Second)
	if _, _, ok := p.Pick(nil); !ok {
		t.Fatal("debt should be repaid")
	}
}

// ---- Client ----

type scripted struct {
	mu     sync.Mutex
	calls  int
	steps  []func(onDelta func(llm.Delta) error, model string) (llm.Message, error)
	models []string
}

func (s *scripted) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	s.mu.Lock()
	i := s.calls
	s.calls++
	s.models = append(s.models, req.Model)
	s.mu.Unlock()
	f := s.steps[min(i, len(s.steps)-1)]
	m, err := f(onDelta, req.Model)
	return m, llm.Usage{InputTokens: 1, OutputTokens: 1}, err
}
func (s *scripted) ListModels(context.Context) ([]string, error) { return nil, nil }

func ok(text string) func(func(llm.Delta) error, string) (llm.Message, error) {
	return func(on func(llm.Delta) error, _ string) (llm.Message, error) {
		_ = on(llm.Delta{Text: text})
		return llm.Message{Role: "assistant", Content: text}, nil
	}
}
func failBefore(status int) func(func(llm.Delta) error, string) (llm.Message, error) {
	return func(func(llm.Delta) error, string) (llm.Message, error) {
		return llm.Message{}, &llm.Error{Status: status, Message: fmt.Sprintf("http %d", status)}
	}
}

func clientFor(p *Pool, by map[string]*scripted) *Client {
	return &Client{Pool: p, Build: func(_ context.Context, id string) (llm.Client, error) {
		c, ok := by[id]
		if !ok {
			return nil, errors.New("unknown key")
		}
		return c, nil
	}, Sleep: func(context.Context, time.Duration) error { return nil }}
}

func TestClientFailsOverBeforeFirstDelta(t *testing.T) {
	ms := members("a", "b")
	h := NewHealth(newClock().Now)
	p := New(Config{Members: ms, RetryBudget: 2}, h, nil)
	a := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){failBefore(500)}}
	b := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){ok("hello")}}
	c := clientFor(p, map[string]*scripted{"a": a, "b": b})
	var got string
	msg, _, err := c.Stream(context.Background(), llm.Request{Model: "alias"}, func(d llm.Delta) error { got += d.Text; return nil })
	if err != nil || msg.Content != "hello" || got != "hello" {
		t.Fatalf("msg=%q got=%q err=%v", msg.Content, got, err)
	}
	if a.models[0] != "m-a" || b.models[0] != "m-b" {
		t.Fatalf("models a=%v b=%v", a.models, b.models)
	}
	if h.Snapshot(ms[0].Deployment).Failures != 1 || h.Snapshot(ms[1].Deployment).Successes != 1 {
		t.Fatal("outcomes not reported")
	}
}

func TestClientNoSwitchAfterOutput(t *testing.T) {
	ms := members("a", "b")
	p := New(Config{Members: ms, RetryBudget: 2}, NewHealth(newClock().Now), nil)
	mid := func(on func(llm.Delta) error, _ string) (llm.Message, error) {
		_ = on(llm.Delta{Text: "par"})
		return llm.Message{}, &llm.Error{Message: "stream cut", Retryable: true}
	}
	a := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){mid}}
	b := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){ok("never")}}
	c := clientFor(p, map[string]*scripted{"a": a, "b": b})
	var got string
	_, _, err := c.Stream(context.Background(), llm.Request{}, func(d llm.Delta) error { got += d.Text; return nil })
	if err == nil || got != "par" {
		t.Fatalf("err=%v got=%q", err, got)
	}
	if b.calls != 0 {
		t.Fatal("switched member after output started")
	}
}

func TestClientHoldsNonMeaningfulDeltas(t *testing.T) {
	ms := members("a", "b")
	p := New(Config{Members: ms, RetryBudget: 1}, NewHealth(newClock().Now), nil)
	emptyThenFail := func(on func(llm.Delta) error, _ string) (llm.Message, error) {
		_ = on(llm.Delta{Done: true})
		return llm.Message{}, &llm.Error{Kind: llm.KindEmpty, Message: "empty"}
	}
	a := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){emptyThenFail}}
	b := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){ok("x")}}
	c := clientFor(p, map[string]*scripted{"a": a, "b": b})
	dones := 0
	_, _, err := c.Stream(context.Background(), llm.Request{}, func(d llm.Delta) error {
		if d.Done {
			dones++
		}
		return nil
	})
	if err != nil || dones != 0 {
		t.Fatalf("err=%v dones=%d (the empty attempt's Done must not reach the caller)", err, dones)
	}
}

func TestClientRetryBudgetAndRateLimited(t *testing.T) {
	ms := members("a", "b", "c")
	h := NewHealth(newClock().Now)
	p := New(Config{Members: ms, RetryBudget: 1}, h, nil)
	f := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){failBefore(503)}}
	c := clientFor(p, map[string]*scripted{"a": f, "b": f, "c": f})
	_, _, err := c.Stream(context.Background(), llm.Request{}, func(llm.Delta) error { return nil })
	if err == nil || f.calls != 2 {
		t.Fatalf("calls=%d err=%v (budget 1 => 2 attempts)", f.calls, err)
	}
	// All members cooling for a long time: rate_limited, no calls.
	p2 := New(Config{Members: members("a")}, h, nil)
	h.Report(Deployment{SecretID: "a", Model: "m-a"}, Outcome{Status: 429, RetryAfter: 5 * time.Minute}, time.Minute, 3)
	g := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){ok("x")}}
	c2 := clientFor(p2, map[string]*scripted{"a": g})
	_, _, err = c2.Stream(context.Background(), llm.Request{}, func(llm.Delta) error { return nil })
	var le *llm.Error
	if !errors.As(err, &le) || le.Status != 429 || g.calls != 0 {
		t.Fatalf("err=%v calls=%d", err, g.calls)
	}
}

func TestClientWaitsBrieflyForCooldown(t *testing.T) {
	clk := newClock()
	h := NewHealth(clk.Now)
	ms := members("a")
	p := New(Config{Members: ms}, h, nil)
	h.Report(ms[0].Deployment, Outcome{Status: 429, RetryAfter: time.Second}, time.Minute, 3)
	g := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){ok("x")}}
	c := clientFor(p, map[string]*scripted{"a": g})
	slept := time.Duration(0)
	c.Sleep = func(_ context.Context, d time.Duration) error { slept += d; clk.Add(d); return nil }
	if _, _, err := c.Stream(context.Background(), llm.Request{}, func(llm.Delta) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if slept != time.Second || g.calls != 1 {
		t.Fatalf("slept=%v calls=%d", slept, g.calls)
	}
}

func TestClientCanceledNotReported(t *testing.T) {
	ms := members("a", "b")
	h := NewHealth(newClock().Now)
	p := New(Config{Members: ms, RetryBudget: 2, AllowedFails: 1}, h, nil)
	ctx, cancel := context.WithCancel(context.Background())
	a := &scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){
		func(func(llm.Delta) error, string) (llm.Message, error) {
			cancel()
			return llm.Message{}, context.Canceled
		},
	}}
	c := clientFor(p, map[string]*scripted{"a": a, "b": a})
	_, _, err := c.Stream(ctx, llm.Request{}, func(llm.Delta) error { return nil })
	if !errors.Is(err, context.Canceled) || h.Cooling(ms[0].Deployment) || a.calls != 1 {
		t.Fatalf("err=%v calls=%d", err, a.calls)
	}
}

// ---- concurrency (run with -race) ----

func TestConcurrentWeightedAndLeastBusy(t *testing.T) {
	for _, strat := range []string{contracts.PoolWeighted, contracts.PoolLeastBusy, contracts.PoolLatency, contracts.PoolPriority} {
		t.Run(strat, func(t *testing.T) {
			h := NewHealth(nil)
			ms := members("a", "b", "c")
			ms[0].Weight = 3
			p := New(Config{Strategy: strat, Members: ms}, h, nil)
			var wg sync.WaitGroup
			var mu sync.Mutex
			counts := map[string]int{}
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := 0; i < 200; i++ {
						m, _, ok := p.Pick(nil)
						if !ok {
							t.Error("no member")
							return
						}
						end := h.Begin(m.Deployment)
						p.Report(m.Deployment, Outcome{Latency: time.Millisecond, Tokens: 1})
						end()
						mu.Lock()
						counts[m.SecretID]++
						mu.Unlock()
						_ = h.Snapshot(m.Deployment)
					}
				}()
			}
			wg.Wait()
			total := 0
			for _, n := range counts {
				total += n
			}
			if total != 1600 {
				t.Fatalf("total = %d", total)
			}
			if strat == contracts.PoolWeighted {
				// weights 3:1:1 over 1600 picks, exact for smooth WRR
				if counts["a"] != 960 || counts["b"] != 320 || counts["c"] != 320 {
					t.Fatalf("weighted counts = %v", counts)
				}
			}
		})
	}
}

func TestTrackedReportsAndFromContract(t *testing.T) {
	h := NewHealth(newClock().Now)
	d := Deployment{SecretID: "a", Model: "m"}
	c := Track(&scripted{steps: []func(func(llm.Delta) error, string) (llm.Message, error){failBefore(500)}}, h, d)
	for i := 0; i < 3; i++ {
		_, _, _ = c.Stream(context.Background(), llm.Request{}, func(llm.Delta) error { return nil })
	}
	if !h.Cooling(d) {
		t.Fatal("three failures should cool the tracked deployment")
	}
	rpm := 10
	cfg := FromContract(contracts.Pool{Alias: "x", Strategy: "weighted", CooldownS: 5, Members: []contracts.PoolMember{{SecretID: "s", Model: "m", Weight: 2, Enabled: true, RPMLimit: &rpm}}})
	if cfg.Cooldown != 5*time.Second || cfg.Members[0].RPM != 10 || cfg.Members[0].Weight != 2 {
		t.Fatalf("cfg = %+v", cfg)
	}
}
