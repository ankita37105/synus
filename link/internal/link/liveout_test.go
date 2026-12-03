package link

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func liveFrames(cs *capSender) []map[string]any { return agentEvents(cs, KindStepOutput) }

func waitLive(t *testing.T, cs *capSender, n int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f := liveFrames(cs); len(f) >= n {
			return f
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("want %d step_output frames, got %d", n, len(liveFrames(cs)))
	return nil
}

func withLiveTiming(t *testing.T, every time.Duration, chunk int) {
	t.Helper()
	oe, oc := liveOutputEvery, liveOutputChunk
	liveOutputEvery, liveOutputChunk = every, chunk
	t.Cleanup(func() { liveOutputEvery, liveOutputChunk = oe, oc })
}

func TestLiveOutputNotSentWithoutHubOptIn(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	t.Cleanup(func() { forgetLiveOutput(ts) })
	h.mapEvent(ts, sev(1, "tool.output", "tool", "terminal", "tool_call_id", "c1", "delta", "hello\n"))
	time.Sleep(50 * time.Millisecond)
	if n := len(liveFrames(cs)); n != 0 {
		t.Fatalf("old hub got %d step_output frames", n)
	}
}

func TestLiveOutputCoalescesPerStep(t *testing.T) {
	withLiveTiming(t, 100*time.Millisecond, 4<<10)
	h, cs, ts, _ := newAgentsHandler(t)
	t.Cleanup(func() { forgetLiveOutput(ts) })
	h.liveOutput.Store(true)
	h.mapEvent(ts, sev(1, "tool.output", "tool", "terminal", "tool_call_id", "c1", "delta", "a\n"))
	f := waitLive(t, cs, 1)
	if p := payload(f[0]); p["step_id"] != "c1" || p["text"] != "a\n" || p["task_id"] != "T1" {
		t.Fatalf("first frame %v", p)
	}
	h.mapEvent(ts, sev(2, "tool.output", "tool", "terminal", "tool_call_id", "c1", "delta", "b\n"))
	h.mapEvent(ts, sev(3, "tool.output", "tool", "terminal", "tool_call_id", "c1", "delta", "c\n"))
	if n := len(liveFrames(cs)); n != 1 {
		t.Fatalf("burst not coalesced: %d frames", n)
	}
	f = waitLive(t, cs, 2)
	if p := payload(f[1]); p["text"] != "b\nc\n" {
		t.Fatalf("coalesced frame %v", p)
	}
}

func TestLiveOutputChunkCapKeepsNewest(t *testing.T) {
	withLiveTiming(t, 50*time.Millisecond, 64)
	h, cs, ts, _ := newAgentsHandler(t)
	t.Cleanup(func() { forgetLiveOutput(ts) })
	h.liveOutput.Store(true)
	h.mapEvent(ts, sev(1, "tool.output", "tool_call_id", "c1", "delta", "x"))
	waitLive(t, cs, 1)
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("line of output\n")
	}
	b.WriteString("LAST\n")
	h.mapEvent(ts, sev(2, "tool.output", "tool_call_id", "c1", "delta", b.String()))
	f := waitLive(t, cs, 2)
	text, _ := payload(f[1])["text"].(string)
	if len(text) > 64 || !strings.HasSuffix(text, "LAST\n") {
		t.Fatalf("chunk %d bytes %q", len(text), text)
	}
}

func TestLiveOutputPendingDroppedWhenStepEnds(t *testing.T) {
	withLiveTiming(t, 100*time.Millisecond, 4<<10)
	h, cs, ts, _ := newAgentsHandler(t)
	t.Cleanup(func() { forgetLiveOutput(ts) })
	h.liveOutput.Store(true)
	h.mapEvent(ts, sev(1, "tool.started", "tool", "terminal", "tool_call_id", "c1", "preview", "npm i"))
	h.mapEvent(ts, sev(2, "tool.output", "tool", "terminal", "tool_call_id", "c1", "delta", "first\n"))
	h.mapEvent(ts, sev(3, "tool.output", "tool", "terminal", "tool_call_id", "c1", "delta", "pending\n"))
	h.mapEvent(ts, sev(4, "tool.completed", "tool", "terminal", "tool_call_id", "c1", "preview", "done"))
	time.Sleep(250 * time.Millisecond)
	f := liveFrames(cs)
	if len(f) != 1 || payload(f[0])["text"] != "first\n" {
		t.Fatalf("frames after step end: %v", f)
	}
}

func TestLiveOutputNeverBufferedWhileDisconnected(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	t.Cleanup(func() { forgetLiveOutput(ts) })
	h.liveOutput.Store(true)
	h.SetSession(nil)
	h.mapEvent(ts, sev(1, "tool.output", "tool_call_id", "c1", "delta", "lost\n"))
	h.mu.Lock()
	n := len(h.pending)
	h.mu.Unlock()
	if n != 0 {
		t.Fatalf("live output queued for reconnect: %d frames", n)
	}
	h.SetSession(cs)
	h.FlushPending()
	if len(liveFrames(cs)) != 0 {
		t.Fatal("stale live output sent after reconnect")
	}
}

func TestRunFrameLiveOutputAndCap(t *testing.T) {
	var d RunData
	if err := json.Unmarshal([]byte(`{"task_id":"T","live_output":true}`), &d); err != nil || !d.LiveOutput {
		t.Fatalf("run.live_output not read: %v %+v", err, d.LiveOutput)
	}
	found := false
	for _, c := range runCaps() {
		found = found || c == CapLiveOutput
	}
	if !found {
		t.Fatalf("runCaps lack %q", CapLiveOutput)
	}
}

func TestTailBytesRuneSafe(t *testing.T) {
	s := strings.Repeat("é", 100) // 2 bytes each
	got := tailBytes(s, 11)
	if !strings.HasPrefix(got, "é") || len(got) > 11 {
		t.Fatalf("tail %q", got)
	}
}
