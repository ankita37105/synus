package cloudagent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

type fakeMessenger struct {
	mu   sync.Mutex
	sent []contracts.BotMessageIn
	err  error
}

func (f *fakeMessenger) MessageBot(_ context.Context, in contracts.BotMessageIn) (contracts.BotMessageOut, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return contracts.BotMessageOut{}, f.err
	}
	f.sent = append(f.sent, in)
	return contracts.BotMessageOut{Status: "sent", LinkID: "L1", TaskID: "T1"}, nil
}

func (f *fakeMessenger) ListBotsFor(_ context.Context, _ string, _ contracts.Task) ([]contracts.BotInfo, error) {
	return []contracts.BotInfo{{ID: "b1", Handle: "eng", Name: "Eng", Self: false}, {ID: "b0", Handle: "me", Name: "Me", Self: true}}, nil
}

func TestBotMessagingTools(t *testing.T) {
	fm := &fakeMessenger{}
	h := newHarness(t, func(c *Config) { c.BotMsg = fm })
	tk := h.task("ask eng about the build")
	fake := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
				call("c1", "list_bots", `{}`),
				call("c2", "message_bot", `{"to":"eng","text":"is the build green?","request_id":"r1"}`),
				call("c3", "message_bot", `{"to":"eng","text":"fyi","expect_reply":false}`),
				call("c4", "message_bot", `{"to":"","text":""}`),
			}}, nil
		}
		return llm.Message{Role: "assistant", Content: "asked"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	reqs := fake.requests()
	have := map[string]bool{}
	for _, tl := range reqs[0].Tools {
		have[tl.Name] = true
	}
	if !have["message_bot"] || !have["list_bots"] {
		t.Fatalf("tools offered = %v", have)
	}
	fm.mu.Lock()
	defer fm.mu.Unlock()
	if len(fm.sent) != 2 {
		t.Fatalf("sent = %+v", fm.sent)
	}
	s0 := fm.sent[0]
	if s0.Sender.ID != tk.ID || s0.UserID != h.user || s0.To != "eng" || s0.Text != "is the build green?" || !s0.ExpectReply || s0.RequestID != "r1" {
		t.Fatalf("first message = %+v", s0)
	}
	if fm.sent[1].ExpectReply {
		t.Fatal("expect_reply=false was ignored")
	}
	res := map[string]string{}
	for _, m := range reqs[1].Messages {
		if m.Role == "tool" {
			res[m.ToolCallID] = m.Content
		}
	}
	if !strings.Contains(res["c1"], `"handle":"eng"`) || !strings.Contains(res["c1"], `"self":true`) ||
		!strings.Contains(res["c2"], `"link_id":"L1"`) || !strings.HasPrefix(res["c4"], "Error: invalid arguments") {
		t.Fatalf("results = %+v", res)
	}
}

func TestBotMessagingToolsHiddenAndRefusals(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hello")
	fake := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "message_bot", `{"to":"x","text":"y"}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "ok"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	for _, tl := range fake.requests()[0].Tools {
		if tl.Name == "message_bot" || tl.Name == "list_bots" {
			t.Fatalf("%s offered without a messenger", tl.Name)
		}
	}

	// A guard refusal reaches the model as a readable tool error.
	fm := &fakeMessenger{err: &contracts.BotMsgError{Status: 429, Code: contracts.GuardPairRate, Message: "Stopped: too many"}}
	h2 := newHarness(t, func(c *Config) { c.BotMsg = fm })
	tk2 := h2.task("loop")
	fake2 := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "message_bot", `{"to":"eng","text":"again"}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "stopped"}, nil
	}}
	if err := h2.start(tk2, fake2); err != nil {
		t.Fatal(err)
	}
	h2.waitStatus(tk2.ID, contracts.TaskDone)
	var got string
	for _, m := range fake2.requests()[1].Messages {
		if m.Role == "tool" {
			got = m.Content
		}
	}
	if !strings.Contains(got, "pair_rate") {
		t.Fatalf("tool result = %q", got)
	}
}
