package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type huEnv struct {
	u       *HostUpdater
	body    *string
	running *bool
	now     *time.Time
}

func newHU(t *testing.T) *huEnv {
	t.Helper()
	body := "script-v1"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/install.sh" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ctl := filepath.Join(dir, "ctl")
	if err := os.MkdirAll(ctl, 0o700); err != nil {
		t.Fatal(err)
	}
	running := false
	now := time.Unix(1_000_000, 0)
	return &huEnv{body: &body, running: &running, now: &now, u: &HostUpdater{
		HubURL: srv.URL, HTTP: srv.Client(), CtlDir: ctl, StateFile: filepath.Join(dir, "host-update.json"),
		TasksRunning: func() bool { return running }, Now: func() time.Time { return now },
		SigningEnabled: func() bool { return false },
	}}
}

func TestHostUpdateRefusedWhileSigningOn(t *testing.T) {
	e := newHU(t)
	ctx := context.Background()
	e.u.Step(ctx) // baseline
	e.u.SigningEnabled = func() bool { return true }
	*e.body = "script-v2"
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("an unsigned install.sh must not be run while release signing is on")
	}
	if _, code := e.u.Grant(ctx, hsha("script-v2")); code != CodeHostNoInstall || e.hasReq() {
		t.Fatalf("a hub grant is refused too: %q", code)
	}
}

func hsha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (e *huEnv) hasReq() bool { _, err := os.Stat(e.u.requestFile()); return err == nil }

func (e *huEnv) result(sha, status string) {
	_ = os.WriteFile(e.u.resultFile(), []byte(`{"sha256":"`+sha+`","status":"`+status+`","at":1,"exit":1}`), 0o600)
	_ = os.Remove(e.u.requestFile())
}

func TestHostUpdateBaselineThenRequest(t *testing.T) {
	e := newHU(t)
	ctx := context.Background()
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("baseline must not trigger")
	}
	st, _ := e.u.load()
	if st == nil || st.Applied != hsha("script-v1") {
		t.Fatalf("baseline: %+v", st)
	}
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("unchanged sha must not trigger")
	}
	*e.body = "script-v2"
	*e.running = true
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("must wait for running tasks")
	}
	*e.running = false
	e.u.Step(ctx)
	b, err := os.ReadFile(e.u.requestFile())
	if err != nil || string(b) != `{"sha256":"`+hsha("script-v2")+`"}` {
		t.Fatalf("request: %q %v", b, err)
	}
	e.u.Step(ctx) // in flight: nothing new
	e.result(hsha("script-v2"), "ok")
	e.u.Step(ctx)
	st, _ = e.u.load()
	if st.Applied != hsha("script-v2") || st.Tries != 0 || st.InFlight {
		t.Fatalf("after ok: %+v", st)
	}
}

func TestHostUpdateFailedBackoff(t *testing.T) {
	e := newHU(t)
	ctx := context.Background()
	e.u.Step(ctx)
	*e.body = "script-v2"
	e.u.Step(ctx)
	e.result(hsha("script-v2"), "failed")
	e.u.Step(ctx)
	st, _ := e.u.load()
	if st.Tries != 1 || st.InFlight || st.NextAfter != e.now.Add(time.Hour).Unix() {
		t.Fatalf("after fail: %+v", st)
	}
	*e.now = e.now.Add(30 * time.Minute)
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("retried before backoff elapsed")
	}
	*e.now = e.now.Add(31 * time.Minute)
	e.u.Step(ctx)
	if !e.hasReq() {
		t.Fatal("no retry after backoff")
	}
	e.result(hsha("script-v2"), "mismatch")
	e.u.Step(ctx)
	st, _ = e.u.load()
	if st.Tries != 2 || st.NextAfter != e.now.Add(6*time.Hour).Unix() {
		t.Fatalf("second backoff: %+v", st)
	}
}

func TestHostUpdateRefused(t *testing.T) {
	e := newHU(t)
	ctx := context.Background()
	e.u.Step(ctx)
	*e.body = "script-v2"
	e.u.Step(ctx)
	e.result(hsha("script-v2"), "refused")
	e.u.Step(ctx)
	*e.now = e.now.Add(100 * time.Hour)
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("refused sha must not be requested again")
	}
	*e.body = "script-v3"
	e.u.Step(ctx)
	if !e.hasReq() {
		t.Fatal("a newer sha should be requested")
	}
}

func TestHostUpdateNeverOverHTTP(t *testing.T) {
	e := newHU(t)
	e.u.HubURL = "http://127.0.0.1:1"
	e.u.Step(context.Background())
	if _, err := os.Stat(e.u.StateFile); err == nil {
		t.Fatal("http hub must be ignored")
	}
}

func TestConnectDelayPerNode(t *testing.T) {
	a, b := ConnectDelay("node-a"), ConnectDelay("node-b")
	if a != ConnectDelay("node-a") {
		t.Fatal("delay must be stable per node")
	}
	for _, d := range []time.Duration{a, b, ConnectDelay("")} {
		if d < hostConnectGrace || d >= hostConnectGrace+hostConnectSpread {
			t.Fatalf("delay out of range: %v", d)
		}
	}
	if a == b {
		t.Fatalf("two nodes got the same delay %v (unlikely)", a)
	}
}

func TestHostUpdateGatedHoldsButRecordsBaseline(t *testing.T) {
	e := newHU(t)
	ctx := context.Background()
	e.u.SetGated()
	e.u.Step(ctx)
	if st, _ := e.u.load(); st == nil || st.Applied != hsha("script-v1") {
		t.Fatalf("gated step must still record the baseline: %+v", st)
	}
	*e.body = "script-v2"
	e.u.Step(ctx)
	if e.hasReq() {
		t.Fatal("a gated link must not request on its own")
	}
	if got := e.u.AppliedSHA(); got != hsha("script-v1") {
		t.Fatalf("applied sha: %q", got)
	}
	e.u.Connected() // a reconnect clears the gate (old hub: old behavior)
	e.u.Step(ctx)
	if !e.hasReq() {
		t.Fatal("ungated link should request")
	}
}

func TestHostUpdateGrant(t *testing.T) {
	e := newHU(t)
	e.u.PollEvery = 5 * time.Millisecond
	ctx := context.Background()
	e.u.SetGated()
	e.u.Step(ctx)
	*e.body = "script-v2"
	want := hsha("script-v2")

	if _, code := e.u.Grant(ctx, hsha("other")); code != CodeHostMismatch {
		t.Fatalf("mismatch: %q", code)
	}
	*e.running = true
	if _, code := e.u.Grant(ctx, want); code != CodeBusy {
		t.Fatalf("busy: %q", code)
	}
	*e.running = false

	done := make(chan struct{})
	go func() {
		defer close(done)
		for !e.hasReq() {
			time.Sleep(2 * time.Millisecond)
		}
		e.result(want, "ok")
	}()
	applied, code := e.u.Grant(ctx, want)
	<-done
	if code != "" || applied != want {
		t.Fatalf("grant: %q %q", applied, code)
	}
	if applied, code = e.u.Grant(ctx, want); code != "" || applied != want {
		t.Fatalf("second grant must be a no-op: %q %q", applied, code)
	}

	*e.body = "script-v3"
	go func() {
		for !e.hasReq() {
			time.Sleep(2 * time.Millisecond)
		}
		e.result(hsha("script-v3"), "failed")
	}()
	if applied, code = e.u.Grant(ctx, hsha("script-v3")); code != CodeHostFailed || applied != want {
		t.Fatalf("failed grant: %q %q", applied, code)
	}
	if _, code = e.u.Grant(ctx, hsha("script-v3")); code != CodeHostBackoff {
		t.Fatalf("backoff: %q", code)
	}
}

type huSender struct {
	mu   sync.Mutex
	acks []map[string]any
}

func (s *huSender) Send(typ string, data any) error {
	if m, ok := data.(map[string]any); ok && typ == TypeAck {
		s.mu.Lock()
		s.acks = append(s.acks, m)
		s.mu.Unlock()
	}
	return nil
}
func (s *huSender) SendFrame(f Frame, data any) error { return s.Send(f.Type, data) }

func (s *huSender) ack(t *testing.T) map[string]any {
	t.Helper()
	for i := 0; i < 500; i++ {
		s.mu.Lock()
		if len(s.acks) > 0 {
			a := s.acks[0]
			s.acks = s.acks[1:]
			s.mu.Unlock()
			return a
		}
		s.mu.Unlock()
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no ack")
	return nil
}

func TestHandleHostUpdateFrames(t *testing.T) {
	e := newHU(t)
	e.u.PollEvery = 5 * time.Millisecond
	e.u.Step(context.Background()) // baseline script-v1
	snd := &huSender{}
	h := &Handler{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Base: context.Background(),
		AgentVersion: func() string { return "1.0.0" }, HostUpdate: e.u}
	h.SetSession(snd)

	found := false
	for _, c := range h.Caps() {
		found = found || c == CapHostUpdateGate
	}
	if !found {
		t.Fatal("cap not announced")
	}
	if got := h.HelloData()["host_sha"]; got != hsha("script-v1") {
		t.Fatalf("hello host_sha: %v", got)
	}

	h.Dispatch(Frame{ID: "f1", Type: TypeHostUpdate, Data: []byte(`{"allowed":false,"reason":"rollout"}`)})
	if a := snd.ack(t); a["ok"] != true || a["held"] != true || !e.u.Gated() {
		t.Fatalf("hold ack: %v gated=%v", a, e.u.Gated())
	}

	h.Dispatch(Frame{ID: "f2", Type: TypeHostUpdate, Data: []byte(`{"allowed":true,"sha256":"nothex"}`)})
	if a := snd.ack(t); a["ok"] != false {
		t.Fatalf("bad sha must be refused: %v", a)
	}

	*e.body = "script-v2"
	go func() {
		for !e.hasReq() {
			time.Sleep(2 * time.Millisecond)
		}
		e.result(hsha("script-v2"), "ok")
	}()
	h.Dispatch(Frame{ID: "f3", Type: TypeHostUpdate, Data: []byte(`{"allowed":true,"sha256":"` + hsha("script-v2") + `"}`)})
	if a := snd.ack(t); a["ok"] != true || a["sha256"] != hsha("script-v2") {
		t.Fatalf("grant ack: %v", a)
	}
}

// Seen on a real VPS: a fixed installer was refused with "waiting for backoff" left over from the broken
// one, and the hub counted that as a failure of the new installer. A new installer is tried right away.
func TestHostUpdateNewInstallerSkipsOldBackoff(t *testing.T) {
	e := newHU(t)
	ctx := context.Background()
	e.u.Step(ctx)
	*e.body = "script-v2"
	e.u.Step(ctx)
	e.result(hsha("script-v2"), "failed")
	e.u.Step(ctx)
	*e.now = e.now.Add(5 * time.Minute)
	*e.body = "script-v3"
	e.u.Step(ctx)
	if !e.hasReq() {
		t.Fatal("new installer waited for the old installer's backoff")
	}
	st, _ := e.u.load()
	if st.LastTry != hsha("script-v3") || st.Tries != 0 {
		t.Fatalf("new installer should start a fresh ladder: %+v", st)
	}
}
