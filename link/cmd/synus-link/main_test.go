package main

import (
	"bytes"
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
	"github.com/synus/link/internal/seal"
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

func TestSetLocal(t *testing.T) {
	paths := config.Paths{Home: t.TempDir(), State: t.TempDir()}
	if err := cmdSetLocal(paths, []string{"--agent-version", "1.0.0", "--agent-key-stdin"}, strings.NewReader("abc123\n")); err != nil {
		t.Fatal(err)
	}
	r, _ := paths.LoadRelease()
	b, _ := os.ReadFile(paths.AgentKeyFile())
	if r.AgentVersion != "1.0.0" || string(b) != "abc123\n" {
		t.Fatalf("%+v %q", r, b)
	}
	if err := cmdSetLocal(paths, []string{"--agent-version", "../x"}, nil); err == nil {
		t.Fatal("bad version accepted")
	}
}
