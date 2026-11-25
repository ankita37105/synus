// Package connectortools turns a user's connected accounts (Google, GitHub,
// remote MCP servers) into agent tools. OAuth tokens are fetched from the
// connectors service per call and never appear in tool output or errors.
package connectortools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/tools"
)

// MaxResult caps every tool result (bytes of text).
const MaxResult = 20 * 1024

// maxAPIBody bounds how much of a provider response is buffered.
const maxAPIBody = 2 << 20

// Tool is one callable connector tool.
type Tool struct {
	Name        string
	Description string
	Params      json.RawMessage // JSON Schema (object)
	// ConnectorID is the connector the tool belongs to (filled by ForUserWith);
	// per-bot connector access is checked against it.
	ConnectorID string
	// SideEffect tools change something outside Synus (send, create, update,
	// upload); callers must obtain the user's approval first.
	SideEffect bool
	// Describe renders a one-line human summary (first line) plus detail of a
	// call for the approval prompt, from canonical arguments. Nil: the prompt
	// shows the tool name and its full arguments instead (see ApprovalPrompt).
	Describe func(ctx context.Context, userID string, args json.RawMessage) string
	Run      func(ctx context.Context, userID, taskID string, args json.RawMessage) (string, error)
}

// Options overrides endpoints and the HTTP client (tests).
type Options struct {
	// HTTP is used for Google and GitHub calls (default: a 30s client).
	HTTP *http.Client
	// MCPHTTP is used for remote MCP servers (default: SSRF-guarded client).
	MCPHTTP *http.Client
	// MCPGuard checks MCP URLs (default: tools.Guard with AllowPrivate from
	// SYNUS_ALLOW_PRIVATE_HOSTS=1).
	MCPGuard *tools.Guard

	GmailBase    string // https://gmail.googleapis.com/gmail/v1
	CalendarBase string // https://www.googleapis.com/calendar/v3
	DriveBase    string // https://www.googleapis.com/drive/v3
	DriveUpload  string // https://www.googleapis.com/upload/drive/v3
	GitHubBase   string // https://api.github.com
}

func (o Options) withDefaults() Options {
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	if o.MCPGuard == nil {
		o.MCPGuard = &tools.Guard{AllowPrivate: strings.TrimSpace(os.Getenv("SYNUS_ALLOW_PRIVATE_HOSTS")) == "1"}
	}
	if o.MCPHTTP == nil {
		// No overall timeout: SSE streams are long-lived; calls are bounded by ctx.
		o.MCPHTTP = o.MCPGuard.NewClient(0)
	}
	def := func(p *string, v string) {
		if *p == "" {
			*p = v
		}
		*p = strings.TrimRight(*p, "/")
	}
	def(&o.GmailBase, "https://gmail.googleapis.com/gmail/v1")
	def(&o.CalendarBase, "https://www.googleapis.com/calendar/v3")
	def(&o.DriveBase, "https://www.googleapis.com/drive/v3")
	def(&o.DriveUpload, "https://www.googleapis.com/upload/drive/v3")
	def(&o.GitHubBase, "https://api.github.com")
	return o
}

// ForUser returns the tools of the user's connected connectors.
func ForUser(ctx context.Context, svc connectors.Service, userID string) ([]Tool, error) {
	return ForUserWith(ctx, svc, userID, Options{})
}

// ForUserWith is ForUser with explicit options.
func ForUserWith(ctx context.Context, svc connectors.Service, userID string, opt Options) ([]Tool, error) {
	if svc == nil {
		return nil, errors.New("connectortools: no connectors service")
	}
	list, err := svc.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	e := &env{svc: svc, opt: opt.withDefaults()}
	var out []Tool
	seenType := map[string]bool{}
	names := map[string]bool{}
	add := func(connID string, ts []Tool) {
		for _, t := range ts {
			if names[t.Name] {
				continue
			}
			names[t.Name] = true
			if t.ConnectorID == "" {
				t.ConnectorID = connID
			}
			out = append(out, t)
		}
	}
	for _, c := range list {
		if c.Status != connectors.StatusConnected || (c.UserID != "" && c.UserID != userID) {
			continue
		}
		switch c.Type {
		case connectors.TypeGoogle:
			if !seenType[c.Type] { // one Google account's tools; first connected wins
				seenType[c.Type] = true
				add(c.ID, e.googleTools(c))
			}
		case connectors.TypeGitHub:
			if !seenType[c.Type] {
				seenType[c.Type] = true
				add(c.ID, e.githubTools(c))
			}
		case connectors.TypeMCP:
			lctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			ts, err := e.mcpTools(lctx, userID, c)
			cancel()
			if err != nil {
				log.Printf("connectortools: mcp connector %s: %v", c.ID, err)
				continue
			}
			add(c.ID, ts)
		}
	}
	return out, nil
}

// withDescribers gives every side-effect built-in tool its approval summary.
func (e *env) withDescribers(connID string, ts []Tool) []Tool {
	for i := range ts {
		if ts[i].SideEffect {
			ts[i].Describe = e.describer(connID, ts[i].Name)
		}
	}
	return ts
}

// env carries what the tool closures share.
type env struct {
	svc connectors.Service
	opt Options
}

// audited wraps run so every call is recorded (never the arguments).
func (e *env) audited(connID, name string, run func(ctx context.Context, userID string, args json.RawMessage) (string, error)) func(context.Context, string, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID, taskID string, args json.RawMessage) (string, error) {
		// Purpose binding: keyd logs which tool used the credential (the node, if
		// any, was set by the hub MCP endpoint).
		ctx = connectors.WithUse(ctx, connectors.Use{Tool: name, TaskID: taskID})
		e.svc.Audit(ctx, userID, connID, name, taskID)
		if len(bytes.TrimSpace(args)) == 0 {
			args = json.RawMessage(`{}`)
		}
		out, err := run(ctx, userID, args)
		if err != nil {
			return "", err
		}
		return capText(out), nil
	}
}

// capText limits s to MaxResult bytes on a rune boundary.
func capText(s string) string {
	if len(s) <= MaxResult {
		return s
	}
	const note = "\n...[truncated]"
	cut := MaxResult - len(note)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + note
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// decode unmarshals tool arguments with a clear error.
func decode(args json.RawMessage, dst any) error {
	if err := json.Unmarshal(args, dst); err != nil {
		return fmt.Errorf("invalid arguments: %v", err)
	}
	return nil
}

// apiCall performs an authenticated provider request. It returns at most
// maxAPIBody bytes; truncated reports a longer body.
func (e *env) apiCall(ctx context.Context, userID, connID, method, rawURL string, hdr map[string]string, body io.Reader, provider string) (data []byte, truncated bool, err error) {
	tok, err := e.svc.AccessToken(ctx, userID, connID)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", provider, err)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.opt.HTTP.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("%s: request failed: %s", provider, sanitizeErr(err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxAPIBody+1))
	if len(b) > maxAPIBody {
		b, truncated = b[:maxAPIBody], true
	}
	if resp.StatusCode/100 != 2 {
		return nil, false, fmt.Errorf("%s: HTTP %d: %s", provider, resp.StatusCode, apiMessage(b))
	}
	return b, truncated, nil
}

// sanitizeErr drops the URL (which may carry query data) from transport errors.
func sanitizeErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

// apiMessage extracts a short error message from a provider error body.
func apiMessage(b []byte) string {
	var m struct {
		Error json.RawMessage `json:"error"`
		Msg   string          `json:"message"`
	}
	if json.Unmarshal(b, &m) == nil {
		if m.Msg != "" {
			return clip(oneLine(m.Msg), 300)
		}
		var inner struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(m.Error, &inner) == nil && inner.Message != "" {
			return clip(oneLine(inner.Message), 300)
		}
		var s string
		if json.Unmarshal(m.Error, &s) == nil && s != "" {
			return clip(oneLine(s), 300)
		}
	}
	return clip(oneLine(string(b)), 300)
}

func jsonBody(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func intArg(v, def, max int) int {
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

func jsonBodyOrNil(v any) io.Reader {
	if v == nil {
		return nil
	}
	return jsonBody(v)
}
