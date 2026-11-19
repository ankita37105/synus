package updates

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ---- safer policy: no random canary, waves, soak health ----

func nodes(n int, agent string) []rolloutNode {
	out := []rolloutNode{}
	for i := 0; i < n; i++ {
		out = append(out, nd(fmt.Sprintf("n%02d", i), agent))
	}
	return out
}

// onNewAllowed reports every allowed node on the new version (a perfect update).
func onNewAllowed(st *RolloutState, ns []rolloutNode) []rolloutNode {
	out := append([]rolloutNode(nil), ns...)
	for i := range out {
		if st.allows(out[i].ID) {
			out[i].Agent = "2.0"
		}
	}
	return out
}

func allowedCount(st *RolloutState, ns []rolloutNode) int {
	c := 0
	for _, n := range ns {
		if st.allows(n.ID) {
			c++
		}
	}
	return c
}

func TestStateNoFlaggedCanaryWaitsForAdmin(t *testing.T) {
	st := &RolloutState{}
	ns := nodes(5, "1.0")
	for _, now := range []int64{0, 100000, 1000000} {
		st.advance(in(now, ns...))
	}
	if st.Phase != PhaseCanary || len(st.Canaries) != 0 || allowedCount(st, ns) != 0 {
		t.Fatalf("no customer server may be picked: %+v", st)
	}
	// An old state with a picked canary loses it once auto-pick is off.
	old := &RolloutState{ReleaseID: "2.0__1.0", Phase: PhaseCanary, Canaries: []string{"n00"}}
	old.advance(in(10, ns...))
	if len(old.Canaries) != 0 || old.allows("n00") {
		t.Fatalf("picked canary kept: %v", old.Canaries)
	}
	// Explicit opt-in restores the pick.
	st.AutoPickCanary = true
	st.advance(in(5, ns...))
	if len(st.Canaries) != 1 || st.Canaries[0] != "n00" {
		t.Fatalf("auto-pick: %v", st.Canaries)
	}
}

func TestStateWavesDefault10_50_100(t *testing.T) {
	st := &RolloutState{CanaryNodes: []string{"n00"}}
	ns := nodes(20, "1.0")
	soak := int64(DefaultSoakSeconds)
	now := int64(1000)
	st.advance(in(now, ns...))
	ns = onNewAllowed(st, ns)
	st.advance(in(now, ns...))
	now += soak
	if _, op := st.advance(in(now, ns...)); !op || st.Phase != PhaseWave || st.Wave != 0 {
		t.Fatalf("canary soaked: want wave 0: %+v", st)
	}
	if c := allowedCount(st, ns); c != 2 { // 10% of 20
		t.Fatalf("wave 0 allows %d", c)
	}
	// The soak of a wave starts when its servers update.
	now += 2 * soak
	if _, op := st.advance(in(now, ns...)); op {
		t.Fatal("wave advanced before any of its servers updated")
	}
	ns = onNewAllowed(st, ns)
	st.advance(in(now, ns...))
	if _, op := st.advance(in(now+soak-1, ns...)); op {
		t.Fatal("wave advanced before the soak")
	}
	now += soak
	if _, op := st.advance(in(now, ns...)); !op || st.Wave != 1 || allowedCount(st, ns) != 10 {
		t.Fatalf("wave 1: wave=%d allowed=%d", st.Wave, allowedCount(st, ns))
	}
	ns = onNewAllowed(st, ns)
	st.advance(in(now, ns...))
	now += soak
	if _, op := st.advance(in(now, ns...)); !op || st.Phase != PhaseOpen || !contains(st.Done, "2.0__1.0") {
		t.Fatalf("not open after the last wave: %+v", st.Phase)
	}
}

func TestStateWaveMembershipIsStableAndGrows(t *testing.T) {
	st := &RolloutState{CanaryNodes: []string{"n00"}, SoakSeconds: 10}
	ns := nodes(10, "1.0")
	st.advance(in(1, ns...))
	ns = onNewAllowed(st, ns)
	st.advance(in(1, ns...))
	st.advance(in(11, ns...))
	first := append([]string(nil), st.WaveNodes...)
	if len(first) == 0 {
		t.Fatalf("no wave: %+v", st)
	}
	ns = onNewAllowed(st, ns)
	st.advance(in(11, ns...))
	st.advance(in(21, ns...))
	for _, id := range first {
		if !contains(st.WaveNodes, id) && st.Phase != PhaseOpen {
			t.Fatalf("%s dropped out of the waves", id)
		}
	}
	if st.Phase == PhaseWave && len(st.WaveNodes) <= len(first) {
		t.Fatal("waves did not grow")
	}
}

func TestStateSmallFleetSkipsEmptyWaves(t *testing.T) {
	st := &RolloutState{CanaryNodes: []string{"a"}, SoakSeconds: 10}
	st.advance(in(1, nd("a", "2.0"), nd("b", "1.0")))
	// 10% of 2 = 1 (the canary): nothing new; 50% = 1: nothing new; then everyone.
	if _, op := st.advance(in(11, nd("a", "2.0"), nd("b", "1.0"))); !op || st.Phase != PhaseOpen {
		t.Fatalf("phase = %s", st.Phase)
	}
	only := &RolloutState{CanaryNodes: []string{"a"}, SoakSeconds: 10, Waves: []int{100}}
	four := []rolloutNode{nd("a", "2.0"), nd("b", "1.0"), nd("c", "1.0"), nd("d", "1.0")}
	only.advance(in(1, four...))
	if only.advance(in(11, four...)); only.Phase != PhaseOpen {
		t.Fatal("waves [100] = canary then everyone")
	}
}

func waveRig(t *testing.T, n int, threshold float64) (*RolloutState, []rolloutNode, int64) {
	t.Helper()
	st := &RolloutState{CanaryNodes: []string{"n00"}, SoakSeconds: 10, ErrorThreshold: threshold, Waves: []int{50, 100}}
	ns := nodes(n, "1.0")
	st.advance(in(1, ns...))
	ns = onNewAllowed(st, ns)
	st.advance(in(1, ns...))
	st.advance(in(11, ns...))
	if st.Phase != PhaseWave {
		t.Fatalf("setup: %s", st.Phase)
	}
	return st, ns, 11
}

func TestStateWaveFailuresUnderThresholdKeepGoing(t *testing.T) {
	st, ns, now := waveRig(t, 20, 0.2) // 10 servers allowed: 2 failures tolerated
	ns = onNewAllowed(st, ns)
	failed := 0
	for i := range ns {
		if st.allows(ns[i].ID) && ns[i].ID != "n00" && failed < 2 {
			ns[i].Agent, ns[i].FailedNew = "1.0", true
			failed++
		}
	}
	st.advance(in(now, ns...))
	if st.Phase != PhaseWave || len(st.FailedNodes) != 2 {
		t.Fatalf("phase=%s failed=%v", st.Phase, st.FailedNodes)
	}
	if st.advance(in(now+10, ns...)); st.Phase != PhaseOpen {
		t.Fatalf("phase = %s %q", st.Phase, st.PausedReason)
	}
}

func TestStateWaveFailuresOverThresholdPause(t *testing.T) {
	st, ns, now := waveRig(t, 20, 0.1) // 10 servers allowed: 1 failure tolerated
	ns = onNewAllowed(st, ns)
	st.advance(in(now, ns...))
	failed := 0
	for i := range ns {
		if st.allows(ns[i].ID) && ns[i].ID != "n00" && failed < 2 {
			ns[i].FailedNew = true
			failed++
		}
	}
	st.advance(in(now+1, ns...))
	if st.Phase != PhasePaused || st.PausedPhase != PhaseWave || st.PausedReason == "" {
		t.Fatalf("state = %s %q", st.Phase, st.PausedReason)
	}
	if allowedCount(st, ns) != 0 {
		t.Fatal("nobody updates while paused")
	}
	if st.advance(in(now+100000, ns...)); st.Phase != PhasePaused {
		t.Fatal("a paused wave moved on by itself")
	}
}

func TestStateWaveRollbackAfterHealthyCounts(t *testing.T) {
	st, ns, now := waveRig(t, 4, 1) // count threshold: 1 tolerated
	ns = onNewAllowed(st, ns)
	st.advance(in(now, ns...))
	back := 0
	for i := range ns {
		if st.allows(ns[i].ID) && back < 2 {
			ns[i].Agent = "1.0" // runs the old version again
			back++
		}
	}
	st.advance(in(now+1, ns...))
	if st.Phase != PhasePaused {
		t.Fatalf("2 rollbacks with threshold 1: phase %s failed=%v", st.Phase, st.FailedNodes)
	}
}

func TestStateNodeErrorsCount(t *testing.T) {
	st, ns, now := waveRig(t, 4, 0.01) // any failing server pauses
	ns = onNewAllowed(st, ns)
	st.advance(in(now, ns...))
	var id string
	for _, n := range ns {
		if st.allows(n.ID) && n.ID != "n00" {
			id = n.ID
		}
	}
	st.NodeErrors = map[string]int{id: NodeErrorLimit - 1}
	if st.advance(in(now+1, ns...)); st.Phase != PhaseWave {
		t.Fatal("paused below the error limit")
	}
	st.NodeErrors[id] = NodeErrorLimit
	if st.advance(in(now+2, ns...)); st.Phase != PhasePaused {
		t.Fatal("node errors must count")
	}
}

func TestStateOldJSONLoads(t *testing.T) {
	raw := `{"soak_seconds":900,"canary_nodes":["x"],"release_id":"2.0__1.0","phase":"canary","canaries":["x"],"healthy":{},"done":[]}`
	st := &RolloutState{}
	if err := json.Unmarshal([]byte(raw), st); err != nil {
		t.Fatal(err)
	}
	if st.soak() != 900*time.Second || len(st.waves()) != 3 || st.threshold() != DefaultErrorThreshold {
		t.Fatalf("defaults: %+v", st)
	}
	b, _ := json.Marshal(&RolloutState{})
	for _, k := range []string{"waves", "wave_index", "auto_pick_canary", "failed_nodes"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Fatalf("empty optional field %s written: %s", k, b)
		}
	}
}

func TestNormWaves(t *testing.T) {
	if got := normWaves([]int{50, 10, 0, 50, 70}); fmt.Sprint(got) != "[50 70 100]" {
		t.Fatalf("got %v", got)
	}
	if normWaves(nil) != nil {
		t.Fatal("nil")
	}
}

func TestSchedulerWavesAndNoteNodeError(t *testing.T) {
	r, c, _ := rolloutRig(t)
	r.s.rollout.AutoPickCanary, r.s.rollout.Waves = false, nil
	if err := r.s.ConfigureRollout(60, []string{"n0"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		hello(r, fmt.Sprintf("n%d", i), "1.0")
	}
	if len(r.l.frames()) != 1 || r.l.last("n0") == nil {
		t.Fatalf("only the flagged canary: %d frames", len(r.l.frames()))
	}
	r.l.last("n0").done(ack(true), nil)
	hello(r, "n0", "2.0")
	c.add(61 * time.Second)
	r.s.RolloutTick()
	v := r.s.Rollout()
	// 10% of 10 = the canary only, so the first wave that adds servers is 50%.
	if v.Phase != PhaseWave || v.Wave == nil || *v.Wave != 1 || v.WaveNodes != 4 {
		t.Fatalf("view = %+v", v)
	}
	var waveNode string
	for _, f := range r.l.frames() {
		if f.nodeID != "n0" {
			waveNode = f.nodeID
		}
	}
	if waveNode == "" || len(r.l.frames()) != 5 {
		t.Fatalf("wave servers must get the update: %d frames", len(r.l.frames()))
	}
	r.l.last(waveNode).done(ack(true), nil)
	hello(r, waveNode, "2.0")
	r.s.NoteNodeError("n9") // not allowed / not on the new version: ignored
	for i := 0; i < NodeErrorLimit; i++ {
		r.s.NoteNodeError(waveNode)
	}
	v = r.s.Rollout()
	if v.Phase != PhasePaused || v.PausedPhase != PhaseWave || v.Failures["2.0__1.0"] != 1 || v.Wave == nil {
		t.Fatalf("view = %+v", v)
	}
	if err := r.s.ResumeRollout(); err != nil {
		t.Fatal(err)
	}
	if v := r.s.Rollout(); v.Phase != PhaseWave || len(v.FailedNodes) != 0 {
		t.Fatalf("resume must restart the wave: %+v", v)
	}
}

func TestSchedulerPolicyConfig(t *testing.T) {
	r, _, _ := rolloutRig(t)
	off, th, w := false, 2.0, []int{25, 100}
	if err := r.s.ConfigureRolloutPolicy(RolloutPolicy{AutoPickCanary: &off, ErrorThreshold: &th, Waves: &w}); err != nil {
		t.Fatal(err)
	}
	v := r.s.Rollout()
	if v.AutoPickCanary || v.ErrorThreshold != 2 || fmt.Sprint(v.Waves) != "[25 100]" || v.SoakMinutes != 60 {
		t.Fatalf("view = %+v", v)
	}
	hello(r, "n1", "1.0")
	if v := r.s.Rollout(); !v.WaitingForCanary || len(r.l.frames()) != 0 {
		t.Fatalf("must wait for the admin: %+v", v)
	}
	bad := []int{0}
	if r.s.ConfigureRolloutPolicy(RolloutPolicy{Waves: &bad}) != ErrBadRollout {
		t.Fatal("wave 0 accepted")
	}
	neg := -1.0
	if r.s.ConfigureRolloutPolicy(RolloutPolicy{ErrorThreshold: &neg}) != ErrBadRollout {
		t.Fatal("negative threshold accepted")
	}
	// The old two-argument call keeps the other settings.
	if err := r.s.ConfigureRollout(0, []string{"n1"}); err != nil {
		t.Fatal(err)
	}
	if v := r.s.Rollout(); fmt.Sprint(v.Waves) != "[25 100]" || v.ErrorThreshold != 2 || len(r.l.frames()) != 1 {
		t.Fatalf("view = %+v frames=%d", v, len(r.l.frames()))
	}
}
