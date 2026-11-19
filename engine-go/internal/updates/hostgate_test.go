package updates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

type hostFrame struct {
	nodeID, typ string
	data        any
	timeout     time.Duration
	done        func(linkhub.Ack, error)
}

// hostLink records every frame (fakeLink only accepts update frames).
type hostLink struct {
	mu     sync.Mutex
	frames []*hostFrame
}

func (l *hostLink) IsOnline(string) bool { return true }
func (l *hostLink) RequestAsync(nodeID, typ string, data any, timeout time.Duration, done func(linkhub.Ack, error)) error {
	l.mu.Lock()
	l.frames = append(l.frames, &hostFrame{nodeID, typ, data, timeout, done})
	l.mu.Unlock()
	return nil
}
func (l *hostLink) EmitNodeStatus(context.Context, string, string, string, string) {}

// take returns and forgets the host_update frames sent so far.
func (l *hostLink) take() (holds, grants []*hostFrame) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, f := range l.frames {
		if f.typ != FrameHostUpdate {
			continue
		}
		if f.data.(HostUpdateData).Allowed {
			grants = append(grants, f)
		} else {
			holds = append(holds, f)
		}
	}
	l.frames = nil
	return holds, grants
}

func shaOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

type hostRig struct {
	s      *Scheduler
	l      *hostLink
	script string
	auto   bool
	rel    Release
	mu     sync.Mutex
}

func newHostRig(t *testing.T, max int) *hostRig {
	r := &hostRig{l: &hostLink{}, script: "install-v2", auto: true, rel: release("2.0", "1.0")}
	r.s = New(Config{Link: r.l, Store: &fakeStore{status: map[string]string{}}, Max: max,
		Release: func() (Release, error) { r.mu.Lock(); defer r.mu.Unlock(); return r.rel, nil }})
	r.s.SetAutoUpdate(AutoUpdateFunc(func(context.Context, string) (bool, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.auto, nil
	}))
	r.s.SetHostScript(func() ([]byte, error) { r.mu.Lock(); defer r.mu.Unlock(); return []byte(r.script), nil })
	return r
}

func (r *hostRig) hello(nodeID, hostSHA string, gate bool) {
	info := linkhub.HelloInfo{AgentVersion: "2.0", LinkVersion: "1.0", Arch: "amd64", Protocol: 2, HostSHA: hostSHA,
		Caps: []string{wire.CapReattach}}
	if gate {
		info.Caps = append(info.Caps, CapHostUpdateGate)
	}
	r.s.Hello("u1", nodeID, info)
}

func hostAckF(t *testing.T, f *hostFrame, ok bool, code string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"ok": ok, "code": code, "sha256": f.data.(HostUpdateData).SHA256})
	f.done(linkhub.Ack{RefID: "x", OK: ok, Raw: raw}, nil)
}

func TestHostGateOldLinkUntouched(t *testing.T) {
	r := newHostRig(t, 5)
	r.hello("n1", shaOf("install-v1"), false)
	if h, g := r.l.take(); len(h)+len(g) != 0 {
		t.Fatalf("an old link must not get host_update frames: %d %d", len(h), len(g))
	}
}

func TestHostGateHoldOncePerHello(t *testing.T) {
	r := newHostRig(t, 5)
	r.hello("n1", shaOf("install-v2"), true)
	h, g := r.l.take()
	if len(h) != 1 || len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldUpToDate {
		t.Fatalf("holds %d grants %d", len(h), len(g))
	}
	r.s.CheckAll()
	if h, _ := r.l.take(); len(h) != 0 {
		t.Fatal("hold repeated without a new hello")
	}
	r.hello("n1", shaOf("install-v2"), true)
	if h, _ := r.l.take(); len(h) != 1 {
		t.Fatal("a new hello must get the hold again")
	}
}

func TestHostGateGrantUsesSlots(t *testing.T) {
	r := newHostRig(t, 2)
	want := shaOf("install-v2")
	for _, id := range []string{"n1", "n2", "n3"} {
		r.hello(id, shaOf("install-v1"), true)
	}
	h, g := r.l.take()
	// A new installer goes to one server first (installer canary).
	if len(h) != 3 || len(g) != 1 || r.s.Active() != 1 || r.s.Queued() != 0 {
		t.Fatalf("holds %d grants %d active %d queued %d", len(h), len(g), r.s.Active(), r.s.Queued())
	}
	if h[0].data.(HostUpdateData).Reason != HostHoldQueued || h[1].data.(HostUpdateData).Reason != HostHoldCanary ||
		g[0].data.(HostUpdateData).SHA256 != want || g[0].timeout != HostTimeout {
		t.Fatalf("frames: %+v %+v %+v", h[0].data, h[1].data, g[0].data)
	}
	hostAckF(t, g[0], true, "")
	r.s.CheckAll()
	_, g2 := r.l.take()
	if len(g2) != 2 || r.s.Active() != 2 {
		t.Fatalf("after the canary succeeded both slots are used: %d", len(g2))
	}
	r.s.CheckAll()
	if _, g3 := r.l.take(); len(g3) != 0 {
		t.Fatal("no grant beyond the slots / to an applied node")
	}
	// The installer restarted the link (connection lost): its next hello decides.
	g2[1].done(linkhub.Ack{}, linkhub.ErrOffline)
	r.hello(g2[1].nodeID, shaOf("install-v1"), true)
	if _, g4 := r.l.take(); len(g4) != 1 {
		t.Fatal("a lost update with an old host_sha is granted again")
	}
}

func TestHostGateCanaryFailureHaltsFleet(t *testing.T) {
	r := newHostRig(t, 5)
	for _, id := range []string{"n1", "n2", "n3"} {
		r.hello(id, shaOf("install-v1"), true)
	}
	_, g := r.l.take()
	if len(g) != 1 {
		t.Fatalf("one canary grant: %d", len(g))
	}
	hostAckF(t, g[0], false, CodeHostFailed)
	r.hello("n2", shaOf("install-v1"), true)
	h, g := r.l.take()
	if len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldHalted {
		t.Fatalf("a failed canary must stop the installer fleet-wide: %d %+v", len(g), h)
	}
	// A new installer starts over (one server first).
	r.mu.Lock()
	r.script = "install-v3"
	r.mu.Unlock()
	r.s.host.cmu.Lock()
	r.s.host.wantAt = time.Time{}
	r.s.host.cmu.Unlock()
	r.s.CheckAll()
	if _, g = r.l.take(); len(g) != 1 {
		t.Fatalf("new installer: one grant, got %d", len(g))
	}
}

func TestHostGateLostThenBackoffIsFailure(t *testing.T) {
	r := newHostRig(t, 5)
	r.hello("n1", shaOf("install-v1"), true)
	r.hello("n2", shaOf("install-v1"), true)
	_, g := r.l.take()
	if len(g) != 1 || g[0].nodeID != "n1" {
		t.Fatalf("grants %d", len(g))
	}
	g[0].done(linkhub.Ack{}, linkhub.ErrOffline) // the installer restarted the link
	r.hello("n2", shaOf("install-v1"), true)
	if _, g2 := r.l.take(); len(g2) != 0 {
		t.Fatal("while the canary's result is unknown nobody else is granted")
	}
	r.hello("n1", shaOf("install-v1"), true) // still the old installer
	_, g = r.l.take()
	if len(g) != 1 {
		t.Fatalf("regrant: %d", len(g))
	}
	hostAckF(t, g[0], false, CodeHostBackoff) // the link backs off: that run failed
	r.hello("n2", shaOf("install-v1"), true)
	h, g := r.l.take()
	if len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldHalted {
		t.Fatalf("lost + backoff counts as a failure: %d %+v", len(g), h)
	}
}

func TestHostGateLostThenNewSHAConfirms(t *testing.T) {
	r := newHostRig(t, 5)
	r.hello("n1", shaOf("install-v1"), true)
	r.hello("n2", shaOf("install-v1"), true)
	_, g := r.l.take()
	g[0].done(linkhub.Ack{}, linkhub.ErrOffline)
	r.hello("n1", shaOf("install-v2"), true) // reconnected on the new installer
	r.s.CheckAll()
	if _, g = r.l.take(); len(g) != 1 || g[0].nodeID != "n2" {
		t.Fatalf("confirmed by hello: n2 is granted next, got %d", len(g))
	}
}

func TestHostGateFlaggedCanaryFirst(t *testing.T) {
	r := newHostRig(t, 5)
	rid := ReleaseID(r.rel.Manifest)
	r.s.mu.Lock()
	r.s.rollout = &RolloutState{Phase: PhaseOpen, ReleaseID: rid, Done: []string{rid}, CanaryNodes: []string{"n2"}}
	r.s.mu.Unlock()
	r.hello("n2", "", true) // known, online, gate-capable, not on the new installer
	r.hello("n1", shaOf("install-v1"), true)
	h, g := r.l.take()
	if len(g) != 0 || h[1].data.(HostUpdateData).Reason != HostHoldCanary {
		t.Fatalf("n1 waits for the flagged canary: %d %+v", len(g), h)
	}
	r.hello("n2", shaOf("install-v1"), true)
	if _, g = r.l.take(); len(g) != 1 || g[0].nodeID != "n2" {
		t.Fatalf("the flagged canary is granted: %d", len(g))
	}
}

func TestHostGateFailureAndRetry(t *testing.T) {
	r := newHostRig(t, 5)
	r.hello("n1", shaOf("install-v1"), true)
	_, g := r.l.take()
	hostAckF(t, g[0], false, CodeHostFailed)
	r.hello("n1", shaOf("install-v1"), true)
	h, g := r.l.take()
	if len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldFailed {
		t.Fatalf("a failed installer must not be retried: %d", len(g))
	}
	r.mu.Lock()
	r.script = "install-v3"
	r.mu.Unlock()
	r.s.host.cmu.Lock()
	r.s.host.wantAt = time.Time{} // expire the cache
	r.s.host.cmu.Unlock()
	r.hello("n1", shaOf("install-v1"), true)
	_, g = r.l.take()
	if len(g) != 1 {
		t.Fatal("a newer installer is tried again")
	}
	hostAckF(t, g[0], false, "busy")
	r.hello("n1", shaOf("install-v1"), true)
	h, g = r.l.take()
	if len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldRetryLater {
		t.Fatalf("busy must wait before the next grant: %d", len(g))
	}
}

func TestHostGateHolds(t *testing.T) {
	r := newHostRig(t, 5)
	r.mu.Lock()
	r.auto = false
	r.mu.Unlock()
	r.hello("n1", shaOf("install-v1"), true)
	h, g := r.l.take()
	if len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldAutoOff {
		t.Fatalf("auto off: %d", len(g))
	}
	r.mu.Lock()
	r.auto = true
	r.rel.Pinned = true
	r.mu.Unlock()
	r.hello("n1", shaOf("install-v1"), true)
	h, g = r.l.take()
	if len(g) != 0 || h[0].data.(HostUpdateData).Reason != HostHoldPinned {
		t.Fatalf("pinned: %d", len(g))
	}
	r.hello("n2", "", true)
	if h, _ = r.l.take(); h[0].data.(HostUpdateData).Reason != HostHoldNoBaseline {
		t.Fatal("no baseline")
	}
	// Staged rollout: a node that is not a canary waits.
	r.s.mu.Lock()
	got := r.s.hostReasonLocked("n1", nodeInfo{HelloInfo: linkhub.HelloInfo{HostSHA: shaOf("install-v1")}}, shaOf("install-v2"), Release{}, true, true, true)
	r.s.mu.Unlock()
	if got != HostHoldRollout {
		t.Fatalf("rollout: %q", got)
	}
}

func TestHostGateOffWithoutScript(t *testing.T) {
	r := newHostRig(t, 5)
	r.s.SetHostScript(nil)
	r.hello("n1", shaOf("install-v1"), true)
	if h, g := r.l.take(); len(h)+len(g) != 0 {
		t.Fatal("no script: the hub must not gate")
	}
}
