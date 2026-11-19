package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A pinned (rolled back) release serves its own install.sh; the pin ends when a
// newer release is published, exactly like updates.Source.resolve.
func TestLoadInstallScriptServesPinnedRelease(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	writeInstallerFile(t, filepath.Join(builtin, "manifest.json"), `{"agent":{"version":"a2"},"link":{"version":"l2"}}`)
	writeInstallerFile(t, filepath.Join(builtin, "install.sh"), "echo latest\n")
	vol := t.TempDir()
	old := filepath.Join(vol, "history", "a1__l1")
	writeInstallerFile(t, filepath.Join(old, "manifest.json"), `{"agent":{"version":"a1"},"link":{"version":"l1"}}`)
	writeInstallerFile(t, filepath.Join(old, "install.sh"), "echo pinned\n")
	pin := filepath.Join(vol, "history", "pinned.json")

	load := func() string {
		t.Helper()
		b, err := LoadInstallScript("", vol, "https://hub.example.com")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if b := load(); !strings.Contains(b, "echo latest") {
		t.Fatalf("no pin: %q", b)
	}
	writeInstallerFile(t, pin, `{"id":"a1__l1","latest":"a2__l2"}`)
	if b := load(); !strings.Contains(b, "echo pinned") {
		t.Fatalf("pinned: %q", b)
	}
	// An explicit SYNUS_INSTALL_SCRIPT still wins.
	explicit := writeInstallerFile(t, filepath.Join(t.TempDir(), "x.sh"), "echo explicit\n")
	if b, _ := LoadInstallScript(explicit, vol, "https://hub.example.com"); !strings.Contains(string(b), "echo explicit") {
		t.Fatalf("explicit: %q", b)
	}
	// A newer release was published after the pin: the pin no longer applies.
	writeInstallerFile(t, pin, `{"id":"a1__l1","latest":"a0__l0"}`)
	if b := load(); !strings.Contains(b, "echo latest") {
		t.Fatalf("stale pin: %q", b)
	}
	// Unsafe ids and pinned releases without an install.sh fall back.
	writeInstallerFile(t, pin, `{"id":"../a1__l1","latest":"a2__l2"}`)
	if b := load(); !strings.Contains(b, "echo latest") {
		t.Fatalf("unsafe pin: %q", b)
	}
	if err := os.Remove(filepath.Join(old, "install.sh")); err != nil {
		t.Fatal(err)
	}
	writeInstallerFile(t, pin, `{"id":"a1__l1","latest":"a2__l2"}`)
	if b := load(); !strings.Contains(b, "echo latest") {
		t.Fatalf("pinned release without install.sh: %q", b)
	}
}
