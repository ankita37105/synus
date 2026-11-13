package httpapi

import (
	"bytes"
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
	"github.com/synus/hub/internal/hubkeys"
)

const llmStubKey = "sk-stub-HUBKEY-0123456789"

type llmStub struct {
	mu     sync.Mutex
	paths  []string
	auths  []string
	bodies []string
	srv    *httptest.Server
}

func newLLMStub(t *testing.T) *llmStub {
	t.Helper()
	s := &llmStub{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		auth := r.Header.Get("Authorization")
		if auth == "" {
			auth = "x-api-key " + r.Header.Get("x-api-key")
		}
		s.auths = append(s.auths, auth)
		s.bodies = append(s.bodies, string(b))
		s.mu.Unlock()
		stream := bytes.Contains(b, []byte(`"stream":true`))
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pong\"}}]}\n\ndata: [DONE]\n\n")
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)
		case strings.HasSuffix(r.URL.Path, "/messages"):
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"usage\":{\"input_tokens\":3}}}\n\n"+
					"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
					"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong\"}}\n\n"+
					"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
					"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
					"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				return
			}
			fmt.Fprint(w, `{"id":"m","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`)
		case strings.HasSuffix(r.URL.Path, "/models"):
			fmt.Fprint(w, `{"data":[{"id":"gpt-a"},{"id":"gpt-b"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *llmStub) last() (path, auth, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.paths) == 0 {
		return
	}
	i := len(s.paths) - 1
	return s.paths[i], s.auths[i], s.bodies[i]
}

func (s *llmStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.paths)
}

type llmEnv struct {
	*e2e
	stub *llmStub
}

func newLLMEnv(t *testing.T, tweak func(*Deps)) *llmEnv {
	t.Helper()
	// These tests exercise the legacy owner-wide token path (the compat mode, see llm_scope.go);
	// node_llm_pool_test.go covers the strict legacy mode and per-task tokens.
	t.Setenv("SYNUS_NODE_LLM_LEGACY_OPEN", "1")
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	e := newE2E(t, e2eOpts{tweak: func(d *Deps) {
		k, err := hubkeys.New(d.Store, []byte("0123456789abcdef0123456789abcdef"))
		if err != nil {
			t.Fatal(err)
		}
		d.HubKeys = k
		if tweak != nil {
			tweak(d)
		}
	}})
	return &llmEnv{e2e: e, stub: newLLMStub(t)}
}

// hubSecret stores a hub model key for tok's user.
func (e *llmEnv) hubSecret(tok, id, style string) {
	e.t.Helper()
	meta := map[string]any{"storage": "hub", "provider": "custom", "base_url": e.stub.srv.URL + "/v1", "api_style": style, "default_model": "m-default"}
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{"id": id, "kind": "model", "label": id, "meta": meta, "value": llmStubKey})
	e.expectStatus(201, "", code, m, "create hub secret")
}

// node registers a node for the user and returns it with its LLM-only token.
func (e *llmEnv) node(tok, name string) (*fakeNode, string) {
	e.t.Helper()
	n, _ := e.nodeWithTokens(tok, name)
	_, lt := e.nodeTokens(n)
	return n, lt
}

// nodeWithTokens registers a node and returns it with its node token.
func (e *llmEnv) nodeWithTokens(tok, name string) (*fakeNode, string) {
	e.t.Helper()
	n, jt := e.joinNode(tok, name)
	n.mustRegister(jt)
	return n, n.token
}

// nodeTokens returns the node token and the LLM token the hub issues for it.
func (e *llmEnv) nodeTokens(n *fakeNode) (nodeTok, llmTok string) {
	e.t.Helper()
	code, raw := e.call("POST", "/api/node/llm-token", n.token, nil, "")
	var out struct{ Token string }
	if code != 200 || json.Unmarshal([]byte(raw), &out) != nil || !strings.HasPrefix(out.Token, "snl_") {
		e.t.Fatalf("llm-token: %d %s", code, raw)
	}
	return n.token, out.Token
}

func (e *llmEnv) call(method, path, nodeTok string, hdr map[string]string, body string) (int, string) {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if nodeTok != "" {
		req.Header.Set("Authorization", "Bearer "+nodeTok)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const (
	pChat = "/api/node/llm/openai/v1/chat/completions"
	pMsgs = "/api/node/llm/anthropic/v1/messages"
)

func TestNodeLLM_PassthroughOpenAIChat(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm1@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	_, nt := e.node(tok, "vps")
	hdr := map[string]string{"X-Synus-Secret-Id": "k1"}

	code, raw := e.call("POST", pChat, nt, hdr, `{"messages":[{"role":"user","content":"ping"}],"stream":true}`)
	if code != 200 || !strings.Contains(raw, "pong") || !strings.Contains(raw, "[DONE]") {
		t.Fatalf("stream: %d %s", code, raw)
	}
	path, auth, body := e.stub.last()
	if path != "/v1/chat/completions" || auth != "Bearer "+llmStubKey {
		t.Fatalf("provider saw %s %s", path, auth)
	}
	if !strings.Contains(body, `"model":"m-default"`) {
		t.Fatalf("default model not filled: %s", body)
	}
	code, raw = e.call("POST", pChat, nt, hdr, `{"model":"x","messages":[{"role":"user","content":"ping"}]}`)
	if code != 200 || !strings.Contains(raw, `"pong"`) {
		t.Fatalf("non-stream: %d %s", code, raw)
	}
	if strings.Contains(raw, llmStubKey) || strings.Contains(raw, nt) {
		t.Fatal("key or node token leaked")
	}
	// No secret header: the owner's first hub key.
	if code, _ = e.call("POST", pChat, nt, nil, `{"messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatalf("default key: %d", code)
	}
	code, raw = e.call("GET", "/api/node/llm/openai/v1/models", nt, hdr, "")
	if code != 200 || !strings.Contains(raw, "gpt-a") {
		t.Fatalf("models: %d %s", code, raw)
	}
}

func TestNodeLLM_TranslateChatToAnthropicKey(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm2@example.com")
	e.hubSecret(tok, "ka", "anthropic_messages")
	_, nt := e.node(tok, "vps")
	hdr := map[string]string{"X-Synus-Secret-Id": "ka"}

	code, raw := e.call("POST", pChat, nt, hdr, `{"model":"claude-x","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"ping"}],"stream":true}`)
	if code != 200 || !strings.Contains(raw, `"content":"pong"`) || !strings.Contains(raw, "[DONE]") || !strings.Contains(raw, `"finish_reason":"stop"`) {
		t.Fatalf("stream: %d %s", code, raw)
	}
	path, auth, _ := e.stub.last()
	if path != "/v1/messages" || auth != "x-api-key "+llmStubKey {
		t.Fatalf("provider saw %s %s", path, auth)
	}
	code, raw = e.call("POST", pChat, nt, hdr, `{"model":"claude-x","messages":[{"role":"user","content":"ping"}]}`)
	var m struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if code != 200 || json.Unmarshal([]byte(raw), &m) != nil || len(m.Choices) != 1 || m.Choices[0].Message.Content != "pong" {
		t.Fatalf("non-stream: %d %s", code, raw)
	}
	// Anthropic endpoint against an anthropic key is a pass-through; x-api-key carries the node token.
	code, raw = e.call("POST", pMsgs, "", map[string]string{"x-api-key": nt, "X-Synus-Secret-Id": "ka"},
		`{"model":"claude-x","max_tokens":10,"messages":[{"role":"user","content":"ping"}],"stream":true}`)
	if code != 200 || !strings.Contains(raw, "message_stop") {
		t.Fatalf("messages passthrough: %d %s", code, raw)
	}
	// responses is not offered by a custom chat/anthropic provider.
	code, raw = e.call("POST", "/api/node/llm/openai/v1/responses", nt, hdr, `{"input":"x"}`)
	if code != 400 || !strings.Contains(raw, "unsupported_wire") {
		t.Fatalf("responses: %d %s", code, raw)
	}
}

func TestNodeLLM_TranslateMessagesToOpenAIKey(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm3@example.com")
	e.hubSecret(tok, "ko", "openai_chat")
	_, nt := e.node(tok, "vps")
	hdr := map[string]string{"X-Synus-Secret-Id": "ko"}

	code, raw := e.call("POST", pMsgs, nt, hdr, `{"model":"gpt-a","max_tokens":10,"system":"s","messages":[{"role":"user","content":[{"type":"text","text":"ping"}]}],"stream":true}`)
	if code != 200 || !strings.Contains(raw, "event: message_start") || !strings.Contains(raw, `"text":"pong"`) || !strings.Contains(raw, "message_stop") {
		t.Fatalf("stream: %d %s", code, raw)
	}
	if path, auth, _ := e.stub.last(); path != "/v1/chat/completions" || auth != "Bearer "+llmStubKey {
		t.Fatalf("provider saw %s %s", path, auth)
	}
	code, raw = e.call("POST", pMsgs, nt, hdr, `{"model":"gpt-a","max_tokens":10,"messages":[{"role":"user","content":"ping"}]}`)
	if code != 200 || !strings.Contains(raw, `"stop_reason":"end_turn"`) || !strings.Contains(raw, "pong") {
		t.Fatalf("non-stream: %d %s", code, raw)
	}
}

func TestNodeLLM_Authorization(t *testing.T) {
	e := newLLMEnv(t, nil)
	alice := e.user("alice-llm@example.com")
	bob := e.user("bob-llm@example.com")
	e.hubSecret(alice, "ka", "openai_chat")
	e.hubSecret(bob, "kb", "openai_chat")
	nA, ta := e.node(alice, "a1")
	_, tb := e.node(bob, "b1")
	body := `{"messages":[{"role":"user","content":"x"}]}`
	before := e.stub.count()

	if code, _ := e.call("POST", pChat, "", nil, body); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := e.call("POST", pChat, "nope", nil, body); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	// Bob's node cannot use Alice's key (and vice versa): same answer as a missing key.
	code, raw := e.call("POST", pChat, tb, map[string]string{"X-Synus-Secret-Id": "ka"}, body)
	if code != 404 || !strings.Contains(raw, "secret_not_found") {
		t.Fatalf("other user's secret: %d %s", code, raw)
	}
	if code, _ = e.call("POST", pChat, ta, map[string]string{"X-Synus-Secret-Id": "kb"}, body); code != 404 {
		t.Fatalf("other user's secret (2): %d", code)
	}
	if code, _ = e.call("POST", pChat, ta, map[string]string{"X-Synus-Secret-Id": "does-not-exist"}, body); code != 404 {
		t.Fatalf("unknown secret: %d", code)
	}
	if code, _ = e.call("POST", pChat, ta, map[string]string{"X-Synus-Secret-Id": "bad id!"}, body); code != 400 {
		t.Fatalf("malformed id: %d", code)
	}
	if code, _ = e.call("GET", "/api/node/llm/openai/v1/models", tb, map[string]string{"X-Synus-Secret-Id": "ka"}, ""); code != 404 {
		t.Fatalf("models other user's secret: %d", code)
	}
	// A node-stored (non hub) secret cannot be proxied.
	meta, _ := json.Marshal(map[string]any{"storage": "node", "provider": "openai"})
	uid := e.uidOf(alice)
	if _, err := e.st.CreateSecret(context.Background(), contracts.Secret{ID: "knode", UserID: uid, Kind: "model", Label: "n", Meta: meta}, nil); err != nil {
		t.Fatal(err)
	}
	code, raw = e.call("POST", pChat, ta, map[string]string{"X-Synus-Secret-Id": "knode"}, body)
	if code != 400 || !strings.Contains(raw, "not_hub_key") {
		t.Fatalf("node-stored secret: %d %s", code, raw)
	}
	// Task ownership: a task on another node (even the same user's) is rejected.
	_, ta2 := e.node(alice, "a2")
	task, err := e.st.CreateTask(context.Background(), contracts.Task{ID: "task_llm_1", UserID: uid, ThreadID: "t", NodeID: nA.id,
		Status: contracts.TaskRunning, StartedAt: time.Now(), ModelSecretID: "ka"})
	if err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"X-Synus-Secret-Id": "ka", "X-Synus-Task-Id": task.ID}
	if code, raw = e.call("POST", pChat, ta2, hdr, body); code != 403 || !strings.Contains(raw, "task_not_on_node") {
		t.Fatalf("task on another node: %d %s", code, raw)
	}
	if code, _ = e.call("POST", pChat, tb, hdr, body); code != 403 {
		t.Fatalf("task of another user: %d", code)
	}
	if code, _ = e.call("POST", pChat, ta, hdr, body); code != 200 {
		t.Fatalf("own task: %d", code)
	}
	// With only the task id, the task's model secret is used.
	if code, _ = e.call("POST", pChat, ta, map[string]string{"X-Synus-Task-Id": task.ID}, body); code != 200 {
		t.Fatalf("task default key: %d", code)
	}
	if got := e.stub.count() - before; got != 2 {
		t.Fatalf("provider calls = %d, want 2 (only the authorized ones)", got)
	}
}

func TestNodeLLM_RateLimitedPerNode(t *testing.T) {
	e := newLLMEnv(t, func(d *Deps) {
		d.NewLimiter = func(name string, limit int, window time.Duration) Limiter {
			if name == "node_llm" {
				return newRateLimiter(2, time.Minute, 16)
			}
			return nil
		}
	})
	tok := e.user("llm-rate@example.com")
	e.hubSecret(tok, "k1", "openai_chat")
	_, nt := e.node(tok, "vps")
	_, nt2 := e.node(tok, "vps2")
	body := `{"messages":[{"role":"user","content":"x"}]}`
	for i := 0; i < 2; i++ {
		if code, _ := e.call("POST", pChat, nt, nil, body); code != 200 {
			t.Fatalf("call %d: %d", i, code)
		}
	}
	if code, raw := e.call("POST", pChat, nt, nil, body); code != 429 || !strings.Contains(raw, "rate_limited") {
		t.Fatalf("third call: %d %s", code, raw)
	}
	if code, _ := e.call("POST", pChat, nt2, nil, body); code != 200 {
		t.Fatalf("other node must not be limited: %d", code)
	}
}

func TestNodeLLM_NoHubKeys(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("llm-none@example.com")
	_, nt := e.node(tok, "vps")
	code, raw := e.call("POST", pChat, nt, nil, `{"messages":[{"role":"user","content":"x"}]}`)
	if code != 404 || !strings.Contains(raw, "no_hub_key") {
		t.Fatalf("%d %s", code, raw)
	}
}
