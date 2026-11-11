package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func hexSHA(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func slogDiscard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeHub serves the two download endpoints with X-Synus-* headers.
type fakeHub struct {
	srv        *httptest.Server
	bundle     []byte
	link       []byte
	hdrVersion string // X-Synus-Version override ("" = the requested one)
	hdrSHA     string // X-Synus-SHA256 override ("" = real digest)
	hits       atomic.Int32
	gotAuth    atomic.Value
}

func newFakeHub(t *testing.T, bundle, link []byte) *fakeHub {
	h := &fakeHub{bundle: bundle, link: link}
	mux := http.NewServeMux()
	serve := func(w http.ResponseWriter, r *http.Request, body []byte, version string) {
		h.hits.Add(1)
		h.gotAuth.Store(r.Header.Get("Authorization"))
		if h.hdrVersion != "" {
			version = h.hdrVersion
		}
		sum := hexSHA(body)
		if h.hdrSHA != "" {
			sum = h.hdrSHA
		}
		w.Header().Set("X-Synus-Version", version)
		w.Header().Set("X-Synus-SHA256", sum)
		_, _ = w.Write(body)
	}
	mux.HandleFunc("/api/node/bundle", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, h.bundle, r.URL.Query().Get("version"))
	})
	mux.HandleFunc("/api/node/link-binary", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("os") == "" || r.URL.Query().Get("arch") == "" {
			http.Error(w, "bad request", 400)
			return
		}
		serve(w, r, h.link, "2.0.0+abc")
	})
	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

// hubEnv is the real OSEnv (download, sha256, extract, activate) with a fake service manager.
type hubEnv struct {
	*OSEnv
	healthyOK func(version string) bool
}

func (e *hubEnv) RestartAgent(context.Context) error { return nil }
func (e *hubEnv) Health(context.Context) error {
	cur, _ := e.CurrentVersion()
	if e.healthyOK(cur) {
		return nil
	}
	return errors.New("down")
}

func agentFromHub(t *testing.T, h *fakeHub, healthy func(string) bool) (*Updater, *hubEnv, *fakeState) {
	home := t.TempDir()
	env := &hubEnv{OSEnv: &OSEnv{Home: home, HubURL: h.srv.URL, NodeToken: "node-tok", HTTP: h.srv.Client(), TmpDir: filepath.Join(home, "tmp")}, healthyOK: healthy}
	// An existing 1.0.0 install.
	if err := os.MkdirAll(filepath.Join(home, "versions", "1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := env.Activate("1.0.0"); err != nil {
		t.Fatal(err)
	}
	st := &fakeState{version: "1.0.0", failed: map[string]string{}}
	return &Updater{Env: env, State: st, HealthAttempts: 2, HealthInterval: time.Millisecond,
		Sleep: func(context.Context, time.Duration) {}}, env, st
}

func overlayBundle(t *testing.T) []byte {
	return makeTarGz(t, []entry{{name: "synus-agent-2.0.0/README", body: "hi"}})
}

func TestAgentUpdateFromHub(t *testing.T) {
	b := overlayBundle(t)
	h := newFakeHub(t, b, nil)
	u, env, st := agentFromHub(t, h, func(string) bool { return true })
	res, err := u.Apply(context.Background(), "agent", "2.0.0", hexSHA(b))
	if err != nil || res.Version != "2.0.0" || res.Previous != "1.0.0" {
		t.Fatalf("%+v %v", res, err)
	}
	if cur, _ := env.CurrentVersion(); cur != "2.0.0" {
		t.Fatal(cur)
	}
	if v, _ := st.AgentVersion(); v != "2.0.0" {
		t.Fatal(v)
	}
	if h.gotAuth.Load() != "Bearer node-tok" {
		t.Fatalf("node token not sent: %v", h.gotAuth.Load())
	}
	if _, err := os.Stat(filepath.Join(env.Home, "versions", "1.0.0")); err != nil {
		t.Fatal("previous version must be kept")
	}
}

func TestAgentUpdateShaMismatchRejected(t *testing.T) {
	b := overlayBundle(t)
	h := newFakeHub(t, b, nil)
	u, env, _ := agentFromHub(t, h, func(string) bool { return true })
	// The frame announces another digest than the bytes the hub serves.
	_, err := u.Apply(context.Background(), "agent", "2.0.0", hexSHA([]byte("something else")))
	var ue *Error
	if !errors.As(err, &ue) || ue.Code != "sha256_mismatch" {
		t.Fatalf("%v", err)
	}
	if cur, _ := env.CurrentVersion(); cur != "1.0.0" {
		t.Fatal("switched despite mismatch")
	}
	if _, err := os.Stat(filepath.Join(env.Home, "versions", "2.0.0")); err == nil {
		t.Fatal("unverified bundle was extracted")
	}
	// An X-Synus-SHA256 that disagrees with the frame is rejected too.
	h.hdrSHA = hexSHA([]byte("other"))
	u2, _, _ := agentFromHub(t, h, func(string) bool { return true })
	if _, err := u2.Apply(context.Background(), "agent", "2.0.0", hexSHA(b)); err == nil {
		t.Fatal("header/frame sha mismatch accepted")
	}
}

func TestAgentUpdateRollsBackWhenUnhealthy(t *testing.T) {
	b := overlayBundle(t)
	h := newFakeHub(t, b, nil)
	u, env, st := agentFromHub(t, h, func(v string) bool { return v == "1.0.0" })
	res, err := u.Apply(context.Background(), "agent", "2.0.0", hexSHA(b))
	if err == nil || !res.RolledBack || res.Version != "1.0.0" {
		t.Fatalf("%+v %v", res, err)
	}
	if cur, _ := env.CurrentVersion(); cur != "1.0.0" {
		t.Fatal(cur)
	}
	if st.Failed("agent") != "2.0.0" {
		t.Fatal("failed version not remembered")
	}
	hits := h.hits.Load()
	if _, err := u.Apply(context.Background(), "agent", "2.0.0", hexSHA(b)); err == nil || h.hits.Load() != hits {
		t.Fatalf("failed version was retried (hits %d -> %d): %v", hits, h.hits.Load(), err)
	}
}

func linkFromHub(t *testing.T, h *fakeHub) (*Updater, *OSLinkEnv, *fakeState) {
	dir := t.TempDir()
	le := &OSLinkEnv{Version: "1.0.0+old", HubURL: h.srv.URL, NodeToken: "node-tok", HTTP: h.srv.Client(),
		DownloadTo: filepath.Join(dir, "tmp"), StagedPath: filepath.Join(dir, "tmp", "synus-link.new"),
		RequestPath: filepath.Join(dir, "ctl", "swap-link-request")}
	if err := os.MkdirAll(filepath.Join(dir, "ctl"), 0o700); err != nil {
		t.Fatal(err)
	}
	st := &fakeState{failed: map[string]string{}}
	return &Updater{Link: le, State: st}, le, st
}

func TestLinkUpdateStagesAndRequestsSwap(t *testing.T) {
	bin := []byte("\x7fELF new synus-link")
	h := newFakeHub(t, nil, bin)
	u, le, _ := linkFromHub(t, h)
	res, err := u.Apply(context.Background(), "link", "2.0.0+abc", hexSHA(bin))
	if err != nil || res.Finish == nil || res.Component != "link" || res.Version != "1.0.0+old" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(le.RequestPath); err == nil {
		t.Fatal("swap requested before Finish (the ack must go out first)")
	}
	staged, err := os.ReadFile(le.StagedPath)
	if err != nil || string(staged) != string(bin) {
		t.Fatalf("staged binary missing or wrong: %v", err)
	}
	if err := res.Finish(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(le.RequestPath)
	var req SwapRequest
	if err != nil || json.Unmarshal(raw, &req) != nil || req.Version != "2.0.0+abc" || req.SHA256 != hexSHA(bin) {
		t.Fatalf("%s %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(le.StagedPath), "synus-link.download")); err == nil {
		t.Fatal("download file left behind")
	}
}

func TestLinkUpdateRejections(t *testing.T) {
	bin := []byte("new binary")
	cases := map[string]struct {
		mut  func(*fakeHub)
		sha  string
		code string
	}{
		"frame sha differs from bytes": {func(*fakeHub) {}, hexSHA([]byte("x")), "sha256_mismatch"},
		"header sha differs":           {func(h *fakeHub) { h.hdrSHA = hexSHA([]byte("y")) }, hexSHA(bin), "sha256_mismatch"},
		"header version differs":       {func(h *fakeHub) { h.hdrVersion = "9.9.9" }, hexSHA(bin), "version_mismatch"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newFakeHub(t, nil, bin)
			c.mut(h)
			u, le, st := linkFromHub(t, h)
			res, err := u.Apply(context.Background(), "link", "2.0.0+abc", c.sha)
			var ue *Error
			if !errors.As(err, &ue) || ue.Code != c.code || res.Finish != nil {
				t.Fatalf("%+v %v", res, err)
			}
			for _, p := range []string{le.StagedPath, le.RequestPath, filepath.Join(filepath.Dir(le.StagedPath), "synus-link.download")} {
				if _, err := os.Stat(p); err == nil {
					t.Fatalf("%s exists after a rejected download", p)
				}
			}
			if st.Failed("link") != "2.0.0+abc" {
				t.Fatal("failed link version not remembered")
			}
			hits := h.hits.Load()
			if _, err := u.Apply(context.Background(), "link", "2.0.0+abc", c.sha); err == nil || h.hits.Load() != hits {
				t.Fatal("failed link version retried")
			}
			// A different version is attempted again.
			if _, err := u.Apply(context.Background(), "link", "2.0.1+def", hexSHA(bin)); h.hits.Load() == hits {
				t.Fatalf("a different version must be tried: %v", err)
			}
		})
	}
}

func TestLinkUpdateSameVersionNoop(t *testing.T) {
	h := newFakeHub(t, nil, []byte("b"))
	u, _, _ := linkFromHub(t, h)
	res, err := u.Apply(context.Background(), "link", "1.0.0+old", hexSHA([]byte("b")))
	if err != nil || res.Finish != nil || h.hits.Load() != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestLinkUpdateUnsupportedAndBadComponent(t *testing.T) {
	u := &Updater{State: &fakeState{failed: map[string]string{}}}
	if _, err := u.Apply(context.Background(), "link", "2.0.0", hexSHA(nil)); err == nil {
		t.Fatal("link update without LinkEnv")
	}
	if _, err := u.Apply(context.Background(), "hub", "2.0.0", hexSHA(nil)); err == nil {
		t.Fatal("unknown component accepted")
	}
}

func TestReconcileSwap(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "swap-link-result")
	st := &fakeState{failed: map[string]string{}}
	_ = os.WriteFile(f, []byte(`{"version":"2.0.0+abc","status":"rolled_back"}`), 0o644)
	ReconcileSwap(f, st, slogDiscard())
	if st.Failed("link") != "2.0.0+abc" {
		t.Fatal("rollback not recorded as failed")
	}
	if _, err := os.Stat(f); err == nil {
		t.Fatal("result not consumed")
	}
	_ = os.WriteFile(f, []byte(`{"version":"2.0.1","status":"ok"}`), 0o644)
	ReconcileSwap(f, st, slogDiscard())
	if st.Failed("link") != "" {
		t.Fatal("success should clear the failure")
	}
	_ = os.WriteFile(f, []byte(`garbage`), 0o644)
	ReconcileSwap(f, st, slogDiscard())
}

// Windows test hosts cannot create symlinks, so the fake keeps `current` in a file
// (the real symlink switch is covered by TestActivateAndCurrentVersion).
func (e *hubEnv) CurrentVersion() (string, error) {
	b, err := os.ReadFile(filepath.Join(e.Home, "current.txt"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

func (e *hubEnv) Activate(v string) error {
	if _, err := os.Stat(filepath.Join(e.Home, "versions", v)); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(e.Home, "current.txt"), []byte(v), 0o600)
}

func (e *hubEnv) RemoveVersion(v string) error {
	return os.RemoveAll(filepath.Join(e.Home, "versions", v))
}
