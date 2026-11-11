package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/hub/internal/provision"
)

// Tests for the built-in release fallback (SYNUS_BUILTIN_BUNDLE_DIR): the bundle
// volume wins when it holds a manifest or a file; the image's release is used
// otherwise.

func fbWrite(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fbRelease writes a manifest.json listing one agent bundle (and returns its sha256).
func fbRelease(t *testing.T, dir, ver string, body []byte) string {
	t.Helper()
	file := "synus-agent-" + ver + ".tar.gz"
	fbWrite(t, filepath.Join(dir, file), body)
	sum := sha256.Sum256(body)
	m := map[string]any{
		"latest":   ver,
		"versions": map[string]any{ver: map[string]any{"file": file, "sha256": hex.EncodeToString(sum[:])}},
		"link":     map[string]any{},
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	fbWrite(t, filepath.Join(dir, "manifest.json"), b)
	return hex.EncodeToString(sum[:])
}

func TestReleaseDirPrefersVolumeThenBuiltin(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	vol := t.TempDir()

	// Neither has a manifest: the volume dir is returned unchanged.
	if got := releaseDir(vol); got != vol {
		t.Fatalf("no manifests: got %q, want %q", got, vol)
	}
	// Only the built-in release has one.
	fbWrite(t, filepath.Join(builtin, "manifest.json"), []byte("{}"))
	if got := releaseDir(vol); got != builtin {
		t.Fatalf("builtin only: got %q, want %q", got, builtin)
	}
	// Once the volume has a manifest it wins.
	fbWrite(t, filepath.Join(vol, "manifest.json"), []byte("{}"))
	if got := releaseDir(vol); got != vol {
		t.Fatalf("volume manifest must win: got %q", got)
	}
	// An empty volume path falls back to the built-in release.
	if got := releaseDir(""); got != builtin {
		t.Fatalf("empty dir: got %q, want builtin", got)
	}
}

func TestBuiltinBundleDirDefault(t *testing.T) {
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", "")
	if got := builtinBundleDir(); got != "/app/releases" {
		t.Fatalf("default = %q", got)
	}
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", "/somewhere")
	if got := builtinBundleDir(); got != "/somewhere" {
		t.Fatalf("override = %q", got)
	}
}

func TestBundleLookupServesBuiltinRelease(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	body := []byte("builtin-tar-gz")
	sum := fbRelease(t, builtin, "9.9.9", body)

	var c bundleCache
	for _, dir := range []string{"", t.TempDir()} {
		path, ver, got, err := c.lookup(dir, "")
		if err != nil {
			t.Fatalf("lookup(%q): %v", dir, err)
		}
		if path != filepath.Join(builtin, "synus-agent-9.9.9.tar.gz") || ver != "9.9.9" || got != sum {
			t.Fatalf("lookup(%q) = %q %q %q", dir, path, ver, got)
		}
	}
	// A version the built-in manifest does not list is unknown, not an error.
	if _, _, _, err := c.lookup("", "1.0.0"); !errors.Is(err, errUnknownVersion) {
		t.Fatalf("unknown version: %v", err)
	}
}

func TestBundleLookupVolumeWinsOverBuiltin(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	fbRelease(t, builtin, "9.9.9", []byte("builtin"))

	vol := t.TempDir()
	volSum := fbRelease(t, vol, "1.0.0", []byte("volume"))

	var c bundleCache
	path, ver, got, err := c.lookup(vol, "")
	if err != nil {
		t.Fatal(err)
	}
	if ver != "1.0.0" || got != volSum || path != filepath.Join(vol, "synus-agent-1.0.0.tar.gz") {
		t.Fatalf("volume must win: %q %q %q", path, ver, got)
	}
}

func TestBundleLookupNoReleaseAnywhere(t *testing.T) {
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir())
	var c bundleCache
	if _, _, _, err := c.lookup("", ""); !errors.Is(err, errNoBundles) {
		t.Fatalf("empty dir and empty builtin: %v", err)
	}
	if _, _, _, err := c.lookup(t.TempDir(), ""); !errors.Is(err, errNoBundles) {
		t.Fatalf("empty volume and empty builtin: %v", err)
	}
}

func TestArtifactPathPrefersVolumeFile(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	const name = "synus-link-linux-amd64"
	vol := t.TempDir()

	if _, ok := artifactPath(vol, name); ok {
		t.Fatal("no file anywhere must not resolve")
	}
	fbWrite(t, filepath.Join(builtin, name), []byte("builtin"))
	if p, ok := artifactPath(vol, name); !ok || p != filepath.Join(builtin, name) {
		t.Fatalf("builtin fallback: %q %v", p, ok)
	}
	fbWrite(t, filepath.Join(vol, name), []byte("volume"))
	if p, ok := artifactPath(vol, name); !ok || p != filepath.Join(vol, name) {
		t.Fatalf("volume file must win: %q %v", p, ok)
	}
}

func TestInstallerFallsBackToBuiltinRelease(t *testing.T) {
	t.Setenv(allowUnstampedEnv, "")
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	fbWrite(t, filepath.Join(builtin, "install.sh"), []byte(stampedInstaller("echo builtin __SYNUS_HUB_URL__\n")))

	load := func(bdir string) (string, error) {
		b, err := LoadInstallScript("", bdir, "https://hub.example.com")
		return string(b), err
	}

	// Empty volume: the built-in stamped installer, hub URL substituted.
	if b, err := load(t.TempDir()); err != nil || !strings.Contains(b, "echo builtin https://hub.example.com") {
		t.Fatalf("empty volume: %v %q", err, b)
	}
	// No bundle dir at all: still the built-in installer.
	if b, err := load(""); err != nil || !strings.Contains(b, "echo builtin https://hub.example.com") {
		t.Fatalf("no bundle dir: %v %q", err, b)
	}

	// The volume's unstamped template is skipped in favour of the built-in copy.
	vol := t.TempDir()
	fbWrite(t, filepath.Join(vol, "install.sh"), []byte(unstampedInstaller("echo template\n")))
	if b, err := load(vol); err != nil || !strings.Contains(b, "echo builtin") {
		t.Fatalf("unstamped volume copy: %v %q", err, b)
	}

	// A stamped volume copy wins over the built-in one.
	fbWrite(t, filepath.Join(vol, "install.sh"), []byte(stampedInstaller("echo volume\n")))
	if b, err := load(vol); err != nil || !strings.Contains(b, "echo volume") {
		t.Fatalf("stamped volume copy must win: %v %q", err, b)
	}

	// Unstamped everywhere: refused, as before.
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir())
	bad := t.TempDir()
	fbWrite(t, filepath.Join(bad, "install.sh"), []byte(unstampedInstaller("echo x\n")))
	if b, err := load(bad); !errors.Is(err, ErrInstallerNotStamped) || b != "" {
		t.Fatalf("unstamped only: %v %q", err, b)
	}
	// Nothing anywhere: no script.
	if _, err := load(t.TempDir()); !errors.Is(err, provision.ErrNoScript) {
		t.Fatalf("nothing anywhere: %v", err)
	}
}

func TestLinkBinaryRouteServesBuiltinRelease(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	fbRelease(t, builtin, "9.9.9", []byte("tar"))
	fbWrite(t, filepath.Join(builtin, "synus-link-linux-amd64"), []byte("ELF-amd64"))
	fbWrite(t, filepath.Join(builtin, "synus-link-linux-amd64.manifest.json"), []byte(`{"seq":1}`))
	fbWrite(t, filepath.Join(builtin, "synus-link-linux-amd64.sig"), []byte("c2ln"))

	// No bundle volume configured at all: the built-in binary is served.
	s := &server{deps: Deps{BundleDir: ""}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/node/link-binary?os=linux&arch=amd64", nil)
	s.handleLinkBinary(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ELF-amd64" {
		t.Fatalf("builtin link binary: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Synus-SHA256") == "" || rec.Header().Get("X-Synus-Manifest") == "" || rec.Header().Get("X-Synus-Signature") == "" {
		t.Fatalf("signature headers missing: %v", rec.Header())
	}

	// An arch the release does not carry is 404 (the release exists, the file does not).
	rec = httptest.NewRecorder()
	s.handleLinkBinary(rec, httptest.NewRequest(http.MethodGet, "/api/node/link-binary?os=linux&arch=arm64", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing arch: %d", rec.Code)
	}

	// The volume's own binary wins when present.
	vol := t.TempDir()
	fbRelease(t, vol, "1.0.0", []byte("tar"))
	fbWrite(t, filepath.Join(vol, "synus-link-linux-amd64"), []byte("ELF-volume"))
	s = &server{deps: Deps{BundleDir: vol}}
	rec = httptest.NewRecorder()
	s.handleLinkBinary(rec, httptest.NewRequest(http.MethodGet, "/api/node/link-binary?os=linux&arch=amd64", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ELF-volume" {
		t.Fatalf("volume binary must win: %d %q", rec.Code, rec.Body.String())
	}
}

func TestLinkBinaryRouteNoReleaseIs503(t *testing.T) {
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir())
	s := &server{deps: Deps{BundleDir: ""}}
	rec := httptest.NewRecorder()
	s.handleLinkBinary(rec, httptest.NewRequest(http.MethodGet, "/api/node/link-binary?os=linux&arch=amd64", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no release anywhere: %d %s", rec.Code, rec.Body.String())
	}
}
