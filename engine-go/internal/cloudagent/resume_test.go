package cloudagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

// A hub shutdown (redeploy) leaves the running task unfinished instead of failing it, and a run
// started with Resumed tells the model to continue where it stopped.
func TestShutdownLeavesTaskForResume(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("write a long report")
	started := make(chan struct{})
	block := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		_ = onDelta(llm.Delta{Text: "Part one of the report. "})
		close(started)
		<-time.After(time.Hour)
		return llm.Message{}, nil
	}}
	block2 := blockingStream{block}
	if err := h.start(tk, block2); err != nil {
		t.Fatal(err)
	}
	<-started
	h.agent.Close()
	cur, err := h.st.GetTask(context.Background(), h.user, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if contracts.TaskTerminal(cur.Status) {
		t.Fatalf("task ended on shutdown: %q %q", cur.Status, cur.Error)
	}
	paused := false
	for _, e := range h.em.all() {
		if title, _ := e.Payload["title"].(string); strings.Contains(title, "Synus is updating") {
			paused = true
		}
	}
	if !paused {
		t.Fatalf("no pause step: %v", h.em.kinds())
	}

	// The next process continues it.
	h2 := &harness{t: t, st: h.st, em: &fakeEmitter{}, mem: h.mem, fs: h.fs, user: h.user}
	h2.agent = New(Config{Store: h.st, Emit: h2.em, Memory: h.mem, Files: h.fs, Tools: h.agent.cfg.Tools})
	t.Cleanup(h2.agent.Close)
	fake := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "Part two."}, nil
	}}
	if err := h2.agent.Start(Input{Task: cur, Client: fake, Model: "fake-model", Resumed: true}); err != nil {
		t.Fatal(err)
	}
	h2.waitStatus(tk.ID, contracts.TaskDone)
	reqs := fake.requests()
	if len(reqs) == 0 || !strings.Contains(reqs[0].Messages[0].Content, "Synus was updated while you were working") {
		t.Fatalf("resume note missing from the system prompt")
	}
	// The partial text from before the restart is in the history.
	hist := ""
	for _, m := range reqs[0].Messages {
		hist += m.Content
	}
	if !strings.Contains(hist, "Part one of the report.") {
		t.Fatalf("partial reply not in history")
	}
}

// blockingStream makes the fake model honour ctx (the hub shutting down cancels it).
type blockingStream struct{ f *fakeLLM }

func (b blockingStream) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	type res struct {
		m   llm.Message
		u   llm.Usage
		err error
	}
	ch := make(chan res, 1)
	go func() {
		m, u, err := b.f.Stream(ctx, req, onDelta)
		ch <- res{m, u, err}
	}()
	select {
	case r := <-ch:
		return r.m, r.u, r.err
	case <-ctx.Done():
		return llm.Message{}, llm.Usage{}, ctx.Err()
	}
}
func (b blockingStream) ListModels(ctx context.Context) ([]string, error) { return nil, nil }
