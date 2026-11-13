//go:build linux

package vaultd

import (
	"net"
	"os"
	"testing"
)

// Real SO_PEERCRED: the server resolves the connecting process's uid and pid itself.
func TestPeerCredRealSocket(t *testing.T) {
	uid := os.Getuid()
	// Allowed uid: the test process itself.
	e := newEnv(t)
	e.d.Cfg.AgentUID = uid
	e.d.Cfg.LinkUID = uid + 7
	ts := startServer(t, e, nil)
	c, err := net.Dial("unix", ts.path)
	if err != nil {
		t.Fatal(err)
	}
	writeReq(t, c, []byte(`{"v":1,"id":"a","op":"status"}`))
	if r, ok := readResp(t, c); !ok || !r.OK {
		t.Fatalf("own uid refused: %+v", r)
	}
	c.Close()

	p, err := func() (Peer, error) {
		a, b := net.Pipe()
		a.Close()
		b.Close()
		return peerCreds(a)
	}()
	if err == nil {
		t.Fatalf("peerCreds on a non-unix conn returned %+v", p)
	}

	if uid == 0 {
		t.Skip("running as root: every uid is allowed")
	}
	// Disallowed: neither agent, link nor root.
	e2 := newEnv(t)
	e2.d.Cfg.AgentUID = uid + 1
	e2.d.Cfg.LinkUID = uid + 2
	ts2 := startServer(t, e2, nil)
	c2, _ := net.Dial("unix", ts2.path)
	defer c2.Close()
	writeReq(t, c2, []byte(`{"v":1,"id":"a","op":"status"}`))
	if _, ok := readResp(t, c2); ok {
		t.Fatal("foreign uid received a reply")
	}
}
