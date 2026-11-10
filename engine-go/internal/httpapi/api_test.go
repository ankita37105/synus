package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/gateway"
	"github.com/nexus/engine/internal/store"
)

// ---- hand-written fakes ----

// fakeStore is an in-memory contracts.Store. Unused methods fall through to the
// embedded nil interface (they would panic, which would fail a test loudly).
type fakeStore struct {
	contracts.Store
	mu      sync.Mutex
	balance map[string]int64
	keys    []contracts.APIKey
	usage   []contracts.Usage
	events  []contracts.SyncEvent
	msgs    []contracts.Message
	debits  []int64
	credits []int64
	chunks  []contracts.Chunk
}

func newFakeStore() *fakeStore {
	return &fakeStore{balance: map[string]int64{}}
}

func (f *fakeStore) CreditBalance(_ context.Context, uid string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.balance[uid], nil
}

func (f *fakeStore) Debit(ctx context.Context, uid string, amt int64) error {
	if err := ctx.Err(); err != nil { // behave like a real DB driver
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.balance[uid] < amt {
		return errors.New("insufficient")
	}
	f.balance[uid] -= amt
	f.debits = append(f.debits, amt)
	return nil
}

func (f *fakeStore) AddCredit(ctx context.Context, uid string, amt int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.balance[uid] += amt
	f.credits = append(f.credits, amt)
	return nil
}

func (f *fakeStore) RecordUsage(ctx context.Context, u contracts.Usage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usage = append(f.usage, u)
	return nil
}

func (f *fakeStore) SaveKey(_ context.Context, k contracts.APIKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, k)
	return nil
}

func (f *fakeStore) ResolveKey(_ context.Context, uid, provider string) (contracts.APIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys {
		if k.UserID == uid && k.Provider == provider {
			return k, nil
		}
	}
	return contracts.APIKey{}, store.ErrNotFound
}

func (f *fakeStore) ListKeys(_ context.Context, uid string) ([]contracts.APIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.APIKey
	for _, k := range f.keys {
		if k.UserID == uid {
			k.EncSecret = nil // list never exposes secrets
			out = append(out, k)
		}
	}
	return out, nil
}

func (f *fakeStore) DeleteKey(_ context.Context, uid, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, k := range f.keys {
		if k.UserID == uid && k.ID == id {
			f.keys = append(f.keys[:i], f.keys[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

func (f *fakeStore) AppendEvent(ctx context.Context, _ string, e contracts.SyncEvent) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
	return int64(len(f.events)), nil
}

func (f *fakeStore) SaveMessage(ctx context.Context, _ string, m contracts.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, m)
	return nil
}

func (f *fakeStore) bal(uid string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.balance[uid]
}

func (f *fakeStore) HybridSearch(_ context.Context, _ string, _ string, _ []float32, k int) ([]contracts.Chunk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.chunks
	if len(out) > k {
		out = out[:k]
	}
	return out, nil
}

func (f *fakeStore) UpsertChunk(_ context.Context, _, _, _, _ string, _ []float32) error { return nil }

type fakeGateway struct {
	reply   string
	usage   contracts.Usage
	err     error
	calls   int
	lastReq contracts.ChatRequest
	// fn, when set, replaces the default behaviour entirely.
	fn func(ctx context.Context, req contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error)
}

func (g *fakeGateway) Chat(ctx context.Context, req contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error) {
	g.calls++
	g.lastReq = req
	if g.fn != nil {
		return g.fn(ctx, req, onDelta)
	}
	if g.err != nil {
		return contracts.Usage{}, g.err
	}
	onDelta(g.reply)
	return g.usage, nil
}

type fakeSupervisor struct {
	planErr error
	runErr  error
	ran     bool
}

func (s *fakeSupervisor) Plan(_ context.Context, goal string) (contracts.DAG, error) {
	if s.planErr != nil {
		return contracts.DAG{}, s.planErr
	}
	return contracts.DAG{Nodes: []contracts.DAGNode{
		{ID: "n1", Goal: goal},
		{ID: "n2", Goal: goal, DependsOn: []string{"n1"}},
	}}, nil
}

func (s *fakeSupervisor) Run(_ context.Context, _ string, d contracts.DAG, emit func(contracts.SyncEvent)) error {
	s.ran = true
	for _, n := range d.Nodes {
		emit(contracts.SyncEvent{Kind: "subagent_delta", Payload: []byte(`{"node":"` + n.ID + `"}`)})
	}
	return s.runErr
}

// ---- harness ----

var testSecret = []byte("test-secret-test-secret-test-1234")

type harness struct {
	h     http.Handler
	store *fakeStore
	gw    *fakeGateway
	sup   *fakeSupervisor
}

func newHarness() *harness {
	st := newFakeStore()
	gw := &fakeGateway{reply: "hello", usage: contracts.Usage{InTok: 10, OutTok: 5, CostMicroUSD: 100}}
	sup := &fakeSupervisor{}
	h := New(Deps{Store: st, Gateway: gw, Supervisor: sup, TokenSecret: testSecret})
	return &harness{h: h, store: st, gw: gw, sup: sup}
}

func tokenFor(uid string) string { return newTokenSigner(testSecret).issue(uid) }

func (hs *harness) do(method, path, uid string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if uid != "" {
		req.Header.Set("Authorization", "Bearer "+tokenFor(uid))
	}
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("bad json %q: %v", rec.Body.String(), err)
	}
	return m
}

// ---- auth middleware ----

func TestAuthRequired(t *testing.T) {
	hs := newHarness()
	cases := []struct{ method, path string }{
		{"GET", "/api/keys"},
		{"POST", "/api/keys"},
		{"DELETE", "/api/keys/abc"},
		{"GET", "/api/billing/balance"},
		{"POST", "/api/billing/checkout"},
		{"POST", "/api/agents/run"},
		{"POST", "/v1/chat/completions"},
		{"GET", "/api/threads"},
	}
	for _, c := range cases {
		rec := hs.do(c.method, c.path, "", map[string]any{})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: got %d want 401", c.method, c.path, rec.Code)
		}
	}
}

func TestAuthRejectsBadToken(t *testing.T) {
	hs := newHarness()
	forged := newTokenSigner([]byte("another-secret-another-secret-00")).issue("u1")
	for _, tok := range []string{"garbage", "a.b", tokenFor("u1") + "x", forged} {
		req := httptest.NewRequest("GET", "/api/keys", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		hs.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("token %q: got %d want 401", tok, rec.Code)
		}
	}
}

func TestAuthValidToken(t *testing.T) {
	hs := newHarness()
	rec := hs.do("GET", "/api/keys", "u1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d want 200: %s", rec.Code, rec.Body.String())
	}
}

// ---- chat hold + settle ----

func chatBody() map[string]any {
	return map[string]any{
		"model":    "gpt-test",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}
}

func chatHold() int64 {
	return estimateHoldMicroUSD("gpt-test", []oaiMessage{{Role: "user", Content: "hi"}}, 0)
}

func TestChatRejectsZeroBalance(t *testing.T) {
	hs := newHarness()
	rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("got %d want 402", rec.Code)
	}
	if hs.gw.calls != 0 {
		t.Fatalf("gateway must not be called without balance")
	}
}

func TestChatRejectsBalanceBelowHold(t *testing.T) {
	hs := newHarness()
	hs.store.balance["u1"] = chatHold() - 1
	rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("got %d want 402", rec.Code)
	}
	if hs.gw.calls != 0 {
		t.Fatalf("gateway must not be called when hold unaffordable")
	}
	if got := hs.store.bal("u1"); got != chatHold()-1 {
		t.Fatalf("balance changed on rejected request: %d", got)
	}
}

func TestChatValidation(t *testing.T) {
	hs := newHarness()
	hs.store.balance["u1"] = 1_000_000
	rec := hs.do("POST", "/v1/chat/completions", "u1", map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "x"}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing model: got %d want 400", rec.Code)
	}
	rec = hs.do("POST", "/v1/chat/completions", "u1", map[string]any{"model": "m"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty messages: got %d want 400", rec.Code)
	}
}

func TestChatSettle(t *testing.T) {
	hold := chatHold()
	const start = int64(1_000_000)
	cases := []struct {
		name    string
		cost    int64
		wantBal int64
	}{
		{"under hold refunds remainder", 100, start - 100},
		{"exact hold", hold, start - hold},
		{"over hold charges remainder", hold + 5000, start - (hold + 5000)},
		{"zero cost refunds all", 0, start},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			hs := newHarness()
			hs.store.balance["u1"] = start
			hs.gw.usage = contracts.Usage{InTok: 3, OutTok: 4, CostMicroUSD: c.cost}
			rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d want 200: %s", rec.Code, rec.Body.String())
			}
			if got := hs.store.bal("u1"); got != c.wantBal {
				t.Errorf("balance = %d want %d", got, c.wantBal)
			}
			// The hold is reserved first (first debit == hold).
			if len(hs.store.debits) == 0 || hs.store.debits[0] != hold {
				t.Errorf("first debit should be hold %d, got %v", hold, hs.store.debits)
			}
			if len(hs.store.usage) != 1 || hs.store.usage[0].UserID != "u1" {
				t.Errorf("expected one usage record for u1, got %+v", hs.store.usage)
			}
			resp := decode(t, rec)
			choices, _ := resp["choices"].([]any)
			if len(choices) != 1 {
				t.Fatalf("choices = %v", resp["choices"])
			}
			msg := choices[0].(map[string]any)["message"].(map[string]any)
			if msg["content"] != "hello" {
				t.Errorf("reply content = %v", msg["content"])
			}
		})
	}
}

func TestChatRefundsHoldOnGatewayError(t *testing.T) {
	hs := newHarness()
	hs.store.balance["u1"] = 1_000_000
	hs.gw.err = errors.New("upstream down")
	rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("got %d want 502", rec.Code)
	}
	if got := hs.store.bal("u1"); got != 1_000_000 {
		t.Errorf("hold not refunded: balance = %d", got)
	}
	if len(hs.store.usage) != 0 {
		t.Errorf("no usage should be recorded on error")
	}
}

func TestChatStreamSettlesAndEmitsDone(t *testing.T) {
	hs := newHarness()
	hs.store.balance["u1"] = 1_000_000
	body := chatBody()
	body["stream"] = true
	rec := hs.do("POST", "/v1/chat/completions", "u1", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d want 200", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("data: [DONE]")) {
		t.Errorf("missing [DONE] sentinel: %s", rec.Body.String())
	}
	if got := hs.store.bal("u1"); got != 1_000_000-100 {
		t.Errorf("balance = %d want %d", got, 1_000_000-100)
	}
}

func TestChatStreamGatewayErrorRefunds(t *testing.T) {
	hs := newHarness()
	hs.store.balance["u1"] = 1_000_000
	hs.gw.err = errors.New("boom")
	body := chatBody()
	body["stream"] = true
	hs.do("POST", "/v1/chat/completions", "u1", body)
	if got := hs.store.bal("u1"); got != 1_000_000 {
		t.Errorf("hold not refunded on stream error: balance = %d", got)
	}
}

// ---- keys ----

func TestKeysSaveListDelete(t *testing.T) {
	hs := newHarness()

	rec := hs.do("POST", "/api/keys", "u1", map[string]any{"kind": "byok", "provider": "OpenAI", "secret": "sk-secret-123"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("save: got %d: %s", rec.Code, rec.Body.String())
	}
	saved := decode(t, rec)
	id, _ := saved["id"].(string)
	if id == "" || saved["provider"] != "openai" {
		t.Fatalf("unexpected save response: %v", saved)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("sk-secret-123")) {
		t.Errorf("save response leaked the secret")
	}

	bad := []map[string]any{
		{"kind": "weird", "provider": "x", "secret": "s"},
		{"kind": "byok", "provider": "", "secret": "s"},
		{"kind": "byok", "provider": "x", "secret": "  "},
	}
	for _, b := range bad {
		if r := hs.do("POST", "/api/keys", "u1", b); r.Code != http.StatusBadRequest {
			t.Errorf("body %v: got %d want 400", b, r.Code)
		}
	}

	// List returns the key with no secret, scoped to the user.
	rec = hs.do("GET", "/api/keys", "u1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: got %d", rec.Code)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("sk-secret-123")) {
		t.Errorf("list leaked the secret")
	}
	keys, _ := decode(t, rec)["keys"].([]any)
	if len(keys) != 1 || keys[0].(map[string]any)["id"] != id {
		t.Fatalf("list = %v", keys)
	}
	other, _ := decode(t, hs.do("GET", "/api/keys", "u2", nil))["keys"].([]any)
	if len(other) != 0 {
		t.Errorf("u2 sees u1's keys: %v", other)
	}

	// Another tenant cannot delete it.
	if r := hs.do("DELETE", "/api/keys/"+id, "u2", nil); r.Code != http.StatusNotFound {
		t.Errorf("cross-tenant delete: got %d want 404", r.Code)
	}
	// Owner can; a repeat delete is 404.
	if r := hs.do("DELETE", "/api/keys/"+id, "u1", nil); r.Code != http.StatusOK {
		t.Errorf("delete: got %d want 200", r.Code)
	}
	if r := hs.do("DELETE", "/api/keys/"+id, "u1", nil); r.Code != http.StatusNotFound {
		t.Errorf("repeat delete: got %d want 404", r.Code)
	}
	left, _ := decode(t, hs.do("GET", "/api/keys", "u1", nil))["keys"].([]any)
	if len(left) != 0 {
		t.Errorf("key still listed after delete: %v", left)
	}
}

// ---- billing ----

func TestCheckoutCreditsKnownPack(t *testing.T) {
	t.Setenv(devFreeCreditsEnv, "1")
	hs := newHarness()
	rec := hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"product_id": "pack_starter", "gateway": "razorpay"})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	if got := hs.store.bal("u1"); got != products["pack_starter"].CreditMicroUSD {
		t.Errorf("balance = %d want %d", got, products["pack_starter"].CreditMicroUSD)
	}
	resp := decode(t, rec)
	if int64(resp["granted_microusd"].(float64)) != products["pack_starter"].CreditMicroUSD {
		t.Errorf("granted = %v", resp["granted_microusd"])
	}
	if int64(resp["balance_microusd"].(float64)) != products["pack_starter"].CreditMicroUSD {
		t.Errorf("balance_microusd = %v", resp["balance_microusd"])
	}
	if r := hs.do("GET", "/api/billing/balance", "u1", nil); r.Code != http.StatusOK {
		t.Errorf("balance: got %d", r.Code)
	}
}

func TestCheckoutExplicitAmountAndRejects(t *testing.T) {
	t.Setenv(devFreeCreditsEnv, "1")
	hs := newHarness()
	if r := hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"amount_microusd": 2_000_000}); r.Code != http.StatusOK {
		t.Fatalf("explicit amount: got %d", r.Code)
	}
	if got := hs.store.bal("u1"); got != 2_000_000 {
		t.Errorf("balance = %d want 2000000", got)
	}
	if r := hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"amount_microusd": 500_000}); r.Code != http.StatusBadRequest {
		t.Errorf("below $1 minimum: got %d want 400", r.Code)
	}
	if r := hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"product_id": "nope"}); r.Code != http.StatusBadRequest {
		t.Errorf("unknown product: got %d want 400", r.Code)
	}
	if r := hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"amount_microusd": -5}); r.Code != http.StatusBadRequest {
		t.Errorf("negative amount: got %d want 400", r.Code)
	}
	if got := hs.store.bal("u1"); got != 2_000_000 {
		t.Errorf("balance changed by rejected checkout: %d", got)
	}
}

// ---- agents/run ----

func TestAgentsRunHappyPath(t *testing.T) {
	hs := newHarness()
	rec := hs.do("POST", "/api/agents/run", "u1", map[string]any{"goal": "research x", "thread_id": "thr_1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	resp := decode(t, rec)
	if resp["thread_id"] != "thr_1" || resp["status"] != "done" || resp["nodes"].(float64) != 2 {
		t.Errorf("unexpected response: %v", resp)
	}
	if !hs.sup.ran {
		t.Errorf("supervisor.Run not invoked")
	}
	// start status + 2 deltas + done status
	if len(hs.store.events) != 4 {
		t.Fatalf("events = %d want 4", len(hs.store.events))
	}
	for _, e := range hs.store.events {
		if e.ThreadID != "thr_1" {
			t.Errorf("event thread = %q want thr_1", e.ThreadID)
		}
	}
	if hs.store.events[1].Kind != "subagent_delta" {
		t.Errorf("event[1] kind = %s", hs.store.events[1].Kind)
	}
}

func TestAgentsRunErrors(t *testing.T) {
	t.Run("empty goal", func(t *testing.T) {
		hs := newHarness()
		if r := hs.do("POST", "/api/agents/run", "u1", map[string]any{"goal": "  "}); r.Code != http.StatusBadRequest {
			t.Errorf("got %d want 400", r.Code)
		}
	})
	t.Run("plan error", func(t *testing.T) {
		hs := newHarness()
		hs.sup.planErr = errors.New("nope")
		if r := hs.do("POST", "/api/agents/run", "u1", map[string]any{"goal": "g"}); r.Code != http.StatusBadGateway {
			t.Errorf("got %d want 502", r.Code)
		}
		if hs.sup.ran {
			t.Errorf("Run must not execute after plan failure")
		}
	})
	t.Run("run error", func(t *testing.T) {
		hs := newHarness()
		hs.sup.runErr = errors.New("node failed")
		if r := hs.do("POST", "/api/agents/run", "u1", map[string]any{"goal": "g"}); r.Code != http.StatusBadGateway {
			t.Errorf("got %d want 502", r.Code)
		}
	})
	t.Run("no supervisor", func(t *testing.T) {
		h := New(Deps{Store: newFakeStore(), Gateway: &fakeGateway{}, TokenSecret: testSecret})
		req := httptest.NewRequest("POST", "/api/agents/run", bytes.NewBufferString(`{"goal":"g"}`))
		req.Header.Set("Authorization", "Bearer "+tokenFor("u1"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("got %d want 503", rec.Code)
		}
	})
}

// ---- hold sizing, BYOK, disconnects, drain ----

type fakeEmbedder struct{}

func (fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1}
	}
	return out, nil
}
func (fakeEmbedder) Dim() int { return 1 }

// gatewayStyleInTok mirrors the real gateway fallback prompt estimate
// (runes/4 rounded up + 4 per message) over what it actually received.
func gatewayStyleInTok(msgs []contracts.Message) int {
	n := 0
	for _, m := range msgs {
		n += (utf8.RuneCountInString(m.Content)+3)/4 + 4
	}
	return n
}

func TestChatHoldCoversMaxTokensCost(t *testing.T) {
	big := strings.Repeat("lorem ipsum dolor sit amet ", 400) // ~10.8KB per chunk
	cases := []struct {
		model     string
		maxTokens int
		wantOut   int
	}{
		{"gpt-test", 0, gateway.DefaultMaxTokens},
		{"gpt-4o", 4000, 4000},
		{"claude-opus-4", 100000, gateway.MaxMaxTokens},
		{"meta-llama/llama-3.1-70b", 8192, gateway.MaxMaxTokens},
	}
	for _, c := range cases {
		c := c
		t.Run(c.model, func(t *testing.T) {
			st := newFakeStore()
			st.balance["u1"] = 1_000_000_000
			for i := 0; i < ragTopK; i++ {
				st.chunks = append(st.chunks, contracts.Chunk{ID: "c", Body: big})
			}
			var cost int64
			gw := &fakeGateway{}
			gw.fn = func(_ context.Context, req contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error) {
				if req.MaxTokens != c.wantOut {
					t.Errorf("MaxTokens passed = %d want %d", req.MaxTokens, c.wantOut)
				}
				onDelta("ok")
				in := gatewayStyleInTok(req.Messages)
				cost = gateway.EstimateMicroUSD(req.Model, in, req.MaxTokens) // worst case: full output
				return contracts.Usage{InTok: in, OutTok: req.MaxTokens, CostMicroUSD: cost}, nil
			}
			h := &harness{h: New(Deps{Store: st, Gateway: gw, Embedder: fakeEmbedder{}, TokenSecret: testSecret}), store: st, gw: gw}
			body := map[string]any{
				"model":      c.model,
				"max_tokens": c.maxTokens,
				"messages":   []map[string]string{{"role": "user", "content": strings.Repeat("question ", 300)}},
			}
			rec := h.do("POST", "/v1/chat/completions", "u1", body)
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
			}
			if len(st.debits) != 1 {
				t.Fatalf("expected only the hold debit (hold must cover cost), got %v (cost %d)", st.debits, cost)
			}
			if st.debits[0] < cost {
				t.Errorf("hold %d < actual cost %d", st.debits[0], cost)
			}
			if got := st.bal("u1"); got != 1_000_000_000-cost {
				t.Errorf("balance = %d want %d", got, 1_000_000_000-cost)
			}
		})
	}
}

func TestChatBYOKSkipsBalanceAndHold(t *testing.T) {
	hs := newHarness()
	hs.store.keys = append(hs.store.keys, contracts.APIKey{
		ID: "k1", UserID: "u1", Kind: "byok", Provider: gateway.ProviderForModel("gpt-test"), EncSecret: []byte("sk-x"),
	})
	hs.gw.usage = contracts.Usage{InTok: 3, OutTok: 4, CostMicroUSD: 0}
	// Zero balance: a metered request would be rejected with 402.
	rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
	if rec.Code != http.StatusOK {
		t.Fatalf("byok with zero balance: got %d: %s", rec.Code, rec.Body.String())
	}
	if hs.gw.calls != 1 {
		t.Errorf("gateway calls = %d", hs.gw.calls)
	}
	if len(hs.store.debits) != 0 || len(hs.store.credits) != 0 {
		t.Errorf("byok must not hold/settle: debits=%v credits=%v", hs.store.debits, hs.store.credits)
	}
	if len(hs.store.usage) != 1 {
		t.Errorf("usage should still be recorded for byok")
	}

	// A nexus (wholesale) key for the provider is still metered.
	hs2 := newHarness()
	hs2.store.keys = append(hs2.store.keys, contracts.APIKey{ID: "k2", UserID: "u1", Kind: "nexus", Provider: "openai"})
	if rec := hs2.do("POST", "/v1/chat/completions", "u1", chatBody()); rec.Code != http.StatusPaymentRequired {
		t.Errorf("nexus key with zero balance: got %d want 402", rec.Code)
	}
}

func TestChatDrainsBalanceOnShortfall(t *testing.T) {
	hs := newHarness()
	hold := chatHold()
	hs.store.balance["u1"] = hold + 2000
	hs.gw.usage = contracts.Usage{InTok: 3, OutTok: 4, CostMicroUSD: hold + 5000}
	rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	if got := hs.store.bal("u1"); got != 0 {
		t.Errorf("balance = %d want 0 (drained)", got)
	}
	if len(hs.store.debits) != 2 || hs.store.debits[0] != hold || hs.store.debits[1] != 2000 {
		t.Errorf("debits = %v want [%d 2000]", hs.store.debits, hold)
	}
	if len(hs.store.usage) != 1 {
		t.Errorf("usage not recorded")
	}
}

// serveCtx runs a chat request under a caller-controlled context.
func serveCtx(hs *harness, ctx context.Context, body map[string]any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(body)
	req := httptest.NewRequest("POST", "/v1/chat/completions", &buf).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+tokenFor("u1"))
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	return rec
}

func TestChatDisconnectAfterSuccessStillSettles(t *testing.T) {
	for _, stream := range []bool{false, true} {
		hs := newHarness()
		const start = int64(1_000_000)
		hs.store.balance["u1"] = start
		ctx, cancel := context.WithCancel(context.Background())
		hs.gw.fn = func(_ context.Context, _ contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error) {
			onDelta("full reply")
			cancel() // client goes away just as the upstream finishes
			return contracts.Usage{InTok: 3, OutTok: 4, CostMicroUSD: 100}, nil
		}
		body := chatBody()
		body["stream"] = stream
		serveCtx(hs, ctx, body)
		cancel()
		if got := hs.store.bal("u1"); got != start-100 {
			t.Errorf("stream=%v: balance = %d want %d (hold refund lost on disconnect)", stream, got, start-100)
		}
		if len(hs.store.usage) != 1 {
			t.Errorf("stream=%v: usage not recorded after disconnect", stream)
		}
		assistant := 0
		for _, m := range hs.store.msgs {
			if m.Role == "assistant" {
				assistant++
			}
		}
		if assistant != 1 {
			t.Errorf("stream=%v: assistant reply not persisted after disconnect", stream)
		}
	}
}

func TestChatDisconnectMidStreamChargesStreamedOutput(t *testing.T) {
	hs := newHarness()
	const start = int64(1_000_000)
	hs.store.balance["u1"] = start
	partial := strings.Repeat("x", 400) // 100 estimated output tokens
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hs.gw.fn = func(ctx context.Context, _ contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error) {
		onDelta(partial)
		cancel()
		return contracts.Usage{}, ctx.Err()
	}
	body := chatBody()
	body["stream"] = true
	serveCtx(hs, ctx, body)

	in := estimateInputTokens([]oaiMessage{{Role: "user", Content: "hi"}})
	want := gateway.EstimateMicroUSD("gpt-test", in, 100)
	if want <= 0 {
		t.Fatalf("bad test setup: estimate %d", want)
	}
	if got := hs.store.bal("u1"); got != start-want {
		t.Errorf("balance = %d want %d (charge for streamed output, refund rest)", got, start-want)
	}
	if len(hs.store.usage) != 1 || hs.store.usage[0].OutTok != 100 || hs.store.usage[0].CostMicroUSD != want {
		t.Errorf("usage = %+v", hs.store.usage)
	}
}

func TestChatGatewayErrorAfterPartialOutputNonStream(t *testing.T) {
	hs := newHarness()
	const start = int64(1_000_000)
	hs.store.balance["u1"] = start
	hs.gw.fn = func(_ context.Context, _ contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error) {
		onDelta(strings.Repeat("y", 40))
		return contracts.Usage{}, errors.New("upstream reset")
	}
	rec := hs.do("POST", "/v1/chat/completions", "u1", chatBody())
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("got %d want 502", rec.Code)
	}
	in := estimateInputTokens([]oaiMessage{{Role: "user", Content: "hi"}})
	want := gateway.EstimateMicroUSD("gpt-test", in, 10)
	if got := hs.store.bal("u1"); got != start-want {
		t.Errorf("balance = %d want %d", got, start-want)
	}
}

// ---- checkout must not mint credit in production ----

func TestCheckoutRefusesToMintWithoutDevFlag(t *testing.T) {
	t.Setenv(devFreeCreditsEnv, "")
	hs := newHarness()
	for _, body := range []map[string]any{
		{"product_id": "pack_pro", "gateway": "razorpay"},
		{"amount_microusd": 9_000_000_000},
	} {
		// No gateway configured and no dev flag: refuse (503), or 400 for an
		// out-of-range custom amount. Never 2xx, never credit.
		rec := hs.do("POST", "/api/billing/checkout", "u1", body)
		if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusBadRequest {
			t.Fatalf("got %d want 503/400: %s", rec.Code, rec.Body.String())
		}
	}
	if got := hs.store.bal("u1"); got != 0 {
		t.Errorf("checkout minted credit without payment: balance = %d", got)
	}
	if len(hs.store.credits) != 0 {
		t.Errorf("AddCredit called: %v", hs.store.credits)
	}
	// Any value other than exactly "1" is not the dev flag.
	t.Setenv(devFreeCreditsEnv, "true")
	hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"product_id": "pack_starter"})
	if got := hs.store.bal("u1"); got != 0 {
		t.Errorf("non-1 flag minted credit: %d", got)
	}
}

func TestCheckoutDevFlagCapsGrant(t *testing.T) {
	t.Setenv(devFreeCreditsEnv, "1")
	hs := newHarness()
	rec := hs.do("POST", "/api/billing/checkout", "u1", map[string]any{"amount_microusd": 500_000_000})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	if got := hs.store.bal("u1"); got != devFreeCreditCapMicroUSD {
		t.Errorf("balance = %d want cap %d", got, devFreeCreditCapMicroUSD)
	}
}
