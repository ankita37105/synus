package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

// fakeSSH is a minimal in-process SSH server (password auth, exec only).
type fakeSSH struct {
	port     int
	hostKey  ssh.Signer
	user     string
	password string
	handler  func(cmd string, stdin []byte, out io.Writer) int

	mu    sync.Mutex
	cmds  []string
	auths atomic.Int32
}

func startFakeSSH(t *testing.T, user, password string, h func(cmd string, stdin []byte, out io.Writer) int) *fakeSSH {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeSSH{port: ln.Addr().(*net.TCPAddr).Port, hostKey: signer, user: user, password: password, handler: h}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *fakeSSH) commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

func (s *fakeSSH) serve(nc net.Conn) {
	defer nc.Close()
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		s.auths.Add(1)
		if c.User() == s.user && string(p) == s.password {
			return nil, nil
		}
		return nil, io.EOF
	}}
	cfg.AddHostKey(s.currentKey())
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			_ = nch.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			return
		}
		go func() {
			defer ch.Close()
			for req := range creqs {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				n := binary.BigEndian.Uint32(req.Payload)
				cmd := string(req.Payload[4 : 4+n])
				_ = req.Reply(true, nil)
				stdin, _ := io.ReadAll(ch)
				s.mu.Lock()
				s.cmds = append(s.cmds, cmd)
				s.mu.Unlock()
				code := s.handler(cmd, stdin, ch)
				var st [4]byte
				binary.BigEndian.PutUint32(st[:], uint32(code))
				_, _ = ch.SendRequest("exit-status", false, st[:])
				return
			}
		}()
	}
}

func (s *fakeSSH) currentKey() ssh.Signer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostKey
}

func (s *fakeSSH) setHostKey(k ssh.Signer) {
	s.mu.Lock()
	s.hostKey = k
	s.mu.Unlock()
}
