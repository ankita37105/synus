package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sigAgentSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sigLinkSHA  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// sigManifest has the shape scripts/release/write_manifest.sh writes.
const sigManifest = `{
  "agent": {"version": "1.2.0+abc", "file": "synus-agent-1.2.0+abc.tar.gz", "sha256": "` + sigAgentSHA + `"},
  "link": {"version": "1.2.0+def",
    "linux-amd64": {"file": "synus-link-linux-amd64", "sha256": "` + sigLinkSHA + `"},
    "linux-arm64": {"file": "synus-link-linux-arm64", "sha256": "` + sigLinkSHA + `"}}
}
`

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func signB64(priv ed25519.PrivateKey, b []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))
}

func staticFetch(m []byte, sig string, err error) func(context.Context, string, string) ([]byte, string, error) {
	return func(context.Context, string, string) ([]byte, string, error) { return m, sig, err }
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestCheckNoKeyAcceptsEverything(t *testing.T) {
	v := &ReleaseVerifier{KeyFile: filepath.Join(t.TempDir(), "absent.pub")}
	if err := v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA); err != nil {
		t.Fatalf("no key configured must behave as before: %v", err)
	}
	if v.Enabled() {
		t.Fatal("Enabled without keys")
	}
}

func TestCheckSignedManifest(t *testing.T) {
	pub, priv := newKey(t)
	m := []byte(sigManifest)
	good := signB64(priv, m)
	_, other := newKey(t)
	ctx := context.Background()
	cases := []struct {
		name, comp, ver, sha, arch string
		fetch                      func(context.Context, string, string) ([]byte, string, error)
		want                       string
	}{
		{"agent ok", ComponentAgent, "1.2.0+abc", sigAgentSHA, "", staticFetch(m, good, nil), ""},
		{"link ok", ComponentLink, "1.2.0+def", sigLinkSHA, "amd64", staticFetch(m, good, nil), ""},
		{"link arm64 ok", ComponentLink, "1.2.0+def", sigLinkSHA, "arm64", staticFetch(m, good, nil), ""},
		{"unsigned", ComponentAgent, "1.2.0+abc", sigAgentSHA, "", staticFetch(m, "", nil), CodeManifestUnavailable},
		{"fetch error", ComponentAgent, "1.2.0+abc", sigAgentSHA, "", staticFetch(nil, "", errors.New("404")), CodeManifestUnavailable},
		{"wrong key", ComponentAgent, "1.2.0+abc", sigAgentSHA, "", staticFetch(m, signB64(other, m), nil), CodeSignatureInvalid},
		{"garbage sig", ComponentAgent, "1.2.0+abc", sigAgentSHA, "", staticFetch(m, "!!notbase64", nil), CodeSignatureInvalid},
		{"tampered manifest", ComponentAgent, "1.2.0+abc", sigAgentSHA, "",
			staticFetch([]byte(strings.Replace(sigManifest, "aaaa", "cccc", 1)), good, nil), CodeSignatureInvalid},
		{"other version", ComponentAgent, "9.9.9", sigAgentSHA, "", staticFetch(m, good, nil), CodeSignatureInvalid},
		{"other sha", ComponentAgent, "1.2.0+abc", sigLinkSHA, "", staticFetch(m, good, nil), CodeSignatureInvalid},
		{"link wrong version", ComponentLink, "1.2.0+abc", sigLinkSHA, "amd64", staticFetch(m, good, nil), CodeSignatureInvalid},
		{"link unknown arch", ComponentLink, "1.2.0+def", sigLinkSHA, "riscv64", staticFetch(m, good, nil), CodeSignatureInvalid},
		{"no source", ComponentAgent, "1.2.0+abc", sigAgentSHA, "", nil, CodeManifestUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := &ReleaseVerifier{Keys: []ed25519.PublicKey{pub}, Fetch: c.fetch, GOOS: "linux", GOARCH: c.arch}
			if got := code(v.Check(ctx, c.comp, c.ver, c.sha)); got != c.want {
				t.Fatalf("code = %q, want %q", got, c.want)
			}
		})
	}
}

func TestKeyRotationAnyKeyVerifies(t *testing.T) {
	oldPub, _ := newKey(t)
	newPub, newPriv := newKey(t)
	m := []byte(sigManifest)
	v := &ReleaseVerifier{Keys: []ed25519.PublicKey{oldPub, newPub}, Fetch: staticFetch(m, signB64(newPriv, m), nil)}
	if err := v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA); err != nil {
		t.Fatal(err)
	}
}

func TestKeyFileAndBuiltinKey(t *testing.T) {
	pub, priv := newKey(t)
	b64 := base64.StdEncoding.EncodeToString(pub)
	m := []byte(sigManifest)
	dir := t.TempDir()

	file := filepath.Join(dir, "release.pub")
	if err := os.WriteFile(file, []byte("# Synus release key\nsynus-release-ed25519 "+b64+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v := &ReleaseVerifier{KeyFile: file, Fetch: staticFetch(m, "", nil)}
	if !v.Enabled() {
		t.Fatal("key file not picked up")
	}
	if code(v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA)) != CodeManifestUnavailable {
		t.Fatal("unsigned manifest accepted although a key file exists")
	}
	v.Fetch = staticFetch(m, signB64(priv, m), nil)
	if err := v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA); err != nil {
		t.Fatal(err)
	}

	// Broken key file: fail closed.
	bad := filepath.Join(dir, "bad.pub")
	_ = os.WriteFile(bad, []byte("not-a-key\n"), 0o644)
	if code((&ReleaseVerifier{KeyFile: bad}).Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA)) != CodeSigningKeyInvalid {
		t.Fatal("broken key file must refuse updates")
	}

	// Baked-in key (ldflags).
	old := ReleasePublicKey
	ReleasePublicKey = b64
	defer func() { ReleasePublicKey = old }()
	v = &ReleaseVerifier{KeyFile: filepath.Join(dir, "absent.pub"), Fetch: staticFetch(m, "", nil)}
	if code(v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA)) != CodeManifestUnavailable {
		t.Fatal("baked-in key ignored")
	}
}

func TestFetchManifestFromHub(t *testing.T) {
	pub, priv := newKey(t)
	m := []byte(sigManifest)
	sig := signB64(priv, m)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/node/release-manifest" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "nope", http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("component") != "agent" || r.URL.Query().Get("version") != "1.2.0+abc" {
			http.Error(w, "unknown", http.StatusNotFound)
			return
		}
		w.Header().Set(ManifestSignatureHeader, sig)
		_, _ = w.Write(m)
	}))
	defer srv.Close()
	v := NewReleaseVerifier(srv.URL, "tok", srv.Client())
	v.Keys = []ed25519.PublicKey{pub}
	if err := v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA); err != nil {
		t.Fatal(err)
	}
	// Old hub without the endpoint: refused, but not remembered as failed.
	v = NewReleaseVerifier(srv.URL, "wrong", srv.Client())
	v.Keys = []ed25519.PublicKey{pub}
	if code(v.Check(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA)) != CodeManifestUnavailable {
		t.Fatal("404 must be manifest_unavailable")
	}
}

func TestApplyRefusesUnsignedBeforeDownload(t *testing.T) {
	pub, priv := newKey(t)
	f := newFake("1.0.0")
	f.bundle = sigAgentSHA
	f.healthy["1.2.0+abc"] = true
	st := &fakeState{failed: map[string]string{}}
	m := []byte(sigManifest)
	up := &Updater{Env: f, State: st, HealthAttempts: 1,
		Releases: &ReleaseVerifier{Keys: []ed25519.PublicKey{pub}, Fetch: staticFetch(m, "", nil)}}
	_, err := up.Apply(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA)
	if code(err) != CodeManifestUnavailable {
		t.Fatalf("err = %v", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "fetch:") {
			t.Fatal("bundle downloaded before the signature check")
		}
	}
	if st.failed[ComponentAgent] != "" {
		t.Fatal("unavailable manifest must not mark the version failed")
	}

	// Bad signature: sticky failure.
	up.Releases.Fetch = staticFetch(m, signB64(priv, []byte("other")), nil)
	if _, err := up.Apply(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA); code(err) != CodeSignatureInvalid {
		t.Fatalf("err = %v", err)
	}
	if st.failed[ComponentAgent] != "1.2.0+abc" {
		t.Fatal("invalid signature should mark the version failed")
	}

	// Good signature: installs.
	st.failed = map[string]string{}
	up.Releases.Fetch = staticFetch(m, signB64(priv, m), nil)
	if _, err := up.Apply(context.Background(), ComponentAgent, "1.2.0+abc", sigAgentSHA); err != nil {
		t.Fatalf("signed update refused: %v", err)
	}
}
