package updates

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/linkhub"
)

func in(now int64, nodes ...rolloutNode) rolloutIn {
	return rolloutIn{ReleaseID: "2.0__1.0", AgentVer: "2.0", LinkVer: "1.0", Now: now, Nodes: nodes, CanaryWant: 1}
}

func nd(id, agent string) rolloutNode {
	return rolloutNode{ID: id, Online: true, Agent: agent, Link: "1.0"}
}

func TestStateNewReleaseStartsInCanaryAndPicksFirstHealthy(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	st.advance(in(100, nd("b", "1.0"), nd("a", "1.0"), nd("c", "1.0")))
	if st.Phase != PhaseCanary || len(st.Canaries) != 1 || st.Canaries[0] != "a" {
		t.Fatalf("state = %+v", st)
	}
	for _, id := range []string{"b", "c"} {
		if st.allows(id) {
			t.Fatalf("%s must wait", id)
		}
	}
	if !st.allows("a") {
		t.Fatal("canary must be allowed")
	}
}

func TestStateSoakThenOpen(t *testing.T) {
	st := &RolloutState{SoakSeconds: 600, AutoPickCanary: true}
	st.advance(in(0, nd("a", "1.0"), nd("b", "1.0")))
	if _, op := st.advance(in(100, nd("a", "2.0"), nd("b", "1.0"))); op || st.Healthy["a"] != 100 {
		t.Fatalf("opened=%v healthy=%v", op, st.Healthy)
	}
	if _, op := st.advance(in(699, nd("a", "2.0"), nd("b", "1.0"))); op || st.Phase != PhaseCanary {
		t.Fatal("opened before the soak ended")
	}
	if _, op := st.advance(in(700, nd("a", "2.0"), nd("b", "1.0"))); !op || st.Phase != PhaseOpen {
		t.Fatalf("not open after soak: %+v", st)
	}
	if !st.allows("b") {
		t.Fatal("everyone is allowed once open")
	}
}

func TestStateDefaultSoakIs60Minutes(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	st.advance(in(1000, nd("a", "2.0")))
	if _, op := st.advance(in(4599, nd("a", "2.0"))); op {
		t.Fatal("opened before 60 minutes")
	}
	if _, op := st.advance(in(4600, nd("a", "2.0"))); !op {
		t.Fatal("not open at 60 minutes")
	}
}

func TestStateCanaryFailurePauses(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	st.advance(in(0, nd("a", "1.0"), nd("b", "1.0")))
	a := nd("a", "1.0")
	a.FailedNew = true
	st.advance(in(10, a, nd("b", "1.0")))
	if st.Phase != PhasePaused || st.PausedReason == "" || st.allows("b") || st.allows("a") {
		t.Fatalf("state = %+v", st)
	}
	st.advance(in(100000, nd("a", "2.0"), nd("b", "1.0")))
	if st.Phase != PhasePaused {
		t.Fatal("paused release moved on by itself")
	}
}

func TestStateCanaryRollbackAfterHealthyPauses(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	st.advance(in(0, nd("a", "1.0")))
	st.advance(in(10, nd("a", "2.0")))
	st.advance(in(20, nd("a", "1.0"))) // runs the old version again
	if st.Phase != PhasePaused {
		t.Fatalf("phase = %s", st.Phase)
	}
}

func TestStateDisconnectRestartsSoak(t *testing.T) {
	st := &RolloutState{SoakSeconds: 100, AutoPickCanary: true}
	st.advance(in(0, nd("a", "2.0")))
	off := nd("a", "2.0")
	off.Online = false
	st.advance(in(50, off))
	if st.Healthy["a"] != 0 {
		t.Fatal("soak kept across a disconnect")
	}
	st.advance(in(60, nd("a", "2.0")))
	if _, op := st.advance(in(150, nd("a", "2.0"))); op {
		t.Fatal("soak must restart from the reconnect")
	}
	if _, op := st.advance(in(160, nd("a", "2.0"))); !op {
		t.Fatal("not open after the restarted soak")
	}
}

func TestStateAdminFlaggedCanariesAllMustSoak(t *testing.T) {
	st := &RolloutState{SoakSeconds: 10, CanaryNodes: []string{"x", "y"}}
	st.advance(in(0, nd("a", "1.0"), nd("x", "2.0"), nd("y", "1.0")))
	if st.allows("a") || !st.allows("x") || !st.allows("y") {
		t.Fatalf("canaries = %v", st.Canaries)
	}
	if _, op := st.advance(in(100, nd("a", "1.0"), nd("x", "2.0"), nd("y", "1.0"))); op {
		t.Fatal("opened while y has not updated")
	}
	st.advance(in(101, nd("x", "2.0"), nd("y", "2.0")))
	if _, op := st.advance(in(111, nd("x", "2.0"), nd("y", "2.0"))); !op {
		t.Fatal("not open once both soaked")
	}
}

func TestStateOfflineAutoCanaryIsReplaced(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	st.advance(in(0, nd("a", "1.0"), nd("b", "1.0")))
	a := nd("a", "1.0")
	a.Online = false
	st.advance(in(5, a, nd("b", "1.0")))
	if len(st.Canaries) != 1 || st.Canaries[0] != "b" {
		t.Fatalf("canaries = %v", st.Canaries)
	}
}

func TestStateAutoOffNodeIsNotPicked(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	a := nd("a", "1.0")
	a.AutoOff = true
	st.advance(in(0, a, nd("b", "1.0")))
	if len(st.Canaries) != 1 || st.Canaries[0] != "b" {
		t.Fatalf("canaries = %v", st.Canaries)
	}
}

func TestStatePinnedAndPreviouslyOpenedReleasesSkipCanary(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	i := in(0, nd("a", "1.0"))
	i.Pinned = true
	st.advance(i)
	if st.Phase != PhaseOpen || !st.allows("zzz") {
		t.Fatalf("pinned release must be open: %+v", st)
	}
	st.advance(rolloutIn{ReleaseID: "3.0__1.0", Now: 5, Nodes: []rolloutNode{nd("a", "1.0")}})
	if st.Phase != PhaseCanary {
		t.Fatal("new release must start in canary")
	}
	st.advance(i) // back to the pinned (already opened) release
	if st.Phase != PhaseOpen {
		t.Fatal("a release that opened before is not canaried again")
	}
}

func TestStateNoCanaryWhenNobodyOnline(t *testing.T) {
	st := &RolloutState{AutoPickCanary: true}
	st.advance(in(0))
	if _, op := st.advance(in(100000)); op || st.Phase != PhaseCanary {
		t.Fatal("must wait for a canary")
	}
}

// ---- scheduler integration ----

type memRollout struct {
	mu  sync.Mutex
	raw string
}

func (m *memRollout) GetUpdateRollout(context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.raw, nil
}

func (m *memRollout) SaveUpdateRollout(_ context.Context, s string) error {
	m.mu.Lock()
	m.raw = s
	m.mu.Unlock()
	return nil
}

type clk struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clk) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clk) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func rolloutRig(t *testing.T) (*rig, *clk, *memRollout) {
	r := newRig(t, MaxConcurrent)
	c := &clk{t: time.Unix(1_000_000, 0)}
	r.s.nowFn = c.now
	m := &memRollout{}
	r.s.SetRolloutStore(m)
	// The original policy (auto-picked canary, then everyone); wave tests set their own.
	r.s.rollout.AutoPickCanary, r.s.rollout.Waves = true, []int{100}
	return r, c, m
}

func hello(r *rig, id, agent string) {
	r.s.Hello("u", id, linkhub.HelloInfo{AgentVersion: agent, LinkVersion: "1.0"})
}

func TestSchedulerCanaryFirstThenEveryone(t *testing.T) {
	r, c, m := rolloutRig(t)
	for _, id := range []string{"n1", "n2", "n3"} {
		hello(r, id, "1.0")
	}
	if len(r.l.frames()) != 1 || r.l.last("n1") == nil {
		t.Fatalf("only the canary n1 may update: %d frames", len(r.l.frames()))
	}
	r.l.last("n1").done(ack(true), nil)
	hello(r, "n1", "2.0")
	c.add(59 * time.Minute)
	r.s.RolloutTick()
	if len(r.l.frames()) != 1 {
		t.Fatal("others must wait for the soak")
	}
	c.add(2 * time.Minute)
	r.s.RolloutTick()
	if r.l.last("n2") == nil || r.l.last("n3") == nil {
		t.Fatalf("everyone updates after the soak: %d frames", len(r.l.frames()))
	}
	if v := r.s.Rollout(); v.Phase != PhaseOpen {
		t.Fatalf("view = %+v", v)
	}
	if m.raw == "" {
		t.Fatal("state not persisted")
	}
}

func TestSchedulerCanaryFailurePausesThenResumeAndSkip(t *testing.T) {
	r, _, _ := rolloutRig(t)
	hello(r, "n1", "1.0")
	hello(r, "n2", "1.0")
	r.l.last("n1").done(linkhub.Ack{OK: false}, nil) // update failed
	hello(r, "n1", "1.0")
	v := r.s.Rollout()
	if v.Phase != PhasePaused || v.PausedReason == "" {
		t.Fatalf("view = %+v", v)
	}
	if r.l.last("n2") != nil {
		t.Fatal("n2 must not update while paused")
	}
	before := len(r.l.frames())
	if err := r.s.ResumeRollout(); err != nil {
		t.Fatal(err)
	}
	if v := r.s.Rollout(); v.Phase != PhaseCanary || len(r.l.frames()) != before+1 {
		t.Fatalf("view = %+v frames=%d", v, len(r.l.frames()))
	}
	r.l.last("n1").done(linkhub.Ack{OK: false}, nil)
	r.s.CheckAll()
	if r.s.Rollout().Phase != PhasePaused {
		t.Fatal("expected paused again")
	}
	if err := r.s.SkipRollout(); err != nil {
		t.Fatal(err)
	}
	if r.l.last("n2") == nil {
		t.Fatal("skip must release the update to n2")
	}
	if r.s.ResumeRollout() != ErrNotPaused {
		t.Fatal("resume of an open release")
	}
}

func TestSchedulerAdminCanaryAndBusyStillDefers(t *testing.T) {
	r, _, _ := rolloutRig(t)
	busy := map[string]bool{"n2": true}
	r.s.SetBusy(BusyFunc(func(id string) bool { return busy[id] }))
	if err := r.s.ConfigureRollout(60, []string{"n2"}); err != nil {
		t.Fatal(err)
	}
	hello(r, "n1", "1.0")
	hello(r, "n2", "1.0")
	if len(r.l.frames()) != 0 {
		t.Fatal("n1 is not a canary and n2 is busy: no update may start")
	}
	busy["n2"] = false
	r.s.Kick()
	if r.l.last("n2") == nil || r.l.last("n1") != nil {
		t.Fatal("the flagged canary updates once idle")
	}
	if v := r.s.Rollout(); v.SoakSeconds != 60 {
		t.Fatalf("soak = %d", v.SoakSeconds)
	}
}

func TestSchedulerStateSurvivesRestart(t *testing.T) {
	r, _, m := rolloutRig(t)
	hello(r, "n1", "1.0")
	r.l.last("n1").done(linkhub.Ack{OK: false}, nil)
	r.s.CheckAll()
	if r.s.Rollout().Phase != PhasePaused {
		t.Fatal("setup")
	}
	r2 := newRig(t, MaxConcurrent)
	r2.s.SetRolloutStore(m)
	if v := r2.s.Rollout(); v.Phase != PhasePaused || v.ReleaseID != "2.0__1.0" {
		t.Fatalf("restored view = %+v", v)
	}
}

func TestSchedulerManualRequestBypassesGate(t *testing.T) {
	r, _, _ := rolloutRig(t)
	hello(r, "n1", "1.0")
	hello(r, "n2", "1.0")
	if _, err := r.s.Request("u", "n2", ComponentAgent, ""); err != nil || r.l.last("n2") == nil {
		t.Fatalf("manual update must start: %v", err)
	}
}

// A deleted canary that paused the release (or that is still flagged) must not hold it: forgetting
// it lifts the pause it alone caused and drops it from every set.
func TestSchedulerForgetNodeLiftsItsPause(t *testing.T) {
	r, _, _ := rolloutRig(t)
	if err := r.s.ConfigureRollout(60, []string{"n1", "n2"}); err != nil {
		t.Fatal(err)
	}
	hello(r, "n1", "1.0")
	hello(r, "n2", "1.0")
	r.l.last("n1").done(linkhub.Ack{OK: false}, nil) // n1's update failed: paused
	hello(r, "n1", "1.0")
	if v := r.s.Rollout(); v.Phase != PhasePaused {
		t.Fatalf("view = %+v", v)
	}
	r.s.ForgetNode("n1")
	v := r.s.Rollout()
	if v.Phase != PhaseCanary || v.PausedReason != "" || contains(v.CanaryNodes, "n1") || contains(v.Canaries, "n1") || contains(v.FailedNodes, "n1") {
		t.Fatalf("after forget: %+v", v)
	}
	r.s.ForgetNode("n1") // again: nothing to do
	r.s.ForgetNode("nope")
}
