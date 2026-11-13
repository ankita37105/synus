package update

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// swapScript extracts the root helper embedded in deploy/node/install.sh.
func swapScript(t *testing.T) string {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "..", "deploy", "node", "install.sh"))
	if err != nil {
		t.Skip("install.sh not available:", err)
	}
	defer f.Close()
	var out []string
	in := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.Contains(line, "<<'SWAP'"):
			in = true
		case in && line == "SWAP":
			return strings.Join(out, "\n") + "\n"
		case in:
			out = append(out, line)
		}
	}
	t.Fatal("swap script not found in install.sh")
	return ""
}

type swapEnv struct {
	dir, script, bin, ctl, tmp, log string
}

func newSwapEnv(t *testing.T) *swapEnv {
	for _, tool := range []string{"bash", "sha256sum", "sed", "cp", "mktemp", "timeout", "seq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs", tool)
		}
	}
	dir := t.TempDir()
	e := &swapEnv{dir: dir, script: filepath.Join(dir, "swap.sh"), bin: filepath.Join(dir, "bin", "synus-link"),
		ctl: filepath.Join(dir, "state", "ctl"), tmp: filepath.Join(dir, "state", "tmp"), log: filepath.Join(dir, "systemctl.log")}
	for _, d := range []string{filepath.Dir(e.bin), e.ctl, e.tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(e.script, []byte(swapScript(t)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.bin, []byte("OLD"), 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

// fakeSystemctl logs each call; when connect is set it plays the part of a new binary that
// reconnects (writes the sha256 of the installed binary to link-ok).
func (e *swapEnv) systemctl(t *testing.T, connect bool) string {
	p := filepath.Join(e.dir, "systemctl")
	body := "#!/bin/bash\necho \"$*\" >> '" + toSlash(e.log) + "'\n"
	if connect {
		body += "sha256sum '" + toSlash(e.bin) + "' | awk '{print $1}' > '" + toSlash(filepath.Join(e.ctl, "link-ok")) + "'\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func toSlash(p string) string { return filepath.ToSlash(p) }

func (e *swapEnv) request(t *testing.T, version, sha string) {
	req := `{"version":"` + version + `","sha256":"` + sha + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(e.ctl, "swap-link-request"), []byte(req), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e *swapEnv) run(t *testing.T, systemctl string) error {
	cmd := exec.Command("bash", toSlash(e.script))
	cmd.Env = append(os.Environ(),
		"SYNUS_SWAP_STATE="+toSlash(filepath.Join(e.dir, "state")), "SYNUS_SWAP_BIN="+toSlash(e.bin),
		"SYNUS_SWAP_SYSTEMCTL="+toSlash(systemctl), "SYNUS_SWAP_WAIT=2")
	out, err := cmd.CombinedOutput()
	t.Logf("swap helper output:\n%s", out)
	return err
}

func (e *swapEnv) read(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

func (e *swapEnv) restarts(t *testing.T) int {
	return strings.Count(e.read(t, e.log), "restart synus-link.service")
}

func (e *swapEnv) vaultdRestarts(t *testing.T) int {
	return strings.Count(e.read(t, e.log), "try-restart synus-vaultd.service")
}

func TestSwapScriptSuccess(t *testing.T) {
	e := newSwapEnv(t)
	_ = os.WriteFile(filepath.Join(e.tmp, "synus-link.new"), []byte("NEW"), 0o600)
	e.request(t, "2.0.0+abc", hexSHA([]byte("NEW")))
	if err := e.run(t, e.systemctl(t, true)); err != nil {
		t.Fatal(err)
	}
	if e.read(t, e.bin) != "NEW" || e.read(t, e.bin+".prev") != "OLD" {
		t.Fatalf("bin=%q prev=%q", e.read(t, e.bin), e.read(t, e.bin+".prev"))
	}
	if r := e.read(t, filepath.Join(e.ctl, "swap-link-result")); !strings.Contains(r, `"status":"ok"`) || !strings.Contains(r, "2.0.0+abc") {
		t.Fatalf("result %q", r)
	}
	if e.restarts(t) != 1 {
		t.Fatalf("restarts: %s", e.read(t, e.log))
	}
	// synus-vaultd is the same binary: it is restarted (only if running) after the swap.
	if e.vaultdRestarts(t) != 1 {
		t.Fatalf("vaultd restarts: %s", e.read(t, e.log))
	}
	if _, err := os.Stat(filepath.Join(e.ctl, "swap-link-request")); err == nil {
		t.Fatal("request not consumed")
	}
}

func TestSwapScriptRollsBackWhenNewBinaryNeverReconnects(t *testing.T) {
	e := newSwapEnv(t)
	_ = os.WriteFile(filepath.Join(e.tmp, "synus-link.new"), []byte("NEW"), 0o600)
	e.request(t, "2.0.0+abc", hexSHA([]byte("NEW")))
	if err := e.run(t, e.systemctl(t, false)); err == nil {
		t.Fatal("a failed swap must make the helper exit non-zero")
	}
	if e.read(t, e.bin) != "OLD" {
		t.Fatalf("previous binary not restored: %q", e.read(t, e.bin))
	}
	if r := e.read(t, filepath.Join(e.ctl, "swap-link-result")); !strings.Contains(r, `"status":"rolled_back"`) {
		t.Fatalf("result %q", r)
	}
	if e.restarts(t) != 2 {
		t.Fatalf("want a restart for the new and for the restored binary: %s", e.read(t, e.log))
	}
	if e.vaultdRestarts(t) != 2 {
		t.Fatalf("vaultd must follow the link binary on rollback too: %s", e.read(t, e.log))
	}
}

func TestSwapScriptRefusesShaMismatch(t *testing.T) {
	e := newSwapEnv(t)
	_ = os.WriteFile(filepath.Join(e.tmp, "synus-link.new"), []byte("NEW"), 0o600)
	e.request(t, "2.0.0+abc", hexSHA([]byte("something else")))
	if err := e.run(t, e.systemctl(t, true)); err == nil {
		t.Fatal("sha256 mismatch accepted")
	}
	if e.vaultdRestarts(t) != 0 {
		t.Fatal("vaultd restarted without a swap")
	}
	if e.read(t, e.bin) != "OLD" || e.restarts(t) != 0 {
		t.Fatalf("binary touched or service restarted (%d)", e.restarts(t))
	}
}

func TestSwapScriptRefusesBadRequestAndSymlink(t *testing.T) {
	e := newSwapEnv(t)
	sysctl := e.systemctl(t, true)
	_ = os.WriteFile(filepath.Join(e.tmp, "synus-link.new"), []byte("NEW"), 0o600)
	for _, bad := range []string{
		`{"version":"../x","sha256":"` + hexSHA([]byte("NEW")) + `"}`,
		`{"version":"2.0.0","sha256":"xyz"}`,
		`garbage`,
	} {
		_ = os.WriteFile(filepath.Join(e.ctl, "swap-link-request"), []byte(bad), 0o600)
		if err := e.run(t, sysctl); err == nil {
			t.Fatalf("bad request accepted: %s", bad)
		}
	}
	if e.read(t, e.bin) != "OLD" || e.restarts(t) != 0 {
		t.Fatal("binary touched by a bad request")
	}
	// No request at all is a clean no-op (the path unit also fires when the request is removed).
	if err := e.run(t, sysctl); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A symlink as the staged binary must never be followed.
	secret := filepath.Join(e.dir, "secret")
	_ = os.WriteFile(secret, []byte("TOP SECRET"), 0o600)
	_ = os.Remove(filepath.Join(e.tmp, "synus-link.new"))
	if err := os.Symlink(secret, filepath.Join(e.tmp, "synus-link.new")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	e.request(t, "2.0.0+abc", hexSHA([]byte("TOP SECRET")))
	if err := e.run(t, sysctl); err == nil {
		t.Fatal("symlinked staged binary accepted")
	}
	if e.read(t, e.bin) != "OLD" {
		t.Fatal("binary replaced through a symlink")
	}
}
