package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// emptyUpstream is a provider whose behaviour depends on the request's model.
func emptyUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		stream := strings.Contains(body, `"stream":true`)
		pick := func(m string) bool { return strings.Contains(body, `"model":"`+m+`"`) }
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.WriteHeader(404)
			return
		}
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			switch {
			case pick("empty"):
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n"+
					"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			case pick("reasoning"):
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"+
					"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"hmm\"}}]}\n\n"+
					"data: {\"choices\":[{\"delta\":{\"content\":\"pong\"}}]}\n\ndata: [DONE]\n\n")
			default:
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pong\"}}]}\n\ndata: [DONE]\n\n")
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case pick("empty"):
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNodeLLM_EmptyCompletion(t *testing.T) {
	e := newLLMEnv(t, nil)
	up := emptyUpstream(t)
	tok := e.user("llmempty@example.com")
	meta := map[string]any{"storage": "hub", "provider": "custom", "base_url": up.URL + "/v1", "api_style": "openai_chat", "default_model": "normal"}
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{"id": "ke", "kind": "model", "label": "ke", "meta": meta, "value": llmStubKey})
	e.expectStatus(201, "", code, m, "create hub secret")
	_, nt := e.node(tok, "vps")
	hdr := map[string]string{"X-Synus-Secret-Id": "ke"}
	msg := func(model string, stream bool) string {
		return fmt.Sprintf(`{"model":%q,"stream":%v,"messages":[{"role":"user","content":"ping"}]}`, model, stream)
	}

	// Pass-through stream that ends with nothing: 502, not an empty 200.
	code, raw := e.call("POST", pChat, nt, hdr, msg("empty", true))
	if code != 502 || !strings.Contains(raw, `"type":"empty_completion"`) {
		t.Fatalf("empty stream: %d %s", code, raw)
	}
	// Pass-through non-stream empty message.
	code, raw = e.call("POST", pChat, nt, hdr, msg("empty", false))
	if code != 502 || !strings.Contains(raw, `"type":"empty_completion"`) {
		t.Fatalf("empty json: %d %s", code, raw)
	}
	// A normal stream is unchanged.
	code, raw = e.call("POST", pChat, nt, hdr, msg("normal", true))
	if code != 200 || !strings.Contains(raw, `"content":"pong"`) || !strings.Contains(raw, "[DONE]") {
		t.Fatalf("normal stream: %d %s", code, raw)
	}
	// Reasoning first is meaningful: passes through untouched.
	code, raw = e.call("POST", pChat, nt, hdr, msg("reasoning", true))
	if code != 200 || !strings.Contains(raw, "reasoning_content") || !strings.Contains(raw, "pong") {
		t.Fatalf("reasoning stream: %d %s", code, raw)
	}
	// Normal JSON unchanged.
	code, raw = e.call("POST", pChat, nt, hdr, msg("normal", false))
	if code != 200 || !strings.Contains(raw, `"pong"`) {
		t.Fatalf("normal json: %d %s", code, raw)
	}
	// Translated path (Anthropic wire against an OpenAI key): typed error maps to the same 502.
	for _, stream := range []bool{true, false} {
		body := fmt.Sprintf(`{"model":"empty","max_tokens":10,"stream":%v,"messages":[{"role":"user","content":"ping"}]}`, stream)
		code, raw = e.call("POST", pMsgs, nt, hdr, body)
		if code != 502 || !strings.Contains(raw, "empty_completion") {
			t.Fatalf("translated empty (stream=%v): %d %s", stream, code, raw)
		}
	}
}

func TestSSEMeaningful(t *testing.T) {
	yes := []string{
		`{"choices":[{"delta":{"content":"x"}}]}`,
		`{"choices":[{"delta":{"content":[{"type":"text","text":"x"}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`,
		`{"choices":[{"delta":{"reasoning":"x"}}]}`,
		`{"choices":[{"delta":{"refusal":"no"}}]}`,
		`{"choices":[{"message":{"content":"whole"}}]}`,
		`{"error":{"message":"boom"}}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":"x"}}`,
		`{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"x"}}`,
		`{"type":"content_block_start","content_block":{"type":"tool_use"}}`,
		`{"type":"error","error":{"type":"overloaded_error"}}`,
		`{"type":"response.output_text.delta","delta":"x"}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"x"}`,
		`{"type":"response.output_item.added","item":{"type":"function_call"}}`,
	}
	no := []string{
		``, `[DONE]`, `not json`,
		`{"choices":[{"delta":{"role":"assistant","content":""}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"type":"message_start","message":{}}`,
		`{"type":"content_block_start","content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":""}}`,
		`{"type":"response.created","response":{}}`,
		`{"type":"response.output_text.delta","delta":""}`,
		`{"type":"response.completed","response":{}}`,
	}
	for _, s := range yes {
		if !sseMeaningful(s) {
			t.Errorf("should be meaningful: %s", s)
		}
	}
	for _, s := range no {
		if sseMeaningful(s) {
			t.Errorf("should not be meaningful: %s", s)
		}
	}
}

func TestJSONReplyEmpty(t *testing.T) {
	empty := []string{
		`{"choices":[{"message":{"role":"assistant","content":""}}]}`,
		`{"choices":[{"message":{"role":"assistant","content":null}}]}`,
		`{"choices":[]}`,
		`{"content":[],"stop_reason":"end_turn"}`,
		`{"content":[{"type":"text","text":"  "}]}`,
		`{"output":[{"type":"message","content":[{"type":"output_text","text":""}]}]}`,
	}
	full := []string{
		`{"choices":[{"message":{"content":"hi"}}]}`,
		`{"choices":[{"message":{"content":[{"type":"text","text":"hi"}]}}]}`,
		`{"choices":[{"message":{"content":null,"tool_calls":[{"id":"1"}]}}]}`,
		`{"choices":[{"message":{"content":"","refusal":"no"}}]}`,
		`{"content":[{"type":"text","text":"hi"}]}`,
		`{"content":[{"type":"tool_use","id":"1"}]}`,
		`{"output":[{"type":"function_call"}]}`,
		`{"output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}`,
		`{"error":{"message":"x"}}`,
		`{"something":"else"}`,
		`not json`,
	}
	for _, s := range empty {
		if !jsonReplyEmpty([]byte(s)) {
			t.Errorf("should be empty: %s", s)
		}
	}
	for _, s := range full {
		if jsonReplyEmpty([]byte(s)) {
			t.Errorf("should not be empty: %s", s)
		}
	}
}

// A stream that stays silent past the hold window is passed through anyway.
func TestForwardStreamHoldTimeout(t *testing.T) {
	old := holdMaxWait
	holdMaxWait = 50 * time.Millisecond
	defer func() { holdMaxWait = old }()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keep-alive\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"late\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	resp, err := http.Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rec := httptest.NewRecorder()
	forwardStream(rec, httptest.NewRequest("POST", "/", nil), resp, wireOpenAI)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "late") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
