package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
)

func TestStopReasonAllAdapters(t *testing.T) {
	cases := []struct {
		name, style string
		events      []string
		want        string
	}{
		{"chat length", StyleOpenAIChat, []string{
			`data: {"choices":[{"delta":{"content":"Hel"}}]}` + "\n\n",
			`data: {"choices":[{"delta":{},"finish_reason":"length"}]}` + "\n\n", "data: [DONE]\n\n"}, StopLength},
		{"chat stop", StyleOpenAIChat, []string{
			`data: {"choices":[{"delta":{"content":"Hi"},"finish_reason":"stop"}]}` + "\n\n", "data: [DONE]\n\n"}, StopEnd},
		{"responses incomplete", StyleOpenAIResponses, []string{
			`data: {"type":"response.output_text.delta","delta":"Hel"}` + "\n\n",
			`data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n"}, StopLength},
		{"responses completed", StyleOpenAIResponses, []string{
			`data: {"type":"response.output_text.delta","delta":"Hi"}` + "\n\n",
			`data: {"type":"response.completed","response":{}}` + "\n\n"}, StopEnd},
		{"anthropic max_tokens", StyleAnthropic, []string{
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}` + "\n\n",
			`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"}}` + "\n\n"}, StopLength},
		{"anthropic tool_use", StyleAnthropic, []string{
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"x"}}` + "\n\n",
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}` + "\n\n",
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}` + "\n\n"}, StopToolCalls},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, tc.style, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sse(w, tc.events...)
			}))
			m, _, err := c.Stream(context.Background(), userMsg(), func(Delta) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			if m.StopReason != tc.want || m.Truncated() != (tc.want == StopLength) {
				t.Fatalf("stop reason = %q, want %q", m.StopReason, tc.want)
			}
		})
	}
}

func TestStreamErrorsRetryable(t *testing.T) {
	cases := []struct {
		name, style string
		status      int
		events      []string
		want        bool
	}{
		{"chat dropped mid-stream", StyleOpenAIChat, 200, []string{`data: {"choices":[{"delta":{"content":"Hel"}}]}` + "\n\n"}, true},
		{"chat error event", StyleOpenAIChat, 200, []string{`data: {"error":{"message":"Upstream response stream was interrupted"}}` + "\n\n"}, true},
		{"chat context length", StyleOpenAIChat, 200, []string{`data: {"error":{"message":"maximum context length exceeded","type":"invalid_request_error"}}` + "\n\n"}, false},
		{"anthropic overloaded", StyleAnthropic, 200, []string{`data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}` + "\n\n"}, true},
		{"anthropic invalid", StyleAnthropic, 200, []string{`data: {"type":"error","error":{"type":"invalid_request_error","message":"bad"}}` + "\n\n"}, false},
		{"responses dropped", StyleOpenAIResponses, 200, []string{`data: {"type":"response.output_text.delta","delta":"Hel"}` + "\n\n"}, true},
		{"http 401", StyleOpenAIChat, 401, nil, false},
		{"http 400", StyleOpenAIChat, 400, nil, false},
		{"http 503", StyleOpenAIChat, 503, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, tc.style, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status != 200 {
					http.Error(w, `{"error":{"message":"nope"}}`, tc.status)
					return
				}
				sse(w, tc.events...)
			}))
			_, _, err := c.Stream(context.Background(), userMsg(), func(Delta) error { return nil })
			if err == nil {
				t.Fatal("want an error")
			}
			if got := IsRetryable(err); got != tc.want {
				t.Fatalf("IsRetryable(%v) = %v, want %v", err, got, tc.want)
			}
		})
	}
}

func TestIsRetryablePlainErrors(t *testing.T) {
	for err, want := range map[error]bool{
		nil:                      false,
		context.Canceled:         false,
		context.DeadlineExceeded: false,
		io.ErrUnexpectedEOF:      true,
		errStreamEarly:           true,
		errors.New("read: connection reset by peer"): true,
		errors.New("401 unauthorized"):               false,
		errors.New("something odd"):                  false,
		&Error{Status: 429, Message: "slow down"}:    true,
		&Error{Status: 404, Message: "no model"}:     false,
		&Error{Message: "x", Retryable: true}:        true,
	} {
		if got := IsRetryable(err); got != want {
			t.Errorf("IsRetryable(%v) = %v, want %v", err, got, want)
		}
	}
}

func TestClampMaxTokens(t *testing.T) {
	for model, want := range map[string]int{
		"claude-3-5-sonnet-20241022": 8192, "claude-3-haiku-20240307": 4096, "gpt-4": 4096,
		"gpt-4o-mini": 16384, "openai/gpt-4-turbo": 4096, "claude-opus-5-5": 16384, "gpt-5": 16384,
	} {
		if got := ClampMaxTokens(model, 16384); got != want {
			t.Errorf("%s: %d, want %d", model, got, want)
		}
	}
}
