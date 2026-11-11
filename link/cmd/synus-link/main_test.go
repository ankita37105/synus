package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/synus/link/internal/config"
	"github.com/synus/link/internal/fingerprint"
	"github.com/synus/link/internal/release"
	"github.com/synus/link/internal/seal"
	"github.com/synus/link/internal/update"
)

func TestRegisterFlow(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	t.Setenv("SYNUS_HOME", home)
	t.Setenv("SYNUS_LINK_STATE", state)
	var body struct {
		JoinToken string `json:"join_token"`
		PubKey    string `json:"pubkey"`
		FP        string `json:"pubkey_fingerprint"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.JoinToken != "jt-1" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":"bad_token","message":"nope"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"node_id":"node-9","node_token":"nt-secret"}`))
	}))
	defer srv.Close()

	// run before register: no key is ever created by run (L2).
	if code := realMain([]string{"synus-link", "run"}); code == 0 {
		t.Fatal("run without registration must fail")
	}
	if _, err := os.Stat(filepath.Join(state, "key")); err == nil {
		t.Fatal("run created a key")
	}
	if code := realMain([]string{"synus-link", "pubkey"}); code == 0 {
		t.Fatal("pubkey must not create a key")
	}

	t.Setenv("SYNUS_JOIN_TOKEN", "jt-1")
	// Plain http without --insecure-dev is refused before any network call.
	if code := realMain([]string{"synus-link", "register", "--hub", srv.URL}); code == 0 {
		t.Fatal("http hub must be refused")
	}
	t.Setenv("SYNUS_JOIN_TOKEN", "wrong")
	if code := realMain([]string{"synus-link", "register", "--hub", srv.URL, "--insecure-dev"}); code == 0 {
		t.Fatal("bad token must fail")
	}
	t.Setenv("SYNUS_JOIN_TOKEN", "jt-1")
	if code := realMain([]string{"synus-link", "register", "--hub", srv.URL, "--insecure-dev"}); code != 0 {
		t.Fatalf("register failed: %d", code)
	}
	paths := config.Paths{Home: home, State: state}
	st, err := paths.LoadState()
	if err != nil || st.NodeID != "node-9" || st.NodeToken != "nt-secret" || !st.InsecureDev {
		t.Fatalf("%+v %v", st, err)
	}
	kp, err := seal.Load(paths.KeyFile(), nil)
	if err != nil || body.PubKey != kp.PublicB64() {
		t.Fatalf("pubkey mismatch: sent %q have %q (%v)", body.PubKey, kp.PublicB64(), err)
	}
	raw, _ := base64.StdEncoding.DecodeString(body.PubKey)
	if len(raw) != 32 || body.FP != fingerprint.Of(raw) {
		t.Fatalf("fingerprint %q", body.FP)
	}
	var out bytes.Buffer
	if err := cmdPubkey(paths, []string{"--fingerprint"}, &out); err != nil || strings.TrimSpace(out.String()) != body.FP {
		t.Fatalf("%v %q", err, out.String())
	}
	if runtime.GOOS != "windows" {
		for _, f := range []string{paths.KeyFile(), paths.StateFile()} {
			fi, _ := os.Stat(f)
			if fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v", filepath.Base(f), fi.Mode().Perm())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(home, "link")); err == nil {
		t.Fatal("link state written into the agent home despite SYNUS_LINK_STATE")
	}
	// A second register needs --force.
	if code := realMain([]string{"synus-link", "register", "--hub", srv.URL, "--insecure-dev"}); code == 0 {
		t.Fatal("re-register without --force must fail")
	}
}

func TestVerifyArtifact(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "release.pub")
	_ = os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(pub)), 0o644)
	art := filepath.Join(dir, "synus-agent-2.0.0.tar.gz")
	_ = os.WriteFile(art, []byte("bundle"), 0o644)
	sum, _ := update.FileSHA256(art)
	m := release.Manifest{Version: "2.0.0", SHA256: sum, Seq: 4, Created: 1, File: "synus-agent-2.0.0.tar.gz"}
	raw, sig, _ := release.Sign(priv, m)
	_ = os.WriteFile(art+".manifest.json", raw, 0o644)
	_ = os.WriteFile(art+".sig", []byte(base64.StdEncoding.EncodeToString(sig)), 0o644)
	base := []string{"--pubkey-file", keyFile, "--file", art, "--manifest", art + ".manifest.json", "--sig", art + ".sig", "--name", "synus-agent-2.0.0.tar.gz"}

	var out bytes.Buffer
	if err := cmdVerifyArtifact(append(base, "--min-seq", "3"), &out); err != nil || out.String() != "2.0.0 4 "+sum+"\n" {
		t.Fatalf("%v %q", err, out.String())
	}
	if err := cmdVerifyArtifact(append(base, "--min-seq", "4"), &out); err == nil {
		t.Fatal("downgrade (seq == last, other version) accepted")
	}
	if err := cmdVerifyArtifact(append(base, "--min-seq", "4", "--active-version", "2.0.0"), &out); err != nil {
		t.Fatalf("re-install of the active release refused: %v", err)
	}
	bad := append([]string{}, base...)
	bad[len(bad)-1] = "synus-link-linux-amd64"
	if err := cmdVerifyArtifact(bad, &out); err == nil {
		t.Fatal("wrong artifact name accepted")
	}
	_ = os.WriteFile(art, []byte("tampered"), 0o644)
	if err := cmdVerifyArtifact(base, &out); err == nil {
		t.Fatal("tampered artifact accepted")
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_ = os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(otherPub)), 0o644)
	_ = os.WriteFile(art, []byte("bundle"), 0o644)
	if err := cmdVerifyArtifact(base, &out); err == nil {
		t.Fatal("signature by another key accepted")
	}
}

func TestSetLocal(t *testing.T) {
	paths := config.Paths{Home: t.TempDir(), State: t.TempDir()}
	if err := cmdSetLocal(paths, []string{"--agent-version", "1.0.0", "--agent-seq", "7", "--agent-key-stdin"}, strings.NewReader("abc123\n")); err != nil {
		t.Fatal(err)
	}
	r, _ := paths.LoadRelease()
	b, _ := os.ReadFile(paths.AgentKeyFile())
	if r.AgentVersion != "1.0.0" || r.AgentSeq != 7 || string(b) != "abc123\n" {
		t.Fatalf("%+v %q", r, b)
	}
	if err := cmdSetLocal(paths, []string{"--agent-version", "../x", "--agent-seq", "1"}, nil); err == nil {
		t.Fatal("bad version accepted")
	}
}
