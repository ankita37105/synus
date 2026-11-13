package updates

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
)

type busySet struct {
	mu sync.Mutex
	m  map[string]bool
}

func (b *busySet) Busy(id string) bool { b.mu.Lock(); defer b.mu.Unlock(); return b.m[id] }
func (b *busySet) set(id string, v bool) {
	b.mu.Lock()
	b.m[id] = v
	b.mu.Unlock()
}

func TestBusyNodeIsDeferred(t *testing.T) {
	r := newRig(t, 5)
	busy := &busySet{m: map[string]bool{"n": true}}
	r.s.SetBusy(busy)
	r.s.Hello("u", "n", linkhub.HelloInfo{AgentVersion: "1.0"})
	if countFor(r.l, "n") != 0 || r.s.Queued() != 1 || r.s.Active() != 0 {
		t.Fatalf("busy node updated: frames=%d queued=%d", countFor(r.l, "n"), r.s.Queued())
	}
	// A busy node does not hold a slot: another node updates meanwhile.
	r.s.Hello("u", "m", linkhub.HelloInfo{AgentVersion: "1.0"})
	if countFor(r.l, "m") != 1 {
		t.Fatal("idle node must update while another is busy")
	}
	// A manual request also waits for the run.
	if queued, err := r.s.Request("u", "n", "", ""); err != nil || !queued || countFor(r.l, "n") != 0 {
		t.Fatalf("manual request on busy node: queued=%v err=%v", queued, err)
	}
	// Still busy on the next retry.
	r.s.Kick()
	if countFor(r.l, "n") != 0 {
		t.Fatal("updated while still busy")
	}
	// The run ends: the next retry starts it, once.
	busy.set("n", false)
	r.s.Kick()
	r.s.Kick()
	if countFor(r.l, "n") != 1 || r.l.last("n").data.Version != "2.0" {
		t.Fatalf("deferred update not started: %d frames", countFor(r.l, "n"))
	}
	if r.s.Queued() != 0 {
		t.Fatalf("queue not drained: %d", r.s.Queued())
	}
}

func TestAutoUpdateOffSkipsAutomaticOnly(t *testing.T) {
	r := newRig(t, 5)
	r.s.SetAutoUpdate(AutoUpdateFunc(func(_ context.Context, userID string) (bool, error) { return userID != "off", nil }))
	r.s.Hello("off", "n", linkhub.HelloInfo{AgentVersion: "1.0", LinkVersion: "0.1"})
	r.s.CheckAll()
	if countFor(r.l, "n") != 0 {
		t.Fatal("auto-update off, but an update was sent")
	}
	if _, err := r.s.Request("off", "n", "", ""); err != nil || countFor(r.l, "n") != 1 {
		t.Fatalf("manual update with auto off: %v", err)
	}
	r.s.Hello("on", "m", linkhub.HelloInfo{AgentVersion: "1.0"})
	if countFor(r.l, "m") != 1 {
		t.Fatal("auto-update on must update")
	}
	// A setting that cannot be read counts as on.
	r.s.SetAutoUpdate(AutoUpdateFunc(func(context.Context, string) (bool, error) { return false, errors.New("db down") }))
	r.s.Hello("x", "k", linkhub.HelloInfo{AgentVersion: "1.0"})
	if countFor(r.l, "k") != 1 {
		t.Fatal("setting error must default to on")
	}
}

type getStore struct {
	fakeStore
	failed  map[string]string
	patched map[string]string
}

func (g *getStore) GetNode(_ context.Context, _, id string) (contracts.Node, error) {
	return contracts.Node{ID: id, UpdateFailed: g.failed}, nil
}

func (g *getStore) UpdateNode(ctx context.Context, u, id string, p contracts.NodePatch) (contracts.Node, error) {
	if p.UpdateFailed != nil {
		g.mu.Lock()
		g.patched = *p.UpdateFailed
		g.mu.Unlock()
	}
	return g.fakeStore.UpdateNode(ctx, u, id, p)
}

func TestHelloSeedsFailureMemory(t *testing.T) {
	r := newRig(t, 5)
	st := &getStore{fakeStore: fakeStore{status: map[string]string{}}, failed: map[string]string{"agent": "2.0"}}
	r.s.cfg.Store = st
	// After a hub restart the node says it failed 2.0: not announced again; link still is.
	r.s.Hello("u", "n", linkhub.HelloInfo{AgentVersion: "1.0", LinkVersion: "0.9"})
	fr := r.l.frames()
	if len(fr) != 1 || fr[0].data.Component != "link" || !r.s.Failed("n", "agent", "2.0") {
		t.Fatalf("seeded failure ignored: %+v", fr)
	}
	// A nack with a code is stored on the node row and worded with the code.
	fr[0].done(linkhub.Ack{OK: false, Raw: json.RawMessage(`{"ok":false,"code":"health_failed_rolled_back","rolled_back":true,"version":"0.9"}`)}, nil)
	res, ok := r.s.LastResult("n", "link")
	if !ok || res.Code != "health_failed_rolled_back" || !res.RolledBack || res.Running != "0.9" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Message, "rolled back") || !strings.Contains(res.Message, "0.9") {
		t.Fatalf("message = %q", res.Message)
	}
	st.mu.Lock()
	got := st.patched
	st.mu.Unlock()
	if got["link"] != "1.0" || got["agent"] != "2.0" {
		t.Fatalf("update_failed patch = %v", got)
	}
	r.s.SeedFailed("z", map[string]string{"bogus": "1", "link": ""})
	if r.s.Failed("z", "bogus", "1") {
		t.Fatal("unknown component seeded")
	}
}

func TestResultWording(t *testing.T) {
	cases := []struct {
		r    Result
		want string
	}{
		{Result{Component: "agent", Version: "2", OK: true}, "finished"},
		{Result{Component: "link", Version: "2", OK: true, Restarting: true}, "restarting"},
		{Result{Component: "agent", Version: "2", Code: "download_failed", Running: "1"}, "nothing was changed and the server keeps 1"},
		{Result{Component: "agent", Version: "2", Code: "health_failed_rolled_back", RolledBack: true}, "rolled back; the server runs the previous version"},
		{Result{Component: "agent", Version: "2", Code: CodePreviouslyFailed}, "already failed"},
		{Result{Component: "agent", Version: "2", TimedOut: true}, "did not finish"},
		{Result{Component: "agent", Version: "2", Lost: true}, "disconnected"},
	}
	for _, c := range cases {
		if m := message(c.r, DefaultTimeout); !strings.Contains(m, c.want) {
			t.Errorf("%+v: %q lacks %q", c.r, m, c.want)
		}
	}
	// A plain nack (no rolled_back) must not claim a rollback.
	if m := message(Result{Component: "agent", Version: "2"}, DefaultTimeout); strings.Contains(m, "rolled back") {
		t.Errorf("unexpected rollback wording: %q", m)
	}
	if validCode("bad code; rm") || !validCode("sha_mismatch") {
		t.Error("validCode")
	}
}

// writeRelease writes a release directory with fake artifacts.
func writeRelease(t *testing.T, dir, agentVer, linkVer string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	agentFile := "synus-agent-" + agentVer + ".tar.gz"
	w(agentFile, "agent "+agentVer)
	w("synus-link-linux-amd64", "link amd64 "+linkVer)
	w("synus-link-linux-arm64", "link arm64 "+linkVer)
	w("install.sh", "#!/bin/sh\n")
	m := Manifest{
		Agent: AgentRelease{Version: agentVer, File: agentFile},
		Link: LinkRelease{Version: linkVer,
			LinuxAmd64: &File{File: "synus-link-linux-amd64"}, LinuxArm64: &File{File: "synus-link-linux-arm64"}},
	}
	b, _ := json.Marshal(m)
	w("manifest.json", string(b))
}

func TestReleaseHistoryAndRollback(t *testing.T) {
	vol, builtin := t.TempDir(), t.TempDir()
	src := &Source{Keep: 2}

	// Release 1 ships in the image.
	writeRelease(t, builtin, "1.0+aaa", "0.1+aaa")
	r, err := src.Load(vol, builtin)
	if err != nil || r.Manifest.Agent.Version != "1.0+aaa" {
		t.Fatalf("load 1: %v %+v", err, r.Manifest)
	}
	if _, err := src.Rollback(vol, builtin); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("rollback with one release: %v", err)
	}

	// Release 2 is deployed (new image).
	writeRelease(t, builtin, "1.1+bbb", "0.1+aaa")
	if r, _ = src.Load(vol, builtin); r.Manifest.Agent.Version != "1.1+bbb" {
		t.Fatalf("latest = %s", r.Manifest.Agent.Version)
	}
	// The old artifacts are gone from the image dir, but the history still has them.
	_ = os.Remove(filepath.Join(builtin, "synus-agent-1.0+aaa.tar.gz"))

	e, err := src.Rollback(vol, builtin)
	if err != nil || e.AgentVersion != "1.0+aaa" {
		t.Fatalf("rollback: %v %+v", err, e)
	}
	r, err = src.Load(vol, builtin)
	if err != nil || r.Manifest.Agent.Version != "1.0+aaa" {
		t.Fatalf("pinned load: %v %+v", err, r.Manifest)
	}
	a, err := r.Agent("1.0+aaa")
	if err != nil || len(a.SHA256) != 64 {
		t.Fatalf("pinned agent artifact: %v %+v", err, a)
	}
	if b, _ := os.ReadFile(a.Path); string(b) != "agent 1.0+aaa" {
		t.Fatalf("pinned artifact content %q", b)
	}
	if _, err := r.Link("arm64"); err != nil {
		t.Fatalf("pinned link artifact: %v", err)
	}
	h, _ := src.History(vol, builtin)
	if len(h) != 2 || !h[0].Latest || h[0].Active || !h[1].Active {
		t.Fatalf("history = %+v", h)
	}

	// The scheduler offers the older version to a node on the newer one.
	l := &fakeLink{offline: map[string]bool{}}
	s := New(Config{Link: l, Store: &fakeStore{status: map[string]string{}}, Release: func() (Release, error) { return src.Load(vol, builtin) }})
	s.Hello("u", "n", helloFor("1.1+bbb", "0.1+aaa"))
	if f := l.last("n"); f == nil || f.data.Version != "1.0+aaa" {
		t.Fatalf("rollback not announced: %+v", f)
	}

	// Unpin: back to latest.
	if err := src.Unpin(vol); err != nil {
		t.Fatal(err)
	}
	if r, _ = src.Load(vol, builtin); r.Manifest.Agent.Version != "1.1+bbb" {
		t.Fatal("unpin did not restore latest")
	}

	// Pin again, then a newer release is published: the pin ends by itself.
	if _, err := src.Rollback(vol, builtin); err != nil {
		t.Fatal(err)
	}
	writeRelease(t, builtin, "1.2+ccc", "0.2+ccc")
	if r, _ = src.Load(vol, builtin); r.Manifest.Agent.Version != "1.2+ccc" {
		t.Fatalf("new release must end the pin, got %s", r.Manifest.Agent.Version)
	}
	// Keep=2: the oldest release is pruned.
	h, _ = src.History(vol, builtin)
	if len(h) != 2 || h[0].AgentVersion != "1.2+ccc" || h[1].AgentVersion != "1.1+bbb" {
		t.Fatalf("pruned history = %+v", h)
	}
	if _, err := os.Stat(filepath.Join(vol, HistoryDirName, ReleaseID(Manifest{
		Agent: AgentRelease{Version: "1.0+aaa"}, Link: LinkRelease{Version: "0.1+aaa"}}))); !os.IsNotExist(err) {
		t.Fatalf("pruned release dir still there: %v", err)
	}
	if _, err := src.Pin(vol, builtin, "nope"); !errors.Is(err, ErrNotInStore) {
		t.Fatalf("pin unknown: %v", err)
	}
	// No volume: no history, Load still works.
	if _, err := src.Rollback("", builtin); !errors.Is(err, ErrNoHistory) {
		t.Fatalf("no volume: %v", err)
	}
	if _, err := src.Load("", builtin); err != nil {
		t.Fatal(err)
	}
}

func helloFor(agent, link string) linkhub.HelloInfo {
	return linkhub.HelloInfo{AgentVersion: agent, LinkVersion: link}
}
