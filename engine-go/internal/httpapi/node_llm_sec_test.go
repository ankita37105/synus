package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestNodeLLM_OnlyLLMTokenAccepted(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm-tok@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	n, nodeTok := e.nodeWithTokens(tok, "vps")
	_, lt := e.nodeTokens(n)
	if lt == nodeTok || strings.Contains(lt, nodeTok) {
		t.Fatal("the LLM token must be independent of the node token")
	}
	body := `{"messages":[{"role":"user","content":"x"}]}`
	before := e.stub.count()

	// The node token is refused by the proxy (both header styles).
	if code, _ := e.call("POST", pChat, nodeTok, nil, body); code != 401 {
		t.Fatalf("node token on proxy: %d", code)
	}
	if code, _ := e.call("POST", pMsgs, "", map[string]string{"x-api-key": nodeTok}, body); code != 401 {
		t.Fatalf("node token in x-api-key: %d", code)
	}
	// A forged / tampered LLM token is refused.
	if code, _ := e.call("POST", pChat, lt+"x", nil, body); code != 401 {
		t.Fatalf("tampered: %d", code)
	}
	if code, _ := e.call("POST", pChat, "snl_"+strings.Repeat("A", 40)+".sig", nil, body); code != 401 {
		t.Fatalf("forged: %d", code)
	}
	// The LLM token works on the proxy ...
	if code, raw := e.call("POST", pChat, lt, nil, body); code != 200 {
		t.Fatalf("llm token on proxy: %d %s", code, raw)
	}
	// ... and nowhere else under /api/node, nor on the link websocket, nor to mint more tokens.
	for _, c := range [][2]string{{"GET", "/api/node/link"}, {"GET", "/api/node/files/x"}, {"POST", "/api/node/files"}, {"POST", "/api/node/llm-token"}} {
		if code, _ := e.call(c[0], c[1], lt, nil, ""); code != 401 {
			t.Errorf("%s %s with an LLM token = %d, want 401", c[0], c[1], code)
		}
	}
	if got := e.stub.count() - before; got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	// Issuing is stable for one node token, and different nodes get different tokens.
	if _, lt2 := e.nodeTokens(n); lt2 != lt {
		t.Error("LLM token should be stable for the same node token")
	}
	n2, _ := e.nodeWithTokens(tok, "vps2")
	if _, other := e.nodeTokens(n2); other == lt {
		t.Error("two nodes must not share an LLM token")
	}
}

func TestNodeLLM_TokenDiesWithNode(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm-del@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	n, lt := e.node(tok, "vps")
	body := `{"messages":[{"role":"user","content":"x"}]}`
	if code, _ := e.call("POST", pChat, lt, nil, body); code != 200 {
		t.Fatalf("before delete: %d", code)
	}
	if code, m := e.do("DELETE", "/api/nodes/"+n.id, tok, nil); code/100 != 2 {
		t.Fatalf("delete node: %d %v", code, m)
	}
	if code, _ := e.call("POST", pChat, lt, nil, body); code != 401 {
		t.Fatalf("after node deleted: %d", code)
	}
}

func TestNodeLLM_RateLimitBeforeBodyAndBodyCap(t *testing.T) {
	e := newLLMEnv(t, func(d *Deps) {
		d.NewLimiter = func(name string, limit int, window time.Duration) Limiter {
			if name == "node_llm" {
				return newRateLimiter(1, time.Minute, 16)
			}
			return nil
		}
	})
	tok := e.user("llm-cap@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	_, nt := e.node(tok, "vps")
	// Oversize body is refused (the one allowed call).
	big := `{"messages":[{"role":"user","content":"` + strings.Repeat("a", nodeLLMMaxBody+10) + `"}]}`
	if code, raw := e.call("POST", pChat, nt, nil, big); code != 413 {
		t.Fatalf("oversize: %d %.100s", code, raw)
	}
	// Over the rate limit the body is never read: a body that would be a 413 is a 429.
	if code, raw := e.call("POST", pChat, nt, nil, big); code != 429 || !strings.Contains(raw, "rate_limited") {
		t.Fatalf("limited oversize: %d %.100s", code, raw)
	}
}

func TestNodeLLM_DailyBudgetAndAudit(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	oldAudit, oldBudget := llmAuditf, nodeLLMBudgetFn
	llmAuditf = func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(f, a...))
	}
	nodeLLMBudgetFn = func() int { return 2 }
	t.Cleanup(func() { llmAuditf, nodeLLMBudgetFn = oldAudit, oldBudget })

	e := newLLMEnv(t, nil)
	tok := e.user("llm-budget@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	_, nt := e.node(tok, "vps")
	_, nt2 := e.node(tok, "vps2") // same user: shares the budget
	body := `{"model":"gpt-a","messages":[{"role":"user","content":"SECRET-PROMPT-TEXT"}]}`
	hdr := map[string]string{"X-Synus-Secret-Id": "k1"}
	for i, tk := range []string{nt, nt2} {
		if code, _ := e.call("POST", pChat, tk, hdr, body); code != 200 {
			t.Fatalf("call %d: %d", i, code)
		}
	}
	if code, raw := e.call("POST", pChat, nt, hdr, body); code != 429 || !strings.Contains(raw, "daily_budget_exceeded") || !strings.Contains(raw, "Daily model limit reached for hub keys") {
		t.Fatalf("over budget: %d %s", code, raw)
	}
	other := e.user("llm-budget2@example.com")
	e.hubSecret(other, "k2", "openai_chat")
	_, on := e.node(other, "ovps")
	if code, _ := e.call("POST", pChat, on, nil, body); code != 200 {
		t.Fatalf("another user budget is separate: %d", code)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 4 {
		t.Fatalf("audit lines = %d, want 4: %q", len(lines), lines)
	}
	uid := e.uidOf(tok)
	if !strings.Contains(lines[0], "user="+uid) || !strings.Contains(lines[0], "secret=k1") ||
		!strings.Contains(lines[0], "model=gpt-a") || !strings.Contains(lines[0], "status=200") || !strings.Contains(lines[0], "node=") {
		t.Errorf("audit line: %s", lines[0])
	}
	if !strings.Contains(lines[2], "status=429") {
		t.Errorf("rejected call audit: %s", lines[2])
	}
	for _, l := range lines {
		if strings.Contains(l, "SECRET-PROMPT-TEXT") || strings.Contains(l, llmStubKey) || strings.Contains(l, "snl_") {
			t.Errorf("audit line leaks content: %s", l)
		}
	}
}

func TestNodeLLM_TaskMustBeActive(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm-task@example.com")
	e.hubSecret(tok, "ka", "openai_chat")
	n, nt := e.node(tok, "vps")
	uid := e.uidOf(tok)
	body := `{"messages":[{"role":"user","content":"x"}]}`
	mk := func(id, status string) map[string]string {
		if _, err := e.st.CreateTask(context.Background(), contracts.Task{ID: id, UserID: uid, ThreadID: "t", NodeID: n.id,
			Status: status, StartedAt: time.Now(), FinishedAt: time.Now().Add(-3 * time.Minute), ModelSecretID: "ka"}); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"X-Synus-Task-Id": id}
	}
	for _, st := range []string{contracts.TaskQueued, contracts.TaskDone} {
		if code, raw := e.call("POST", pChat, nt, mk("task_"+st, st), body); code != 403 || !strings.Contains(raw, "task_not_active") {
			t.Errorf("%s task: %d %s", st, code, raw)
		}
	}
	for _, st := range []string{contracts.TaskRunning, contracts.TaskWaiting} {
		if code, raw := e.call("POST", pChat, nt, mk("task_"+st, st), body); code != 200 {
			t.Errorf("%s task: %d %s", st, code, raw)
		}
	}
	// Task-less calls keep working (the agent config carries no task id).
	if code, _ := e.call("POST", pChat, nt, nil, body); code != 200 {
		t.Errorf("task-less call: %d", code)
	}
}

func TestNodeLLM_PassthroughErrorScrubsKeyShapes(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm-scrub@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	_, nt := e.node(tok, "vps")
	// A provider that fails and echoes a DIFFERENT key-shaped string than the stored key.
	e.stub.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":"bad key; did you mean sk-proj-abcdef1234567890XYZ or Bearer abcdef1234567890zz ? exact: `+llmStubKey+`"}`)
	})
	code, raw := e.call("POST", pChat, nt, nil, `{"messages":[{"role":"user","content":"x"}]}`)
	if code != 401 {
		t.Fatalf("status %d %s", code, raw)
	}
	for _, leak := range []string{"sk-proj-abcdef", "abcdef1234567890zz", llmStubKey} {
		if strings.Contains(raw, leak) {
			t.Errorf("error body leaks %q: %s", leak, raw)
		}
	}
	if !strings.Contains(raw, "[redacted]") {
		t.Errorf("expected redaction marker: %s", raw)
	}
}

// usageStore persists the counter like the DB-backed store does.
type usageStore struct {
	*fakeStore
	mu   sync.Mutex
	n    map[string]int64
	fail bool
}

func (u *usageStore) IncrLLMUsage(_ context.Context, userID, day string, n int64) (int64, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fail {
		return 0, errors.New("db down")
	}
	u.n[userID+"|"+day] += n
	return u.n[userID+"|"+day], nil
}

func TestNodeLLM_BudgetPersisted(t *testing.T) {
	old := nodeLLMBudgetFn
	nodeLLMBudgetFn = func() int { return 2 }
	t.Cleanup(func() { nodeLLMBudgetFn = old })
	st := &usageStore{fakeStore: newFakeStore(), n: map[string]int64{}}
	s1 := &server{deps: Deps{Store: st}}
	s2 := &server{deps: Deps{Store: st}} // a second replica / a restart sees the same count
	ctx := context.Background()
	if !s1.spendLLMBudget(ctx, "u1") || !s2.spendLLMBudget(ctx, "u1") {
		t.Fatal("within budget refused")
	}
	if s1.spendLLMBudget(ctx, "u1") || s2.spendLLMBudget(ctx, "u1") {
		t.Fatal("persisted budget not shared across servers")
	}
	if !s1.spendLLMBudget(ctx, "u2") {
		t.Fatal("other user shares budget")
	}
	// DB failure falls back to the in-memory counter.
	st.fail = true
	s3 := &server{deps: Deps{Store: st}}
	if !s3.spendLLMBudget(ctx, "u1") || !s3.spendLLMBudget(ctx, "u1") || s3.spendLLMBudget(ctx, "u1") {
		t.Fatal("in-memory fallback wrong")
	}
	if d := secondsToUTCMidnight(time.Date(2026, 1, 1, 23, 59, 0, 0, time.UTC)); d != 60 {
		t.Fatalf("seconds to midnight = %d", d)
	}
	if nodeLLMDefaultBudget != 50000 || nodeLLMRateLimit != 3000 {
		t.Fatal("defaults changed")
	}
}
