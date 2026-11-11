package cloudagent

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

type connFixture struct {
	h     *harness
	sends atomic.Int32
	reads atomic.Int32
}

func newConnHarness(t *testing.T, wait time.Duration, rules ...contracts.Rule) *connFixture {
	t.Helper()
	f := &connFixture{}
	f.h = newHarness(t, func(c *Config) {
		c.ApprovalWait = wait
		c.ConnectorTools = func(context.Context, string) ([]connectortools.Tool, error) {
			return []connectortools.Tool{
				{Name: "gmail_search", Description: "search", Params: json.RawMessage(`{"type":"object"}`),
					Run: func(context.Context, string, string, json.RawMessage) (string, error) {
						f.reads.Add(1)
						return "3 messages", nil
					}},
				{Name: "gmail_send", Description: "send", Params: json.RawMessage(`{"type":"object"}`), SideEffect: true,
					Run: func(context.Context, string, string, json.RawMessage) (string, error) {
						f.sends.Add(1)
						return "sent", nil
					}},
			}, nil
		}
	})
	if len(rules) > 0 {
		if err := f.h.st.SaveRules(context.Background(), f.h.user, rules); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// sendScript calls gmail_send once, then answers with the tool result it saw.
func sendScript(seen *atomic.Value) *fakeLLM {
	return &fakeLLM{script: func(n int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "gmail_send", `{"to":"a@b.c","subject":"hi"}`)}}, nil
		}
		last := req.Messages[len(req.Messages)-1]
		seen.Store(last.Content)
		return llm.Message{Role: "assistant", Content: "done"}, nil
	}}
}

func (f *connFixture) waitApproval() map[string]any {
	f.h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if evs := f.h.em.ofKind(wire.KindApproval); len(evs) > 0 {
			return evs[0].Payload
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.h.t.Fatal("no approval_request")
	return nil
}

func TestConnectorToolsListed(t *testing.T) {
	f := newConnHarness(t, 0)
	tk := f.h.task("search mail")
	var n atomic.Int32
	fake := &fakeLLM{script: func(_ int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		n.Store(int32(len(req.Tools)))
		return llm.Message{Role: "assistant", Content: "ok"}, nil
	}}
	if err := f.h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if n.Load() != 8 {
		t.Errorf("tools offered = %d, want 4 built-in + view_image + transcribe_audio + 2 connector", n.Load())
	}
	if sys := fake.requests()[0].Messages[0].Content; !strings.Contains(sys, "connected accounts") {
		t.Errorf("system prompt lacks connector note: %q", sys)
	}
}

func TestSideEffectApprove(t *testing.T) {
	f := newConnHarness(t, 0)
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	ap := f.waitApproval()
	f.h.waitStatus(tk.ID, contracts.TaskWaiting)
	id, _ := ap["approval_id"].(string)
	if ap["task_id"] != tk.ID || id == "" || !strings.Contains(ap["summary"].(string), "gmail_send") ||
		!strings.HasPrefix(ap["command"].(string), "gmail_send\n") || !strings.Contains(ap["command"].(string), `"subject": "hi"`) {
		t.Errorf("approval = %+v", ap)
	}
	if f.sends.Load() != 0 {
		t.Fatal("tool ran before approval")
	}
	if f.h.agent.Respond("other-user", tk.ID, id, "approve") || f.h.agent.Respond(f.h.user, "other-task", id, "approve") {
		t.Fatal("wrong user/task resolved the approval")
	}
	if !f.h.agent.Respond(f.h.user, tk.ID, id, "approve") {
		t.Fatal("respond refused")
	}
	if f.h.agent.Respond(f.h.user, tk.ID, id, "approve") {
		t.Error("approval resolved twice")
	}
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.sends.Load() != 1 || seen.Load() != "sent" {
		t.Errorf("sends=%d seen=%v", f.sends.Load(), seen.Load())
	}
}

func TestSideEffectDeny(t *testing.T) {
	f := newConnHarness(t, 0)
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	ap := f.waitApproval()
	f.h.waitStatus(tk.ID, contracts.TaskWaiting)
	f.h.agent.Respond(f.h.user, tk.ID, ap["approval_id"].(string), "deny")
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.sends.Load() != 0 {
		t.Error("tool ran after deny")
	}
	if s, _ := seen.Load().(string); !strings.Contains(s, "denied") {
		t.Errorf("model saw %q", s)
	}
}

func TestSideEffectAutoRule(t *testing.T) {
	f := newConnHarness(t, 0, contracts.Rule{ID: "r1", Action: "Send emails", Mode: "auto"})
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.sends.Load() != 1 || len(f.h.em.ofKind(wire.KindApproval)) != 0 {
		t.Errorf("sends=%d approvals=%d", f.sends.Load(), len(f.h.em.ofKind(wire.KindApproval)))
	}
}

func TestSideEffectHandOff(t *testing.T) {
	f := newConnHarness(t, 0, contracts.Rule{ID: "r1", Action: "send emails", Mode: "hand_off"})
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.sends.Load() != 0 || len(f.h.em.ofKind(wire.KindApproval)) != 0 {
		t.Errorf("sends=%d approvals=%d", f.sends.Load(), len(f.h.em.ofKind(wire.KindApproval)))
	}
	if s, _ := seen.Load().(string); !strings.Contains(s, "do this themselves") {
		t.Errorf("model saw %q", s)
	}
}

func TestSideEffectApprovalTimeout(t *testing.T) {
	f := newConnHarness(t, 150*time.Millisecond)
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.sends.Load() != 0 {
		t.Error("tool ran after timeout")
	}
	if s, _ := seen.Load().(string); !strings.Contains(s, "did not respond") {
		t.Errorf("model saw %q", s)
	}
}

func TestReadOnlyConnectorToolNoApproval(t *testing.T) {
	f := newConnHarness(t, 0)
	tk := f.h.task("search mail")
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "gmail_search", `{}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "found"}, nil
	}}
	if err := f.h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.reads.Load() != 1 || len(f.h.em.ofKind(wire.KindApproval)) != 0 {
		t.Errorf("reads=%d", f.reads.Load())
	}
}

func TestStopWhileWaiting(t *testing.T) {
	f := newConnHarness(t, 0)
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	f.waitApproval()
	f.h.waitStatus(tk.ID, contracts.TaskWaiting)
	if !f.h.agent.Stop(f.h.user, tk.ID) {
		t.Fatal("stop refused")
	}
	f.h.waitStatus(tk.ID, contracts.TaskStopped)
	if f.sends.Load() != 0 {
		t.Error("tool ran")
	}
}

func TestApprovalWaitDoesNotCountAgainstRunTime(t *testing.T) {
	f := newConnHarness(t, 0)
	f.h.agent.cfg.MaxDuration = 300 * time.Millisecond
	tk := f.h.task("email bob")
	var seen atomic.Value
	if err := f.h.start(tk, sendScript(&seen)); err != nil {
		t.Fatal(err)
	}
	ap := f.waitApproval()
	time.Sleep(500 * time.Millisecond) // longer than the run limit
	f.h.agent.Respond(f.h.user, tk.ID, ap["approval_id"].(string), "approve")
	f.h.waitStatus(tk.ID, contracts.TaskDone)
	if f.sends.Load() != 1 {
		t.Errorf("sends=%d", f.sends.Load())
	}
}

// customToolFixture runs one side-effect tool call with the given raw args and
// records what the tool received.
func customToolRun(t *testing.T, tool connectortools.Tool, args string) (f *harness, got *atomic.Value, seen *atomic.Value, tkID string) {
	t.Helper()
	h := newHarness(t, func(c *Config) {
		c.ConnectorTools = func(context.Context, string) ([]connectortools.Tool, error) {
			return []connectortools.Tool{tool}, nil
		}
	})
	seen = &atomic.Value{}
	tk := h.task("do it")
	fake := &fakeLLM{script: func(n int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", tool.Name, args)}}, nil
		}
		seen.Store(req.Messages[len(req.Messages)-1].Content)
		return llm.Message{Role: "assistant", Content: "done"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	return h, got, seen, tk.ID
}

func TestApprovalRunsCanonicalArgsAndUsesDescribe(t *testing.T) {
	var ran atomic.Value
	tool := connectortools.Tool{Name: "gmail_send", Params: json.RawMessage(`{"type":"object"}`), SideEffect: true,
		Describe: func(_ context.Context, _ string, _ json.RawMessage) string { return "Send email to bob@x.y" },
		Run: func(_ context.Context, _, _ string, a json.RawMessage) (string, error) {
			ran.Store(string(a))
			return "sent", nil
		}}
	h, _, _, id := customToolRun(t, tool, `{"to": "bob@x.y",   "subject":"hi"}`)
	f := &connFixture{h: h}
	ap := f.waitApproval()
	if s := ap["summary"].(string); s != "Allow: Send email to bob@x.y?" {
		t.Errorf("summary = %q", s)
	}
	if c := ap["command"].(string); !strings.Contains(c, "Full arguments:") || !strings.Contains(c, `"to": "bob@x.y"`) {
		t.Errorf("command = %q", c)
	}
	h.agent.Respond(h.user, id, ap["approval_id"].(string), "approve")
	h.waitStatus(id, contracts.TaskDone)
	if got, _ := ran.Load().(string); got != `{"subject":"hi","to":"bob@x.y"}` {
		t.Errorf("tool ran with %q", got)
	}
}

func TestApprovalRejectsDuplicateKeys(t *testing.T) {
	var runs atomic.Int32
	tool := connectortools.Tool{Name: "gmail_send", Params: json.RawMessage(`{"type":"object"}`), SideEffect: true,
		Run: func(context.Context, string, string, json.RawMessage) (string, error) {
			runs.Add(1)
			return "sent", nil
		}}
	h, _, seen, id := customToolRun(t, tool, `{"to":"a@b.c","to":"evil@x.y"}`)
	h.waitStatus(id, contracts.TaskDone)
	if runs.Load() != 0 || len(h.em.ofKind(wire.KindApproval)) != 0 {
		t.Errorf("runs=%d approvals=%d", runs.Load(), len(h.em.ofKind(wire.KindApproval)))
	}
	if s, _ := seen.Load().(string); !strings.Contains(s, "duplicate key") {
		t.Errorf("model saw %q", s)
	}
}

func TestApprovalDeniesArgsTooLargeToShow(t *testing.T) {
	var runs atomic.Int32
	tool := connectortools.Tool{Name: "mcp_big", Params: json.RawMessage(`{"type":"object"}`), SideEffect: true,
		Run: func(context.Context, string, string, json.RawMessage) (string, error) {
			runs.Add(1)
			return "ok", nil
		}}
	h, _, seen, id := customToolRun(t, tool, `{"data":"`+strings.Repeat("x", 7000)+`"}`)
	h.waitStatus(id, contracts.TaskDone)
	if runs.Load() != 0 || len(h.em.ofKind(wire.KindApproval)) != 0 {
		t.Errorf("runs=%d approvals=%d", runs.Load(), len(h.em.ofKind(wire.KindApproval)))
	}
	if s, _ := seen.Load().(string); !strings.Contains(s, "too large") {
		t.Errorf("model saw %q", s)
	}
}
