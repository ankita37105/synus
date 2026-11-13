package cloudagent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

func fastRetries(t *testing.T) {
	t.Helper()
	old := retryBackoff
	retryBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryBackoff = old })
}

// sseServer is a fake OpenAI chat endpoint; reply gets the 1-based call
// number and the decoded request body and writes the SSE response.
type sseServer struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func (s *sseServer) client(t *testing.T, reply func(n int, body map[string]any, w http.ResponseWriter)) llm.Client {
	t.Helper()
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		n := len(s.bodies)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		reply(n, body, w)
	}))
	t.Cleanup(ts.Close)
	c, err := llm.New(llm.Config{Provider: "custom", APIStyle: llm.StyleOpenAIChat, BaseURL: ts.URL + "/v1", APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (s *sseServer) requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.bodies...)
}

func writeSSE(w http.ResponseWriter, events ...string) {
	fl := w.(http.Flusher)
	for _, e := range events {
		fmt.Fprint(w, e)
		fl.Flush()
	}
}

func textChunk(s string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": s}}}})
	return "data: " + string(b) + "\n\n"
}

func finishChunk(reason string) string {
	return `data: {"choices":[{"delta":{},"finish_reason":"` + reason + `"}]}` + "\n\n"
}

func (h *harness) messages(threadID string) []contracts.Message {
	h.t.Helper()
	ms, err := h.st.ListMessages(context.Background(), h.user, threadID)
	if err != nil {
		h.t.Fatal(err)
	}
	return ms
}

func stepTitles(h *harness) []string {
	var out []string
	for _, e := range h.em.ofKind(wire.KindStep) {
		out = append(out, fmt.Sprint(e.Payload["title"]))
	}
	return out
}

func hasTitle(titles []string, sub string) bool {
	for _, s := range titles {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// A stream that drops mid-answer is retried; the browser is told to drop the
// partial text and the answer is the retry's.
func TestStreamDroppedMidwayThenSuccess(t *testing.T) {
	fastRetries(t)
	h := newHarness(t, nil)
	tk := h.task("write a haiku")
	srv := &sseServer{}
	c := srv.client(t, func(n int, _ map[string]any, w http.ResponseWriter) {
		if n == 1 {
			writeSSE(w, textChunk("Autumn moon, half"))
			return // connection closes without finish_reason or [DONE]
		}
		writeSSE(w, textChunk("Autumn moonlight, "), textChunk("a worm digs silently."), finishChunk("stop"), "data: [DONE]\n\n")
	})
	if err := h.start(tk, c); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	if n := len(srv.requests()); n != 2 {
		t.Fatalf("requests = %d", n)
	}
	ms := h.messages(tk.ThreadID)
	if got := ms[len(ms)-1].Content; got != "Autumn moonlight, a worm digs silently." {
		t.Fatalf("answer = %q", got)
	}
	resets := 0
	for _, e := range h.em.ofKind(wire.KindDelta) {
		if e.Payload["reset"] == true {
			resets++
		}
	}
	if resets != 1 {
		t.Errorf("reset deltas = %d", resets)
	}
	if !hasTitle(stepTitles(h), "Connection dropped, retrying (1/3)") {
		t.Errorf("steps = %v", stepTitles(h))
	}
}

// finish_reason "length" on a text answer: the model is asked to continue and
// the parts are joined.
func TestLengthFinishIsContinued(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("write a long essay")
	srv := &sseServer{}
	c := srv.client(t, func(n int, body map[string]any, w http.ResponseWriter) {
		switch n {
		case 1:
			writeSSE(w, textChunk("Part one. "), finishChunk("length"), "data: [DONE]\n\n")
		case 2:
			writeSSE(w, textChunk("Part two. "), finishChunk("length"), "data: [DONE]\n\n")
		default:
			writeSSE(w, textChunk("The end."), finishChunk("stop"), "data: [DONE]\n\n")
		}
	})
	if err := h.start(tk, c); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	ms := h.messages(tk.ThreadID)
	if got := ms[len(ms)-1].Content; got != "Part one. Part two. The end." {
		t.Fatalf("answer = %q", got)
	}
	reqs := srv.requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d", len(reqs))
	}
	msgs, _ := reqs[2]["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	prev := msgs[len(msgs)-2].(map[string]any)
	if last["role"] != "user" || !strings.Contains(fmt.Sprint(last["content"]), "Continue exactly") ||
		prev["role"] != "assistant" || prev["content"] != "Part one. Part two. " {
		t.Fatalf("continuation request tail = %v / %v", prev, last)
	}
	if mt, _ := reqs[0]["max_tokens"].(float64); int(mt) != maxTokens {
		t.Errorf("max_tokens = %v", reqs[0]["max_tokens"])
	}
}

// A tool call cut off by the token limit is retried once with a note.
func TestTruncatedToolCallRetriedWithNote(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("make a landing page")
	srv := &sseServer{}
	c := srv.client(t, func(n int, body map[string]any, w http.ResponseWriter) {
		if n == 1 {
			writeSSE(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"create_file","arguments":"{\"name\":\"a.html\",\"content\":\"<html"}}]}}]}`+"\n\n",
				finishChunk("length"), "data: [DONE]\n\n")
			return
		}
		writeSSE(w, textChunk("Here is a shorter plan."), finishChunk("stop"), "data: [DONE]\n\n")
	})
	if err := h.start(tk, c); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	reqs := srv.requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	msgs, _ := reqs[1]["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	if last["role"] != "user" || !strings.Contains(fmt.Sprint(last["content"]), "split the content") {
		t.Fatalf("retry request tail = %v", last)
	}
	if len(h.em.ofKind(wire.KindFile)) != 0 {
		t.Error("the truncated call must not run")
	}
}

// A message injected while the model works is seen at the next turn; an
// answer given meanwhile is kept and the model then answers the new message.
func TestInjectDuringRunIsSeen(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("write a poem about the sea")
	inTurn := make(chan struct{})
	release := make(chan struct{})
	fake := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			close(inTurn)
			<-release
			_ = onDelta(llm.Delta{Text: "The sea is wide."})
			return llm.Message{Role: "assistant", Content: "The sea is wide.", StopReason: llm.StopEnd}, nil
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role != "user" || last.Content != "make it rhyme" {
			return llm.Message{Role: "assistant", Content: "did not see it"}, nil
		}
		return llm.Message{Role: "assistant", Content: "The sea is wide, the tide inside."}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	<-inTurn
	id, ok := h.agent.ActiveForThread(tk.ThreadID)
	if !ok || id != tk.ID {
		t.Fatalf("ActiveForThread = %q %v", id, ok)
	}
	if _, ok := h.agent.ActiveForThread("other-thread"); ok {
		t.Error("ActiveForThread matched another thread")
	}
	if h.agent.Inject(tk.ID, contracts.Message{ThreadID: "other-thread", Content: "x"}) {
		t.Error("Inject accepted a message for another thread")
	}
	if !h.agent.Inject(tk.ID, contracts.Message{ID: "m2", ThreadID: tk.ThreadID, Role: "user", Content: "make it rhyme"}) {
		t.Fatal("Inject returned false for a live run")
	}
	close(release)
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	var answers []string
	for _, m := range h.messages(tk.ThreadID) {
		if m.Role == "assistant" {
			answers = append(answers, m.Content)
		}
	}
	if len(answers) != 2 || answers[0] != "The sea is wide." || answers[1] != "The sea is wide, the tide inside." {
		t.Fatalf("answers = %q", answers)
	}
	reqs := fake.requests()
	if len(reqs) != 2 {
		t.Fatalf("model calls = %d", len(reqs))
	}
	if !hasTitle(stepTitles(h), "Got your new message") {
		t.Errorf("steps = %v", stepTitles(h))
	}
	if h.agent.Inject(tk.ID, contracts.Message{ThreadID: tk.ThreadID, Content: "late"}) {
		t.Error("Inject must be false after the run ended")
	}
	if _, ok := h.agent.ActiveForThread(tk.ThreadID); ok {
		t.Error("ActiveForThread true after the run ended")
	}
}

// The last retry moves to the first fallback model and records it.
func TestLastRetryUsesFallback(t *testing.T) {
	fastRetries(t)
	h := newHarness(t, nil)
	tk := h.task("hi")
	bad := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{}, &llm.Error{Message: "custom: Upstream response stream was interrupted", Retryable: true}
	}}
	good := &fakeLLM{script: func(_ int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "hello from " + req.Model}, nil
	}}
	err := h.agent.Start(Input{Task: tk, Client: bad, Model: "fake-model", Auto: true,
		Fallbacks: []Fallback{{Client: good, Model: "backup-model"}}})
	if err != nil {
		t.Fatal(err)
	}
	done := h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait()
	if n := len(bad.requests()); n != 3 {
		t.Errorf("primary attempts = %d, want 3", n)
	}
	if done.Model != "backup-model" {
		t.Errorf("task model = %q", done.Model)
	}
	ms := h.messages(tk.ThreadID)
	if got := ms[len(ms)-1].Content; got != "hello from backup-model" {
		t.Fatalf("answer = %q", got)
	}
	if !hasTitle(stepTitles(h), "retrying (3/3) with backup-model") {
		t.Errorf("steps = %v", stepTitles(h))
	}
}

// When every retry fails, the text already shown is saved and the task fails
// with a readable error.
func TestFinalFailureKeepsPartialText(t *testing.T) {
	fastRetries(t)
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(n int, _ llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			_ = onDelta(llm.Delta{Text: "Here is the start of"})
		}
		return llm.Message{}, &llm.Error{Message: "custom: stream ended early", Retryable: true}
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	failed := h.waitStatus(tk.ID, contracts.TaskFailed)
	h.agent.Wait()
	if n := len(fake.requests()); n != 1+len(retryBackoff) {
		t.Errorf("attempts = %d", n)
	}
	if !strings.Contains(failed.Error, "The model request failed") {
		t.Errorf("error = %q", failed.Error)
	}
	// The partial text of the first attempt was reset away; nothing else was
	// shown, so no message is saved.
	for _, m := range h.messages(tk.ThreadID) {
		if m.Role == "assistant" {
			t.Fatalf("unexpected assistant message %q", m.Content)
		}
	}

	// A failure after text was kept (earlier turn) saves it.
	h2 := newHarness(t, nil)
	tk2 := h2.task("hi")
	fake2 := &fakeLLM{script: func(n int, _ llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			_ = onDelta(llm.Delta{Text: "Let me look that up."})
			return llm.Message{Role: "assistant", Content: "Let me look that up.", ToolCalls: []llm.ToolCall{call("c", "read_file", `{"file_id":"nope"}`)}}, nil
		}
		_ = onDelta(llm.Delta{Text: " Found"})
		return llm.Message{}, &llm.Error{Status: 401, Message: "custom returned 401: bad key"}
	}}
	if err := h2.start(tk2, fake2); err != nil {
		t.Fatal(err)
	}
	failed2 := h2.waitStatus(tk2.ID, contracts.TaskFailed)
	h2.agent.Wait()
	if !strings.Contains(failed2.Error, "rejected the API key") {
		t.Errorf("error = %q", failed2.Error)
	}
	ms := h2.messages(tk2.ThreadID)
	if last := ms[len(ms)-1]; last.Role != "assistant" || last.Content != "Let me look that up. Found" {
		t.Fatalf("partial = %+v", last)
	}
}

// A message injected and saved before the run loaded its history is already
// in the conversation: draining the inbox must not add it a second time.
func TestInboxSkipsMessagesAlreadyInHistory(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("first")
	r := &run{in: Input{Task: tk}, histIDs: map[string]bool{"seen": true}}
	r.inbox = []contracts.Message{
		{ID: "seen", ThreadID: tk.ThreadID, Role: "user", Content: "already in history"},
		{ID: "new", ThreadID: tk.ThreadID, Role: "user", Content: "fresh"},
	}
	got := h.agent.takeInbox(r, nil)
	if len(got) != 1 || got[0].Content != "fresh" {
		t.Fatalf("takeInbox = %+v", got)
	}
}
