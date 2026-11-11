package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

type entry struct {
	name, body, link string
	typ              byte
	size             int64 // overrides len(body) in the header when > 0
	mode             int64
}

func makeTarGz(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link}
		if e.mode != 0 {
			h.Mode = e.mode
		}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if typ == tar.TypeDir {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			_, _ = tw.Write([]byte(e.body))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestExtractRejectsUnsafe(t *testing.T) {
	cases := map[string][]entry{
		"traversal":       {{name: "../evil", body: "x"}},
		"nested traverse": {{name: "a/../../evil", body: "x"}},
		"absolute":        {{name: "/etc/passwd", body: "x"}},
		"backslash":       {{name: `..\evil`, body: "x"}},
		"symlink escape":  {{name: "l", typ: tar.TypeSymlink, link: "../../outside"}},
		"symlink abs":     {{name: "l", typ: tar.TypeSymlink, link: "/etc"}},
		// Even a harmless-looking internal symlink is refused: no links at all.
		"symlink inside": {{name: "a", body: "x"}, {name: "l", typ: tar.TypeSymlink, link: "a"}},
		"write through symlink": {
			{name: "l", typ: tar.TypeSymlink, link: "/tmp"}, {name: "l/pwned", body: "x"}},
		"hardlink":     {{name: "a", body: "x"}, {name: "h", typ: tar.TypeLink, link: "a"}},
		"hardlink out": {{name: "h", typ: tar.TypeLink, link: "/etc/shadow"}},
		"device":       {{name: "dev", typ: tar.TypeChar}},
		"fifo":         {{name: "f", typ: tar.TypeFifo}},
		"duplicate":    {{name: "a", body: "x"}, {name: "a", body: "y"}},
	}
	for name, es := range cases {
		t.Run(name, func(t *testing.T) {
			dest := t.TempDir()
			if err := ExtractTarGz(bytes.NewReader(makeTarGz(t, es)), dest); err == nil {
				t.Fatal("expected rejection")
			}
			if _, err := os.Lstat(filepath.Join(dest, "l")); err == nil {
				t.Fatal("a link was created before the rejection")
			}
		})
	}
}

func TestExtractCapsAndModes(t *testing.T) {
	dest := t.TempDir()
	if err := ExtractTarGz(bytes.NewReader(makeTarGz(t, []entry{{name: "suid", body: "x", mode: 0o4777}})), dest); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(dest, "suid"))
		if fi.Mode()&os.ModeSetuid != 0 || fi.Mode().Perm()&0o022 != 0 {
			t.Fatalf("mode %v", fi.Mode())
		}
	}
	// A header claiming more than the per-entry cap is refused before copying anything.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "big", Typeflag: tar.TypeReg, Mode: 0o644, Size: maxEntryBytes + 1})
	_ = gz.Close()
	if err := ExtractTarGz(bytes.NewReader(buf.Bytes()), t.TempDir()); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("size cap: %v", err)
	}
}

func TestExtractOKAndFlatten(t *testing.T) {
	data := makeTarGz(t, []entry{
		{name: "synus-agent-1.0.0/", typ: tar.TypeDir},
		{name: "synus-agent-1.0.0/pyproject.toml", body: "[project]"},
		{name: "synus-agent-1.0.0/scripts/synus/x.sh", body: "echo"},
	})
	home := t.TempDir()
	tb := filepath.Join(home, "b.tgz")
	_ = os.WriteFile(tb, data, 0o600)
	o := &OSEnv{Home: home}
	if err := o.Extract(context.Background(), tb, "1.0.0", strings.Repeat("0", 64)); err == nil {
		t.Fatal("the apply side must re-check the sha256")
	}
	sum, _ := FileSHA256(tb)
	if err := o.Extract(context.Background(), tb, "1.0.0", sum); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "versions", "1.0.0", "pyproject.toml")); err != nil {
		t.Fatal("wrapper dir should be flattened:", err)
	}
	if _, err := os.Stat(filepath.Join(home, "versions", "1.0.0.partial")); err == nil {
		t.Fatal("staging dir left behind")
	}
	// Garbage input is an error, not a panic.
	_ = os.WriteFile(tb, []byte("nope"), 0o600)
	sum, _ = FileSHA256(tb)
	if err := o.Extract(context.Background(), tb, "1.0.1", sum); err == nil {
		t.Fatal("expected gzip error")
	}
}

func TestSHA256(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(p, []byte("abc"), 0o600)
	got, err := (&OSEnv{}).SHA256(p)
	if err != nil || got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(got, err)
	}
}

func TestActivateAndCurrentVersion(t *testing.T) {
	home := t.TempDir()
	o := &OSEnv{Home: home}
	for _, v := range []string{"1.0.0", "1.1.0"} {
		_ = os.MkdirAll(filepath.Join(home, "versions", v), 0o755)
	}
	if v, err := o.CurrentVersion(); v != "" || err != nil {
		t.Fatal(v, err)
	}
	if err := o.Activate("1.0.0"); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks unavailable:", err)
		}
		t.Fatal(err)
	}
	if v, _ := o.CurrentVersion(); v != "1.0.0" {
		t.Fatal(v)
	}
	if err := o.Activate("1.1.0"); err != nil {
		t.Fatal(err)
	}
	if v, _ := o.CurrentVersion(); v != "1.1.0" {
		t.Fatal(v)
	}
	if err := o.RemoveVersion("1.1.0"); err == nil {
		t.Fatal("must refuse to remove active version")
	}
	if err := o.RemoveVersion("1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := o.Activate("9.9.9"); err == nil {
		t.Fatal("activating a missing version must fail")
	}
	if err := o.Activate("../x"); err == nil {
		t.Fatal("bad version activated")
	}
}

func writeBundle(t *testing.T, home, version string, files ...string) string {
	t.Helper()
	dir := filepath.Join(home, "versions", version)
	_ = os.MkdirAll(filepath.Join(dir, "scripts", "synus"), 0o755)
	for _, f := range files {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(f, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(f)), []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

type ranCmd struct {
	line string
	env  string
}

func TestInstallFollowsRequirements(t *testing.T) {
	home := t.TempDir()
	dir := writeBundle(t, home, "2.0.0", "pyproject.toml", "uv.lock",
		"scripts/synus/preflight.sh", "scripts/synus/install_overlay.sh")
	var cmds []ranCmd
	o := &OSEnv{Home: home, Run: func(_ context.Context, d string, env []string, name string, args ...string) error {
		if d != dir {
			t.Errorf("command ran in %s, want the bundle dir %s", d, dir)
		}
		cmds = append(cmds, ranCmd{
			line: strings.TrimSuffix(filepath.Base(name), ".exe") + " " + strings.Join(args, " "),
			env:  strings.Join(env, ";"),
		})
		return nil
	}}
	if err := o.Install(context.Background(), "2.0.0"); err != nil {
		t.Fatal(err)
	}
	venv := filepath.Join(dir, ".venv")
	want := []string{
		"bash " + filepath.Join(dir, "scripts", "synus", "preflight.sh") + " --json --install-dir " + home,
		"uv python install --no-bin --no-registry 3.14",
		"uv sync --locked --no-dev --python 3.14 --extra messaging",
		"bash " + filepath.Join(dir, "scripts", "synus", "install_overlay.sh"),
		"synus --version",
	}
	if len(cmds) != len(want) {
		t.Fatalf("got %d commands: %v", len(cmds), cmds)
	}
	for i, w := range want {
		if cmds[i].line != w {
			t.Errorf("command %d = %q, want %q", i, cmds[i].line, w)
		}
		for _, e := range []string{"SYNUS_HOME=" + home, "SYNUS_VERSION=2.0.0", "UV_PROJECT_ENVIRONMENT=" + venv,
			"UV_PYTHON_INSTALL_DIR=" + filepath.Join(home, "python"), "UV_PYTHON_PREFERENCE=only-managed"} {
			if !strings.Contains(cmds[i].env, e) {
				t.Errorf("command %d env lacks %s: %s", i, e, cmds[i].env)
			}
		}
	}
	// Only the overlay hook gets the venv interpreter.
	for i, c := range cmds {
		has := strings.Contains(c.env, "SYNUS_PYTHON="+filepath.Join(venv, "bin", "python"))
		if has != (i == 3) {
			t.Errorf("command %d SYNUS_PYTHON presence = %v", i, has)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "python")); err != nil {
		t.Errorf("python install dir not created: %v", err)
	}
}

func TestInstallStopsOnFailure(t *testing.T) {
	for _, failAt := range []string{"preflight.sh", "python install", "sync", "install_overlay.sh", "--version"} {
		t.Run(failAt, func(t *testing.T) {
			home := t.TempDir()
			writeBundle(t, home, "2.0.0", "pyproject.toml", "uv.lock", "scripts/synus/preflight.sh", "scripts/synus/install_overlay.sh")
			var n int
			o := &OSEnv{Home: home, Run: func(_ context.Context, _ string, _ []string, name string, args ...string) error {
				n++
				if strings.Contains(name+" "+strings.Join(args, " "), failAt) {
					return errors.New("boom")
				}
				return nil
			}}
			err := o.Install(context.Background(), "2.0.0")
			if err == nil {
				t.Fatal("expected an error")
			}
			if failAt == "preflight.sh" && (n != 1 || !strings.Contains(err.Error(), "preflight")) {
				t.Fatalf("preflight failure must stop everything with a clear message: n=%d err=%v", n, err)
			}
		})
	}
}

func TestInstallRefusesProjectWithoutLock(t *testing.T) {
	home := t.TempDir()
	writeBundle(t, home, "2.0.0", "pyproject.toml")
	o := &OSEnv{Home: home, Run: func(context.Context, string, []string, string, ...string) error {
		t.Error("nothing may run for an unlocked project")
		return nil
	}}
	if err := o.Install(context.Background(), "2.0.0"); err == nil || !strings.Contains(err.Error(), "uv.lock") {
		t.Fatal(err)
	}
}

func TestInstallOverlayOnlyBundle(t *testing.T) {
	home := t.TempDir()
	writeBundle(t, home, "2.0.0", "scripts/synus/install_overlay.sh")
	var cmds []string
	o := &OSEnv{Home: home, Run: func(_ context.Context, _ string, env []string, name string, args ...string) error {
		cmds = append(cmds, name)
		if strings.Contains(strings.Join(env, ";"), "SYNUS_PYTHON=") {
			t.Error("no venv, so no SYNUS_PYTHON")
		}
		return nil
	}}
	if err := o.Install(context.Background(), "2.0.0"); err != nil || len(cmds) != 1 || cmds[0] != "bash" {
		t.Fatal(cmds, err)
	}
}

func TestVenvIsPerVersion(t *testing.T) {
	o := &OSEnv{Home: "/h"}
	if a, b := o.VenvDir("1.0.0"), o.VenvDir("1.1.0"); a == b || filepath.Dir(a) != o.versionDir("1.0.0") {
		t.Fatal(a, b)
	}
}

func TestServicesTriggerAndConfirmRestart(t *testing.T) {
	ctl := t.TempDir()
	var pid atomic.Int64
	pid.Store(100)
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Emulate the root path unit: the trigger file appearing restarts the agent once.
		if _, err := os.Stat(filepath.Join(ctl, TriggerRestartAgent)); err == nil {
			pid.CompareAndSwap(100, 200)
		}
		_, _ = w.Write([]byte(`{"status":"ok","pid":` + strconv.FormatInt(pid.Load(), 10) + `}`))
	}))
	defer agent.Close()
	s := &Services{CtlDir: ctl, Agent: &hermes.Client{BaseURL: agent.URL}, Poll: 10 * time.Millisecond, RestartTimeout: 3 * time.Second}
	if err := s.RestartAgent(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pid.Load() != 200 {
		t.Fatal("restart not observed")
	}
	// No pid change -> an error, never a false success.
	s.RestartTimeout = 100 * time.Millisecond
	if err := s.RestartAgent(context.Background()); err == nil {
		t.Fatal("restart reported success although the pid never changed")
	}
	down := false
	s.Shutdown = func() { down = true }
	_ = s.DisableLink(context.Background())
	if !down {
		t.Fatal("DisableLink must stop the daemon")
	}
}
