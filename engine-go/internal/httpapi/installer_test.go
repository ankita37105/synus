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

func TestLoadInstallScriptCandidateOrder(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	dir := t.TempDir()
	explicit := writeInstallerFile(t, filepath.Join(dir, "explicit.sh"), "echo explicit\n")
	vol := t.TempDir()
	writeInstallerFile(t, filepath.Join(vol, "install.sh"), "echo volume\n")
	writeInstallerFile(t, filepath.Join(builtin, "install.sh"), "echo builtin\n")

	load := func(path, bdir string) string {
		b, err := LoadInstallScript(path, bdir, "https://hub.example.com")
		if err != nil {
			t.Fatalf("load(%q,%q): %v", path, bdir, err)
		}
		return string(b)
	}
	if b := load(explicit, vol); !strings.Contains(b, "echo explicit") {
		t.Fatalf("explicit first: %q", b)
	}
	if b := load(filepath.Join(dir, "missing.sh"), vol); !strings.Contains(b, "echo volume") {
		t.Fatalf("volume second: %q", b)
	}
	if b := load("", t.TempDir()); !strings.Contains(b, "echo builtin") {
		t.Fatalf("builtin last: %q", b)
	}
	if b := load("", ""); !strings.Contains(b, "echo builtin") {
		t.Fatalf("no dirs: %q", b)
	}
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir())
	if _, err := LoadInstallScript("", t.TempDir(), "https://hub.example.com"); !errors.Is(err, provision.ErrNoScript) {
		t.Fatalf("nothing anywhere: %v", err)
	}
}

func TestLoadInstallScriptSubstitutesOnlyHubURL(t *testing.T) {
	body := "HUB=__SYNUS_HUB_URL__ OTHER={{SYNUS_HUB_URL}} {{HUB_URL}} KEY=__SYNUS_RELEASE_PUBKEY__\n"
	p := writeInstallerFile(t, filepath.Join(t.TempDir(), "install.sh"), body)
	b, err := LoadInstallScript(p, "", "https://hub.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "HUB=https://hub.example.com OTHER={{SYNUS_HUB_URL}} {{HUB_URL}} KEY=__SYNUS_RELEASE_PUBKEY__\n" {
		t.Fatalf("substitution = %q", b)
	}
}

func TestLoadInstallScriptRejectsOversizedFile(t *testing.T) {
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir())
	p := writeInstallerFile(t, filepath.Join(t.TempDir(), "install.sh"), strings.Repeat("#", maxInstallerSize+1))
	if _, err := LoadInstallScript(p, "", "https://hub.example.com"); !errors.Is(err, provision.ErrNoScript) {
		t.Fatalf("oversized installer: %v", err)
	}
}

func TestInstallScriptHandlerServesAnyScript(t *testing.T) {
	// No stamping step any more: an installer without a release key is served as-is.
	p := writeInstallerFile(t, filepath.Join(t.TempDir(), "install.sh"), "echo __SYNUS_HUB_URL__\n")
	s := &server{deps: Deps{PublicURL: "https://hub.example.com", InstallScriptPath: p}}
	rec := httptest.NewRecorder()
	s.handleInstallScript(rec, httptest.NewRequest(http.MethodGet, "/install.sh", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "echo https://hub.example.com\n" {
		t.Fatalf("/install.sh = %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	if !s.requireInstaller(rec) {
		t.Fatalf("requireInstaller refused: %d %s", rec.Code, rec.Body.String())
	}
}
