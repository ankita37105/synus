package update

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

func TestUVSyncArgsIncludeMCP(t *testing.T) {
	args := UVSyncArgs()
	for _, want := range []string{"messaging", "mcp", "anthropic"} {
		i := slices.Index(args, want)
		if i < 1 || args[i-1] != "--extra" {
			t.Errorf("uv sync args lack --extra %s: %v", want, args)
		}
	}
	if args[0] != "sync" || !slices.Contains(args, "--locked") || !slices.Contains(args, "--no-dev") {
		t.Fatalf("unexpected uv sync args: %v", args)
	}
	// The install really runs them.
	home := t.TempDir()
	writeBundle(t, home, "2.0.0", "pyproject.toml", "uv.lock")
	var sync string
	o := &OSEnv{Home: home, Progress: &bytes.Buffer{}, Run: func(_ context.Context, _ string, _ []string, name string, a ...string) error {
		if len(a) > 0 && a[0] == "sync" {
			sync = strings.Join(a, " ")
		}
		return nil
	}}
	if err := o.Install(context.Background(), "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sync, "--extra mcp") {
		t.Fatalf("install ran %q", sync)
	}
}

func TestTimeoutsNest(t *testing.T) {
	if !(InstallTimeout < SpoolInstallTimeout && SpoolInstallTimeout < AgentUpdateBudget && SpoolExtractTimeout < AgentUpdateBudget) {
		t.Fatal("timeouts must nest: install < spool wait < whole update")
	}
	if extractTimeout != SpoolExtractTimeout || installTimeout != SpoolInstallTimeout {
		t.Fatal("SpoolEnv must use the shared timeouts")
	}
}

func symlinkOK(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	if err := os.Symlink("x", filepath.Join(d, "l")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks unavailable:", err)
		}
		t.Fatal(err)
	}
}

func TestPruneKeepsCurrentAndPrevious(t *testing.T) {
	symlinkOK(t)
	home := t.TempDir()
	o := &OSEnv{Home: home, Progress: &bytes.Buffer{}}
	vs := []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0"}
	for _, v := range vs {
		if err := os.MkdirAll(filepath.Join(home, "versions", v, ".venv"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.MkdirAll(filepath.Join(home, "versions", "1.4.0.partial"), 0o755)
	for _, v := range vs {
		if err := o.Activate(v); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(home, "versions"))
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	want := []string{"1.2.0", "1.3.0", "1.4.0.partial"}
	if !slices.Equal(got, want) {
		t.Fatalf("versions after activations = %v, want %v (current + previous, partials untouched)", got, want)
	}
	if cur, _ := o.CurrentVersion(); cur != "1.3.0" {
		t.Fatal(cur)
	}
	// Rolling back to the previous version keeps both again.
	if err := o.Activate("1.2.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "versions", "1.3.0")); err != nil {
		t.Fatal("rollback pruned the version it replaced")
	}
	// Prune never removes the active version, even when not asked to keep it.
	if removed, err := o.Prune(); err != nil || slices.Contains(removed, "1.2.0") {
		t.Fatal(removed, err)
	}
}

func TestReinstallCurrentKeepsLiveVenv(t *testing.T) {
	symlinkOK(t)
	home := t.TempDir()
	o := &OSEnv{Home: home, Progress: &bytes.Buffer{}, Run: func(context.Context, string, []string, string, ...string) error {
		return nil
	}}
	tgz := makeTarGz(t, []entry{{name: "pyproject.toml", body: "[project]\n"}, {name: "uv.lock", body: "x"}})
	p := filepath.Join(t.TempDir(), "b.tar.gz")
	_ = os.WriteFile(p, tgz, 0o600)
	sum, _ := FileSHA256(p)
	ctx := context.Background()
	if err := o.Extract(ctx, p, "3.0.0", sum); err != nil {
		t.Fatal(err)
	}
	if err := o.Install(ctx, "3.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := o.Activate("3.0.0"); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(home, "versions", "3.0.0", ".venv", "bin", "synus")
	_ = os.MkdirAll(filepath.Dir(live), 0o755)
	_ = os.WriteFile(live, []byte("live"), 0o755)

	// Same version again (installer re-run, or the hub re-announcing it).
	ran := 0
	o.Run = func(context.Context, string, []string, string, ...string) error { ran++; return nil }
	if err := o.Extract(ctx, p, "3.0.0", sum); err != nil {
		t.Fatal(err)
	}
	if err := o.Install(ctx, "3.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := o.Activate("3.0.0"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(live); err != nil || string(b) != "live" {
		t.Fatalf("live venv was replaced: %q %v", b, err)
	}
	if ran != 0 {
		t.Fatalf("re-install of the active version ran %d commands", ran)
	}
	if err := o.RemoveVersion("3.0.0"); err == nil {
		t.Fatal("active version removed")
	}
	// Different content under the active version name is refused, live files untouched.
	other := makeTarGz(t, []entry{{name: "pyproject.toml", body: "[project]\nname='x'\n"}, {name: "uv.lock", body: "y"}})
	p2 := filepath.Join(t.TempDir(), "b2.tar.gz")
	_ = os.WriteFile(p2, other, 0o600)
	sum2, _ := FileSHA256(p2)
	if err := o.Extract(ctx, p2, "3.0.0", sum2); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("expected a refusal, got %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatal("live venv gone after a refused extract")
	}
}

func TestStreamRunnerStreamsRedactsAndHeartbeats(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not on PATH")
	}
	old := HeartbeatEvery
	HeartbeatEvery = 200 * time.Millisecond
	defer func() { HeartbeatEvery = old }()
	var out syncBuf
	run := StreamRunner(&out)
	err = run(context.Background(), t.TempDir(), nil, sh, "-c",
		`echo "Resolved 12 packages from https://user:s3cret@pypi.example/simple"; sleep 1; echo done >&2`)
	if err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{ProgressPrefix + "Resolved 12 packages", "https://***@pypi.example", "still working: sh", ProgressPrefix + "done"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "s3cret") {
		t.Fatal("credential leaked into the progress stream")
	}
	err = run(context.Background(), t.TempDir(), nil, sh, "-c", `echo "token https://a:b@h/x failed"; exit 3`)
	if err == nil || !strings.Contains(err.Error(), "failed") || strings.Contains(err.Error(), "a:b@") {
		t.Fatalf("error must carry the redacted tail: %v", err)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestAgentHealthyDeepCheck(t *testing.T) {
	type agent struct {
		detailed, toolsets string
		toolsetsCode       int
	}
	cases := map[string]struct {
		a  agent
		ok bool
	}{
		"healthy":           {agent{`{"pid":42,"gateway_state":"running","status":"degraded"}`, `{"data":[{"name":"web","tools":["web_search"]}]}`, 200}, true},
		"no pid":            {agent{`{"gateway_state":"running"}`, `{"data":[{"name":"web","tools":["x"]}]}`, 200}, false},
		"startup failed":    {agent{`{"pid":4,"gateway_state":"startup_failed"}`, `{"data":[{"name":"web","tools":["x"]}]}`, 200}, false},
		"registry broken":   {agent{`{"pid":4}`, `{"error":"x"}`, 500}, false},
		"no tools":          {agent{`{"pid":4}`, `{"data":[{"name":"web","tools":[]}]}`, 200}, false},
		"old agent no list": {agent{`{"pid":4}`, ``, 404}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health" && r.Header.Get("Authorization") != "Bearer k" {
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case "/health":
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				case "/health/detailed":
					_, _ = w.Write([]byte(c.a.detailed))
				case "/v1/toolsets":
					w.WriteHeader(c.a.toolsetsCode)
					_, _ = w.Write([]byte(c.a.toolsets))
				default:
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			cl := &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}
			err := AgentHealthy(context.Background(), cl)
			if (err == nil) != c.ok {
				t.Fatalf("ok=%v err=%v", c.ok, err)
			}
			if err := (&OSEnv{Agent: cl}).Health(context.Background()); (err == nil) != c.ok {
				t.Fatalf("OSEnv.Health disagrees: %v", err)
			}
			if err := (&SpoolEnv{Agent: cl}).Health(context.Background()); (err == nil) != c.ok {
				t.Fatalf("SpoolEnv.Health disagrees: %v", err)
			}
		})
	}
	if AgentHealthy(context.Background(), nil) == nil {
		t.Fatal("nil client must fail")
	}
}

type lockedState struct {
	mu     sync.Mutex
	failed map[string]string
}

func (s *lockedState) AgentVersion() (string, error) { return "", nil }
func (s *lockedState) SetAgentVersion(string) error  { return nil }
func (s *lockedState) Failed(c string) string        { s.mu.Lock(); defer s.mu.Unlock(); return s.failed[c] }
func (s *lockedState) SetFailed(c, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed[c] = v
	return nil
}

func TestSwapSuccessRecordedAfterHello(t *testing.T) {
	ctl := t.TempDir()
	result := filepath.Join(ctl, SwapResultName)
	st := &lockedState{failed: map[string]string{ComponentLink: "2.0.0"}}
	oldPoll := swapPoll
	swapPoll = 5 * time.Millisecond
	defer func() { swapPoll = oldPoll }()
	swapReg.mu.Lock()
	swapReg.watching = false
	swapReg.mu.Unlock()

	ReconcileSwap(result, st, slogDiscard()) // nothing pending at startup
	if st.Failed(ComponentLink) != "2.0.0" {
		t.Fatal("no result yet: state must not change")
	}
	// hello sent -> link-ok written; the helper then reports ok.
	if err := WriteLinkOK(filepath.Join(ctl, "link-ok")); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(result, []byte(`{"version":"2.0.1","status":"ok"}`), 0o600)
	deadline := time.Now().Add(5 * time.Second)
	for st.Failed(ComponentLink) != "" {
		if time.Now().After(deadline) {
			t.Fatal("swap success after hello was not recorded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, err := os.Stat(result); !errors.Is(err, os.ErrNotExist); _, err = os.Stat(result) {
		if time.Now().After(deadline) {
			t.Fatal("result not consumed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
