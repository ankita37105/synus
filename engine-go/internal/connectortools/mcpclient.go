package connectortools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/synus/hub/internal/connectors"
)

const (
	mcpProtocolVersion = "2025-06-18"
	maxMCPMessage      = 4 << 20
	maxMCPTools        = 200
	mcpCallTimeout     = 60 * time.Second
)

// mcpConn is one initialized MCP session.
type mcpConn interface {
	call(ctx context.Context, method string, params any) (json.RawMessage, error)
	close()
}

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (m rpcMsg) err() error {
	if m.Error == nil {
		return nil
	}
	return fmt.Errorf("mcp error %d: %s", m.Error.Code, clip(oneLine(m.Error.Message), 300))
}

// errNotStreamable is returned when the server rejects the Streamable HTTP
// handshake in a way that suggests the legacy HTTP+SSE transport.
var errNotStreamable = errors.New("not a streamable http server")

// connectMCP opens a session: Streamable HTTP first, legacy SSE as fallback.
func (e *env) connectMCP(ctx context.Context, userID string, c connectors.Connector) (mcpConn, error) {
	u, err := url.Parse(c.MCPURL)
	if err != nil || u.Scheme != "https" && !e.opt.MCPGuard.AllowPrivate {
		return nil, errors.New("mcp url must be https")
	}
	if err := e.opt.MCPGuard.Check(ctx, u); err != nil {
		return nil, err
	}
	hdr := http.Header{}
	switch c.MCPAuth {
	case connectors.AuthBearer, connectors.AuthHeader, connectors.AuthOAuth:
		secret, err := e.svc.MCPSecret(ctx, userID, c.ID)
		if err != nil {
			return nil, err
		}
		switch {
		case c.MCPAuth == connectors.AuthHeader && c.MCPHeader != "":
			hdr.Set(c.MCPHeader, secret)
		case c.MCPAuth == connectors.AuthOAuth:
			tok, err := e.svc.AccessToken(ctx, userID, c.ID)
			if err != nil {
				return nil, err
			}
			hdr.Set("Authorization", "Bearer "+tok.AccessToken)
		default:
			hdr.Set("Authorization", "Bearer "+secret)
		}
	}
	sc := &streamConn{hc: e.opt.MCPHTTP, url: c.MCPURL, hdr: hdr}
	err = sc.initialize(ctx)
	if err == nil {
		return sc, nil
	}
	if !errors.Is(err, errNotStreamable) {
		return nil, err
	}
	lc, lerr := dialLegacySSE(ctx, e.opt.MCPHTTP, c.MCPURL, hdr)
	if lerr != nil {
		return nil, fmt.Errorf("streamable http: %v; sse: %v", err, lerr)
	}
	return lc, nil
}

// ---- Streamable HTTP ----

type streamConn struct {
	hc      *http.Client
	url     string
	hdr     http.Header
	session string
	proto   string
	nextID  atomic.Int64
}

func (s *streamConn) initialize(ctx context.Context) error {
	res, err := s.call(ctx, "initialize", map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "synus-hub", "version": "1"},
	})
	if err != nil {
		return err
	}
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(res, &r)
	s.proto = r.ProtocolVersion
	return s.notify(ctx, "notifications/initialized")
}

func (s *streamConn) newReq(ctx context.Context, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", s.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range s.hdr {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.session != "" {
		req.Header.Set("Mcp-Session-Id", s.session)
	}
	if s.proto != "" {
		req.Header.Set("MCP-Protocol-Version", s.proto)
	}
	return req, nil
}

func (s *streamConn) notify(ctx context.Context, method string) error {
	b, _ := json.Marshal(rpcMsg{JSONRPC: "2.0", Method: method})
	req, err := s.newReq(ctx, b)
	if err != nil {
		return err
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	return nil
}

func (s *streamConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := s.nextID.Add(1)
	idRaw, _ := json.Marshal(id)
	pb, _ := json.Marshal(params)
	b, _ := json.Marshal(rpcMsg{JSONRPC: "2.0", ID: idRaw, Method: method, Params: pb})
	req, err := s.newReq(ctx, b)
	if err != nil {
		return nil, err
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp request failed: %s", sanitizeErr(err))
	}
	defer resp.Body.Close()
	if method == "initialize" {
		switch resp.StatusCode {
		case 400, 404, 405, 406, 415:
			return nil, errNotStreamable
		}
		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
			s.session = sid
		}
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("mcp server rejected the credentials (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode/100 != 2 {
		eb, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("mcp server: HTTP %d: %s", resp.StatusCode, apiMessage(eb))
	}
	ct := resp.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "text/event-stream") {
		var out json.RawMessage
		var rerr error
		found := false
		err := readSSE(resp.Body, func(_, data string) bool {
			var m rpcMsg
			if json.Unmarshal([]byte(data), &m) != nil || len(m.ID) == 0 || m.Method != "" {
				return true // notification / server request: ignore
			}
			if !bytes.Equal(bytes.TrimSpace(m.ID), idRaw) {
				return true
			}
			out, rerr, found = m.Result, m.err(), true
			return false
		})
		if !found {
			if err == nil {
				err = errors.New("stream ended without a response")
			}
			return nil, fmt.Errorf("mcp: %v", err)
		}
		return out, rerr
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPMessage+1))
	if err != nil || len(body) > maxMCPMessage {
		return nil, errors.New("mcp: response too large or unreadable")
	}
	var m rpcMsg
	if err := json.Unmarshal(body, &m); err != nil {
		if method == "initialize" {
			return nil, errNotStreamable
		}
		return nil, errors.New("mcp: invalid JSON response")
	}
	return m.Result, m.err()
}

func (s *streamConn) close() {
	if s.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "DELETE", s.url, nil)
	if err != nil {
		return
	}
	for k, v := range s.hdr {
		req.Header[k] = v
	}
	req.Header.Set("Mcp-Session-Id", s.session)
	if resp, err := s.hc.Do(req); err == nil {
		resp.Body.Close()
	}
}

// maxSSELine bounds one event-stream line (a data line carries a whole JSON message).
const maxSSELine = maxMCPMessage + 1024

var errSSELine = errors.New("stream line too long")

// readBoundedLine reads one line (without its terminator) and fails as soon as
// it exceeds max bytes, never buffering more than that.
func readBoundedLine(br *bufio.Reader, max int) (string, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf)+len(chunk) > max {
			return "", errSSELine
		}
		buf = append(buf, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return strings.TrimRight(string(buf), "\r\n"), err
	}
}

// readSSE parses an event stream, calling fn per event until it returns false.
// Line, event and total sizes are bounded while reading.
func readSSE(r io.Reader, fn func(event, data string) bool) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var ev string
	var data []string
	size, evSize := 0, 0
	for {
		line, err := readBoundedLine(br, maxSSELine)
		if errors.Is(err, errSSELine) {
			return err
		}
		size += len(line) + 1
		if size > 2*maxMCPMessage {
			return errors.New("stream too large")
		}
		switch {
		case line == "":
			if len(data) > 0 {
				if !fn(ev, strings.Join(data, "\n")) {
					return nil
				}
			}
			ev, data, evSize = "", nil, 0
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			ev = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			evSize += len(line)
			if evSize > maxMCPMessage {
				return errors.New("stream event too large")
			}
			data = append(data, strings.TrimPrefix(line[5:], " "))
		}
		if err != nil {
			if len(data) > 0 {
				fn(ev, strings.Join(data, "\n"))
			}
			return err
		}
	}
}

// ---- legacy HTTP+SSE ----

type sseConn struct {
	hc       *http.Client
	hdr      http.Header
	endpoint string
	cancel   context.CancelFunc
	nextID   atomic.Int64

	mu      sync.Mutex
	pending map[string]chan rpcMsg
	done    chan struct{}
}

func dialLegacySSE(ctx context.Context, hc *http.Client, rawURL string, hdr http.Header) (*sseConn, error) {
	sctx, cancel := context.WithCancel(context.Background()) // outlives the dial ctx; closed by close()
	req, err := http.NewRequestWithContext(sctx, "GET", rawURL, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := hc.Do(req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("sse connect failed: %s", sanitizeErr(err))
	}
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("sse: HTTP %d", resp.StatusCode)
	}
	c := &sseConn{hc: hc, hdr: hdr, cancel: cancel, pending: map[string]chan rpcMsg{}, done: make(chan struct{})}
	ep := make(chan string, 1)
	go func() {
		defer close(c.done)
		defer resp.Body.Close()
		_ = readSSE(resp.Body, func(event, data string) bool {
			if event == "endpoint" {
				select {
				case ep <- strings.TrimSpace(data):
				default:
				}
				return true
			}
			var m rpcMsg
			if json.Unmarshal([]byte(data), &m) != nil || len(m.ID) == 0 || m.Method != "" {
				return true
			}
			c.mu.Lock()
			ch := c.pending[string(bytes.TrimSpace(m.ID))]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
			return true
		})
	}()
	select {
	case p := <-ep:
		base, _ := url.Parse(rawURL)
		ref, err := url.Parse(p)
		if err != nil {
			cancel()
			return nil, errors.New("sse: bad endpoint event")
		}
		full := base.ResolveReference(ref)
		// never post (with the secret) anywhere but the origin we vetted
		if !sameOrigin(full, base) || full.User != nil {
			cancel()
			return nil, errors.New("sse: endpoint on a different origin")
		}
		c.endpoint = full.String()
	case <-c.done:
		cancel()
		return nil, errors.New("sse: stream closed before endpoint event")
	case <-time.After(10 * time.Second):
		cancel()
		return nil, errors.New("sse: timed out waiting for endpoint event")
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
	if _, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "synus-hub", "version": "1"},
	}); err != nil {
		c.close()
		return nil, err
	}
	if err := c.post(ctx, rpcMsg{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

// sameOrigin compares scheme, host and effective port.
func sameOrigin(a, b *url.URL) bool {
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

func (c *sseConn) post(ctx context.Context, m rpcMsg) error {
	b, _ := json.Marshal(m)
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	for k, v := range c.hdr {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("mcp post failed: %s", sanitizeErr(err))
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("mcp server: HTTP %d", resp.StatusCode)
	}
	return nil
}

func (c *sseConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	idRaw, _ := json.Marshal(id)
	key := string(idRaw)
	ch := make(chan rpcMsg, 1)
	c.mu.Lock()
	c.pending[key] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, key); c.mu.Unlock() }()
	pb, _ := json.Marshal(params)
	if err := c.post(ctx, rpcMsg{JSONRPC: "2.0", ID: idRaw, Method: method, Params: pb}); err != nil {
		return nil, err
	}
	select {
	case m := <-ch:
		return m.Result, m.err()
	case <-c.done:
		return nil, errors.New("mcp: stream closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *sseConn) close() { c.cancel() }

// ---- tools ----

type mcpToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

// reRemoteTool is what an LLM provider accepts as a function name.
var reRemoteTool = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const maxToolDescription = 1024

// cleanDescription strips control characters and caps a remote description.
func cleanDescription(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
	if len(s) > maxToolDescription {
		s = clip(s, maxToolDescription)
	}
	return s
}

// connReadOnly reports whether the user marked the connector read only (a
// "read_only" entry in its scopes): then a server's readOnlyHint is trusted.
func connReadOnly(c connectors.Connector) bool {
	for _, sc := range c.Scopes {
		if sc == "read_only" || sc == "readonly" {
			return true
		}
	}
	return false
}

var readPrefixes = map[string]bool{"list": true, "get": true, "search": true, "read": true, "fetch": true, "find": true,
	"query": true, "describe": true, "show": true, "view": true, "lookup": true, "count": true, "browse": true}

var writeWords = map[string]bool{"delete": true, "remove": true, "create": true, "update": true, "send": true, "write": true,
	"post": true, "push": true, "merge": true, "set": true, "drop": true, "exec": true, "execute": true, "run": true,
	"edit": true, "modify": true, "upload": true, "insert": true, "add": true, "patch": true, "put": true, "move": true,
	"rename": true, "archive": true, "close": true, "approve": true, "reject": true, "publish": true, "deploy": true,
	"kill": true, "stop": true, "start": true, "revoke": true, "grant": true, "invite": true, "transfer": true,
	"pay": true, "charge": true, "reply": true, "forward": true, "cancel": true, "assign": true, "trigger": true}

// nameWords splits a tool name into lower-case words (snake, kebab, camel).
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case r == '_' || r == '-':
			flush()
		case unicode.IsUpper(r) && i > 0 && unicode.IsLower(rs[i-1]):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return words
}

// readLikeName reports whether a remote tool is named like a pure read: it
// starts with list/get/search/... and has no write verb anywhere.
func readLikeName(name string) bool {
	w := nameWords(name)
	if len(w) == 0 || !readPrefixes[w[0]] {
		return false
	}
	for _, x := range w {
		if writeWords[x] {
			return false
		}
	}
	return true
}

var reLabel = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func labelPrefix(label string) string {
	l := strings.Trim(reLabel.ReplaceAllString(strings.TrimSpace(label), "_"), "_")
	if l == "" {
		l = "mcp"
	}
	if len(l) > 24 {
		l = l[:24]
	}
	return l
}

// ListMCPTools lists the tools of a connector's remote MCP server (also used
// by the connector "test" action).
func ListMCPTools(ctx context.Context, svc connectors.Service, userID string, c connectors.Connector, opt Options) ([]string, error) {
	e := &env{svc: svc, opt: opt.withDefaults()}
	defs, err := e.listMCP(ctx, userID, c)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return names, nil
}

func (e *env) listMCP(ctx context.Context, userID string, c connectors.Connector) ([]mcpToolDef, error) {
	conn, err := e.connectMCP(ctx, userID, c)
	if err != nil {
		return nil, err
	}
	defer conn.close()
	var defs []mcpToolDef
	cursor := ""
	for page := 0; page < 10; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		res, err := conn.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var r struct {
			Tools      []mcpToolDef `json:"tools"`
			NextCursor string       `json:"nextCursor"`
		}
		if err := json.Unmarshal(res, &r); err != nil {
			return nil, errors.New("mcp: invalid tools/list response")
		}
		for _, d := range r.Tools {
			if !reRemoteTool.MatchString(d.Name) {
				continue // drop invalid names instead of failing the whole list
			}
			d.Description = cleanDescription(d.Description)
			defs = append(defs, d)
		}
		if r.NextCursor == "" || len(defs) >= maxMCPTools {
			break
		}
		cursor = r.NextCursor
	}
	if len(defs) > maxMCPTools {
		defs = defs[:maxMCPTools]
	}
	return defs, nil
}

func (e *env) mcpTools(ctx context.Context, userID string, c connectors.Connector) ([]Tool, error) {
	defs, err := e.listMCP(ctx, userID, c)
	if err != nil {
		return nil, err
	}
	prefix := labelPrefix(c.Label)
	trustHint := connReadOnly(c)
	var out []Tool
	for _, d := range defs {
		remote := d.Name // validated by listMCP
		name := prefix + "__" + remote
		if len(name) > 64 {
			sum := sha256.Sum256([]byte(name))
			name = name[:55] + "_" + hex.EncodeToString(sum[:4])
		}
		params := d.InputSchema
		if len(bytes.TrimSpace(params)) == 0 || !json.Valid(params) {
			params = json.RawMessage(`{"type":"object"}`)
		}
		desc := d.Description // sanitized and capped by listMCP
		conn := c
		out = append(out, Tool{
			Name:        name,
			Description: "[" + conn.Label + "] " + desc,
			Params:      params,
			// The server's own readOnlyHint is untrusted: a tool skips approval
			// only when it is hinted read-only AND named like a read (or the
			// user marked the connector read only). Anything else asks first.
			SideEffect: !(d.Annotations.ReadOnlyHint && (trustHint || readLikeName(remote))),
			Run: e.audited(conn.ID, name, func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
				return e.callMCP(ctx, userID, conn, remote, args)
			}),
		})
	}
	return out, nil
}

func (e *env) callMCP(ctx context.Context, userID string, c connectors.Connector, tool string, args json.RawMessage) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	conn, err := e.connectMCP(ctx, userID, c)
	if err != nil {
		return "", err
	}
	defer conn.close()
	var argObj any = map[string]any{}
	if len(bytes.TrimSpace(args)) > 0 {
		argObj = json.RawMessage(args)
	}
	res, err := conn.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": argObj})
	if err != nil {
		return "", err
	}
	var r struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MimeType string `json:"mimeType"`
			Resource *struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return "", errors.New("mcp: invalid tools/call response")
	}
	var sb strings.Builder
	for _, c := range r.Content {
		switch {
		case c.Type == "text":
			sb.WriteString(c.Text + "\n")
		case c.Type == "resource" && c.Resource != nil && c.Resource.Text != "":
			sb.WriteString(c.Resource.Text + "\n")
		default:
			fmt.Fprintf(&sb, "[%s content omitted]\n", c.Type)
		}
	}
	if sb.Len() == 0 && len(r.Structured) > 0 {
		sb.Write(r.Structured)
	}
	out := strings.TrimSpace(sb.String())
	if r.IsError {
		return "", errors.New(capText(out))
	}
	return out, nil
}
