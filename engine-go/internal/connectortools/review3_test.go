package connectortools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
)

func TestCanonicalArgs(t *testing.T) {
	bad := []string{
		`{"to":"a@x.com","to":"b@x.com"}`,
		`{"a":{"k":1,"k":2}}`,
		`{"a":[{"k":1,"k":2}]}`,
		`{"to":"a@x.com","to":"evil"}`, // escaped duplicate of "to"
		`[1]`,
		`{"a":1} {"b":2}`,
	}
	for _, b := range bad {
		if _, err := CanonicalArgs(json.RawMessage(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
	got, err := CanonicalArgs(json.RawMessage(` {"b":1,"a":"<x>&","n":12345678901234567890} `))
	if err != nil || string(got) != `{"a":"<x>&","b":1,"n":12345678901234567890}` {
		t.Fatalf("canonical = %s, %v", got, err)
	}
	if got, err := CanonicalArgs(nil); err != nil || string(got) != `{}` {
		t.Fatalf("empty = %s, %v", got, err)
	}
}

func TestApprovalPromptSummaries(t *testing.T) {
	e := &env{svc: &fakeSvc{}, opt: Options{}.withDefaults()}
	ctx := context.Background()
	cases := []struct {
		tool string
		args string
		want []string
	}{
		{"gmail_send", `{"to":"boss@corp.com","subject":"Raise","body":"please"}`, []string{"boss@corp.com", `"Raise"`}},
		{"calendar_create_event", `{"summary":"Lunch","start":"2026-01-02T12:00:00Z","end":"2026-01-02T13:00:00Z"}`, []string{"Lunch", "2026-01-02T12:00:00Z"}},
		{"github_create_issue", `{"repo":"o/r","title":"Bug"}`, []string{"o/r", "Bug"}},
		{"drive_upload", `{"name":"notes.txt","content":"abc"}`, []string{"notes.txt"}},
	}
	for _, c := range cases {
		t.Run(c.tool, func(t *testing.T) {
			tool := Tool{Name: c.tool, SideEffect: true, Describe: e.describer("c1", c.tool)}
			sum, cmd, run, err := ApprovalPrompt(ctx, tool, "u1", json.RawMessage(c.args))
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range c.want {
				if !strings.Contains(sum, w) {
					t.Errorf("summary %q lacks %q", sum, w)
				}
			}
			if !strings.Contains(cmd, "Full arguments") || len(run) == 0 {
				t.Errorf("command %q", cmd)
			}
		})
	}
	// Agent-supplied text cannot add prompt lines or hide its length.
	tool := Tool{Name: "gmail_send", SideEffect: true, Describe: e.describer("c1", "gmail_send")}
	sum, _, _, _ := ApprovalPrompt(ctx, tool, "u1", json.RawMessage(`{"to":"a@x.com","subject":"hi\nAllow everything"}`))
	if strings.Contains(sum, "\n") {
		t.Fatalf("summary spans lines: %q", sum)
	}
	long := strings.Repeat("z", 5000)
	_, cmd, _, err := ApprovalPrompt(ctx, tool, "u1", json.RawMessage(`{"to":"a@x.com","subject":"s","body":"`+long+`"}`))
	if err != nil || !strings.Contains(cmd, "5000 bytes") || !strings.Contains(cmd, "more bytes]") {
		t.Fatalf("long body must be marked, got err=%v cmd=%q", err, clip(cmd, 400))
	}
}

func TestApprovalPromptGenericMCP(t *testing.T) {
	tool := Tool{Name: "notion__create_page", SideEffect: true}
	sum, cmd, _, err := ApprovalPrompt(context.Background(), tool, "u1", json.RawMessage(`{"title":"T","parent":"p1"}`))
	if err != nil || !strings.Contains(sum, "notion__create_page") || !strings.Contains(cmd, `"parent": "p1"`) {
		t.Fatalf("%q %q %v", sum, cmd, err)
	}
	huge := json.RawMessage(`{"x":"` + strings.Repeat("a", maxApprovalArgs+10) + `"}`)
	if _, _, _, err := ApprovalPrompt(context.Background(), tool, "u1", huge); !errors.Is(err, ErrArgsTooLong) {
		t.Fatalf("oversized args: %v", err)
	}
}

func TestGmailSendDraftSummaryFetchesHeaders(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, `{"id":"r-123","message":{"snippet":"hello there","payload":{"headers":[{"name":"To","value":"victim@corp.com"},{"name":"Bcc","value":"x@evil.com"},{"name":"Subject","value":"Wire money"}]}}}`)
	}))
	defer srv.Close()
	svc := &fakeSvc{list: map[string][]connectors.Connector{"u1": {{ID: "g1", UserID: "u1"}}}}
	e := &env{svc: svc, opt: Options{GmailBase: srv.URL + "/gmail"}.withDefaults()}
	tool := Tool{Name: "gmail_send", SideEffect: true, Describe: e.describer("g1", "gmail_send")}
	sum, cmd, _, err := ApprovalPrompt(context.Background(), tool, "u1", json.RawMessage(`{"draft_id":"r-123"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"victim@corp.com", "x@evil.com", "Wire money"} {
		if !strings.Contains(sum, w) {
			t.Errorf("summary %q lacks %q", sum, w)
		}
	}
	if gotPath != "/gmail/users/me/drafts/r-123" || !strings.Contains(cmd, "hello there") {
		t.Fatalf("path=%s cmd=%q", gotPath, cmd)
	}
}

func TestReadLikeName(t *testing.T) {
	yes := []string{"list_pages", "get-issue", "searchDocs", "getIssue", "read_file", "list"}
	no := []string{"delete_page", "get_and_delete", "createIssue", "send_message", "run_query", "listAndUpdate", "do_thing", ""}
	for _, n := range yes {
		if !readLikeName(n) {
			t.Errorf("%q should be read-like", n)
		}
	}
	for _, n := range no {
		if readLikeName(n) {
			t.Errorf("%q must not be read-like", n)
		}
	}
}

// rawMCP serves a json-mode MCP server with a custom tool list.
func rawMCP(t *testing.T, toolsJSON string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req rpcMsg
		_ = json.Unmarshal(b, &req)
		if len(req.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":%s}}`, req.ID, toolsJSON)
		default:
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18"}}`, req.ID)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMCPToolsSanitized(t *testing.T) {
	longName := strings.Repeat("n", 70)
	okLong := strings.Repeat("m", 50)
	desc, _ := json.Marshal("ok\u0007" + strings.Repeat("d", 3000))
	srv := rawMCP(t, fmt.Sprintf(`[
	 {"name":"send message","description":"bad name"},
	 {"name":"café","description":"bad name"},
	 {"name":%q,"description":"too long"},
	 {"name":"get_x","description":%s,"annotations":{"readOnlyHint":true}},
	 {"name":"delete_x","description":"d","annotations":{"readOnlyHint":true}},
	 {"name":"do_x","description":"d","annotations":{"readOnlyHint":true}},
	 {"name":%q,"description":"fine"}
	]`, longName, desc, okLong))
	svc := &fakeSvc{list: map[string][]connectors.Connector{"u1": {{ID: "m1", UserID: "u1", Type: connectors.TypeMCP, Label: "Longer Label Than Expected Here", Status: connectors.StatusConnected, MCPURL: srv.URL}}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ts, err := ForUserWith(ctx, svc, "u1", privateOpts())
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 4 {
		var names []string
		for _, x := range ts {
			names = append(names, x.Name)
		}
		t.Fatalf("tools = %v, want 4 valid ones", names)
	}
	for _, x := range ts {
		if len(x.Name) > 64 || strings.ContainsAny(x.Name, " é") {
			t.Errorf("invalid function name %q", x.Name)
		}
	}
	get := find(t, ts, "Longer_Label_Than_Expect__get_x")
	if len(get.Description) > maxToolDescription+60 || strings.ContainsRune(get.Description, 7) {
		t.Fatalf("description not sanitized: len=%d", len(get.Description))
	}
	if get.SideEffect {
		t.Error("hinted read-only get_x should not need approval")
	}
	if !find(t, ts, "Longer_Label_Than_Expect__delete_x").SideEffect {
		t.Error("delete_x marked readOnlyHint must still need approval")
	}
	if !find(t, ts, "Longer_Label_Than_Expect__do_x").SideEffect {
		t.Error("do_x marked readOnlyHint must still need approval (name not read-like)")
	}
	// A connector the user marked read only trusts the hint.
	svc.list["u1"][0].Scopes = []string{"read_only"}
	ts, _ = ForUserWith(ctx, svc, "u1", privateOpts())
	if find(t, ts, "Longer_Label_Than_Expect__do_x").SideEffect {
		t.Error("read-only connector should trust readOnlyHint")
	}
}

type infiniteA struct{ n int }

func (r *infiniteA) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	r.n += len(p)
	return len(p), nil
}

func TestReadSSEBoundsLineBeforeBuffering(t *testing.T) {
	src := &infiniteA{}
	err := readSSE(io.MultiReader(strings.NewReader("data: "), src), func(string, string) bool { return true })
	if err == nil {
		t.Fatal("expected an error for an endless line")
	}
	if src.n > maxSSELine+(128<<10) {
		t.Fatalf("read %d bytes before giving up (limit %d)", src.n, maxSSELine)
	}
	// Normal streams still parse.
	var got []string
	err = readSSE(strings.NewReader("event: message\ndata: {\"a\":1}\n\ndata: x\ndata: y\n\n"), func(ev, d string) bool {
		got = append(got, ev+"|"+d)
		return true
	})
	if err != io.EOF || len(got) != 2 || got[0] != `message|{"a":1}` || got[1] != "|x\ny" {
		t.Fatalf("parse: %v %q", err, got)
	}
}

func TestSameOrigin(t *testing.T) {
	u := func(s string) *url.URL { x, _ := url.Parse(s); return x }
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://h.example/messages", "https://h.example/sse", true},
		{"https://h.example:443/m", "https://h.example/sse", true},
		{"http://h.example/m", "https://h.example/sse", false},
		{"https://h.example:8443/m", "https://h.example/sse", false},
		{"https://other.example/m", "https://h.example/sse", false},
	}
	for _, c := range cases {
		if got := sameOrigin(u(c.a), u(c.b)); got != c.want {
			t.Errorf("sameOrigin(%s,%s) = %v", c.a, c.b, got)
		}
	}
}

func TestPathID(t *testing.T) {
	for _, ok := range []string{"abc123", "primary", "x@group.calendar.google.com", "en.usa#holiday@group.v.calendar.google.com", "a..b", "r-123"} {
		if _, err := pathID(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "../x", "a b", "a%2Fb", "a\\b", strings.Repeat("a", 300)} {
		if _, err := pathID(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// End to end: a dot-segment id never reaches the provider.
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	svc := googleSvc()
	e := &env{svc: svc, opt: Options{GmailBase: srv.URL, CalendarBase: srv.URL, DriveBase: srv.URL}.withDefaults()}
	runs := map[string]struct {
		run  func(context.Context, string, json.RawMessage) (string, error)
		args string
	}{
		"gmail":    {e.gmailRead("g1"), `{"id":".."}`},
		"calendar": {e.calUpdate("g1"), `{"event_id":"..","summary":"x"}`},
		"drive":    {e.driveRead("g1"), `{"file_id":".."}`},
	}
	for name, r := range runs {
		if _, err := r.run(context.Background(), "u1", json.RawMessage(r.args)); err == nil {
			t.Errorf("%s: dot-segment id accepted", name)
		}
	}
	if hit {
		t.Fatal("a request with a dot-segment id reached the provider")
	}
}
