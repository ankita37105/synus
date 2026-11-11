package cloudagent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

// A tool call whose arguments the model never finished must come back as an
// error result; the tool must not run on a guessed {}.
func TestToolCallArgsErrorIsNotExecuted(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("make a file")
	fake := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{
				ID: "c1", Name: "create_file", Arguments: json.RawMessage(`{}`),
				ArgsError: "the model sent tool arguments that are not a valid JSON object",
			}}}, nil
		}
		_ = onDelta(llm.Delta{Text: "ok"})
		return llm.Message{Role: "assistant", Content: "ok"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	reqs := fake.requests()
	if len(reqs) != 2 {
		t.Fatalf("model calls = %d", len(reqs))
	}
	var got string
	for _, m := range reqs[1].Messages {
		if m.Role == "tool" && m.ToolCallID == "c1" {
			got = m.Content
		}
	}
	if !strings.HasPrefix(got, "Error: tool call rejected") || !strings.Contains(got, "not a valid JSON object") {
		t.Fatalf("tool result = %q", got)
	}
}
