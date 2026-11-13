package vaultd

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"
)

// Socket framing limits (PVAULT-NODE 2).
const (
	maxFrame    = 8 << 20
	idleTimeout = 60 * time.Second
	bodyTimeout = 10 * time.Second
	maxConns    = 64
	socketPerm  = 0o660
)

// Server serves the unix socket.
type Server struct {
	D     *Daemon
	Path  string
	Group string // socket group name ("" = leave the group alone; tests)
	Log   *slog.Logger
	// PeerFn resolves the peer credentials (SO_PEERCRED on Linux). Tests inject their own.
	PeerFn func(net.Conn) (Peer, error)
	// Idle overrides the idle timeout (tests).
	Idle time.Duration

	mu sync.Mutex
	ln net.Listener
}

// Listen creates the socket (0660, group set) and starts accepting in Serve.
func (s *Server) Listen() error {
	if s.PeerFn == nil {
		s.PeerFn = peerCreds
	}
	if s.Log == nil {
		s.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if fi, err := os.Lstat(s.Path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return errors.New("socket path exists and is not a socket")
		}
		_ = os.Remove(s.Path)
	}
	ln, err := net.Listen("unix", s.Path)
	if err != nil {
		return err
	}
	if err := os.Chmod(s.Path, socketPerm); err != nil {
		_ = ln.Close()
		return err
	}
	if s.Group != "" {
		g, err := user.LookupGroup(s.Group)
		if err != nil {
			_ = ln.Close()
			return errors.New("socket group " + s.Group + " not found")
		}
		gid, _ := strconv.Atoi(g.Gid)
		if err := os.Chown(s.Path, -1, gid); err != nil {
			_ = ln.Close()
			return err
		}
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	return nil
}

// Close stops listening.
func (s *Server) Close() error {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// Serve accepts connections until ctx is done or Close is called.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln == nil {
		return errors.New("not listening")
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	sem := make(chan struct{}, maxConns)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case sem <- struct{}{}:
			go func() {
				defer func() { <-sem }()
				s.serveConn(ctx, c)
			}()
		default:
			_ = c.Close()
		}
	}
}

func (s *Server) serveConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	peer, err := s.PeerFn(c)
	if err != nil || !s.D.Allowed(peer) {
		return // closed without a reply
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := s.Idle
	if idle <= 0 {
		idle = idleTimeout
	}
	var hdr [4]byte
	for {
		_ = c.SetReadDeadline(time.Now().Add(idle))
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n > maxFrame {
			writeFrame(c, Response{V: 1, OK: false, Error: &RespErr{Code: "too_large", Message: "request is too large"}})
			return
		}
		body := make([]byte, n)
		_ = c.SetReadDeadline(time.Now().Add(bodyTimeout))
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		var req Request
		var resp Response
		if err := json.Unmarshal(body, &req); err != nil {
			resp = Response{V: 1, OK: false, Error: &RespErr{Code: "bad_request", Message: "request is not valid JSON"}}
		} else {
			resp = s.D.Handle(cctx, peer, req)
		}
		// Zero request bytes: they may hold values (save_login).
		zero(body)
		if !writeFrame(c, resp) {
			return
		}
	}
}

// writeFrame encodes resp; an oversized result is replaced by a too_large error.
func writeFrame(c net.Conn, resp Response) bool {
	b, err := json.Marshal(resp)
	if err != nil || len(b) > maxFrame {
		b, _ = json.Marshal(Response{V: 1, ID: resp.ID, OK: false, Error: &RespErr{Code: "too_large", Message: "response is too large"}})
	}
	out := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	_ = c.SetWriteDeadline(time.Now().Add(bodyTimeout))
	_, err = c.Write(out)
	return err == nil
}
