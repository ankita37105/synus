package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	}}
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
