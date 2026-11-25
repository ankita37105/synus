package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// autoEnv is a pool env whose server can use the hub LLM proxy (so its Auto
// pick and failover see the hub keys ka and kb).
func autoEnv(t *testing.T) *poolEnv {
	t.Helper()
	p := newPoolEnv(t, nil)
	caps := []string{wire.CapHubLLM}
	if _, err := p.st.UpdateNode(context.Background(), p.uid, p.nodeID, contracts.NodePatch{Caps: &caps}); err != nil {
		t.Fatal(err)
	}
	return p
}

// An Auto run whose key is out of plan quota moves to the owner's other key
// within the same request, and the used-up key is skipped from then on.
func TestAutoRun_QuotaFailsOverToOtherKey(t *testing.T) {
	p := autoEnv(t)
	p.task("auto1", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "auto1", Secret: "ka", Auto: true})
	p.a.set("quota")
	for _, stream := range []bool{false, true} {
		body := `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`
		if stream {
			body = `{"model":"gpt-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		}
		code, raw := p.call("POST", pChat, tok, nil, body)
		if code != 200 || !strings.Contains(raw, "from-B") {
			t.Fatalf("stream=%v: %d %s", stream, code, raw)
		}
	}
	if p.a.n() != 1 {
		t.Fatalf("the used-up key was called %d times, want 1 (key-wide cooldown)", p.a.n())
	}
	// Every model of the key is out, not only the one that failed: a call on
	// another model of ka goes straight to kb.
	if code, raw := p.call("POST", pChat, tok, nil, `{"model":"gpt-z","messages":[{"role":"user","content":"hi"}]}`); code != 200 || !strings.Contains(raw, "from-B") || p.a.n() != 1 {
		t.Fatalf("other model on the used-up key: %d %s (a calls %d)", code, raw, p.a.n())
	}
	// The shared health shows it (pools and the Auto pick read the same state).
	_, m := p.do("GET", "/api/pools/"+p.poolID+"/health", p.tok, nil)
	if h0 := m["members"].([]any)[0].(map[string]any); h0["state"] != "cooldown" || !strings.Contains(h0["last_error"].(string), "quota") {
		t.Fatalf("health = %v", h0)
	}
}

// A run on a fixed model never moves to another key: the error is returned
// as the provider sent it.
func TestFixedRun_QuotaDoesNotFailOver(t *testing.T) {
	p := autoEnv(t)
	p.task("fixed1", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "fixed1", Secret: "ka"})
	p.a.set("quota")
	code, raw := p.call("POST", pChat, tok, nil, `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`)
	if code != 429 || !strings.Contains(raw, "daily limit") || p.b.n() != 0 {
		t.Fatalf("%d %s (b calls %d)", code, raw, p.b.n())
	}
}

// A model that refuses the request (a 4xx such as an unsupported value) is
// skipped for the next model: the user never sees one model's refusal while
// another can answer.
func TestAutoRun_BadRequestFailsOverToNextModel(t *testing.T) {
	p := autoEnv(t)
	p.task("auto2", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "auto2", Secret: "ka", Auto: true})
	p.a.set("400")
	code, raw := p.call("POST", pChat, tok, nil, `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || !strings.Contains(raw, "from-B") {
		t.Fatalf("%d %s (b calls %d)", code, raw, p.b.n())
	}
}

// A provider that rejects the reasoning settings gets the request again
// without them, on the same model (fixed and Auto runs alike).
func TestRun_ReasoningRejectRetriesWithoutReasoning(t *testing.T) {
	p := autoEnv(t)
	p.task("fixed2", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "fixed2", Secret: "ka"})
	p.a.set("reasoning400")
	for _, stream := range []bool{false, true} {
		body := `{"model":"gpt-a","reasoning_effort":"medium","chat_template_kwargs":{"reasoning_effort":"medium"},"messages":[{"role":"user","content":"hi"}]}`
		if stream {
			body = `{"model":"gpt-a","stream":true,"reasoning_effort":"medium","messages":[{"role":"user","content":"hi"}]}`
		}
		code, raw := p.call("POST", pChat, tok, nil, body)
		if code != 200 || !strings.Contains(raw, "from-A") {
			t.Fatalf("stream=%v: %d %s", stream, code, raw)
		}
	}
	if p.b.n() != 0 {
		t.Fatalf("fixed run moved to another key (%d calls)", p.b.n())
	}
}

// A rate limited provider with many models does not use up the failover
// chain: after its first 429 the chain moves to the next provider.
func TestAutoRun_RateLimitedProviderSkippedForNextProvider(t *testing.T) {
	p := autoEnv(t)
	c := newMemberStub(t, "from-C")
	p.b.list = []string{"gpt-5-b1", "gpt-5-b2", "gpt-5-b3", "gpt-5-b4", "gpt-5-b5", "gpt-5-b6"}
	p.poolSecret(p.tok, "kc", c, "sk-cccccccccccc")
	p.task("auto3", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "auto3", Secret: "ka", Auto: true})
	p.a.set("quota")
	p.b.set("429")
	code, raw := p.call("POST", pChat, tok, nil, `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || !strings.Contains(raw, "from-C") {
		t.Fatalf("%d %s (a=%d b=%d c=%d)", code, raw, p.a.n(), p.b.n(), c.n())
	}
	if p.b.n() != 1 {
		t.Fatalf("rate limited provider was called %d times, want 1", p.b.n())
	}
}

// When the only other provider is briefly cooling (an earlier rate limit) and
// the chosen key's quota is used up, the request still tries that provider
// instead of failing on the used-up key again.
func TestAutoRun_TriesCoolingProviderOverUsedUpKey(t *testing.T) {
	p := autoEnv(t)
	p.task("auto4", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "auto4", Secret: "ka", Auto: true})
	p.a.set("quota")
	p.b.set("429")
	if code, _ := p.call("POST", pChat, tok, nil, `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`); code != 429 {
		t.Fatalf("first call = %d, want 429 (both providers refuse)", code)
	}
	p.b.set("ok")
	code, raw := p.call("POST", pChat, tok, nil, `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || !strings.Contains(raw, "from-B") {
		t.Fatalf("%d %s (a=%d b=%d)", code, raw, p.a.n(), p.b.n())
	}
	if p.a.n() != 1 {
		t.Fatalf("used-up key called %d times, want 1", p.a.n())
	}
}
