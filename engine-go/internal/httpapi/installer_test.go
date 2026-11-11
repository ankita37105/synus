package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/hub/internal/provision"
)

// testReleaseKeyB64 is a syntactically valid stand-in for a stamped release key
// (32 bytes of base64: 43 characters and one "=" pad).
var testReleaseKeyB64 = strings.Repeat("A", 43) + "="

// stampedInstaller is installer content as `synus-release stamp-installer` leaves it.
func stampedInstaller(body string) string {
	return "#!/bin/bash\nRELEASE_PUBKEY_B64=\"" + testReleaseKeyB64 + "\"\n" + body
}

// unstampedInstaller is the repo template before stamping.
func unstampedInstaller(body string) string {
	return "#!/bin/bash\nRELEASE_PUBKEY_B64=\"__SYNUS_RELEASE_PUBKEY__\"\n" + body
}

func writeInstallerFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallerStampedCheck(t *testing.T) {
	cases := map[string]struct {
		body    string
		stamped bool
	}{
		"stamped":               {stampedInstaller("echo ok\n"), true},
		"template placeholder":  {unstampedInstaller("echo ok\n"), false},
		"placeholder elsewhere": {stampedInstaller("# leftover __SYNUS_RELEASE_PUBKEY__\n"), false},
		"short key":             {"RELEASE_PUBKEY_B64=\"AAAA\"\n", false},
		"indented assignment":   {"  RELEASE_PUBKEY_B64=\"" + testReleaseKeyB64 + "\"\n", false},
		"no assignment at all":  {"echo ok\n", false},
	}
	for name, c := range cases {
		if got := installerStamped([]byte(c.body)); got != c.stamped {
			t.Errorf("%s: stamped = %v, want %v", name, got, c.stamped)
		}
	}
}

func TestLoadInstallScriptPrefersStampedCandidates(t *testing.T) {
	t.Setenv(allowUnstampedEnv, "")
	dir := t.TempDir()
	explicit := writeInstallerFile(t, filepath.Join(dir, "explicit.sh"), stampedInstaller("echo explicit\n"))
	bundle := t.TempDir()
	writeInstallerFile(t, filepath.Join(bundle, "install.sh"), stampedInstaller("echo bundle\n"))
	explicitUnstamped := writeInstallerFile(t, filepath.Join(dir, "unstamped.sh"), unstampedInstaller("echo unstamped\n"))
	bundleUnstamped := t.TempDir()
	writeInstallerFile(t, filepath.Join(bundleUnstamped, "install.sh"), unstampedInstaller("echo bu\n"))

	load := func(path, bdir string) (string, error) {
		b, err := LoadInstallScript(path, bdir, "https://hub.example.com")
		return string(b), err
	}

	// The explicit stamped path wins over the bundle copy.
	if b, err := load(explicit, bundle); err != nil || !strings.Contains(b, "echo explicit") {
		t.Fatalf("explicit first: %v %q", err, b)
	}
	// An unstamped explicit path is skipped in favour of a stamped bundle copy.
	if b, err := load(explicitUnstamped, bundle); err != nil || !strings.Contains(b, "echo bundle") {
		t.Fatalf("stamped bundle after unstamped explicit: %v %q", err, b)
	}
	// A missing explicit path falls through to the bundle copy.
	if b, err := load(filepath.Join(dir, "missing.sh"), bundle); err != nil || !strings.Contains(b, "echo bundle") {
		t.Fatalf("missing explicit: %v %q", err, b)
	}
	// Only unstamped candidates: refused, never served.
	if b, err := load(explicitUnstamped, bundleUnstamped); !errors.Is(err, ErrInstallerNotStamped) || b != "" {
		t.Fatalf("unstamped only: err=%v body=%q", err, b)
	}
	// Nothing at all.
	if _, err := load("", t.TempDir()); !errors.Is(err, provision.ErrNoScript) {
		t.Fatalf("no candidates: %v", err)
	}
}

func TestLoadInstallScriptSubstitutesOnlyHubURL(t *testing.T) {
	t.Setenv(allowUnstampedEnv, "")
	body := stampedInstaller("HUB=__SYNUS_HUB_URL__ OTHER={{SYNUS_HUB_URL}} {{HUB_URL}}\n")
	p := writeInstallerFile(t, filepath.Join(t.TempDir(), "install.sh"), body)
	b, err := LoadInstallScript(p, "", "https://hub.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "HUB=https://hub.example.com OTHER={{SYNUS_HUB_URL}} {{HUB_URL}}") {
		t.Fatalf("substitution = %q", b)
	}
}

func TestLoadInstallScriptRejectsOversizedFile(t *testing.T) {
	t.Setenv(allowUnstampedEnv, "")
	p := writeInstallerFile(t, filepath.Join(t.TempDir(), "install.sh"),
		stampedInstaller(strings.Repeat("#", maxInstallerSize)))
	if _, err := LoadInstallScript(p, "", "https://hub.example.com"); !errors.Is(err, provision.ErrNoScript) {
		t.Fatalf("oversized installer: %v", err)
	}
}

func TestLoadInstallScriptDevFallbackIsOptIn(t *testing.T) {
	dir := t.TempDir()
	bundleDir := filepath.Join(dir, "bundle")
	writeInstallerFile(t, filepath.Join(bundleDir, "install.sh"), unstampedInstaller("echo bundle\n"))
	devPath := writeInstallerFile(t, filepath.Join(dir, "dev", "install.sh"),
		unstampedInstaller("echo dev __SYNUS_HUB_URL__\n"))
	saved := devInstallScriptPaths
	devInstallScriptPaths = []string{devPath}
	t.Cleanup(func() { devInstallScriptPaths = saved })

	// Flag unset: the unstamped bundle copy is refused; the dev copy is never used.
	t.Setenv(allowUnstampedEnv, "")
	if _, err := LoadInstallScript("", bundleDir, "https://hub.example.com"); !errors.Is(err, ErrInstallerNotStamped) {
		t.Fatalf("without the flag: %v", err)
	}
	// Only the exact value "1" enables the fallback.
	for _, v := range []string{"true", "yes", "0"} {
		t.Setenv(allowUnstampedEnv, v)
		if _, err := LoadInstallScript("", bundleDir, "https://hub.example.com"); !errors.Is(err, ErrInstallerNotStamped) {
			t.Fatalf("%s=%q must not enable the dev fallback: %v", allowUnstampedEnv, v, err)
		}
	}
	// Flag set: the dev copy is served unstamped (with a warning), URL substituted.
	t.Setenv(allowUnstampedEnv, "1")
	b, err := LoadInstallScript("", bundleDir, "https://hub.example.com")
	if err != nil {
		t.Fatalf("dev fallback: %v", err)
	}
	if !strings.Contains(string(b), "echo dev https://hub.example.com") {
		t.Fatalf("dev fallback body = %q", b)
	}
	// The explicitly configured path is the dev candidate too (repo file, hub run elsewhere).
	explicitDev := writeInstallerFile(t, filepath.Join(dir, "explicit-dev.sh"), unstampedInstaller("echo explicit-dev __SYNUS_HUB_URL__\n"))
	b, err = LoadInstallScript(explicitDev, filepath.Join(dir, "empty"), "https://hub.example.com")
	if err != nil || !strings.Contains(string(b), "echo explicit-dev https://hub.example.com") {
		t.Fatalf("explicit unstamped path with the flag: %v %q", err, b)
	}
	// A stamped bundle copy still wins over the dev fallback.
	writeInstallerFile(t, filepath.Join(bundleDir, "install.sh"), stampedInstaller("echo stamped\n"))
	b, err = LoadInstallScript("", bundleDir, "https://hub.example.com")
	if err != nil || !strings.Contains(string(b), "echo stamped") {
		t.Fatalf("stamped must win over dev: %v %q", err, b)
	}
}

func TestInstallScriptHandlerRefusesUnstamped(t *testing.T) {
	t.Setenv(allowUnstampedEnv, "")
	p := writeInstallerFile(t, filepath.Join(t.TempDir(), "install.sh"), unstampedInstaller("echo\n"))
	s := &server{deps: Deps{PublicURL: "https://hub.example.com", InstallScriptPath: p}}

	rec := httptest.NewRecorder()
	s.handleInstallScript(rec, httptest.NewRequest(http.MethodGet, "/install.sh", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"installer_not_stamped"`) {
		t.Fatalf("unstamped /install.sh = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "echo") {
		t.Fatal("unstamped script body leaked into the response")
	}

	// The provisioning precheck refuses the same way, before any server row or token exists.
	rec = httptest.NewRecorder()
	if s.requireInstaller(rec) {
		t.Fatal("requireInstaller accepted an unstamped installer")
	}
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "installer_not_stamped") {
		t.Fatalf("requireInstaller = %d %s", rec.Code, rec.Body.String())
	}

	// Stamped (what synus-release stamp-installer produces), it is served with the hub URL.
	writeInstallerFile(t, p, stampedInstaller("echo __SYNUS_HUB_URL__\n"))
	rec = httptest.NewRecorder()
	s.handleInstallScript(rec, httptest.NewRequest(http.MethodGet, "/install.sh", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "echo https://hub.example.com") {
		t.Fatalf("stamped /install.sh = %d %s", rec.Code, rec.Body.String())
	}
}
