package cloudagent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

func okReply(text string) llm.Message { return llm.Message{Role: "assistant", Content: text} }

func lastAnswer(h *harness, threadID string) string {
	ms := h.messages(threadID)
	return ms[len(ms)-1].Content
}

// An empty reply is retried once on the same model with a short nudge.
func TestEmptyReplyRetriedOnceWithNudge(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{}, &llm.Error{Kind: llm.KindEmpty, Message: "custom: the model returned an empty reply"}
		}
		return okReply("here you go"), nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	reqs := fake.requests()
	if len(reqs) != 2 {
		t.Fatalf("calls = %d, want 2", len(reqs))
	}
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	if last.Role != "user" || last.Content != emptyNote {
		t.Errorf("retry did not carry the nudge: %+v", last)
	}
	if got := lastAnswer(h, tk.ThreadID); got != "here you go" {
		t.Errorf("answer = %q", got)
	}
	if !hasTitle(stepTitles(h), "The model returned nothing, retrying") {
		t.Errorf("steps = %v", stepTitles(h))
	}
}

// Two empty replies (including ones a client returns without an error) move to
// the fallback model.
func TestEmptyTwiceSwitchesToFallback(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	bad := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "  "}, nil
	}}
	good := &fakeLLM{script: func(_ int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		return okReply("from " + req.Model), nil
	}}
	err := h.agent.Start(Input{Task: tk, Client: bad, Model: "fake-model",
		Fallbacks: []Fallback{{Client: good, Model: "backup-model"}}})
	if err != nil {
		t.Fatal(err)
	}
	done := h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	if n := len(bad.requests()); n != 2 {
		t.Errorf("primary calls = %d, want 2", n)
	}
	if done.Model != "backup-model" || lastAnswer(h, tk.ThreadID) != "from backup-model" {
		t.Errorf("model = %q answer = %q", done.Model, lastAnswer(h, tk.ThreadID))
	}
	if !hasTitle(stepTitles(h), "returned nothing, switching to backup-model") {
		t.Errorf("steps = %v", stepTitles(h))
	}
}

// With no fallback the user gets the clear message.
func TestEmptyTwiceNoFallbackMessage(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{}, &llm.Error{Kind: llm.KindEmpty, Message: "custom: empty"}
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	failed := h.waitStatus(tk.ID, contracts.TaskFailed)
	want := "fake-model returned an empty reply twice and no fallback model is configured. Try another model or add a second key."
	if failed.Error != want {
		t.Errorf("error = %q", failed.Error)
	}
	if n := len(fake.requests()); n != 2 {
		t.Errorf("calls = %d, want 2", n)
	}
}

// A refusal with no fallback fails the task but keeps the narration the user
// already saw.
func TestRefusedNoFallbackKeepsEarlierText(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(n int, _ llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			_ = onDelta(llm.Delta{Text: "Let me check. "})
			return llm.Message{Role: "assistant", Content: "Let me check. ",
				ToolCalls: []llm.ToolCall{call("c", "read_file", `{"file_id":"x"}`)}}, nil
		}
		return llm.Message{}, &llm.Error{Kind: llm.KindRefused, Message: "custom: I can't help with that"}
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	failed := h.waitStatus(tk.ID, contracts.TaskFailed)
	if !strings.Contains(failed.Error, "The model declined to answer (I can't help with that)") {
		t.Errorf("error = %q", failed.Error)
	}
	if n := len(fake.requests()); n != 2 {
		t.Errorf("refusal must not be retried on the same model: calls = %d", n)
	}
	if got := lastAnswer(h, tk.ThreadID); !strings.Contains(got, "Let me check.") {
		t.Errorf("earlier narration lost: %q", got)
	}
}

// The empty-answer path itself keeps earlier narration too.
func TestEmptyAnswerKeepsNarration(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(n int, _ llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			_ = onDelta(llm.Delta{Text: "Looking into it. "})
			return llm.Message{Role: "assistant", Content: "Looking into it. ",
				ToolCalls: []llm.ToolCall{call("c", "read_file", `{"file_id":"x"}`)}}, nil
		}
		return llm.Message{Role: "assistant"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskFailed)
	if got := lastAnswer(h, tk.ThreadID); !strings.Contains(got, "Looking into it.") {
		t.Errorf("narration lost: %q", got)
	}
}

// Refused replies go straight to the fallback, with no same-model retry.
func TestRefusedGoesStraightToFallback(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	bad := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{}, &llm.Error{Kind: llm.KindFiltered, Message: "custom: blocked by the content filter"}
	}}
	good := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) { return okReply("fine"), nil }}
	err := h.agent.Start(Input{Task: tk, Client: bad, Model: "fake-model", Fallbacks: []Fallback{{Client: good, Model: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	if n := len(bad.requests()); n != 1 {
		t.Errorf("primary calls = %d, want 1", n)
	}
}

// Reasoning that used the whole budget is retried with more room and low effort.
func TestTruncatedReasoningRetriesWithBiggerBudget(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{}, &llm.Error{Kind: llm.KindTruncatedReasoning, Message: "custom: out of room"}
		}
		return okReply("done"), nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	reqs := fake.requests()
	if len(reqs) != 2 {
		t.Fatalf("calls = %d", len(reqs))
	}
	if reqs[1].ReasoningEffort != "low" || reqs[1].MaxTokens <= reqs[0].MaxTokens {
		t.Errorf("retry request: effort=%q max=%d (first %d)", reqs[1].ReasoningEffort, reqs[1].MaxTokens, reqs[0].MaxTokens)
	}
	// A client that returns an empty length-stopped reply with no error is treated the same.
	tk2 := h.task("again")
	fake2 := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", StopReason: llm.StopLength}, nil
		}
		return okReply("second"), nil
	}}
	if err := h.start(tk2, fake2); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk2.ID, contracts.TaskDone)
	if r := fake2.requests(); len(r) != 2 || r[1].ReasoningEffort != "low" {
		t.Errorf("implicit truncated reasoning not retried: %d", len(r))
	}
}

// Thinking is streamed on its own channel and never saved as the answer.
func TestThinkingDeltasUseThinkingChannel(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(_ int, _ llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		_ = onDelta(llm.Delta{Thinking: "pondering"})
		_ = onDelta(llm.Delta{Text: "the answer"})
		return llm.Message{Role: "assistant", Content: "the answer", Reasoning: "pondering"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	var thinking, text []string
	for _, e := range h.em.ofKind(wire.KindDelta) {
		if e.Payload["channel"] == "thinking" {
			if e.Payload["task_id"] != tk.ID || e.Payload["message_id"] == "" {
				t.Errorf("thinking payload = %v", e.Payload)
			}
			thinking = append(thinking, fmt.Sprint(e.Payload["text"]))
		} else if s, _ := e.Payload["text"].(string); s != "" {
			text = append(text, s)
		}
	}
	if strings.Join(thinking, "") != "pondering" {
		t.Errorf("thinking = %v", thinking)
	}
	if strings.Contains(strings.Join(text, ""), "pondering") {
		t.Errorf("thinking leaked into the answer deltas: %v", text)
	}
	if got := lastAnswer(h, tk.ThreadID); got != "the answer" {
		t.Errorf("saved answer = %q", got)
	}
}

// Blank assistant messages already in the thread are not fed back to the model.
func TestBlankAssistantHistorySkipped(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("first")
	// An empty assistant message from an earlier failed run, then a new user turn.
	if err := h.st.SaveMessage(context.Background(), h.user, contracts.Message{ID: randomHex(8), ThreadID: tk.ThreadID, Role: "assistant", Content: "  ", TaskID: "old"}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) { return okReply("ok"), nil }}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	for _, m := range fake.requests()[0].Messages {
		if m.Role == "assistant" && strings.TrimSpace(m.Content) == "" {
			t.Errorf("blank assistant message reached the model: %+v", m)
		}
	}
}
