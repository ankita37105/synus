package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Legacy MCP HTTP+SSE transport (spec 2024-11-05): GET opens an event stream,
// the server announces a POST endpoint in an `endpoint` event, and replies to
// POSTed JSON-RPC requests arrive on the stream.

const mcpLegacyProtocolVersion = "2024-11-05"

// errMCPNotStreamable means the server rejected the Streamable HTTP handshake
// in a way that suggests the legacy transport.
var errMCPNotStreamable = errors.New("not a streamable http server")

type mcpLegacy struct {
	hc       *http.Client
	endpoint string
	cancel   context.CancelFunc
	nextID   int

	mu      sync.Mutex
	pending map[int]chan json.RawMessage
	done    chan struct{}
}

// dialLegacy opens the SSE stream, learns the endpoint, and performs the
// initialize handshake. On success c.legacy is set and rpc() routes through it.
func (c *mcpConn) dialLegacy(ctx context.Context) error {
	base, err := validateURL(ctx, c.url, c.m.cfg.AllowPrivate)
	if err != nil {
		return err
	}
	hc := *c.m.gc
	hc.Timeout = 0 // the stream is long-lived; ctx bounds it
	sctx, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, cancel) // tie the stream to the caller's ctx
	req, err := http.NewRequestWithContext(sctx, http.MethodGet, base.String(), nil)
	if err != nil {
		cancel()
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "synus-hub")
	c.setAuth(req)
	resp, err := hc.Do(req)
	if err != nil {
		cancel()
		return errors.New("could not reach the MCP server")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		resp.Body.Close()
		cancel()
		return errors.New("the MCP server rejected the credentials")
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		resp.Body.Close()
		cancel()
		return fmt.Errorf("the MCP server answered HTTP %d and does not support the SSE transport", resp.StatusCode)
	}
	l := &mcpLegacy{hc: &hc, pending: map[int]chan json.RawMessage{}, done: make(chan struct{})}
	l.cancel = func() { stop(); cancel() }
	ep := make(chan string, 1)
	go func() {
		defer close(l.done)
		defer resp.Body.Close()
		readSSEEvents(resp.Body, func(event, data string) {
			if event == "endpoint" {
				select {
				case ep <- strings.TrimSpace(data):
				default:
				}
				return
			}
			var probe struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal([]byte(data), &probe) != nil || len(probe.ID) == 0 || probe.Method != "" {
				return
			}
			var id int
			if json.Unmarshal(probe.ID, &id) != nil {
				return
			}
			l.mu.Lock()
			ch := l.pending[id]
			l.mu.Unlock()
			if ch != nil {
				select {
				case ch <- json.RawMessage(data):
				default:
				}
			}
		})
	}()
	select {
	case p := <-ep:
		ref, err := url.Parse(p)
		if err != nil {
			l.cancel()
			return errors.New("the MCP server sent a bad endpoint event")
		}
		full := base.ResolveReference(ref)
		if !sameOriginURL(full, base) {
			l.cancel()
			return errors.New("the MCP server's endpoint is on a different origin")
		}
		if _, err := validateURL(ctx, full.String(), c.m.cfg.AllowPrivate); err != nil {
			l.cancel()
			return err
		}
		l.endpoint = full.String()
	case <-l.done:
		l.cancel()
		return errors.New("the MCP server closed the stream before sending an endpoint")
	case <-time.After(10 * time.Second):
		l.cancel()
		return errors.New("timed out waiting for the MCP endpoint event")
	case <-ctx.Done():
		l.cancel()
		return ctx.Err()
	}
	c.legacy = l
	if _, err := l.rpc(ctx, c, "initialize", map[string]any{
		"protocolVersion": mcpLegacyProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "synus-hub", "version": "1"},
	}, true); err != nil {
		c.closeLegacy()
		return err
	}
	if _, err := l.rpc(ctx, c, "notifications/initialized", nil, false); err != nil {
		c.closeLegacy()
		return err
	}
	return nil
}

func (c *mcpConn) closeLegacy() {
	if c.legacy != nil {
		c.legacy.cancel()
		c.legacy = nil
	}
}

func (l *mcpLegacy) rpc(ctx context.Context, c *mcpConn, method string, params any, wantResult bool) (json.RawMessage, error) {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	var ch chan json.RawMessage
	id := 0
	if wantResult {
		l.mu.Lock()
		l.nextID++
		id = l.nextID
		ch = make(chan json.RawMessage, 1)
		l.pending[id] = ch
		l.mu.Unlock()
		defer func() { l.mu.Lock(); delete(l.pending, id); l.mu.Unlock() }()
		msg["id"] = id
	}
	if params != nil {
		msg["params"] = params
	}
	body, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "synus-hub")
	c.setAuth(req)
	resp, err := l.hc.Do(req)
	if err != nil {
		return nil, errors.New("could not reach the MCP server")
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, errors.New("the MCP server rejected the credentials")
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("the MCP server answered HTTP %d", resp.StatusCode)
	}
	if !wantResult {
		return nil, nil
	}
	var raw json.RawMessage
	select {
	case raw = <-ch:
	case <-l.done:
		select {
		case raw = <-ch:
		default:
			return nil, errors.New("the MCP server closed the stream without replying")
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, errors.New("the MCP server sent an invalid reply")
	}
	if env.Error != nil {
		return nil, fmt.Errorf("the MCP server returned an error: %s", truncate(env.Error.Message, 120))
	}
	return env.Result, nil
}

func sameOriginURL(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

// readSSEEvents parses an event stream and calls fn per event (bounded sizes).
func readSSEEvents(r io.Reader, fn func(event, data string)) {
	const maxEvent = 8 << 20
	buf := make([]byte, 0, 4096)
	chunk := make([]byte, 4096)
	var ev string
	var data []string
	size := 0
	handle := func(line string) {
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "":
			if len(data) > 0 {
				fn(ev, strings.Join(data, "\n"))
			}
			ev, data, size = "", nil, 0
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			ev = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			size += len(line)
			if size <= maxEvent {
				data = append(data, strings.TrimPrefix(line[5:], " "))
			}
		}
	}
	for {
		n, err := r.Read(chunk)
		buf = append(buf, chunk[:n]...)
		for {
			i := bytes.IndexByte(buf, '\n')
			if i < 0 {
				break
			}
			handle(string(buf[:i]))
			buf = buf[i+1:]
		}
		if len(buf) > maxEvent || err != nil {
			return
		}
	}
}
