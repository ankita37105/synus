package vaultd

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testServer struct {
	srv  *Server
	path string
}

func startServer(t *testing.T, e *tenv, peer func(net.Conn) (Peer, error)) *testServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "sv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &Server{D: e.d, Path: filepath.Join(dir, "v.sock"), PeerFn: peer, Idle: 400 * time.Millisecond}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = s.Serve(ctx) }()
	t.Cleanup(func() { cancel(); _ = s.Close() })
	return &testServer{srv: s, path: s.Path}
}

func fixedPeer(p Peer) func(net.Conn) (Peer, error) {
	return func(net.Conn) (Peer, error) { return p, nil }
}

func writeReq(t *testing.T, c net.Conn, body []byte) {
	t.Helper()
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(body)))
	if _, err := c.Write(append(h[:], body...)); err != nil {
		t.Fatal(err)
	}
}

func readResp(t *testing.T, c net.Conn) (Response, bool) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var h [4]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return Response{}, false
	}
	b := make([]byte, binary.BigEndian.Uint32(h[:]))
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatal(err)
	}
	var r Response
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r, true
}

func TestSocketFramingAndOpSets(t *testing.T) {
	e := newEnv(t)
	ts := startServer(t, e, fixedPeer(agentPeer))
	c, err := net.Dial("unix", ts.path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Two sequential requests on one connection.
	for i := 0; i < 2; i++ {
		writeReq(t, c, []byte(`{"v":1,"id":"a","op":"status","args":{}}`))
		r, ok := readResp(t, c)
		if !ok || !r.OK || r.ID != "a" || r.V != 1 {
			t.Fatalf("%+v %v", r, ok)
		}
	}
	// An allowed uid calling an op outside its set.
	writeReq(t, c, []byte(`{"v":1,"id":"b","op":"pv_put","args":{}}`))
	if r, _ := readResp(t, c); r.OK || r.Error.Code != "unauthorized_peer" || r.ID != "b" {
		t.Fatalf("%+v", r)
	}
	// Garbage JSON, unknown op, wrong version.
	writeReq(t, c, []byte(`{not json`))
	if r, _ := readResp(t, c); r.Error == nil || r.Error.Code != "bad_request" {
		t.Fatalf("%+v", r)
	}
	writeReq(t, c, []byte(`{"v":2,"id":"c","op":"status"}`))
	if r, _ := readResp(t, c); r.Error == nil || r.Error.Code != "bad_request" {
		t.Fatalf("%+v", r)
	}
	// A frame over 8 MiB is refused with too_large and the connection is closed.
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], maxFrame+1)
	_, _ = c.Write(h[:])
	if r, ok := readResp(t, c); !ok || r.Error == nil || r.Error.Code != "too_large" {
		t.Fatalf("%+v %v", r, ok)
	}
	if _, ok := readResp(t, c); ok {
		t.Fatal("connection stayed open after an oversized frame")
	}
}

func TestSocketUnknownPeerClosedWithoutReply(t *testing.T) {
	e := newEnv(t)
	ts := startServer(t, e, fixedPeer(Peer{UID: 4999, PID: 1}))
	c, err := net.Dial("unix", ts.path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	writeReq(t, c, []byte(`{"v":1,"id":"a","op":"status","args":{}}`))
	if _, ok := readResp(t, c); ok {
		t.Fatal("unknown uid got a reply")
	}
	// A peer lookup failure is treated the same way.
	ts2 := startServer(t, e, func(net.Conn) (Peer, error) { return Peer{}, io.ErrUnexpectedEOF })
	c2, _ := net.Dial("unix", ts2.path)
	defer c2.Close()
	writeReq(t, c2, []byte(`{"v":1,"id":"a","op":"status"}`))
	if _, ok := readResp(t, c2); ok {
		t.Fatal("unresolvable peer got a reply")
	}
}

func TestSocketIdleTimeout(t *testing.T) {
	e := newEnv(t)
	ts := startServer(t, e, fixedPeer(agentPeer))
	c, _ := net.Dial("unix", ts.path)
	defer c.Close()
	time.Sleep(700 * time.Millisecond)
	// The write itself may already fail (broken pipe) once the server closed the connection.
	var h [4]byte
	body := []byte(`{"v":1,"id":"a","op":"status"}`)
	binary.BigEndian.PutUint32(h[:], uint32(len(body)))
	_, _ = c.Write(append(h[:], body...))
	if _, ok := readResp(t, c); ok {
		t.Fatal("idle connection was not closed")
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 60; i++ {
		e.must(agentPeer, "status", map[string]any{})
	}
	e.wantErr(agentPeer, "status", map[string]any{}, "rate_limited")
	// The link is not throttled (it relays the hub's bursts).
	for i := 0; i < 100; i++ {
		e.must(linkPeer, "status", map[string]any{})
	}
}

func TestClientRoundTrip(t *testing.T) {
	e := newEnv(t)
	ts := startServer(t, e, fixedPeer(linkPeer))
	c := &Client{Path: ts.path}
	var id struct {
		VaultPub string `json:"vault_pub"`
		FP       string `json:"fp"`
	}
	if err := c.Do(context.Background(), "identity", map[string]any{}, &id); err != nil || id.VaultPub == "" || id.FP == "" {
		t.Fatal(err, id)
	}
	err := c.Do(context.Background(), "fill", map[string]any{}, nil)
	if ve, ok := err.(*Error); !ok || ve.Code != "unauthorized_peer" {
		t.Fatalf("%v", err)
	}
	if err := (&Client{Path: filepath.Join(t.TempDir(), "nope.sock")}).Do(context.Background(), "status", nil, nil); err == nil {
		t.Fatal("expected unavailable")
	} else if ve := err.(*Error); ve.Code != "vaultd_unavailable" {
		t.Fatal(err)
	}
}

func TestMigrateEnvFileViaSocketAsRoot(t *testing.T) {
	e := newEnv(t)
	ts := startServer(t, e, fixedPeer(rootPeer))
	p := filepath.Join(t.TempDir(), "secrets", "env.json")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(`[{"id":"e1","label":"GH","site_url":"https://github.com","username":"o","password":"LEGACY-PW","extra":""}]`), 0o600)
	n, err := MigrateEnvFile(context.Background(), &Client{Path: ts.path}, p)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("env.json survived")
	}
	// Failure keeps the file (nothing lost).
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(`[{"id":"e2","label":"X","password":"p"}]`), 0o600)
	if _, err := MigrateEnvFile(context.Background(), &Client{Path: filepath.Join(t.TempDir(), "gone.sock")}, p); err == nil {
		t.Fatal("expected failure")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("env.json removed although the import failed")
	}
}
