package vaultd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// cdpConn is a minimal Chrome DevTools Protocol client for one page target. It never logs
// message bodies (Input.insertText and Network.setCookies carry secret values).
type cdpConn struct {
	tr      cdpTransport
	mu      sync.Mutex
	nextID  int64
	waiters map[int64]chan cdpResp
	closed  chan struct{}
	err     error
}

// cdpTransport moves whole CDP messages: a websocket to a page (the agent's browser) or a NUL-framed pipe
// (the vault's own browser, --remote-debugging-pipe).
type cdpTransport interface {
	send(ctx context.Context, msg []byte) error
	recv() ([]byte, error)
	close()
}

type wsTransport struct{ ws *websocket.Conn }

func (t wsTransport) send(ctx context.Context, msg []byte) error {
	return t.ws.Write(ctx, websocket.MessageText, msg)
}

func (t wsTransport) recv() ([]byte, error) {
	_, data, err := t.ws.Read(context.Background())
	return data, err
}

func (t wsTransport) close() { _ = t.ws.Close(websocket.StatusNormalClosure, "") }

// cdpCaller is what page automation needs: one command, one decoded result. *cdpConn (one page websocket)
// and *cdpSession (a flattened session on a browser pipe) both implement it.
type cdpCaller interface {
	call(ctx context.Context, method string, params any, out any) error
}

type cdpResp struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// loopbackHost reports whether h is a loopback name/address allowed for CDP.
func loopbackHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// parseCDPURL validates cdp_url (http(s) on a loopback host, port in the allow list) and
// returns the host:port to dial.
func parseCDPURL(raw string, ports []int) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "ws") || u.Host == "" {
		return "", errf("no_target", "cdp_url must be http://127.0.0.1:<port>")
	}
	if !loopbackHost(u.Hostname()) {
		return "", errf("no_target", "cdp_url host must be loopback")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return "", errf("no_target", "cdp_url needs a port")
	}
	ok := false
	for _, p := range ports {
		// 0 = any unprivileged port. The agent's Chromium (Hermes browser_launcher) starts with
		// --remote-debugging-port=0, so its port is random; a fixed list made every vault login fail with
		// "no_target" on real servers. Every connection still goes through attach → verifyAgentCDP, which
		// refuses unless the listener is the agent's own browser process (cdpowner.go).
		if p == port || (p == 0 && port >= 1024 && port <= 65535) {
			ok = true
		}
	}
	if !ok {
		return "", errf("no_target", "cdp port is not allowed")
	}
	host := u.Hostname()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, u.Port()), nil
}

type cdpTargetInfo struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// dialTarget lists the targets of the browser at cdp_url, requires target_id among them and
// attaches to its page websocket. The websocket URL is rebuilt from the validated loopback
// host:port, never taken from the browser's answer.
func dialTarget(ctx context.Context, cdpURL, targetID string, ports []int) (*cdpConn, error) {
	hostport, err := parseCDPURL(cdpURL, ports)
	if err != nil {
		return nil, err
	}
	if !validTargetID(targetID) {
		return nil, errf("no_target", "bad target_id")
	}
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hostport+"/json/list", nil)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, errf("cdp_error", "browser debugging port is not reachable")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || resp.StatusCode != 200 {
		return nil, errf("cdp_error", "could not list browser targets")
	}
	var targets []cdpTargetInfo
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, errf("cdp_error", "unexpected target list")
	}
	found := false
	for _, t := range targets {
		if t.ID == targetID && (t.Type == "page" || t.Type == "") {
			found = true
		}
	}
	if !found {
		return nil, errf("no_target", "target_id not found")
	}
	ws, _, err := websocket.Dial(ctx, "ws://"+hostport+"/devtools/page/"+targetID, nil)
	if err != nil {
		return nil, errf("cdp_error", "could not attach to the target")
	}
	ws.SetReadLimit(32 << 20)
	return newCDPConn(wsTransport{ws}), nil
}

func newCDPConn(tr cdpTransport) *cdpConn {
	c := &cdpConn{tr: tr, waiters: map[int64]chan cdpResp{}, closed: make(chan struct{})}
	go c.readLoop()
	return c
}

func validTargetID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (c *cdpConn) readLoop() {
	defer close(c.closed)
	for {
		data, err := c.tr.recv()
		if err != nil {
			c.mu.Lock()
			c.err = err
			for id, ch := range c.waiters {
				close(ch)
				delete(c.waiters, id)
			}
			c.mu.Unlock()
			return
		}
		var r cdpResp
		if json.Unmarshal(data, &r) != nil || r.ID == 0 {
			continue // events are ignored
		}
		c.mu.Lock()
		ch := c.waiters[r.ID]
		delete(c.waiters, r.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- r
		}
	}
}

// call sends one command and decodes its result into out (may be nil). Errors carry the CDP
// error message but never the params.
func (c *cdpConn) call(ctx context.Context, method string, params any, out any) error {
	return c.callSession(ctx, "", method, params, out)
}

// callSession is call addressed to a flattened target session (sessionId "" = the connection's own target).
func (c *cdpConn) callSession(ctx context.Context, sessionID, method string, params any, out any) error {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return errf("cdp_error", "browser connection closed")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan cdpResp, 1)
	c.waiters[id] = ch
	c.mu.Unlock()
	env := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		env["sessionId"] = sessionID
	}
	msg, err := json.Marshal(env)
	if err != nil {
		return errf("internal", "encode failed")
	}
	if err := c.tr.send(ctx, msg); err != nil {
		zero(msg)
		return errf("cdp_error", "write to the browser failed")
	}
	zero(msg)
	select {
	case r, ok := <-ch:
		if !ok {
			return errf("cdp_error", "browser connection closed")
		}
		if r.Error != nil {
			return errf("cdp_error", "%s: %s", method, r.Error.Message)
		}
		if out != nil && len(r.Result) > 0 {
			if err := json.Unmarshal(r.Result, out); err != nil {
				return errf("cdp_error", "unexpected %s result", method)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.waiters, id)
		c.mu.Unlock()
		return errf("timeout", "browser did not answer %s", method)
	}
}

func (c *cdpConn) close() { c.tr.close() }

// cdpSession addresses one attached target of a browser-level connection.
type cdpSession struct {
	c   *cdpConn
	sid string
}

func (s *cdpSession) call(ctx context.Context, method string, params any, out any) error {
	return s.c.callSession(ctx, s.sid, method, params, out)
}

// evalString evaluates a side-effect-free expression and returns its string value.
func (c *cdpConn) evalString(ctx context.Context, expr string) (string, error) {
	return evalStringOn(ctx, c, expr)
}

func evalStringOn(ctx context.Context, c cdpCaller, expr string) (string, error) {
	var res struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := c.call(ctx, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &res); err != nil {
		return "", err
	}
	if len(res.ExceptionDetails) > 0 {
		return "", errf("cdp_error", "evaluation failed")
	}
	var s string
	if err := json.Unmarshal(res.Result.Value, &s); err != nil {
		return "", errf("cdp_error", "unexpected evaluation result")
	}
	return s, nil
}

// topOrigin reads the top frame's location.origin (the browser's own value, normalised).
// about:blank and similar report "null" and are returned as "" with a nil error.
func (c *cdpConn) topOrigin(ctx context.Context) (string, error) {
	o, err := c.evalString(ctx, "location.origin")
	if err != nil {
		// Cross-origin top is not reachable from a subframe evaluation: treat as no origin.
		return "", err
	}
	if o == "" || o == "null" {
		return "", nil
	}
	n, err := NormOrigin(o)
	if err != nil {
		return "", errf("origin_mismatch", "the page origin is not a valid origin")
	}
	return n, nil
}

func cdpSelectorArg(sel string) (string, error) {
	if sel == "" || len(sel) > 512 || strings.ContainsAny(sel, "\x00") {
		return "", fmt.Errorf("bad selector")
	}
	return sel, nil
}
