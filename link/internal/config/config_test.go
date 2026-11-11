package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestValidateHubURL(t *testing.T) {
	cases := []struct {
		url string
		dev bool
		ok  bool
	}{
		{"https://hub.example.com", false, true},
		{"https://hub.example.com/", false, true},
		{"http://hub.example.com", false, false},
		{"http://hub.example.com", true, false},
		{"http://localhost:8642", false, false},
		{"http://localhost:8642", true, true},
		{"http://127.0.0.1:8642", true, true},
		{"ftp://x", true, false},
		{"https://u:p@hub.example.com", false, false},
		{"not a url", false, false},
	}
	for _, c := range cases {
		_, err := ValidateHubURL(c.url, c.dev)
		if (err == nil) != c.ok {
			t.Errorf("%s dev=%v: err=%v want ok=%v", c.url, c.dev, err, c.ok)
		}
	}
}

func TestWSURL(t *testing.T) {
	u, _ := ValidateHubURL("https://hub.example.com/", false)
	if got := WSURL(u); got != "wss://hub.example.com/api/node/link" {
		t.Fatal(got)
	}
	u, _ = ValidateHubURL("http://localhost:8642", true)
	if got := WSURL(u); got != "ws://localhost:8642/api/node/link" {
		t.Fatal(got)
	}
}

func TestStateRoundTrip(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	if _, err := p.LoadState(); err != ErrNotRegistered {
		t.Fatal(err)
	}
	if err := p.SaveState(&State{HubURL: "https://h", NodeID: "n1", NodeToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	s, err := p.LoadState()
	if err != nil || s.NodeToken != "tok" {
		t.Fatalf("%v %v", s, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p.StateFile())
		if st.Mode().Perm() != 0o600 {
			t.Fatal(st.Mode().Perm())
		}
	}
}

func TestSeparateStateDirAndRelease(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	p := Paths{Home: home, State: state}
	if p.KeyFile() != filepath.Join(state, "key") || p.StateFile() != filepath.Join(state, "state.json") {
		t.Fatal(p.KeyFile(), p.StateFile())
	}
	if (Paths{Home: home}).KeyFile() != filepath.Join(home, "link", "key") {
		t.Fatal("dev default moved")
	}
	rs := ReleaseStore{P: p}
	if v, err := rs.AgentVersion(); v != "" || err != nil || rs.Failed("agent") != "" {
		t.Fatal(v, err)
	}
	if err := rs.SetAgentVersion("1.2.3"); err != nil {
		t.Fatal(err)
	}
	if err := rs.SetFailed("link", "9.9"); err != nil {
		t.Fatal(err)
	}
	if v, _ := rs.AgentVersion(); v != "1.2.3" || rs.Failed("link") != "9.9" || rs.Failed("agent") != "" {
		t.Fatal(v, rs.Failed("link"))
	}
	_ = rs.SetFailed("link", "")
	if rs.Failed("link") != "" {
		t.Fatal("not cleared")
	}
}
