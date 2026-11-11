package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Tests for release serving: the bundle volume's manifest.json wins; otherwise
// the release built into the image (SYNUS_BUILTIN_BUNDLE_DIR) is used.

func fbWrite(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func hexSum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// fbRelease writes an agent tarball, a linux-amd64 synus-link and a manifest.json
// listing both (with sha256 for the agent only; the hub hashes the link itself).
func fbRelease(t *testing.T, dir, agentVer, linkVer string, agent, link []byte) {
	t.Helper()
	fbWrite(t, filepath.Join(dir, "synus-agent-"+agentVer+".tar.gz"), agent)
	fbWrite(t, filepath.Join(dir, "synus-link-linux-amd64"), link)
	b, err := json.Marshal(map[string]any{
		"agent": map[string]any{"version": agentVer, "file": "synus-agent-" + agentVer + ".tar.gz", "sha256": hexSum(agent)},
		"link":  map[string]any{"version": linkVer, "linux-amd64": map[string]any{"file": "synus-link-linux-amd64"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fbWrite(t, filepath.Join(dir, "manifest.json"), b)
}

func getRec(h http.HandlerFunc, url string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, url, nil))
	return rec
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

func TestLinkBinaryServesBuiltinWithHeaders(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	fbRelease(t, builtin, "9.9.9+a", "0.5.0+a", []byte("tar"), []byte("ELF-amd64"))
	// Old signature sidecars are never relayed.
	fbWrite(t, filepath.Join(builtin, "synus-link-linux-amd64.sig"), []byte("c2ln"))
	fbWrite(t, filepath.Join(builtin, "synus-link-linux-amd64.manifest.json"), []byte(`{"seq":1}`))

	s := &server{deps: Deps{BundleDir: ""}}
	rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=linux&arch=amd64")
	if rec.Code != http.StatusOK || rec.Body.String() != "ELF-amd64" {
		t.Fatalf("builtin link binary: %d %q", rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("X-Synus-SHA256") != hexSum([]byte("ELF-amd64")) || h.Get("X-Synus-Version") != "0.5.0+a" {
		t.Fatalf("headers = %v", h)
	}
	if h.Get("X-Synus-Signature") != "" || h.Get("X-Synus-Manifest") != "" {
		t.Fatalf("signature headers relayed: %v", h)
	}
	// The manifest lists no arm64 build: 404. Other platforms: 400.
	if rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=linux&arch=arm64"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing arch: %d", rec.Code)
	}
	if rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=windows&arch=amd64"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad os: %d", rec.Code)
	}
}

func TestVolumeManifestOverridesBuiltin(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	fbRelease(t, builtin, "1.0.0", "1.0.0", []byte("builtin"), []byte("ELF-builtin"))
	vol := t.TempDir()
	s := &server{deps: Deps{BundleDir: vol}}
	if rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=linux&arch=amd64"); rec.Body.String() != "ELF-builtin" {
		t.Fatalf("empty volume must use builtin: %d %q", rec.Code, rec.Body.String())
	}
	fbRelease(t, vol, "2.0.0", "2.0.0", []byte("volume"), []byte("ELF-volume"))
	rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=linux&arch=amd64")
	if rec.Body.String() != "ELF-volume" || rec.Header().Get("X-Synus-Version") != "2.0.0" {
		t.Fatalf("volume manifest must win: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
}

func TestAgentVersionResolution(t *testing.T) {
	builtin := t.TempDir()
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
	fbRelease(t, builtin, "3.1.0+abc", "1.0.0", []byte("the-tar"), []byte("ELF"))
	s := &server{}
	rel, err := s.loadRelease()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", "latest", "3.1.0+abc"} {
		a, err := rel.Agent(v)
		if err != nil || a.Version != "3.1.0+abc" || a.SHA256 != hexSum([]byte("the-tar")) {
			t.Fatalf("Agent(%q) = %+v %v", v, a, err)
		}
	}
	if _, err := rel.Agent("0.0.1"); err == nil {
		t.Fatal("an old version must be unknown")
	}
}

func TestManifestRejectsUnsafeFileNames(t *testing.T) {
	for _, name := range []string{"../../etc/passwd", "a/b.tar.gz", `a\b.tar.gz`, ".hidden", "/abs"} {
		builtin := t.TempDir()
		t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", builtin)
		b, _ := json.Marshal(map[string]any{
			"agent": map[string]any{"version": "1.0.0", "file": name},
			"link":  map[string]any{"version": "1.0.0", "linux-amd64": map[string]any{"file": name}},
		})
		fbWrite(t, filepath.Join(builtin, "manifest.json"), b)
		s := &server{}
		if _, err := s.loadRelease(); err == nil {
			t.Errorf("file name %q must be refused", name)
		}
		if rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=linux&arch=amd64"); rec.Code == http.StatusOK {
			t.Errorf("file name %q served", name)
		}
	}
}

func TestLinkBinaryNoReleaseIs503(t *testing.T) {
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir())
	s := &server{deps: Deps{BundleDir: ""}}
	if rec := getRec(s.handleLinkBinary, "/api/node/link-binary?os=linux&arch=amd64"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no release anywhere: %d %s", rec.Code, rec.Body.String())
	}
}
