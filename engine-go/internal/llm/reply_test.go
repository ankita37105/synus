package llm

import (
	"net/http"
	"strings"
	"testing"
)

func sseData(events ...string) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = "data: " + e + "\n\n"
	}
	return out
}

func serve(style string, events ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, events...)
	})
}

func TestChatReplyShapes(t *testing.T) {
	cases := []struct {
		name     string
		events   []string
		wantText string
		wantKind ErrKind
		wantThk  string
		wantIn   int
		wantOut  int
	}{
		{name: "array content", events: sseData(
			`{"choices":[{"delta":{"content":[{"type":"text","text":"Hel"},{"type":"text","text":"lo"}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"), wantText: "Hello"},
		{name: "float usage and string index", events: sseData(
			`{"choices":[{"delta":{"content":"ok"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":11.0,"completion_tokens":"7"}}`, "[DONE]"),
			wantText: "ok", wantIn: 11, wantOut: 7},
		{name: "reasoning then answer", events: sseData(
			`{"choices":[{"delta":{"reasoning_content":"think "}}]}`,
			`{"choices":[{"delta":{"reasoning":"more"}}]}`,
			`{"choices":[{"delta":{"content":"answer"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"), wantText: "answer", wantThk: "think more"},
		{name: "reasoning_details", events: sseData(
			`{"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","text":"hmm"}],"content":"fine"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"), wantText: "fine", wantThk: "hmm"},
		{name: "reasoning only then length", events: sseData(
			`{"choices":[{"delta":{"reasoning_content":"thinking forever"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}]}`, "[DONE]"), wantKind: KindTruncatedReasoning},
		{name: "refusal", events: sseData(
			`{"choices":[{"delta":{"refusal":"I cannot help with that"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"), wantKind: KindRefused},
		{name: "content_filter", events: sseData(
			`{"choices":[{"delta":{},"finish_reason":"content_filter"}]}`, "[DONE]"), wantKind: KindFiltered},
		{name: "finish error", events: sseData(
			`{"choices":[{"delta":{},"finish_reason":"error"}]}`, "[DONE]"), wantKind: KindFiltered},
		{name: "empty done", events: sseData("[DONE]"), wantKind: KindEmpty},
		{name: "empty stop", events: sseData(
			`{"choices":[{"delta":{"role":"assistant","content":""},"finish_reason":"stop"}]}`, "[DONE]"), wantKind: KindEmpty},
		{name: "whitespace only", events: sseData(
			`{"choices":[{"delta":{"content":"  \n"},"finish_reason":"stop"}]}`, "[DONE]"), wantKind: KindEmpty},
		{name: "message shaped chunk", events: sseData(
			`{"choices":[{"message":{"role":"assistant","content":"whole reply"},"finish_reason":"stop"}]}`, "[DONE]"), wantText: "whole reply"},
		{name: "message after delta not doubled", events: sseData(
			`{"choices":[{"delta":{"content":"abc"}}]}`,
			`{"choices":[{"message":{"content":"abc"},"finish_reason":"stop"}]}`, "[DONE]"), wantText: "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, StyleOpenAIChat, serve(StyleOpenAIChat, tc.events...))
			m, u, _, deltas, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
			if tc.wantKind != KindNone {
				if KindOf(err) != tc.wantKind {
					t.Fatalf("kind = %v (err %v), want %v", KindOf(err), err, tc.wantKind)
				}
				if !IsRetryable(err) == (tc.wantKind != KindRefused) {
					t.Errorf("IsRetryable = %v for %v", IsRetryable(err), tc.wantKind)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if m.Content != tc.wantText {
				t.Errorf("content = %q, want %q", m.Content, tc.wantText)
			}
			if m.Reasoning != tc.wantThk {
				t.Errorf("reasoning = %q, want %q", m.Reasoning, tc.wantThk)
			}
			if tc.wantThk != "" {
				var got strings.Builder
				for _, d := range deltas {
					got.WriteString(d.Thinking)
				}
				if got.String() != tc.wantThk {
					t.Errorf("thinking deltas = %q", got.String())
				}
			}
			if u.InputTokens != tc.wantIn || u.OutputTokens != tc.wantOut {
				t.Errorf("usage = %+v", u)
			}
		})
	}
}

func TestChatNeverSendsEmptyAssistant(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = readBody(t, r)
		sse(w, sseData(`{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`, "[DONE]")...)
	}))
	_, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{
		{Role: "user", Content: "a"}, {Role: "assistant", Content: "  "}, {Role: "user", Content: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range body["messages"].([]any) {
		if m.(map[string]any)["role"] == "assistant" {
			t.Errorf("empty assistant message was sent: %v", m)
		}
	}
}

func TestChatReasoningEffortStrippedOn400(t *testing.T) {
	calls := 0
	var efforts []any
	c := newTestClient(t, StyleOpenAIChat, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b := readBody(t, r)
		efforts = append(efforts, b["reasoning_effort"])
		if calls == 1 {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":{"message":"Unsupported parameter: reasoning_effort is not supported with this model"}}`))
			return
		}
		sse(w, sseData(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, "[DONE]")...)
	}))
	// custom provider never sends it, so use the adapter directly with openai naming.
	oc := c.(*openAIChat)
	oc.provider = "openai"
	m, _, _, _, err := collect(c, Request{Model: "o3-mini", ReasoningEffort: "low", Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil || m.Content != "ok" {
		t.Fatalf("err=%v m=%+v", err, m)
	}
	if calls != 2 || efforts[0] != "low" || efforts[1] != nil {
		t.Errorf("calls=%d efforts=%v", calls, efforts)
	}
}

func TestResponsesReplyShapes(t *testing.T) {
	cases := []struct {
		name     string
		events   []string
		wantText string
		wantKind ErrKind
	}{
		{name: "ok", events: sseData(
			`{"type":"response.output_text.delta","delta":"hi"}`,
			`{"type":"response.completed","response":{"usage":{"input_tokens":3.0,"output_tokens":2}}}`), wantText: "hi"},
		{name: "incomplete max tokens no text", events: sseData(
			`{"type":"response.reasoning_summary_text.delta","delta":"hmm"}`,
			`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`), wantKind: KindTruncatedReasoning},
		{name: "incomplete content filter", events: sseData(
			`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"}}}`), wantKind: KindFiltered},
		{name: "refusal", events: sseData(
			`{"type":"response.refusal.delta","delta":"no"}`,
			`{"type":"response.completed","response":{}}`), wantKind: KindRefused},
		{name: "empty completed", events: sseData(`{"type":"response.completed","response":{}}`), wantKind: KindEmpty},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, StyleOpenAIResponses, serve(StyleOpenAIResponses, tc.events...))
			m, _, _, deltas, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
			if tc.wantKind != KindNone {
				if KindOf(err) != tc.wantKind {
					t.Fatalf("kind = %v (err %v), want %v", KindOf(err), err, tc.wantKind)
				}
				return
			}
			if err != nil || m.Content != tc.wantText {
				t.Fatalf("err=%v m=%+v", err, m)
			}
			_ = deltas
		})
	}
}

func TestAnthropicReplyShapes(t *testing.T) {
	start := `{"type":"message_start","message":{"usage":{"input_tokens":5}}}`
	cases := []struct {
		name     string
		events   []string
		wantText string
		wantThk  string
		wantKind ErrKind
	}{
		{name: "thinking then text", events: sseData(start,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"ponder"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"answer"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
			`{"type":"message_stop"}`), wantText: "answer", wantThk: "ponder"},
		{name: "refusal", events: sseData(start,
			`{"type":"message_delta","delta":{"stop_reason":"refusal"},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`), wantKind: KindRefused},
		{name: "pause_turn empty", events: sseData(start,
			`{"type":"message_delta","delta":{"stop_reason":"pause_turn"},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`), wantKind: KindEmpty},
		{name: "pause_turn with text is truncated", events: sseData(start,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"part"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"pause_turn"}}`), wantText: "part"},
		{name: "empty end_turn", events: sseData(start,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`), wantKind: KindEmpty},
		{name: "max_tokens no text", events: sseData(start,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"x"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`), wantKind: KindTruncatedReasoning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, StyleAnthropic, serve(StyleAnthropic, tc.events...))
			m, _, _, _, err := collect(c, Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
			if tc.wantKind != KindNone {
				if KindOf(err) != tc.wantKind {
					t.Fatalf("kind = %v (err %v), want %v", KindOf(err), err, tc.wantKind)
				}
				return
			}
			if err != nil || m.Content != tc.wantText || m.Reasoning != tc.wantThk {
				t.Fatalf("err=%v m=%+v", err, m)
			}
			if tc.name == "pause_turn with text is truncated" && !m.Truncated() {
				t.Error("pause_turn reply should be Truncated() so the agent continues it")
			}
		})
	}
}

func TestReasoningModelHelpers(t *testing.T) {
	for _, m := range []string{"o1", "o3-mini", "o4-mini", "gpt-5", "gpt-5-mini", "openai/gpt-5.1", "deepseek-r1", "deepseek-reasoner",
		"qwen3-235b-thinking", "qwq-32b", "gemini-2.5-pro", "gemini-3-pro", "kimi-k2-thinking", "glm-4.5", "x-ai/grok-4"} {
		if !IsReasoningModel(m) {
			t.Errorf("IsReasoningModel(%q) = false", m)
		}
	}
	for _, m := range []string{"gpt-4o", "claude-sonnet-4", "llama-3.1-70b", "deepseek-chat", "gemini-2.0-flash", "omni-moderation", "o"} {
		if IsReasoningModel(m) {
			t.Errorf("IsReasoningModel(%q) = true", m)
		}
	}
	if got := ClampMaxTokens("o3-mini", 2000); got != 8192 {
		t.Errorf("floor: %d", got)
	}
	if got := ClampMaxTokens("gpt-4o", 2000); got != 2000 {
		t.Errorf("non-reasoning must not be floored: %d", got)
	}
	if got := ClampMaxTokens("gpt-5", 16384); got != 16384 {
		t.Errorf("want above floor unchanged: %d", got)
	}
}

func TestPickAutoDropsFreeAndAutoForComplex(t *testing.T) {
	cands := []Candidate{
		{SecretID: "a", Model: "openrouter/auto"},
		{SecretID: "a", Model: "meta-llama/llama-3.3-70b-instruct:free"},
		{SecretID: "a", Model: "anthropic/claude-sonnet-4"},
	}
	got := PickAuto(cands, AutoRequest{Mode: "deep"})
	for _, c := range got {
		if strings.HasSuffix(c.Model, ":free") || c.Model == "openrouter/auto" {
			if (AutoRequest{Mode: "deep"}).Complex() {
				t.Errorf("kept %s for a complex request", c.Model)
			}
		}
	}
	only := PickAuto([]Candidate{{SecretID: "a", Model: "x/y:free"}}, AutoRequest{Mode: "deep"})
	if len(only) != 1 {
		t.Errorf("last resort candidate must survive, got %v", only)
	}
}

func TestPickAutoDemotesThinkingForShortChat(t *testing.T) {
	cands := []Candidate{
		{SecretID: "a", Model: "qwen3-30b-thinking"},
		{SecretID: "a", Model: "qwen3-30b-instruct"},
	}
	got := PickAuto(cands, AutoRequest{Text: "hi"})
	if len(got) != 2 || strings.Contains(got[0].Model, "thinking") {
		t.Errorf("order = %v", got)
	}
}
