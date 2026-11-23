package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// shrinkStale makes the stale timers test-sized (restored on cleanup).
func shrinkStale(t *testing.T, stale, keepAlive time.Duration) {
	t.Helper()
	oa, ob, om, ok := autoStaleAfter, autoChainBudget, autoMinAttempt, autoKeepAliveEvery
	autoStaleAfter, autoChainBudget, autoMinAttempt, autoKeepAliveEvery = stale, 10*time.Second, 10*time.Millisecond, keepAlive
	t.Cleanup(func() { autoStaleAfter, autoChainBudget, autoMinAttempt, autoKeepAliveEvery = oa, ob, om, ok })
}

const streamBody = `{"model":"gpt-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`

func (p *poolEnv) memberHealth(i int) map[string]any {
	p.t.Helper()
	_, m := p.do("GET", "/api/pools/"+p.poolID+"/health", p.tok, nil)
	return m["members"].([]any)[i].(map[string]any)
}

// An Auto stream whose provider never answers (no headers, or only comments)
// fails over to the next candidate, and the silent model is skipped afterwards.
func TestAutoStale_HangFailsOverAndCoolsModel(t *testing.T) {
	for _, mode := range []string{"hang", "hangsse"} {
		t.Run(mode, func(t *testing.T) {
			shrinkStale(t, 250*time.Millisecond, time.Hour)
			p := autoEnv(t)
			p.task("st1", contracts.TaskRunning, "ka", "gpt-a")
			tok := p.scopedToken(llmClaims{Task: "st1", Secret: "ka", Auto: true})
			p.a.set(mode)
			start := time.Now()
			code, raw := p.call("POST", pChat, tok, nil, streamBody)
			if code != 200 || !strings.Contains(raw, "from-B") || strings.Contains(raw, "ping") {
				t.Fatalf("%d %s", code, raw)
			}
			if d := time.Since(start); d < 200*time.Millisecond || d > 5*time.Second {
				t.Fatalf("failover took %v", d)
			}
			// The stale model is cooling (20 min), only that model: health says why.
			h0 := p.memberHealth(0)
			if h0["state"] != "cooldown" || !strings.Contains(h0["last_error"].(string), "unresponsive") {
				t.Fatalf("health = %v", h0)
			}
			// The next request does not touch it again.
			if code, raw := p.call("POST", pChat, tok, nil, streamBody); code != 200 || !strings.Contains(raw, "from-B") || p.a.n() != 1 {
				t.Fatalf("second: %d %s (a calls %d)", code, raw, p.a.n())
			}
		})
	}
}

// With nothing else to fail over to, the client gets a clear gateway-timeout
// error naming the model.
func TestAutoStale_NoOtherCandidateGivesClear504(t *testing.T) {
	shrinkStale(t, 150*time.Millisecond, time.Hour)
	p := autoEnv(t)
	p.task("st2", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "st2", Secret: "ka", Auto: true})
	p.a.set("hang")
	p.b.set("hang")
	code, raw := p.call("POST", pChat, tok, nil, streamBody)
	if code != 504 || !strings.Contains(raw, "did not respond") || !strings.Contains(raw, "model ") || !strings.Contains(raw, "upstream_timeout") {
		t.Fatalf("%d %s", code, raw)
	}
}

// While the proxy waits and fails over, a streaming client gets keep-alives
// (SSE comments on the OpenAI wire); the answer still arrives in the same stream.
func TestAutoStale_KeepAliveWhileFailingOver(t *testing.T) {
	shrinkStale(t, 500*time.Millisecond, 100*time.Millisecond)
	p := autoEnv(t)
	p.task("st3", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "st3", Secret: "ka", Auto: true})
	p.a.set("hang")
	code, raw := p.call("POST", pChat, tok, nil, streamBody)
	if code != 200 || !strings.Contains(raw, ": ping") || !strings.Contains(raw, "from-B") {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Index(raw, ": ping") > strings.Index(raw, "from-B") {
		t.Fatalf("keep-alive must precede the answer: %s", raw)
	}
	// Everything silent: the status is already committed, so the failure is an
	// in-stream error event, not a broken body.
	p.b.set("hang")
	p.a.set("hang")
	p.task("st3b", contracts.TaskRunning, "ka", "gpt-a")
	tok = p.scopedToken(llmClaims{Task: "st3b", Secret: "ka", Auto: true})
	code, raw = p.call("POST", pChat, tok, nil, streamBody)
	if code != 200 || !strings.Contains(raw, ": ping") || !strings.Contains(raw, `data: {"error"`) || !strings.Contains(raw, "did not respond") {
		t.Fatalf("%d %s", code, raw)
	}
}

// A fixed-model run is never stale-aborted or failed over; a non-stream Auto
// request is not bounded either (headers come with the finished answer).
func TestAutoStale_OnlyStreamingAutoRunsAreBounded(t *testing.T) {
	if bodyStreams([]byte(`{"stream":false}`)) || !bodyStreams([]byte(`{"stream":true}`)) || bodyStreams([]byte(`x`)) {
		t.Fatal("bodyStreams")
	}
	shrinkStale(t, 100*time.Millisecond, time.Hour)
	p := autoEnv(t)
	p.task("st4", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "st4", Secret: "ka"}) // fixed model
	p.a.set("ok")
	if code, raw := p.call("POST", pChat, tok, nil, streamBody); code != 200 || !strings.Contains(raw, "from-A") {
		t.Fatalf("%d %s", code, raw)
	}
}

// The Anthropic wire gets the official ping event, and a late failure is an
// error event of that wire.
func TestKAWriter_AnthropicPingAndError(t *testing.T) {
	old := autoKeepAliveEvery
	autoKeepAliveEvery = 20 * time.Millisecond
	defer func() { autoKeepAliveEvery = old }()
	rec := httptest.NewRecorder()
	k := newKAWriter(rec, wireAnthropic)
	time.Sleep(100 * time.Millisecond)
	llmErr(k, wireAnthropic, 504, "upstream_timeout", "the model provider did not respond")
	k.finish()
	out := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(out, "event: ping") || !strings.Contains(out, "event: error") || !strings.Contains(out, "did not respond") {
		t.Fatalf("%d %s", rec.Code, out)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type %q", ct)
	}
}

// Without a keep-alive the handler's own status and headers pass through.
func TestKAWriter_PassThroughBeforeFirstPing(t *testing.T) {
	rec := httptest.NewRecorder()
	k := newKAWriter(rec, wireOpenAI)
	llmErr(k, wireOpenAI, 504, "upstream_timeout", "slow")
	k.finish()
	if rec.Code != 504 || !strings.Contains(rec.Body.String(), "upstream_timeout") || rec.Header().Get("Content-Type") == "" {
		t.Fatalf("%d %s %v", rec.Code, rec.Body.String(), rec.Header())
	}
}
