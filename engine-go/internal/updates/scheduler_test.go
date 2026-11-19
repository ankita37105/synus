package updates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

type sent struct {
	nodeID  string
	data    wire.UpdateData
	timeout time.Duration
	done    func(linkhub.Ack, error)
}

type fakeLink struct {
	mu      sync.Mutex
	offline map[string]bool
	sent    []*sent
}

func (f *fakeLink) IsOnline(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.offline[id]
}

func (f *fakeLink) RequestAsync(nodeID, typ string, data any, timeout time.Duration, done func(linkhub.Ack, error)) error {
	if typ != wire.FrameUpdate {
		return fmt.Errorf("unexpected frame %q", typ)
	}
	if !f.IsOnline(nodeID) {
		return linkhub.ErrOffline
	}
	f.mu.Lock()
	f.sent = append(f.sent, &sent{nodeID: nodeID, data: data.(wire.UpdateData), timeout: timeout, done: done})
	f.mu.Unlock()
	return nil
}

func (f *fakeLink) EmitNodeStatus(context.Context, string, string, string, string) {}

func (f *fakeLink) frames() []*sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*sent(nil), f.sent...)
}

func (f *fakeLink) last(nodeID string) *sent {
	fr := f.frames()
	for i := len(fr) - 1; i >= 0; i-- {
		if fr[i].nodeID == nodeID {
			return fr[i]
		}
	}
	return nil
}

type fakeStore struct {
	mu     sync.Mutex
	status map[string]string
}

func (s *fakeStore) UpdateNode(_ context.Context, _, nodeID string, p contracts.NodePatch) (contracts.Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Status != nil {
		s.status[nodeID] = *p.Status
	}
	return contracts.Node{ID: nodeID}, nil
}

func (s *fakeStore) get(nodeID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status[nodeID]
}

type rig struct {
	t   *testing.T
	s   *Scheduler
	l   *fakeLink
	st  *fakeStore
	rel Release
	mu  sync.Mutex
}

func newRig(t *testing.T, max int) *rig {
	r := &rig{t: t, l: &fakeLink{offline: map[string]bool{}}, st: &fakeStore{status: map[string]string{}}}
	r.rel = release("2.0", "1.0")
	r.s = New(Config{Link: r.l, Store: r.st, Max: max, Release: func() (Release, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.rel, nil
	}})
	return r
}

func (r *rig) setRelease(rel Release) { r.mu.Lock(); r.rel = rel; r.mu.Unlock() }

func release(agentVer, linkVer string) Release {
	return Release{Manifest: Manifest{
		Agent: AgentRelease{Version: agentVer, File: "a.tgz", SHA256: "aa" + agentVer},
		Link: LinkRelease{
			Version:    linkVer,
			LinuxAmd64: &File{File: "l-amd64", SHA256: "a1" + linkVer},
			LinuxArm64: &File{File: "l-arm64", SHA256: "a2" + linkVer},
		},
	}}
}

func ack(ok bool) linkhub.Ack { return linkhub.Ack{OK: ok} }

func TestVersionComparison(t *testing.T) {
	r := newRig(t, 5)
	// Same versions: nothing to do.
	r.s.Hello("u", "same", linkhub.HelloInfo{AgentVersion: "2.0", LinkVersion: "1.0"})
	// Node does not report versions (old build): nothing to do.
	r.s.Hello("u", "silent", linkhub.HelloInfo{})
	if n := len(r.l.frames()); n != 0 {
		t.Fatalf("%d frames for current/silent nodes", n)
	}
	// Any difference, newer or older, is an update (the hub is the source of truth).
	r.s.Hello("u", "old", linkhub.HelloInfo{AgentVersion: "1.9", LinkVersion: "1.0"})
	fr := r.l.frames()
	if len(fr) != 1 || fr[0].data.Component != "agent" || fr[0].data.Version != "2.0" || fr[0].data.SHA256 != "aa2.0" {
		t.Fatalf("agent update = %+v", fr)
	}
	r.s.Hello("u", "newer", linkhub.HelloInfo{AgentVersion: "2.0", LinkVersion: "9.9", Arch: "arm64"})
	got := r.l.last("newer")
	if got == nil || got.data.Component != "link" || got.data.Version != "1.0" || got.data.SHA256 != "a21.0" ||
		got.data.SHA256ByPlatform["linux-amd64"] != "a11.0" || got.data.SHA256ByPlatform["linux-arm64"] != "a21.0" {
		t.Fatalf("link update = %+v", got)
	}
	if got.timeout != DefaultTimeout || DefaultTimeout != 75*time.Minute || DefaultTimeout < NodeAgentUpdateBudget+10*time.Minute {
		t.Fatalf("timeout = %v", got.timeout)
	}
	if r.st.get("old") != contracts.NodeStatusUpdating {
		t.Fatalf("status = %q", r.st.get("old"))
	}
	// Both components differ: one slot per node, the link update waits for the agent's.
	r.s.Hello("u", "both", linkhub.HelloInfo{AgentVersion: "1.0", LinkVersion: "0.1"})
	if c := countFor(r.l, "both"); c != 1 || r.l.last("both").data.Component != "agent" {
		t.Fatalf("both: %d frames", c)
	}
	r.l.last("both").done(ack(true), nil)
	if c := countFor(r.l, "both"); c != 2 || r.l.last("both").data.Component != "link" {
		t.Fatalf("link update must follow the agent's: %d frames", c)
	}
}

func countFor(l *fakeLink, id string) int {
	n := 0
	for _, f := range l.frames() {
		if f.nodeID == id {
			n++
		}
	}
	return n
}

func TestConcurrencyCap(t *testing.T) {
	r := newRig(t, MaxConcurrent)
	if MaxConcurrent != 5 {
		t.Fatalf("cap = %d", MaxConcurrent)
	}
	ids := []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8"}
	for _, id := range ids {
		r.s.Hello("u", id, linkhub.HelloInfo{AgentVersion: "1.0"})
	}
	if r.s.Active() != 5 || r.s.Queued() != 3 || len(r.l.frames()) != 5 {
		t.Fatalf("active=%d queued=%d frames=%d", r.s.Active(), r.s.Queued(), len(r.l.frames()))
	}
	// A duplicate hello of a running or queued node does not double-queue it.
	r.s.Hello("u", "n1", linkhub.HelloInfo{AgentVersion: "1.0"})
	r.s.Hello("u", "n8", linkhub.HelloInfo{AgentVersion: "1.0"})
	if r.s.Active() != 5 || r.s.Queued() != 3 {
		t.Fatalf("after duplicates: active=%d queued=%d", r.s.Active(), r.s.Queued())
	}
	// An ack starts the next queued node (FIFO).
	r.l.last("n1").done(ack(true), nil)
	if r.s.Active() != 5 || r.s.Queued() != 2 || r.l.last("n6") == nil || r.l.last("n7") != nil {
		t.Fatalf("after ack: active=%d queued=%d", r.s.Active(), r.s.Queued())
	}
	if r.st.get("n1") != contracts.NodeStatusOnline {
		t.Fatalf("n1 status = %q", r.st.get("n1"))
	}
	// A timeout (the link layer reports ErrTimeout after 20 minutes) also frees the slot.
	r.l.last("n2").done(linkhub.Ack{}, linkhub.ErrTimeout)
	if r.l.last("n7") == nil || r.s.Queued() != 1 {
		t.Fatalf("after timeout: queued=%d", r.s.Queued())
	}
	// A refused update frees the slot too.
	r.l.last("n3").done(ack(false), nil)
	if r.l.last("n8") == nil || r.s.Queued() != 0 || r.s.Active() != 5 {
		t.Fatalf("after nack: active=%d queued=%d", r.s.Active(), r.s.Queued())
	}
	// Never more than 5 at once, however it unfolds.
	for _, id := range []string{"n4", "n5", "n6", "n7", "n8"} {
		r.l.last(id).done(ack(true), nil)
		if r.s.Active() > 5 {
			t.Fatalf("active = %d", r.s.Active())
		}
	}
	if r.s.Active() != 0 {
		t.Fatalf("active = %d at the end", r.s.Active())
	}
}

func TestQueuedNodeThatWentOfflineIsSkipped(t *testing.T) {
	r := newRig(t, 1)
	r.s.Hello("u", "a", linkhub.HelloInfo{AgentVersion: "1.0"})
	r.s.Hello("u", "b", linkhub.HelloInfo{AgentVersion: "1.0"})
	r.s.Hello("u", "c", linkhub.HelloInfo{AgentVersion: "1.0"})
	r.l.mu.Lock()
	r.l.offline["b"] = true
	r.l.mu.Unlock()
	r.l.last("a").done(ack(true), nil)
	if r.l.last("c") == nil || r.s.Active() != 1 || r.s.Queued() != 0 {
		t.Fatalf("c must start after b is skipped: active=%d queued=%d", r.s.Active(), r.s.Queued())
	}
	if r.s.Failed("b", "agent", "2.0") {
		t.Fatal("an offline node is not a failed version")
	}
}

func TestFailedVersionMemory(t *testing.T) {
	r := newRig(t, 5)
	info := linkhub.HelloInfo{AgentVersion: "1.0"}
	r.s.Hello("u", "n", info)
	r.l.last("n").done(ack(false), nil) // rolled back
	if !r.s.Failed("n", "agent", "2.0") {
		t.Fatal("failure not remembered")
	}
	// The node reconnects still on 1.0: not resent.
	r.s.Hello("u", "n", info)
	r.s.CheckAll()
	if countFor(r.l, "n") != 1 {
		t.Fatalf("failed version resent: %d frames", countFor(r.l, "n"))
	}
	// Other nodes are unaffected.
	r.s.Hello("u", "m", info)
	if countFor(r.l, "m") != 1 {
		t.Fatal("another node must still get the update")
	}
	// A timeout counts as a failure as well.
	r.l.last("m").done(linkhub.Ack{}, linkhub.ErrTimeout)
	r.s.Hello("u", "m", info)
	if countFor(r.l, "m") != 1 || !r.s.Failed("m", "agent", "2.0") {
		t.Fatal("timed-out version must not be resent")
	}
	// A dropped connection (e.g. a link restart) is not a failure.
	r.s.Hello("u", "k", info)
	r.l.last("k").done(linkhub.Ack{}, linkhub.ErrOffline)
	if r.s.Failed("k", "agent", "2.0") {
		t.Fatal("a lost connection must not be remembered as failed")
	}
	// The manifest moves on: the node is offered the new version, memory is pruned.
	r.setRelease(release("3.0", "1.0"))
	r.s.Hello("u", "n", info)
	fr := r.l.last("n")
	if countFor(r.l, "n") != 2 || fr.data.Version != "3.0" {
		t.Fatalf("new manifest version not offered: %d frames", countFor(r.l, "n"))
	}
	if r.s.Failed("n", "agent", "2.0") {
		t.Fatal("stale failure not pruned")
	}
	// The same applies per component.
	r.l.last("n").done(ack(false), nil)
	if !r.s.Failed("n", "agent", "3.0") || r.s.Failed("n", "link", "1.0") {
		t.Fatal("failures are per component and version")
	}
}

func TestManualRequestBypassesFailedMemoryAndCap(t *testing.T) {
	r := newRig(t, 1)
	r.s.Hello("u", "a", linkhub.HelloInfo{AgentVersion: "1.0"})
	r.s.Hello("u", "b", linkhub.HelloInfo{AgentVersion: "1.0"})
	r.l.last("a").done(ack(false), nil)
	r.l.last("b").done(ack(false), nil)
	if !r.s.Failed("a", "agent", "2.0") {
		t.Fatal("setup")
	}
	queued, err := r.s.Request("u", "a", "", "")
	if err != nil || queued || countFor(r.l, "a") != 2 || r.s.Failed("a", "agent", "2.0") {
		t.Fatalf("manual retry: queued=%v err=%v frames=%d", queued, err, countFor(r.l, "a"))
	}
	// The cap still applies: b waits behind a.
	queued, err = r.s.Request("u", "b", "", "latest")
	if err != nil || !queued || countFor(r.l, "b") != 1 {
		t.Fatalf("manual queued: queued=%v err=%v", queued, err)
	}
	if _, err := r.s.Request("u", "a", "", "0.0.1"); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("unknown version: %v", err)
	}
	r.l.mu.Lock()
	r.l.offline["z"] = true
	r.l.mu.Unlock()
	if _, err := r.s.Request("u", "z", "", ""); !errors.Is(err, linkhub.ErrOffline) {
		t.Fatalf("offline: %v", err)
	}
	// Manual requests work for a node that is already current, and for the link.
	r.l.last("a").done(ack(true), nil) // frees the slot; b starts
	if r.l.last("b") == nil || countFor(r.l, "b") != 2 {
		t.Fatal("b must start when a finishes")
	}
	r.l.last("b").done(ack(true), nil)
	if _, err := r.s.Request("u", "a", "link", ""); err != nil || r.l.last("a").data.Component != "link" {
		t.Fatalf("manual link update: %v", err)
	}
}

func TestNoReleaseMeansNoUpdates(t *testing.T) {
	r := newRig(t, 5)
	r.s.cfg.Release = func() (Release, error) { return Release{}, ErrNoRelease }
	r.s.Hello("u", "n", linkhub.HelloInfo{AgentVersion: "1.0"})
	if len(r.l.frames()) != 0 {
		t.Fatal("frame sent without a release")
	}
	if _, err := r.s.Request("u", "n", "", ""); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("manual without release: %v", err)
	}
}

func TestRunChecksConnectedNodesAtStart(t *testing.T) {
	r := newRig(t, 5)
	r.s.Hello("u", "n", linkhub.HelloInfo{AgentVersion: "2.0"}) // current at hello time
	r.setRelease(release("3.0", "1.0"))                         // the manifest changed afterwards
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.s.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for countFor(r.l, "n") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if countFor(r.l, "n") != 1 || r.l.last("n").data.Version != "3.0" {
		t.Fatalf("startup check: %d frames", countFor(r.l, "n"))
	}
}

func TestLoadManifest(t *testing.T) {
	dir := t.TempDir()
	w := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("a.tgz", "agent")
	w("l-amd64", "link")
	w("manifest.json", `{"agent":{"version":"1.0+x","file":"a.tgz"},"link":{"version":"0.1+x","linux-amd64":{"file":"l-amd64","sha256":"ABCD"}}}`)
	var src Source
	rel, err := src.Load(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rel.Manifest.Agent.SHA256) != 64 {
		t.Fatalf("agent sha not computed: %q", rel.Manifest.Agent.SHA256)
	}
	if rel.Manifest.Link.LinuxAmd64.SHA256 != "abcd" {
		t.Fatalf("link sha = %q", rel.Manifest.Link.LinuxAmd64.SHA256)
	}
	if _, err := rel.Link("arm64"); !errors.Is(err, ErrNoFile) {
		t.Fatalf("missing arm64: %v", err)
	}
	if _, err := src.Load(t.TempDir(), t.TempDir()); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("no manifest: %v", err)
	}
	w("manifest.json", `{"agent":{"version":"1.0","file":"../a.tgz"}}`)
	if _, err := src.Load(dir, ""); err == nil {
		t.Fatal("unsafe file name accepted")
	}
}
