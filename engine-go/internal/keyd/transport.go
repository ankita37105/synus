package keyd

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ConnAuth authenticates connections. Exactly one mechanism applies:
// CheckPeer (unix sockets: SO_PEERCRED uid check) or Token (tcp fallback for
// platforms without peer credentials: the first frame must be op "auth").
type ConnAuth struct {
	CheckPeer func(net.Conn) error
	Token     string
}

// Serve accepts connections on ln until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener, auth ConnAuth) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			log.Printf("keyd: accept: %v", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serveConn(ctx, c, auth)
		}()
	}
}

func (s *Server) serveConn(ctx context.Context, c net.Conn, auth ConnAuth) {
	defer c.Close()
	if auth.CheckPeer != nil {
		if err := auth.CheckPeer(c); err != nil {
			log.Printf("keyd: rejected connection: %v", err)
			return
		}
	}
	needAuth := auth.Token != ""
	for {
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Minute))
		var req Request
		if err := ReadFrame(c, &req); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && ctx.Err() == nil {
				log.Printf("keyd: read: %v", err)
			}
			return
		}
		if needAuth {
			var a struct {
				Token string `json:"token"`
			}
			okTok := req.Op == OpAuth && decodeArgs(req.Args, &a) == nil &&
				subtle.ConstantTimeCompare([]byte(a.Token), []byte(auth.Token)) == 1
			if !okTok {
				_ = WriteFrame(c, Response{V: ProtocolVersion, ID: req.ID, Error: errf(CodeAuthFailed, "authentication required")})
				return
			}
			needAuth = false
			_ = WriteFrame(c, Response{V: ProtocolVersion, ID: req.ID, OK: true, Result: []byte("{}")})
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		resp := s.Handle(rctx, req)
		cancel()
		_ = c.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if err := WriteFrame(c, resp); err != nil {
			return
		}
	}
}

// ListenUnix listens on a unix socket at path with the given mode. A stale
// socket file is removed first.
func ListenUnix(path string, mode os.FileMode) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, mode); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Endpoint formats: "unix:/path/to.sock" or "tcp:127.0.0.1:port#token".
func splitEndpoint(ep string) (network, addr, token string, err error) {
	switch {
	case strings.HasPrefix(ep, "unix:"):
		return "unix", strings.TrimPrefix(ep, "unix:"), "", nil
	case strings.HasPrefix(ep, "tcp:"):
		rest := strings.TrimPrefix(ep, "tcp:")
		addr, token, _ = strings.Cut(rest, "#")
		return "tcp", addr, token, nil
	}
	return "", "", "", errors.New("keyd: bad endpoint " + ep)
}
