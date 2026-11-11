package connectortools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/tools"
)

type auditRec struct{ user, conn, tool, task string }

type fakeSvc struct {
	mu      sync.Mutex
	list    map[string][]connectors.Connector // userID -> connectors
	secrets map[string]string
	audits  []auditRec
}

func (f *fakeSvc) List(_ context.Context, u string) ([]connectors.Connector, error) {
	return f.list[u], nil
}
func (f *fakeSvc) AccessToken(_ context.Context, u, id string) (connectors.Token, error) {
	for _, c := range f.list[u] {
		if c.ID == id {
			return connectors.Token{AccessToken: "tok-" + u + "-" + id}, nil
		}
	}
	return connectors.Token{}, connectors.ErrNotFound
}
func (f *fakeSvc) MCPSecret(_ context.Context, u, id string) (string, error) {
	if s, ok := f.secrets[u+"/"+id]; ok {
		return s, nil
	}
	return "", connectors.ErrNotFound
}
func (f *fakeSvc) ByType(_ context.Context, u, typ string) ([]connectors.Connector, error) {
	var out []connectors.Connector
	for _, c := range f.list[u] {
		if c.Type == typ {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeSvc) Audit(_ context.Context, u, c, tool, task string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, auditRec{u, c, tool, task})
}

func find(t *testing.T, ts []Tool, name string) Tool {
	t.Helper()
	for _, x := range ts {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("tool %q not found", name)
	return Tool{}
}

func has(ts []Tool, name string) bool {
	for _, x := range ts {
		if x.Name == name {
			return true
		}
	}
	return false
}

func b64(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }

func newGoogleFake(t *testing.T) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var seen []string
	mux := http.NewServeMux()
	rec := func(r *http.Request, body string) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" auth="+r.Header.Get("Authorization")+" body="+body)
		mu.Unlock()
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		bb, _ := io.ReadAll(r.Body)
		rec(r, string(bb))
		p := r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		switch {
		case p == "/gmail/users/me/messages" && r.Method == "GET":
			fmt.Fprint(w, `{"messages":[{"id":"m1"},{"id":"m2"}]}`)
		case p == "/gmail/users/me/messages/m1":
			if r.URL.Query().Get("format") == "full" {
				fmt.Fprintf(w, `{"id":"m1","snippet":"hi","payload":{"mimeType":"multipart/alternative","headers":[{"name":"From","value":"a@x.com"},{"name":"Subject","value":"Hello"}],"parts":[{"mimeType":"text/plain","body":{"data":%q}},{"mimeType":"text/html","body":{"data":%q}},{"mimeType":"application/pdf","filename":"a.pdf","body":{"size":5}}]}}`, b64("plain body"), b64("<b>html</b>"))
				return
			}
			fmt.Fprint(w, `{"id":"m1","snippet":"snip &amp; more","payload":{"headers":[{"name":"From","value":"a@x.com"},{"name":"Subject","value":"Hello"},{"name":"Date","value":"Mon"}]}}`)
		case p == "/gmail/users/me/messages/m2":
			fmt.Fprint(w, `{"id":"m2","snippet":"s2","payload":{"headers":[{"name":"Subject","value":"Two"}]}}`)
		case p == "/gmail/users/me/drafts":
			fmt.Fprint(w, `{"id":"d1"}`)
		case p == "/gmail/users/me/messages/send":
			fmt.Fprint(w, `{"id":"sent1"}`)
		case p == "/gmail/users/me/drafts/send":
			fmt.Fprint(w, `{"id":"sent2"}`)
		case p == "/cal/calendars/primary/events" && r.Method == "GET":
			fmt.Fprint(w, `{"items":[{"id":"e1","summary":"Standup","start":{"dateTime":"2026-01-01T09:00:00Z"},"end":{"dateTime":"2026-01-01T09:15:00Z"}}]}`)
		case p == "/cal/calendars/primary/events" && r.Method == "POST":
			fmt.Fprint(w, `{"id":"e2","summary":"Lunch","start":{"date":"2026-01-02"},"end":{"date":"2026-01-03"}}`)
		case p == "/cal/calendars/primary/events/e2" && r.Method == "PATCH":
			fmt.Fprint(w, `{"id":"e2","summary":"Lunch 2","start":{"date":"2026-01-02"},"end":{"date":"2026-01-03"}}`)
		case p == "/drive/files" && r.Method == "GET":
			fmt.Fprint(w, `{"files":[{"id":"f1","name":"Doc","mimeType":"application/vnd.google-apps.document","modifiedTime":"2026-01-01"}]}`)
		case p == "/drive/files/f1":
			fmt.Fprint(w, `{"id":"f1","name":"Doc","mimeType":"application/vnd.google-apps.document"}`)
		case p == "/drive/files/f1/export":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "exported text for "+r.URL.Query().Get("mimeType"))
		case p == "/drive/files/big":
			fmt.Fprint(w, `{"id":"big","name":"big.txt","mimeType":"text/plain"}`)
		case p == "/upload/files" && r.Method == "POST":
			fmt.Fprint(w, `{"id":"up1","name":"n.txt"}`)
		case p == "/drive/files/bin":
			fmt.Fprint(w, `{"id":"bin","name":"x.zip","mimeType":"application/zip"}`)
		case p == "/gmail/users/me/messages/forbidden":
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"code":403,"message":"Insufficient Permission"}}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"message":"nope `+p+`"}}`)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &seen
}

func googleSvc(scopes ...string) *fakeSvc {
	return &fakeSvc{list: map[string][]connectors.Connector{
		"u1": {{ID: "g1", UserID: "u1", Type: connectors.TypeGoogle, Status: connectors.StatusConnected, Scopes: scopes}},
	}}
}

func TestGoogleTools(t *testing.T) {
	srv, seen := newGoogleFake(t)
	svc := googleSvc()
	opt := Options{GmailBase: srv.URL + "/gmail", CalendarBase: srv.URL + "/cal", DriveBase: srv.URL + "/drive", DriveUpload: srv.URL + "/upload"}
	ts, err := ForUserWith(context.Background(), svc, "u1", opt)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"gmail_search", "gmail_read", "gmail_draft", "gmail_send", "calendar_list", "calendar_create_event", "calendar_update_event", "drive_search", "drive_read", "drive_upload"} {
		x := find(t, ts, n)
		if !json.Valid(x.Params) {
			t.Fatalf("%s: invalid schema", n)
		}
		wantSide := strings.HasSuffix(n, "_send") || strings.HasSuffix(n, "_draft") || strings.Contains(n, "create") || strings.Contains(n, "update") || strings.HasSuffix(n, "upload")
		if x.SideEffect != wantSide {
			t.Errorf("%s SideEffect=%v want %v", n, x.SideEffect, wantSide)
		}
	}
	run := func(name, args string) (string, error) {
		return find(t, ts, name).Run(context.Background(), "u1", "task9", json.RawMessage(args))
	}

	out, err := run("gmail_search", `{"query":"from:a"}`)
	if err != nil || !strings.Contains(out, "id=m1") || !strings.Contains(out, "Subject: Hello") || !strings.Contains(out, "snip & more") {
		t.Fatalf("search: %q %v", out, err)
	}
	out, err = run("gmail_read", `{"id":"m1"}`)
	if err != nil || !strings.Contains(out, "plain body") || !strings.Contains(out, "a.pdf") || strings.Contains(out, "<b>") {
		t.Fatalf("read: %q %v", out, err)
	}
	if out, err = run("gmail_draft", `{"to":"b@x.com","subject":"Hi é","body":"yo"}`); err != nil || !strings.Contains(out, "d1") {
		t.Fatalf("draft: %q %v", out, err)
	}
	if out, err = run("gmail_send", `{"to":"b@x.com","subject":"Hi","body":"yo"}`); err != nil || !strings.Contains(out, "sent1") {
		t.Fatalf("send: %q %v", out, err)
	}
	if out, err = run("gmail_send", `{"draft_id":"d1"}`); err != nil || !strings.Contains(out, "sent2") {
		t.Fatalf("send draft: %q %v", out, err)
	}
	if _, err = run("gmail_send", `{"to":"b@x.com\r\nBcc: evil@x.com","subject":"Hi","body":"yo"}`); err == nil {
		t.Fatal("header injection must be rejected")
	}
	if out, err = run("calendar_list", `{}`); err != nil || !strings.Contains(out, "Standup") {
		t.Fatalf("cal list: %q %v", out, err)
	}
	if out, err = run("calendar_create_event", `{"summary":"Lunch","start":"2026-01-02","end":"2026-01-03","attendees":["a@x.com"]}`); err != nil || !strings.Contains(out, "id=e2") {
		t.Fatalf("cal create: %q %v", out, err)
	}
	if _, err = run("calendar_create_event", `{"summary":"x","start":"tomorrow","end":"2026-01-03"}`); err == nil {
		t.Fatal("bad time must fail")
	}
	if out, err = run("calendar_update_event", `{"event_id":"e2","summary":"Lunch 2"}`); err != nil || !strings.Contains(out, "Lunch 2") {
		t.Fatalf("cal update: %q %v", out, err)
	}
	if out, err = run("drive_search", `{"query":"it's"}`); err != nil || !strings.Contains(out, "id=f1") {
		t.Fatalf("drive search: %q %v", out, err)
	}
	if out, err = run("drive_read", `{"file_id":"f1"}`); err != nil || !strings.Contains(out, "exported text for text/plain") {
		t.Fatalf("drive read: %q %v", out, err)
	}
	if _, err = run("drive_read", `{"file_id":"bin"}`); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("binary read: %v", err)
	}
	if out, err = run("drive_upload", `{"name":"n.txt","content":"hello"}`); err != nil || !strings.Contains(out, "up1") {
		t.Fatalf("upload: %q %v", out, err)
	}
	_, err = run("gmail_read", `{"id":"forbidden"}`)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), "Insufficient Permission") {
		t.Fatalf("api error: %v", err)
	}
	if strings.Contains(err.Error(), "tok-") {
		t.Fatal("token leaked in error")
	}

	all := strings.Join(*seen, "\n")
	if !strings.Contains(all, "auth=Bearer tok-u1-g1") {
		t.Fatal("bearer token not sent")
	}
	if !strings.Contains(all, "drive/files?") || !strings.Contains(all, "it%5C%27s") {
		t.Fatalf("drive query not escaped: %s", all)
	}
	if len(svc.audits) < 15 {
		t.Fatalf("audits: %d", len(svc.audits))
	}
	for _, a := range svc.audits {
		if a.user != "u1" || a.conn != "g1" || a.task != "task9" || a.tool == "" {
			t.Fatalf("bad audit %+v", a)
		}
	}
}

func TestGoogleScopesLimitTools(t *testing.T) {
	svc := googleSvc("https://www.googleapis.com/auth/calendar.events")
	ts, _ := ForUserWith(context.Background(), svc, "u1", Options{})
	if has(ts, "gmail_search") || has(ts, "drive_read") || !has(ts, "calendar_list") {
		t.Fatalf("scope filtering wrong: %d tools", len(ts))
	}
}

func TestResultCap(t *testing.T) {
	big := strings.Repeat("é", 50000)
	mux := http.NewServeMux()
	mux.HandleFunc("/drive/files/big", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") == "media" {
			fmt.Fprint(w, big)
			return
		}
		fmt.Fprint(w, `{"id":"big","name":"big.txt","mimeType":"text/plain"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	svc := googleSvc()
	ts, _ := ForUserWith(context.Background(), svc, "u1", Options{DriveBase: srv.URL + "/drive"})
	out, err := find(t, ts, "drive_read").Run(context.Background(), "u1", "", json.RawMessage(`{"file_id":"big"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > MaxResult || !strings.HasSuffix(out, "[truncated]") {
		t.Fatalf("cap: len=%d", len(out))
	}
	if !strings.HasPrefix(out[strings.Index(out, "\n\n")+2:], "é") {
		t.Fatal("bad utf8 prefix")
	}
	if capText(strings.Repeat("a", MaxResult)) != strings.Repeat("a", MaxResult) {
		t.Fatal("exact-size text must not be truncated")
	}
}

func TestTenantIsolation(t *testing.T) {
	svc := googleSvc()
	svc.list["u2"] = []connectors.Connector{{ID: "g2", UserID: "u2", Type: connectors.TypeGitHub, Status: connectors.StatusConnected}}
	ts1, _ := ForUser(context.Background(), svc, "u1")
	ts2, _ := ForUser(context.Background(), svc, "u2")
	if has(ts1, "github_search") || !has(ts1, "gmail_search") || has(ts2, "gmail_search") || !has(ts2, "github_search") {
		t.Fatal("tools leaked across users")
	}
	// A tool built for u1 cannot obtain u2's tokens.
	_, err := find(t, ts1, "gmail_search").Run(context.Background(), "u2", "", json.RawMessage(`{"query":"x"}`))
	if err == nil {
		t.Fatal("expected failure for foreign user")
	}
	// Disconnected/expired connectors yield no tools.
	svc.list["u3"] = []connectors.Connector{{ID: "g3", Type: connectors.TypeGoogle, Status: connectors.StatusExpired}}
	if ts3, _ := ForUser(context.Background(), svc, "u3"); len(ts3) != 0 {
		t.Fatal("expired connector exposed tools")
	}
}

func TestGitHubTools(t *testing.T) {
	var gotAuth, gotBody, gotVer string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotVer = r.Header.Get("Authorization"), r.Header.Get("X-GitHub-Api-Version")
		bb, _ := io.ReadAll(r.Body)
		if len(bb) > 0 {
			gotBody = string(bb)
		}
		switch r.URL.Path {
		case "/search/repositories":
			fmt.Fprint(w, `{"total_count":1,"items":[{"full_name":"o/r","description":"d","stargazers_count":5,"html_url":"https://github.com/o/r"}]}`)
		case "/search/issues":
			fmt.Fprint(w, `{"total_count":1,"items":[{"number":3,"title":"Bug","state":"open","html_url":"https://github.com/o/r/pull/3","pull_request":{}}]}`)
		case "/search/code":
			fmt.Fprint(w, `{"total_count":1,"items":[{"path":"a.go","html_url":"u","repository":{"full_name":"o/r"}}]}`)
		case "/repos/o/r":
			fmt.Fprint(w, `{"full_name":"o/r","description":"desc","language":"Go","default_branch":"main","stargazers_count":2,"open_issues_count":1,"html_url":"https://github.com/o/r"}`)
		case "/repos/o/r/contents/README.md":
			fmt.Fprintf(w, `{"type":"file","encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte("# readme")))
		case "/repos/o/r/contents/src":
			fmt.Fprint(w, `[{"name":"a.go","type":"file"},{"name":"pkg","type":"dir"}]`)
		case "/repos/o/r/issues/3":
			fmt.Fprint(w, `{"title":"Bug","body":"it breaks","state":"open","user":{"login":"bob"},"labels":[{"name":"bug"}]}`)
		case "/repos/o/r/issues/3/comments":
			if r.Method == "POST" {
				fmt.Fprint(w, `{"html_url":"https://github.com/o/r/issues/3#c1"}`)
				return
			}
			fmt.Fprint(w, `[{"body":"me too","user":{"login":"amy"}}]`)
		case "/repos/o/r/issues":
			fmt.Fprint(w, `{"number":9,"html_url":"https://github.com/o/r/issues/9"}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	svc := &fakeSvc{list: map[string][]connectors.Connector{"u1": {{ID: "gh", Type: connectors.TypeGitHub, Status: connectors.StatusConnected}}}}
	ts, _ := ForUserWith(context.Background(), svc, "u1", Options{GitHubBase: srv.URL})
	run := func(n, a string) (string, error) {
		return find(t, ts, n).Run(context.Background(), "u1", "t", json.RawMessage(a))
	}
	for _, c := range []struct{ tool, args, want string }{
		{"github_search", `{"query":"x"}`, "o/r | stars 5"},
		{"github_search", `{"query":"x","kind":"issues"}`, "o/r #3 [pr open] Bug"},
		{"github_search", `{"query":"x","kind":"code"}`, "o/r:a.go"},
		{"github_read", `{"repo":"o/r","kind":"repo"}`, "language: Go"},
		{"github_read", `{"repo":"o/r","kind":"file","path":"README.md"}`, "# readme"},
		{"github_read", `{"repo":"o/r","kind":"file","path":"src"}`, "dir pkg"},
		{"github_read", `{"repo":"o/r","kind":"issue","number":3}`, "me too"},
		{"github_create_issue", `{"repo":"o/r","title":"T","body":"B","labels":["bug"]}`, "Issue #9"},
		{"github_comment", `{"repo":"o/r","number":3,"body":"hi"}`, "Comment posted"},
	} {
		out, err := run(c.tool, c.args)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: %q %v (want %q)", c.tool, out, err, c.want)
		}
	}
	if gotAuth != "Bearer tok-u1-gh" || gotVer == "" || !strings.Contains(gotBody, `"body":"hi"`) {
		t.Fatalf("headers/body: %q %q %q", gotAuth, gotVer, gotBody)
	}
	for _, bad := range []string{`{"repo":"../x","kind":"repo"}`, `{"repo":"o/r","kind":"file","path":"../etc"}`, `{"repo":"o/r","kind":"nope"}`} {
		if _, err := run("github_read", bad); err == nil {
			t.Errorf("expected error for %s", bad)
		}
	}
	if _, err := run("github_read", `{"repo":"o/r","kind":"issue","number":404}`); err == nil || !strings.Contains(err.Error(), "Not Found") {
		t.Errorf("404: %v", err)
	}
	if !find(t, ts, "github_create_issue").SideEffect || !find(t, ts, "github_comment").SideEffect || find(t, ts, "github_read").SideEffect {
		t.Fatal("side-effect flags")
	}
}

// ---- MCP client ----

// fakeMCP is a minimal MCP server. mode: "json", "sse" (streamable, SSE
// responses) or "legacy" (HTTP+SSE).
type fakeMCP struct {
	t       *testing.T
	mode    string
	auth    string
	srv     *httptest.Server
	mu      sync.Mutex
	streams map[string]chan string
	calls   []string
}

func newFakeMCP(t *testing.T, mode, auth string) *fakeMCP {
	f := &fakeMCP{t: t, mode: mode, auth: auth, streams: map[string]chan string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMCP) reply(req rpcMsg) *rpcMsg {
	res := func(v any) *rpcMsg {
		b, _ := json.Marshal(v)
		return &rpcMsg{JSONRPC: "2.0", ID: req.ID, Result: b}
	}
	switch req.Method {
	case "initialize":
		return res(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fake", "version": "1"}})
	case "tools/list":
		var p struct{ Cursor string }
		_ = json.Unmarshal(req.Params, &p)
		if p.Cursor == "" {
			return res(map[string]any{"tools": []map[string]any{
				{"name": "search", "description": "Search things", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}, "annotations": map[string]any{"readOnlyHint": true}},
			}, "nextCursor": "p2"})
		}
		return res(map[string]any{"tools": []map[string]any{{"name": "create", "description": "Create", "inputSchema": map[string]any{"type": "object"}}}})
	case "tools/call":
		var p struct {
			Name      string
			Arguments map[string]any
		}
		_ = json.Unmarshal(req.Params, &p)
		f.mu.Lock()
		f.calls = append(f.calls, p.Name)
		f.mu.Unlock()
		if p.Name == "boom" {
			return res(map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": "it broke"}}})
		}
		return res(map[string]any{"content": []map[string]string{{"type": "text", "text": fmt.Sprintf("%s:%v", p.Name, p.Arguments["q"])}, {"type": "image", "text": ""}}})
	}
	return &rpcMsg{JSONRPC: "2.0", ID: req.ID, Error: &struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{-32601, "no method"}}
}

func (f *fakeMCP) serve(w http.ResponseWriter, r *http.Request) {
	if f.auth != "" && r.Header.Get("Authorization") != f.auth && r.Header.Get("X-Api-Key") != f.auth {
		w.WriteHeader(401)
		return
	}
	if f.mode == "legacy" {
		f.serveLegacy(w, r)
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var req rpcMsg
	_ = json.NewDecoder(r.Body).Decode(&req)
	if len(req.ID) == 0 {
		w.WriteHeader(202)
		return
	}
	resp := f.reply(req)
	if req.Method == "initialize" {
		w.Header().Set("Mcp-Session-Id", "sess-1")
	} else if r.Header.Get("Mcp-Session-Id") != "sess-1" {
		w.WriteHeader(400)
		return
	}
	b, _ := json.Marshal(resp)
	if f.mode == "sse" {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (f *fakeMCP) serveLegacy(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "GET":
		ch := make(chan string, 16)
		f.mu.Lock()
		f.streams["s1"] = ch
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprint(w, "event: endpoint\ndata: /messages?sessionId=s1\n\n")
		fl.Flush()
		for {
			select {
			case m := <-ch:
				fmt.Fprintf(w, "event: message\ndata: %s\n\n", m)
				fl.Flush()
			case <-r.Context().Done():
				return
			}
		}
	case r.Method == "POST" && r.URL.Path == "/messages":
		var req rpcMsg
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(202)
		if len(req.ID) == 0 {
			return
		}
		b, _ := json.Marshal(f.reply(req))
		f.mu.Lock()
		ch := f.streams["s1"]
		f.mu.Unlock()
		ch <- string(b)
	default:
		w.WriteHeader(405)
	}
}

func mcpSvc(f *fakeMCP, auth, header, secret string) *fakeSvc {
	return &fakeSvc{
		list: map[string][]connectors.Connector{"u1": {{ID: "m1", UserID: "u1", Type: connectors.TypeMCP, Label: "My Notion!", Status: connectors.StatusConnected,
			MCPURL: f.srv.URL + "/mcp", MCPAuth: auth, MCPHeader: header}}},
		secrets: map[string]string{"u1/m1": secret},
	}
}

func privateOpts() Options {
	return Options{MCPGuard: &tools.Guard{AllowPrivate: true}}
}

func TestMCPClientModes(t *testing.T) {
	for _, mode := range []string{"json", "sse", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			f := newFakeMCP(t, mode, "Bearer s3cret")
			svc := mcpSvc(f, connectors.AuthBearer, "", "s3cret")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			ts, err := ForUserWith(ctx, svc, "u1", privateOpts())
			if err != nil {
				t.Fatal(err)
			}
			s := find(t, ts, "My_Notion__search")
			cr := find(t, ts, "My_Notion__create")
			if s.SideEffect || !cr.SideEffect {
				t.Fatalf("side effects: search=%v create=%v", s.SideEffect, cr.SideEffect)
			}
			if !strings.Contains(string(s.Params), `"q"`) || !strings.Contains(s.Description, "Search things") {
				t.Fatalf("schema/desc: %s %s", s.Params, s.Description)
			}
			out, err := s.Run(ctx, "u1", "task1", json.RawMessage(`{"q":"hello"}`))
			if err != nil || !strings.Contains(out, "search:hello") || !strings.Contains(out, "[image content omitted]") {
				t.Fatalf("call: %q %v", out, err)
			}
			if len(svc.audits) != 1 || svc.audits[0].tool != "My_Notion__search" || svc.audits[0].task != "task1" {
				t.Fatalf("audit: %+v", svc.audits)
			}
			names, err := ListMCPTools(ctx, svc, "u1", svc.list["u1"][0], privateOpts())
			if err != nil || len(names) != 2 {
				t.Fatalf("ListMCPTools: %v %v", names, err)
			}
		})
	}
}

func TestMCPToolError(t *testing.T) {
	f := newFakeMCP(t, "json", "")
	svc := mcpSvc(f, connectors.AuthNone, "", "")
	e := &env{svc: svc, opt: privateOpts().withDefaults()}
	_, err := e.callMCP(context.Background(), "u1", svc.list["u1"][0], "boom", nil)
	if err == nil || !strings.Contains(err.Error(), "it broke") {
		t.Fatalf("got %v", err)
	}
}

func TestMCPHeaderAuthAndRejection(t *testing.T) {
	f := newFakeMCP(t, "json", "key123")
	svc := mcpSvc(f, connectors.AuthHeader, "X-Api-Key", "key123")
	ts, _ := ForUserWith(context.Background(), svc, "u1", privateOpts())
	if len(ts) != 2 {
		t.Fatalf("header auth: %d tools", len(ts))
	}
	svc = mcpSvc(f, connectors.AuthBearer, "", "wrong")
	if ts, _ := ForUserWith(context.Background(), svc, "u1", privateOpts()); len(ts) != 0 {
		t.Fatal("rejected credentials must yield no tools")
	}
	_, err := ListMCPTools(context.Background(), svc, "u1", svc.list["u1"][0], privateOpts())
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("got %v", err)
	}
}

func TestMCPSSRFBlocked(t *testing.T) {
	f := newFakeMCP(t, "json", "")
	svc := mcpSvc(f, connectors.AuthNone, "", "") // 127.0.0.1 httptest URL
	if ts, _ := ForUser(context.Background(), svc, "u1"); len(ts) != 0 {
		t.Fatal("loopback MCP url must be blocked without SYNUS_ALLOW_PRIVATE_HOSTS")
	}
	svc.list["u1"][0].MCPURL = "http://example.com/mcp"
	if _, err := ListMCPTools(context.Background(), svc, "u1", svc.list["u1"][0], Options{}); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http url must be refused: %v", err)
	}
}

func TestMCPLabelPrefix(t *testing.T) {
	if labelPrefix("  ") != "mcp" || labelPrefix("My Notion!") != "My_Notion" || len(labelPrefix(strings.Repeat("a", 80))) != 24 {
		t.Fatal("labelPrefix")
	}
}

func TestTokens(t *testing.T) {
	tk := NewTokens()
	a, err := tk.IssueNodeToken(context.Background(), "u1", "n1")
	if err != nil || !strings.HasPrefix(a, NodeTokenPrefix) {
		t.Fatal(a, err)
	}
	if id, ok := tk.Lookup(a); !ok || id.UserID != "u1" || id.NodeID != "n1" {
		t.Fatal("lookup")
	}
	b, _ := tk.IssueNodeToken(context.Background(), "u1", "n1")
	if _, ok := tk.Lookup(a); ok {
		t.Fatal("old token must be revoked on rotation")
	}
	if _, ok := tk.Lookup(b); !ok {
		t.Fatal("new token must work")
	}
	if _, ok := tk.Lookup("synmcp_nope"); ok {
		t.Fatal("unknown")
	}
	if _, ok := tk.Lookup(strings.Repeat("x", 200)); ok {
		t.Fatal("oversized")
	}
	tk.Revoke("n1")
	if _, ok := tk.Lookup(b); ok {
		t.Fatal("revoke")
	}
	var nilTk *Tokens
	if _, err := nilTk.IssueNodeToken(context.Background(), "u", "n"); err == nil {
		t.Fatal("nil registry must error")
	}
}
