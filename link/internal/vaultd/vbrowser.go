package vaultd

import (
	"bufio"
	"context"
	"io"
	"net"
	"sync"
	"time"
)

// The vault's own browser (PVAULT-NODE 3.8). Passwords and TOTP seeds are typed into a headless Chromium that
// only vaultd talks to, never into the agent's browser (which the agent controls and could read back).
//
// systemd socket activation starts `synus-vaultd browser-child` as the account synus-vault-browser for every
// connection to /run/synus/vault-browser.sock (root:synus-vault 0660: only vaultd and root can connect). The child
// starts Chromium with --remote-debugging-pipe (no TCP debugging port exists) and relays the connection to the
// pipe unchanged, so the wire format here is the pipe's: one JSON message, then a NUL byte.

// DefaultBrowserSocket is the socket the browser-child units listen on.
const DefaultBrowserSocket = "/run/synus/vault-browser.sock"

const maxPipeMsg = 32 << 20

// pipeTransport frames CDP messages as JSON followed by a NUL byte (Chromium's --remote-debugging-pipe format).
type pipeTransport struct {
	rw  io.ReadWriteCloser
	r   *bufio.Reader
	wmu sync.Mutex
}

func newPipeTransport(rw io.ReadWriteCloser) *pipeTransport {
	return &pipeTransport{rw: rw, r: bufio.NewReaderSize(rw, 64<<10)}
}

func (t *pipeTransport) send(ctx context.Context, msg []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	buf := make([]byte, len(msg)+1)
	copy(buf, msg)
	t.wmu.Lock()
	defer t.wmu.Unlock()
	_, err := t.rw.Write(buf)
	zero(buf)
	return err
}

func (t *pipeTransport) recv() ([]byte, error) {
	var out []byte
	for {
		chunk, err := t.r.ReadSlice(0)
		out = append(out, chunk...)
		if len(out) > maxPipeMsg {
			return nil, io.ErrShortBuffer
		}
		if err == nil {
			return out[:len(out)-1], nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

func (t *pipeTransport) close() { _ = t.rw.Close() }

// vbPage is one page in a freshly started vault browser. closing it ends the browser process (the child kills it
// and deletes its profile when the connection drops).
type vbPage struct {
	c *cdpConn
	s *cdpSession
}

func (p *vbPage) close() { p.c.close() }

// openVaultBrowser starts a vault browser and attaches to a blank page.
func (d *Daemon) openVaultBrowser(ctx context.Context) (*vbPage, error) {
	var conn net.Conn
	var err error
	if d.BrowserDial != nil {
		conn, err = d.BrowserDial(ctx)
	} else {
		var nd net.Dialer
		conn, err = nd.DialContext(ctx, "unix", d.Cfg.BrowserSocket)
	}
	if err != nil {
		return nil, errf("no_browser", "this server has no browser for the vault; log in by hand or ask the owner to reinstall")
	}
	c := newCDPConn(newPipeTransport(conn))
	fail := func(e error) (*vbPage, error) {
		c.close()
		return nil, e
	}
	var ct struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "Target.createTarget", map[string]any{"url": "about:blank"}, &ct); err != nil || ct.TargetID == "" {
		return fail(errf("no_browser", "the vault's browser did not start"))
	}
	var at struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "Target.attachToTarget", map[string]any{"targetId": ct.TargetID, "flatten": true}, &at); err != nil || at.SessionID == "" {
		return fail(errf("no_browser", "the vault's browser did not start"))
	}
	s := &cdpSession{c: c, sid: at.SessionID}
	for _, m := range []string{"Page.enable", "Network.enable"} {
		if err := s.call(ctx, m, map[string]any{}, nil); err != nil {
			return fail(errf("no_browser", "the vault's browser did not start"))
		}
	}
	// A headless page is not always "focused": without this Input.insertText can be dropped. Best effort.
	_ = s.call(ctx, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, nil)
	return &vbPage{c: c, s: s}, nil
}

// Page settle timing (tests shorten them).
var (
	vbPoll        = 250 * time.Millisecond
	vbSettleLimit = 15 * time.Second
	vbLoadLimit   = 25 * time.Second
)
