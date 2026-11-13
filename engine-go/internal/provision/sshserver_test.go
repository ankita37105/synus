package provision

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

// execHandler runs one exec request: it reads stdin, writes stdout/stderr and
// returns the exit status.
type execHandler func(cmd string, stdin []byte, stdout, stderr io.Writer) int

// testSSH is an in-process SSH server for provisioner tests.
type testSSH struct {
	ln   net.Listener
	port int

	mu       sync.Mutex
	hostKey  ssh.Signer
	user     string
	password string
	pubKey   ssh.PublicKey // accepted client key (optional)
	handler  execHandler
	cmds     []string
	stdins   [][]byte

	// kbdQuestions, when set, makes the server offer only keyboard-interactive
	// login with these questions (password auth is disabled). kbdAnswers records
	// what the client answered.
	kbdQuestions []string
	kbdAnswers   [][]string

	handshakes   atomic.Int32 // completed key exchanges (successful or aborted by the client)
	authAttempts atomic.Int32 // any auth callback invocation
	keepalives   atomic.Int32 // keepalive@openssh.com global requests received
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func startSSH(t *testing.T, user, password string, h execHandler) *testSSH {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testSSH{ln: ln, port: ln.Addr().(*net.TCPAddr).Port, hostKey: newSigner(t), user: user, password: password, handler: h}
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

func (s *testSSH) setHostKey(k ssh.Signer) {
	s.mu.Lock()
	s.hostKey = k
	s.mu.Unlock()
}

func (s *testSSH) commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

func (s *testSSH) stdinOf(i int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stdins[i]
}

func (s *testSSH) serve(nc net.Conn) {
	defer nc.Close()
	s.mu.Lock()
	hk, user, pw, pub, kq := s.hostKey, s.user, s.password, s.pubKey, s.kbdQuestions
	s.mu.Unlock()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			s.authAttempts.Add(1)
			if c.User() == user && pw != "" && string(p) == pw {
				return nil, nil
			}
			return nil, io.EOF
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			s.authAttempts.Add(1)
			if c.User() == user && pub != nil && bytes.Equal(k.Marshal(), pub.Marshal()) {
				return nil, nil
			}
			return nil, io.EOF
		},
	}
	if len(kq) > 0 {
		cfg.PasswordCallback = nil
		cfg.KeyboardInteractiveCallback = func(c ssh.ConnMetadata, ch ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			s.authAttempts.Add(1)
			echos := make([]bool, len(kq))
			ans, err := ch("", "", kq, echos)
			s.mu.Lock()
			s.kbdAnswers = append(s.kbdAnswers, ans)
			s.mu.Unlock()
			if err == nil && len(kq) == 1 && len(ans) == 1 && ans[0] == pw {
				return nil, nil
			}
			return nil, io.EOF
		}
	}
	cfg.AddHostKey(hk)
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	s.handshakes.Add(1)
	if err != nil {
		return
	}
	defer sc.Close()
	go func() {
		for r := range reqs {
			if r.Type == "keepalive@openssh.com" {
				s.keepalives.Add(1)
			}
			if r.WantReply {
				_ = r.Reply(false, nil)
			}
		}
	}()
	for nch := range chans {
		if nch.ChannelType() != "session" {
			_ = nch.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			return
		}
		go s.session(ch, creqs)
	}
}

func (s *testSSH) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		n := binary.BigEndian.Uint32(req.Payload)
		cmd := string(req.Payload[4 : 4+n])
		_ = req.Reply(true, nil)
		stdin, _ := io.ReadAll(ch) // client closes its side after the reader ends
		s.mu.Lock()
		s.cmds = append(s.cmds, cmd)
		s.stdins = append(s.stdins, stdin)
		h := s.handler
		s.mu.Unlock()
		code := h(cmd, stdin, ch, ch.Stderr())
		var st [4]byte
		binary.BigEndian.PutUint32(st[:], uint32(code))
		_, _ = ch.SendRequest("exit-status", false, st[:])
		return
	}
}

func hostPort(s *testSSH) (string, int) { return "127.0.0.1", s.port }

var _ = strconv.Itoa

func pemEncode(b *pem.Block) []byte { return pem.EncodeToMemory(b) }
