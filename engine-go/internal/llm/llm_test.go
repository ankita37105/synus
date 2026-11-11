package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "sk-test-SECRETKEY123456"

func newTestClient(t *testing.T, style string, h http.Handler) Client {
	t.Helper()
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	retryBase = time.Millisecond
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	c, err := New(Config{Provider: "custom", APIStyle: style, BaseURL: ts.URL + "/v1", APIKey: testKey,
		ExtraHeaders: map[string]string{"X-Title": "synus"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	for _, e := range events {
		fmt.Fprint(w, e)
		fl.Flush()
	}
}

func readBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	b, _ := io.ReadAll(r.Body)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("bad request body: %v", err)
	}
	return m
}

var weatherTool = Tool{Name: "get_weather", Description: "weather", Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`)}

func collect(c Client, req Request) (Message, Usage, string, []Delta, error) {
	var deltas []Delta
	var text strings.Builder
	m, u, err := c.Stream(context.Background(), req, func(d Delta) error {
		deltas = append(deltas, d)
		text.WriteString(d.Text)
		return nil
	})
	return m, u, text.String(), deltas, err
}

func TestOpenAIChat_TextAndToolCalls(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("X-Title") != "synus" {
			t.Errorf("bad request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		body = readBody(t, r)
		sse(w,
			`data: {"choices":[{"delta":{"role":"assistant","content":"Hel"}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"content":"lo"}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"get_weather","arguments":""}}]}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"ci"}}]}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ty\":\"Paris\"}"}}]}}]}`+"\n\n",
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"get_weather","arguments":"{}"}}]}}]}`+"\n\n",
			`data: {"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`+"\n\n",
			"data: [DONE]\n\n")
	}))
	temp := 0.2
	msg, usage, text, deltas, err := collect(c, Request{Model: "m", MaxTokens: 100, Temperature: &temp, Tools: []Tool{weatherTool},
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "c0", Name: "get_weather", Arguments: json.RawMessage(`{"city":"X"}`)}}},
			{Role: "tool", ToolCallID: "c0", Content: "sunny"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello" || msg.Content != "Hello" || msg.Role != "assistant" {
		t.Fatalf("text %q msg %+v", text, msg)
	}
	if len(msg.ToolCalls) != 2 || msg.ToolCalls[0].ID != "call_1" || string(msg.ToolCalls[0].Arguments) != `{"city":"Paris"}` || string(msg.ToolCalls[1].Arguments) != `{}` {
		t.Fatalf("tool calls %+v", msg.ToolCalls)
	}
	if usage != (Usage{11, 7}) {
		t.Fatalf("usage %+v", usage)
	}
	last := deltas[len(deltas)-1]
	if !last.Done || len(last.ToolCalls) != 2 || last.Usage == nil || last.Usage.InputTokens != 11 {
		t.Fatalf("final delta %+v", last)
	}
	if body["stream"] != true || body["model"] != "m" || body["max_tokens"] != float64(100) {
		t.Fatalf("body %v", body)
	}
	msgs := body["messages"].([]any)
	asst := msgs[2].(map[string]any)
	tc := asst["tool_calls"].([]any)[0].(map[string]any)
	if asst["content"] != nil || tc["function"].(map[string]any)["arguments"] != `{"city":"X"}` {
		t.Fatalf("assistant msg %v", asst)
	}
	if tm := msgs[3].(map[string]any); tm["role"] != "tool" || tm["tool_call_id"] != "c0" {
		t.Fatalf("tool msg %v", tm)
	}
	if len(body["tools"].([]any)) != 1 {
		t.Fatalf("tools %v", body["tools"])
	}
}

func TestOpenAIChat_ListModels(t *testing.T) {
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"b"},{"id":"models/a"},{"id":"b"}]}`)
	}))
	got, err := c.ListModels(context.Background())
	if err != nil || len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestOpenAIResponses_TextAndFunctionCalls(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleOpenAIResponses, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path %s", r.URL.Path)
		}
		body = readBody(t, r)
		sse(w,
			"event: response.output_text.delta\ndata: "+`{"type":"response.output_text.delta","delta":"Hi "}`+"\n\n",
			"event: response.output_text.delta\ndata: "+`{"type":"response.output_text.delta","delta":"there"}`+"\n\n",
			`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_9","name":"get_weather"}}`+"\n\n",
			`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"{\"city\":"}`+"\n\n",
			`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"\"Oslo\"}"}`+"\n\n",
			`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_9","name":"get_weather","arguments":"{\"city\":\"Oslo\"}"}}`+"\n\n",
			`data: {"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":3}}}`+"\n\n")
	}))
	msg, usage, text, _, err := collect(c, Request{Model: "m", Tools: []Tool{weatherTool}, Messages: []Message{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "calling", ToolCalls: []ToolCall{{ID: "c1", Name: "get_weather", Arguments: json.RawMessage(`{}`)}}},
		{Role: "tool", ToolCallID: "c1", Content: "rain"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hi there" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_9" || string(msg.ToolCalls[0].Arguments) != `{"city":"Oslo"}` {
		t.Fatalf("%q %+v", text, msg)
	}
	if usage != (Usage{5, 3}) {
		t.Fatalf("usage %+v", usage)
	}
	if body["instructions"] != "be brief" || body["stream"] != true {
		t.Fatalf("body %v", body)
	}
	in := body["input"].([]any)
	if len(in) != 4 || in[2].(map[string]any)["type"] != "function_call" || in[3].(map[string]any)["type"] != "function_call_output" ||
		in[3].(map[string]any)["call_id"] != "c1" {
		t.Fatalf("input %v", in)
	}
	if tl := body["tools"].([]any)[0].(map[string]any); tl["name"] != "get_weather" || tl["type"] != "function" {
		t.Fatalf("tools %v", tl)
	}
}

func TestOpenAIResponses_FailedEvent(t *testing.T) {
	c := newTestClient(t, StyleOpenAIResponses, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"type":"response.failed","response":{"error":{"message":"boom"}}}`+"\n\n")
	}))
	_, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
}

func TestAnthropic_TextAndToolUse(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleAnthropic, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != testKey || r.Header.Get("anthropic-version") == "" || r.Header.Get("Authorization") != "" {
			t.Errorf("bad headers %v", r.Header)
		}
		body = readBody(t, r)
		sse(w,
			"event: message_start\ndata: "+`{"type":"message_start","message":{"usage":{"input_tokens":20,"output_tokens":1}}}`+"\n\n",
			"event: content_block_start\ndata: "+`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n",
			"event: ping\ndata: {\"type\":\"ping\"}\n\n",
			"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me "}}`+"\n\n",
			"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"check."}}`+"\n\n",
			"event: content_block_start\ndata: "+`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}`+"\n\n",
			"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\""}}`+"\n\n",
			"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":": \"Rome\"}"}}`+"\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n",
			"event: message_delta\ndata: "+`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":15}}`+"\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	msg, usage, text, _, err := collect(c, Request{Model: "claude", Tools: []Tool{weatherTool}, Messages: []Message{
		{Role: "system", Content: "sys prompt"},
		{Role: "user", Content: "weather?"},
		{Role: "assistant", Content: "ok", ToolCalls: []ToolCall{{ID: "t0", Name: "get_weather", Arguments: json.RawMessage(`{"city":"X"}`)}, {ID: "t1", Name: "get_weather", Arguments: json.RawMessage(`{"city":"Y"}`)}}},
		{Role: "tool", ToolCallID: "t0", Content: "r0"},
		{Role: "tool", ToolCallID: "t1", Content: "r1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if text != "Let me check." || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "toolu_1" || string(msg.ToolCalls[0].Arguments) != `{"city": "Rome"}` {
		t.Fatalf("%q %+v", text, msg)
	}
	if usage != (Usage{20, 15}) {
		t.Fatalf("usage %+v", usage)
	}
	if body["system"] != "sys prompt" || body["max_tokens"] != float64(4096) {
		t.Fatalf("body %v", body)
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("want user/assistant/user, got %d: %v", len(msgs), msgs)
	}
	a := msgs[1].(map[string]any)["content"].([]any)
	if len(a) != 3 || a[1].(map[string]any)["type"] != "tool_use" || a[1].(map[string]any)["input"].(map[string]any)["city"] != "X" {
		t.Fatalf("assistant blocks %v", a)
	}
	u := msgs[2].(map[string]any)["content"].([]any)
	if len(u) != 2 || u[0].(map[string]any)["type"] != "tool_result" || u[1].(map[string]any)["tool_use_id"] != "t1" {
		t.Fatalf("tool results %v", u)
	}
	if tl := body["tools"].([]any)[0].(map[string]any); tl["input_schema"] == nil {
		t.Fatalf("tools %v", tl)
	}
}

func TestAnthropic_ErrorEventAndListModels(t *testing.T) {
	c := newTestClient(t, StyleAnthropic, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			fmt.Fprint(w, `{"data":[{"id":"claude-x"}]}`)
			return
		}
		sse(w, "event: error\ndata: "+`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`+"\n\n")
	}))
	if m, err := c.ListModels(context.Background()); err != nil || len(m) != 1 {
		t.Fatalf("%v %v", m, err)
	}
	_, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil || !strings.Contains(err.Error(), "Overloaded") {
		t.Fatalf("err %v", err)
	}
}

func TestRetriesOn429And5xxThenSucceeds(t *testing.T) {
	var n int32
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch atomic.AddInt32(&n, 1) {
		case 1:
			w.WriteHeader(429)
		case 2:
			w.WriteHeader(503)
		default:
			sse(w, `data: {"choices":[{"delta":{"content":"ok"}}]}`+"\n\n", "data: [DONE]\n\n")
		}
	}))
	m, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err != nil || m.Content != "ok" || n != 3 {
		t.Fatalf("err=%v content=%q attempts=%d", err, m.Content, n)
	}
}

func TestNoRetryOn4xxAndKeyRedacted(t *testing.T) {
	var n int32
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(401)
		fmt.Fprintf(w, `{"error":{"message":"Incorrect API key provided: %s. Also sk-other-ABCDEFGH12345"}}`, testKey)
	}))
	_, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil || n != 1 {
		t.Fatalf("err=%v attempts=%d", err, n)
	}
	if strings.Contains(err.Error(), "SECRETKEY") || strings.Contains(err.Error(), "ABCDEFGH") || !strings.Contains(err.Error(), "401") {
		t.Fatalf("unredacted or unreadable: %v", err)
	}
	var le *Error
	if !errors.As(err, &le) || le.Status != 401 {
		t.Fatalf("not an *Error: %v", err)
	}
}

func TestGivesUpAfterRetries(t *testing.T) {
	var n int32
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(500)
	}))
	_, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil || int(n) != maxAttempts {
		t.Fatalf("err=%v attempts=%d", err, n)
	}
}

func TestCallbackErrorAbortsAndIsReturnedAsIs(t *testing.T) {
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"choices":[{"delta":{"content":"a"}}]}`+"\n\n", `data: {"choices":[{"delta":{"content":"b"}}]}`+"\n\n")
	}))
	stop := errors.New("stop now")
	_, _, err := c.Stream(context.Background(), Request{Model: "m"}, func(Delta) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("err %v", err)
	}
}

func TestContextCancel(t *testing.T) {
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _, err := c.Stream(ctx, Request{Model: "m"}, func(Delta) error { return nil })
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestValidateBaseURL(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	bad := []string{
		"http://api.example.com/v1", "ftp://x/y", "https://user:pw@api.example.com/v1", "https://api.example.com/v1?key=1",
		"https://api.example.com/v1#frag", "", "not a url", "https://localhost/v1", "https://127.0.0.1/v1", "https://10.1.2.3/v1",
		"https://169.254.169.254/latest", "https://[::1]/v1",
	}
	for _, u := range bad {
		if _, err := ValidateBaseURL(u); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if got, err := ValidateBaseURL("https://api.example.com/v1/"); err != nil || got != "https://api.example.com/v1" {
		t.Errorf("good url: %q %v", got, err)
	}
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	if _, err := ValidateBaseURL("http://127.0.0.1:11434/v1"); err != nil {
		t.Errorf("private allowed: %v", err)
	}
	if _, err := ValidateBaseURL("http://127.0.0.1/v1?x=1"); err == nil {
		t.Error("query accepted")
	}
}

func TestNewDefaults(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	cases := []struct {
		cfg   Config
		style string
		err   bool
	}{
		{Config{Provider: "openai", APIKey: "k"}, StyleOpenAIChat, false},
		{Config{Provider: "anthropic", APIKey: "k"}, StyleAnthropic, false},
		{Config{Provider: "openrouter", APIKey: "k"}, StyleOpenAIChat, false},
		{Config{Provider: "openai", APIStyle: StyleOpenAIResponses}, StyleOpenAIResponses, false},
		{Config{Provider: "custom", APIStyle: StyleOpenAIChat}, "", true},                              // no base_url
		{Config{Provider: "custom", BaseURL: "https://x.example.com/v1"}, "", true},                    // no style
		{Config{Provider: "custom", APIStyle: "weird", BaseURL: "https://x.example.com/v1"}, "", true}, // bad style
		{Config{Provider: "nope"}, "", true},
		{Config{Provider: "openai", BaseURL: "http://evil.example.com"}, "", true},
		{Config{Provider: "openai", ExtraHeaders: map[string]string{"Bad Header": "x"}}, "", true},
	}
	for i, c := range cases {
		cl, err := New(c.cfg)
		if (err != nil) != c.err {
			t.Errorf("case %d: err=%v", i, err)
			continue
		}
		if err == nil {
			var got string
			switch cl.(type) {
			case *openAIChat:
				got = StyleOpenAIChat
			case *openAIResponses:
				got = StyleOpenAIResponses
			case *anthropicMessages:
				got = StyleAnthropic
			}
			if got != c.style {
				t.Errorf("case %d: style %s want %s", i, got, c.style)
			}
		}
	}
}
