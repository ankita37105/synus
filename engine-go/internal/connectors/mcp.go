package connectors

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// AddMCPInput creates an mcp connector with a static credential or none.
type AddMCPInput struct {
	Label     string
	URL       string
	Auth      string // none | bearer | header
	Header    string // header name when Auth == "header"
	Secret    string
	CatalogID string
}

var headerNameRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

var reservedHeaders = map[string]bool{
	"host": true, "content-length": true, "content-type": true, "transfer-encoding": true,
	"connection": true, "upgrade": true, "accept": true, "mcp-session-id": true, "te": true,
}

// AddMCP validates the server, lists its tools (failing clearly when it is
// unreachable) and stores the connector with the secret encrypted.
func (m *Manager) AddMCP(ctx context.Context, userID string, in AddMCPInput) (Connector, error) {
	u, err := validateURL(ctx, in.URL, m.cfg.AllowPrivate)
	if err != nil {
		return Connector{}, err
	}
	if in.Auth == "" {
		in.Auth = AuthNone
	}
	switch in.Auth {
	case AuthNone:
		in.Secret, in.Header = "", ""
	case AuthBearer:
		in.Header = ""
		if strings.TrimSpace(in.Secret) == "" {
			return Connector{}, fmt.Errorf("%w: secret is required for bearer auth", ErrInvalidArgs)
		}
	case AuthHeader:
		if !headerNameRE.MatchString(in.Header) || reservedHeaders[strings.ToLower(in.Header)] {
			return Connector{}, fmt.Errorf("%w: invalid header name", ErrInvalidArgs)
		}
		if strings.TrimSpace(in.Secret) == "" {
			return Connector{}, fmt.Errorf("%w: secret is required for header auth", ErrInvalidArgs)
		}
	case AuthOAuth:
		return Connector{}, fmt.Errorf("%w: oauth servers connect through /start", ErrInvalidArgs)
	default:
		return Connector{}, fmt.Errorf("%w: auth must be none, bearer or header", ErrInvalidArgs)
	}
	if strings.ContainsAny(in.Secret, "\r\n\x00") {
		return Connector{}, fmt.Errorf("%w: invalid secret", ErrInvalidArgs)
	}
	label, err := cleanLabel(in.Label, u.Hostname())
	if err != nil {
		return Connector{}, err
	}
	existing, err := m.st.ListConnectors(ctx, userID)
	if err != nil {
		return Connector{}, err
	}
	if err := m.checkLabelFree(existing, label, ""); err != nil {
		return Connector{}, err
	}
	if _, err := m.ListMCPTools(ctx, u.String(), in.Auth, in.Header, in.Secret); err != nil {
		return Connector{}, flowErr("mcp_unreachable", "%v", err)
	}
	rec := Record{Connector: Connector{
		ID: newID(), UserID: userID, Type: TypeMCP, Label: label, Status: StatusConnected,
		Account: u.Host, Scopes: []string{}, MCPURL: u.String(), MCPAuth: in.Auth, MCPHeader: in.Header,
		CatalogID: in.CatalogID, CreatedAt: m.now().UTC(),
	}}
	if err := m.save(ctx, rec, secretBlob{MCPSecret: in.Secret}); err != nil {
		return Connector{}, err
	}
	return rec.Connector, nil
}

// ---- minimal MCP client (Streamable HTTP; JSON or SSE replies) ----

const mcpProtocolVersion = "2025-03-26"

type mcpConn struct {
	m       *Manager
	url     string
	hname   string
	hvalue  string
	session string
	nextID  int
	legacy  *mcpLegacy // set when the server only speaks legacy HTTP+SSE
}

func (c *mcpConn) setAuth(req *http.Request) {
	if c.hname != "" && c.hvalue != "" {
		req.Header.Set(c.hname, c.hvalue)
	}
}

// rpc posts one JSON-RPC message. With wantResult it waits for the response
// with the matching id (reading it from JSON or an SSE stream).
func (c *mcpConn) rpc(ctx context.Context, method string, params any, wantResult bool) (json.RawMessage, error) {
	if c.legacy != nil {
		return c.legacy.rpc(ctx, c, method, params, wantResult)
	}
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	id := 0
	if wantResult {
		c.nextID++
		id = c.nextID
		msg["id"] = id
	}
	if params != nil {
		msg["params"] = params
	}
	body, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", mcpProtocolVersion)
	req.Header.Set("User-Agent", "synus-hub")
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	c.setAuth(req)
	resp, err := c.m.gc.Do(req)
	if err != nil {
		return nil, errors.New("could not reach the MCP server")
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.session = sid
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, errors.New("the MCP server rejected the credentials")
	case method == "initialize" && (resp.StatusCode == 400 || resp.StatusCode == 404 || resp.StatusCode == 405 || resp.StatusCode == 406 || resp.StatusCode == 415):
		return nil, errMCPNotStreamable
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("the MCP server answered HTTP %d", resp.StatusCode)
	}
	if !wantResult {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, nil
	}
	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	var raw json.RawMessage
	if strings.HasPrefix(ctype, "text/event-stream") {
		raw, err = readSSEResponse(io.LimitReader(resp.Body, 8<<20), id)
	} else {
		var b []byte
		b, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		raw = b
	}
	if err != nil {
		return nil, err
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

func truncate(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		return s[:n]
	}
	return s
}

// readSSEResponse returns the first JSON-RPC message whose id matches.
func readSSEResponse(r io.Reader, id int) (json.RawMessage, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	var data []string
	flush := func() json.RawMessage {
		if len(data) == 0 {
			return nil
		}
		payload := strings.Join(data, "\n")
		data = nil
		var probe struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal([]byte(payload), &probe) != nil {
			return nil
		}
		if strings.TrimSpace(string(probe.ID)) == fmt.Sprint(id) {
			return json.RawMessage(payload)
		}
		return nil
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if m := flush(); m != nil {
				return m, nil
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
		}
	}
	if m := flush(); m != nil {
		return m, nil
	}
	return nil, errors.New("the MCP server closed the stream without replying")
}

// ListMCPTools connects to an MCP server (Streamable HTTP) and returns its tool
// names. auth is none|bearer|header|oauth; for bearer and oauth secret is the
// token, for header it is the value of header. Falls back to the legacy
// HTTP+SSE transport when Streamable HTTP initialize is rejected.
func (m *Manager) ListMCPTools(ctx context.Context, rawURL, auth, header, secret string) ([]string, error) {
	u, err := validateURL(ctx, rawURL, m.cfg.AllowPrivate)
	if err != nil {
		return nil, err
	}
	c := &mcpConn{m: m, url: u.String()}
	switch auth {
	case AuthBearer, AuthOAuth:
		c.hname, c.hvalue = "Authorization", "Bearer "+secret
	case AuthHeader:
		c.hname, c.hvalue = header, secret
	}
	ictx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := c.rpc(ictx, "initialize", map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "synus-hub", "version": "1"},
	}, true); err != nil {
		if !errors.Is(err, errMCPNotStreamable) {
			return nil, err
		}
		// legacy HTTP+SSE fallback (dialLegacy performs the handshake itself)
		if lerr := c.dialLegacy(ictx); lerr != nil {
			return nil, fmt.Errorf("streamable http not supported; sse: %w", lerr)
		}
	} else {
		_, _ = c.rpc(ictx, "notifications/initialized", nil, false)
	}
	defer c.closeLegacy()
	names := []string{}
	var cursor string
	for page := 0; page < 10; page++ {
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		res, err := c.rpc(ictx, "tools/list", params, true)
		if err != nil {
			return nil, err
		}
		var tl struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(res, &tl); err != nil {
			return nil, errors.New("the MCP server sent an invalid tool list")
		}
		for _, t := range tl.Tools {
			if t.Name != "" {
				names = append(names, t.Name)
			}
		}
		if tl.NextCursor == "" {
			break
		}
		cursor = tl.NextCursor
	}
	if c.session != "" { // best-effort session close
		req, err := http.NewRequestWithContext(ictx, http.MethodDelete, c.url, nil)
		if err == nil {
			req.Header.Set("Mcp-Session-Id", c.session)
			c.setAuth(req)
			if resp, err := m.gc.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	}
	return names, nil
}
