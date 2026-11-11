package update

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/synus/link/internal/hubapi"
)

// fakeEnv is an in-memory host: a set of version dirs and a current pointer.
type fakeEnv struct {
	current  string
	versions map[string]bool
	bundle   string // sha the "download" will hash to
	calls    []string

	failExtract, failInstall bool
	healthy                  map[string]bool // version -> healthy
	failRestartFor           map[string]bool

	// X-Synus-* headers the fake hub serves with the bundle ("" = absent).
	hdrSHA, hdrVersion string
}

// fakeState is an in-memory StateStore.
type fakeState struct {
	version string
	failed  map[string]string
}

func (s *fakeState) AgentVersion() (string, error)  { return s.version, nil }
func (s *fakeState) SetAgentVersion(v string) error { s.version = v; return nil }
func (s *fakeState) Failed(c string) string         { return s.failed[c] }
func (s *fakeState) SetFailed(c, v string) error    { s.failed[c] = v; return nil }

func newFake(current string) *fakeEnv {
	return &fakeEnv{
		current: current, versions: map[string]bool{current: current != ""},
		healthy: map[string]bool{}, failRestartFor: map[string]bool{},
	}
}

func (f *fakeEnv) rec(s string) { f.calls = append(f.calls, s) }

func (f *fakeEnv) CurrentVersion() (string, error) { return f.current, nil }
func (f *fakeEnv) Fetch(ctx context.Context, v string) (*hubapi.Artifact, error) {
	f.rec("fetch:" + v)
	return &hubapi.Artifact{Path: "/tmp/" + v + ".tgz", SHA256: f.hdrSHA, Version: f.hdrVersion}, nil
}
func (f *fakeEnv) SHA256(string) (string, error) { return f.bundle, nil }
func (f *fakeEnv) Cleanup(string)                { f.rec("cleanup") }
func (f *fakeEnv) Extract(_ context.Context, _, v, _ string) error {
	f.rec("extract:" + v)
	if f.failExtract {
		return errors.New("bad tar")
	}
	f.versions[v] = true
	return nil
}
func (f *fakeEnv) Install(_ context.Context, v string) error {
	f.rec("install:" + v)
	if f.failInstall {
		return errors.New("uv failed")
	}
	return nil
}
func (f *fakeEnv) Activate(v string) error {
	f.rec("activate:" + v)
	if !f.versions[v] {
		return errors.New("no such version")
	}
	f.current = v
	return nil
}
func (f *fakeEnv) RemoveVersion(v string) error {
	f.rec("remove:" + v)
	delete(f.versions, v)
	return nil
}
func (f *fakeEnv) RestartAgent(context.Context) error {
	f.rec("restart@" + f.current)
	if f.failRestartFor[f.current] {
		return errors.New("restart failed")
	}
	return nil
}
func (f *fakeEnv) Health(context.Context) error {
	if f.healthy[f.current] {
		return nil
	}
	return errors.New("connection refused")
}

const goodSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func newUpdater(e *fakeEnv) *Updater {
	return &Updater{Env: e, State: &fakeState{version: e.current, failed: map[string]string{}},
		HealthAttempts: 3, HealthInterval: time.Millisecond, Sleep: func(context.Context, time.Duration) {}}
}

func touched(e *fakeEnv) bool {
	for _, c := range e.calls {
		for _, p := range []string{"extract", "install", "activate", "restart"} {
			if strings.HasPrefix(c, p) {
				return true
			}
		}
	}
	return false
}

func TestApplySuccess(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.healthy["1.0.1"] = true
	res, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err != nil || res.Version != "1.0.1" || res.Previous != "1.0.0" || res.RolledBack {
		t.Fatalf("%+v %v", res, err)
	}
	if e.current != "1.0.1" || !e.versions["1.0.0"] {
		t.Fatal("previous version must be kept for rollback")
	}
}

func TestHubAnnouncementMismatches(t *testing.T) {
	cases := map[string]struct {
		mut  func(*fakeEnv)
		code string
	}{
		"header sha differs":     {func(e *fakeEnv) { e.hdrSHA = strings.Repeat("c", 64) }, "sha256_mismatch"},
		"header version differs": {func(e *fakeEnv) { e.hdrVersion = "0.9.0" }, "version_mismatch"},
		"file differs":           {func(e *fakeEnv) { e.bundle = strings.Repeat("b", 64) }, "sha256_mismatch"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newFake("1.0.0")
			e.bundle = goodSHA
			e.healthy["1.0.1"] = true
			c.mut(e)
			u := newUpdater(e)
			_, err := u.Apply(context.Background(), "agent", "1.0.1", goodSHA)
			var ue *Error
			if !errors.As(err, &ue) || ue.Code != c.code {
				t.Fatalf("want code %s, got %v", c.code, err)
			}
			if touched(e) || e.current != "1.0.0" {
				t.Fatalf("host touched after rejection: %v", e.calls)
			}
			if got := Public(err); got != "update failed: "+c.code {
				t.Fatalf("public error %q", got)
			}
			if u.State.Failed("agent") != "1.0.1" {
				t.Fatal("rejected version not remembered as failed")
			}
		})
	}
}

func TestFailedVersionNotRetriedUntilDifferentOne(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.healthy["1.0.0"] = true // 1.0.1 never becomes healthy -> rollback
	u := newUpdater(e)
	if _, err := u.Apply(context.Background(), "agent", "1.0.1", goodSHA); err == nil {
		t.Fatal("expected rollback")
	}
	if u.State.Failed("agent") != "1.0.1" {
		t.Fatal("failure not recorded")
	}
	n := len(e.calls)
	_, err := u.Apply(context.Background(), "agent", "1.0.1", goodSHA)
	var ue *Error
	if !errors.As(err, &ue) || ue.Code != CodePreviouslyFailed || len(e.calls) != n {
		t.Fatalf("retry was not refused without work: %v calls=%v", err, e.calls[n:])
	}
	// A different announcement is attempted and, on success, clears the memory.
	e.healthy["1.0.2"] = true
	if _, err := u.Apply(context.Background(), "agent", "1.0.2", goodSHA); err != nil {
		t.Fatal(err)
	}
	if u.State.Failed("agent") != "" {
		t.Fatal("failure memory not cleared by a successful update")
	}
}

func TestSuccessRecordsVersion(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.healthy["1.0.1"] = true
	u := newUpdater(e)
	if _, err := u.Apply(context.Background(), "", "1.0.1", goodSHA); err != nil { // "" = agent
		t.Fatal(err)
	}
	if v, _ := u.State.AgentVersion(); v != "1.0.1" {
		t.Fatal(v)
	}
}

func TestRollbackKeepsOldVersion(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.healthy["1.0.0"] = true
	u := newUpdater(e)
	if _, err := u.Apply(context.Background(), "agent", "1.0.1", goodSHA); err == nil {
		t.Fatal("expected rollback")
	}
	if v, _ := u.State.AgentVersion(); v != "1.0.0" {
		t.Fatalf("failed update must not advance the version: %s", v)
	}
}

func TestApplyInstallFailureLeavesCurrent(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.failInstall = true
	res, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err == nil || e.current != "1.0.0" || e.versions["1.0.1"] || res.RolledBack {
		t.Fatalf("%+v %v current=%s versions=%v", res, err, e.current, e.versions)
	}
	for _, c := range e.calls {
		if strings.HasPrefix(c, "restart") {
			t.Fatal("agent must not be restarted when install fails")
		}
	}
	if Public(err) != "update failed: install_failed" || strings.Contains(Public(err), "uv failed") {
		t.Fatalf("details leaked to the hub: %q", Public(err))
	}
}

func TestApplyExtractFailure(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.failExtract = true
	if _, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA); err == nil || e.current != "1.0.0" {
		t.Fatal(err)
	}
}

func TestApplyUnhealthyRollsBack(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.healthy["1.0.0"] = true // new version never becomes healthy
	res, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err == nil || !strings.Contains(err.Error(), "rolled back to 1.0.0") {
		t.Fatal(err)
	}
	if !res.RolledBack || res.Version != "1.0.0" || e.current != "1.0.0" {
		t.Fatalf("%+v current=%s", res, e.current)
	}
	if e.versions["1.0.1"] {
		t.Fatal("failed version should be removed")
	}
	n := strings.Join(e.calls, ",")
	if !strings.Contains(n, "restart@1.0.1") || !strings.Contains(n, "restart@1.0.0") {
		t.Fatalf("calls: %v", e.calls)
	}
}

func TestApplyRestartFailureRollsBack(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	e.healthy["1.0.0"] = true
	e.failRestartFor["1.0.1"] = true
	res, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err == nil || !res.RolledBack || e.current != "1.0.0" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestApplyRollbackAlsoUnhealthy(t *testing.T) {
	e := newFake("1.0.0")
	e.bundle = goodSHA
	res, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err == nil || !strings.Contains(err.Error(), "not healthy") || !res.RolledBack {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestApplyNoPreviousCannotRollBack(t *testing.T) {
	e := newFake("")
	e.bundle = goodSHA
	_, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err == nil || !strings.Contains(err.Error(), "no previous version") {
		t.Fatal(err)
	}
}

func TestApplySameVersionIsIdempotent(t *testing.T) {
	e := newFake("1.0.0")
	e.healthy["1.0.0"] = true
	if _, err := newUpdater(e).Apply(context.Background(), "agent", "1.0.0", goodSHA); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 0 {
		t.Fatalf("no work expected: %v", e.calls)
	}
}

func TestApplyRejectsBadInput(t *testing.T) {
	e := newFake("1.0.0")
	u := newUpdater(e)
	for _, v := range []string{"", "../etc", "a/b", "..", "v1 2", ".hidden", strings.Repeat("a", 100)} {
		if _, err := u.Apply(context.Background(), "agent", v, goodSHA); err == nil {
			t.Errorf("version %q accepted", v)
		}
	}
	if _, err := u.Apply(context.Background(), "agent", "1.2.3", "xyz"); err == nil {
		t.Error("bad sha accepted")
	}
	if len(e.calls) != 0 {
		t.Fatal(fmt.Sprint("touched host: ", e.calls))
	}
}
