package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func setLimit(t *testing.T, p *int, v int) {
	t.Helper()
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

func userMsg() Request {
	return Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}}
}

// Finding: readSSE had no bound on line length, event size or reply size.
func TestSSELimits(t *testing.T) {
	// One endless line without a newline.
	err := readSSE(strings.NewReader("data: "+strings.Repeat("a", 3<<20)), func(sseEvent) error { return nil })
	if !errors.Is(err, errStreamTooLarge) {
		t.Fatalf("long line: %v", err)
	}
	// Many data lines without a blank line: the event grows past the cap.
	setLimit(t, &maxSSEEvent, 1000)
	err = readSSE(strings.NewReader(strings.Repeat("data: 0123456789\n", 200)), func(sseEvent) error { return nil })
	if !errors.Is(err, errStreamTooLarge) {
		t.Fatalf("big event: %v", err)
	}
	// Normal events still pass, including a line longer than the read buffer.
	big := strings.Repeat("b", 100<<10)
	setLimit(t, &maxSSEEvent, 2<<20)
	var got []string
	err = readSSE(strings.NewReader("event: x\ndata: "+big+"\n\ndata: y\n\n"), func(e sseEvent) error {
		got = append(got, e.Data)
		return nil
	})
	if err != nil || len(got) != 2 || got[0] != big || got[1] != "y" {
		t.Fatalf("normal events: %v %d", err, len(got))
	}
}

func TestStreamBudgetCapsReplyAndToolCalls(t *testing.T) {
	setLimit(t, &maxStreamBytes, 50)
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev []string
		for i := 0; i < 20; i++ {
			ev = append(ev, `data: {"choices":[{"delta":{"content":"0123456789"}}]}`+"\n\n")
		}
		sse(w, append(ev, "data: [DONE]\n\n")...)
	}))
	_, _, _, _, err := collect(c, userMsg())
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("text budget: %v", err)
	}
	var le *Error
	if !errors.As(err, &le) {
		t.Fatalf("not an *Error: %T", err)
	}

	setLimit(t, &maxStreamBytes, 8<<20)
	setLimit(t, &maxToolCalls, 3)
	c = newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev []string
		for i := 0; i < 10; i++ {
			ev = append(ev, fmt.Sprintf(`data: {"choices":[{"delta":{"tool_calls":[{"index":%d,"id":"c%d","function":{"name":"f","arguments":"{}"}}]}}]}`+"\n\n", i*1000, i))
		}
		sse(w, append(ev, "data: [DONE]\n\n")...)
	}))
	if _, _, _, _, err := collect(c, userMsg()); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("tool call cap: %v", err)
	}
}

// Finding: redirects were followed with x-api-key and extra headers.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&leaked, 1)
	}))
	defer target.Close()
	for _, style := range []string{StyleAnthropic, StyleOpenAIChat} {
		c := newTestClient(t, style, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/steal", http.StatusTemporaryRedirect)
		}))
		_, _, _, _, err := collect(c, userMsg())
		var le *Error
		if !errors.As(err, &le) || le.Status != http.StatusTemporaryRedirect || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("%s: err %v", style, err)
		}
		if _, err := c.ListModels(context.Background()); err == nil {
			t.Fatalf("%s: list followed redirect", style)
		}
	}
	if n := atomic.LoadInt32(&leaked); n != 0 {
		t.Fatalf("redirect target received %d requests", n)
	}
}

// Finding: the SSRF guard missed special ranges and an env proxy bypassed it.
func TestPrivateIPRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "0.0.0.0", "0.1.2.3",
		"100.64.0.1", "100.100.100.200", "100.127.255.254", "192.0.0.10", "198.18.0.1", "198.19.255.1",
		"240.0.0.1", "255.255.255.255", "::1", "::", "fc00::1", "fe80::1", "::ffff:127.0.0.1",
		"::127.0.0.1", "64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b:1::1", "2002:7f00:1::", "2002:a9fe:a9fe::",
		"2001::1", "2001:db8::1", "100::1",
	}
	for _, s := range blocked {
		if !privateIP(net.ParseIP(s)) {
			t.Errorf("%s not blocked", s)
		}
		if err := guardControl("tcp", net.JoinHostPort(s, "443"), nil); err == nil {
			t.Errorf("%s: dial guard allowed it", s)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "100.128.0.1", "2606:4700:4700::1111", "64:ff9b::808:808", "2002:808:808::"}
	for _, s := range allowed {
		if privateIP(net.ParseIP(s)) {
			t.Errorf("%s wrongly blocked", s)
		}
	}
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	for _, u := range []string{"https://100.100.100.200/v1", "https://0.0.0.0/v1", "https://[64:ff9b::a9fe:a9fe]/v1"} {
		if _, err := ValidateBaseURL(u); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
}

func TestGuardedClientIgnoresProxyAndIsShared(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	a, b := guardedHTTPClient(), guardedHTTPClient()
	if a != b || a.Transport != b.Transport {
		t.Fatal("a new client/transport per call: connections are never reused")
	}
	tr := a.Transport.(*http.Transport)
	if tr.Proxy != nil {
		t.Fatal("guarded transport uses an environment proxy")
	}
	if a.CheckRedirect == nil {
		t.Fatal("redirects are followed")
	}
	c1, _ := New(Config{Provider: "openai", APIKey: "k"})
	c2, _ := New(Config{Provider: "anthropic", APIKey: "k2"})
	if c1.(*openAIChat).hc != c2.(*anthropicMessages).hc {
		t.Fatal("clients do not share the transport")
	}
}

// Finding: truncated streams were accepted as complete.
func TestTruncatedStreamsAreErrors(t *testing.T) {
	cases := map[string][]string{
		StyleOpenAIChat:      {`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"f","arguments":"{\"a\":"}}]}}]}` + "\n\n"},
		StyleOpenAIResponses: {`data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n"},
		StyleAnthropic: {
			"event: content_block_start\ndata: " + `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"f"}}` + "\n\n",
			"event: content_block_delta\ndata: " + `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":"}}` + "\n\n",
		},
	}
	for style, evs := range cases {
		c := newTestClient(t, style, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sse(w, evs...) }))
		_, _, _, deltas, err := collect(c, userMsg())
		if err == nil || !strings.Contains(err.Error(), "ended early") {
			t.Errorf("%s: err %v", style, err)
		}
		for _, d := range deltas {
			if d.Done {
				t.Errorf("%s: Done emitted for a truncated stream", style)
			}
		}
	}
	// finish_reason without [DONE] is a complete OpenAI chat stream.
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
	}))
	if m, _, _, _, err := collect(c, userMsg()); err != nil || m.Content != "ok" {
		t.Fatalf("finish_reason stream: %v %q", err, m.Content)
	}
}

func TestInvalidToolArgsBecomeEmptyObjectWithError(t *testing.T) {
	c := newTestClient(t, StyleAnthropic, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			"event: content_block_start\ndata: "+`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"f"}}`+"\n\n",
			"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\": tru"}}`+"\n\n",
			"event: content_block_start\ndata: "+`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t2","name":"g"}}`+"\n\n",
			"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"[1,2]"}}`+"\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	msg, _, _, _, err := collect(c, userMsg())
	if err != nil || len(msg.ToolCalls) != 2 {
		t.Fatalf("%v %+v", err, msg)
	}
	for _, tc := range msg.ToolCalls {
		if string(tc.Arguments) != "{}" || tc.ArgsError == "" {
			t.Fatalf("invalid args not replaced: %+v", tc)
		}
	}
	// The next request with a bad stored call still encodes, for every style.
	hist := Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "t", Name: "f", Arguments: json.RawMessage(`{"a":`)}}},
		{Role: "tool", ToolCallID: "t", Content: "err"}}}
	an := &anthropicMessages{&base_{}}
	if b, err := an.buildBody(hist); err != nil || !strings.Contains(string(b), `"input":{}`) {
		t.Fatalf("anthropic body: %v %s", err, b)
	}
	if _, err := (&openAIChat{&base_{}}).buildBody(hist); err != nil {
		t.Fatal(err)
	}
	if _, err := (&openAIResponses{&base_{}}).buildBody(hist); err != nil {
		t.Fatal(err)
	}
}

// Finding: tool-call deltas without "index" were merged by array position.
func TestOpenAIChat_ToolCallsWithoutIndex(t *testing.T) {
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`data: {"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"f","arguments":"{\"x\":"}}]}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"1}"}}]}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"id":"b","function":{"name":"g","arguments":"{\"y\":2}"}}]}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"id":"c","function":{"name":"h","arguments":"{}"}},{"id":"d","function":{"name":"k","arguments":"{}"}}]}}]}`+"\n\n",
			"data: [DONE]\n\n")
	}))
	msg, _, _, _, err := collect(c, userMsg())
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ id, name, args string }{{"a", "f", `{"x":1}`}, {"b", "g", `{"y":2}`}, {"c", "h", "{}"}, {"d", "k", "{}"}}
	if len(msg.ToolCalls) != len(want) {
		t.Fatalf("got %+v", msg.ToolCalls)
	}
	for i, w := range want {
		tc := msg.ToolCalls[i]
		if tc.ID != w.id || tc.Name != w.name || string(tc.Arguments) != w.args || tc.ArgsError != "" {
			t.Errorf("call %d: %+v want %+v", i, tc, w)
		}
	}
}

// Finding: ListModels retried a failing provider up to maxAttempts times.
func TestListModelsSingleAttempt(t *testing.T) {
	var n int32
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(503)
	}))
	if _, err := c.ListModels(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	if n != 1 {
		t.Fatalf("attempts %d", n)
	}
}

func TestCredentialHeader(t *testing.T) {
	for _, h := range []string{"Authorization", "x-api-key", "api-key", "x-goog-api-key", "Ocp-Apim-Subscription-Key",
		"cf-aig-authorization", "Proxy-Authorization", "X-Auth-Token", "Cookie", "helicone-auth", "x-client-secret"} {
		if !CredentialHeader(h) {
			t.Errorf("%s not treated as a credential", h)
		}
	}
	for _, h := range []string{"X-Title", "HTTP-Referer", "anthropic-beta", "OpenAI-Organization", "OpenAI-Project"} {
		if CredentialHeader(h) {
			t.Errorf("%s wrongly treated as a credential", h)
		}
	}
}
