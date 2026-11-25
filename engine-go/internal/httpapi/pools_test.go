package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// memberStub is a fake model provider for one pool member. mode selects how it
// answers: ok (default), 500, 429 (with Retry-After), 401, empty (a 200 stream
// with no content), partial (a stream that starts with real text).
type memberStub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	mode   string
	calls  int
	models []string
	auths  []string
	reply  string
	list   []string // model ids /models lists (default: gpt-a)
}

func newMemberStub(t *testing.T, reply string) *memberStub {
	t.Helper()
	m := &memberStub{mode: "ok", reply: reply}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/models") {
			m.mu.Lock()
			list := m.list
			m.mu.Unlock()
			if len(list) == 0 {
				fmt.Fprint(w, `{"data":[{"id":"gpt-a"}]}`)
				return
			}
			var ids []string
			for _, id := range list {
				ids = append(ids, fmt.Sprintf(`{"id":%q}`, id))
			}
			fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(ids, ","))
			return
		}
		m.mu.Lock()
		m.calls++
		mode := m.mode
		m.auths = append(m.auths, r.Header.Get("Authorization"))
		m.models = append(m.models, modelOf(string(b)))
		m.mu.Unlock()
		stream := strings.Contains(string(b), `"stream":true`)
		switch mode {
		case "500":
			w.WriteHeader(500)
			fmt.Fprint(w, `{"error":{"message":"boom"}}`)
		case "429":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"message":"slow down"}}`)
		case "reasoning400":
			if strings.Contains(string(b), "reasoning_effort") {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"message":"DeepSeek V4.1 reasoning_effort must be low, high, xhigh, max, or an integer within [1, 100] in chat_template_kwargs"}}`)
				return
			}
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", m.reply)
				return
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, m.reply)
		case "400":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"bad request"}}`)
		case "quota":
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"message":"Request limit reached. Please upgrade your plan or wait for the daily limit to reset at 00:00 UTC."}}`)
		case "hang":
			// accepts the request and never answers
			<-r.Context().Done()
		case "hangsse":
			// 200 event stream with only comments, then silence
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keep-alive\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "401":
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
		case "empty":
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\ndata: [DONE]\n\n")
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
		default:
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", m.reply)
				return
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, m.reply)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func modelOf(body string) string {
	i := strings.Index(body, `"model":"`)
	if i < 0 {
		return ""
	}
	rest := body[i+len(`"model":"`):]
	return rest[:strings.Index(rest, `"`)]
}

func (m *memberStub) set(mode string) { m.mu.Lock(); m.mode = mode; m.mu.Unlock() }
func (m *memberStub) n() int          { m.mu.Lock(); defer m.mu.Unlock(); return m.calls }
func (m *memberStub) lastModel() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.models) == 0 {
		return ""
	}
	return m.models[len(m.models)-1]
}

// poolSecret stores a hub key (openai_chat style) that points at stub.
func (e *llmEnv) poolSecret(tok, id string, stub *memberStub, key string) {
	e.t.Helper()
	meta := map[string]any{"storage": "hub", "provider": "custom", "base_url": stub.srv.URL + "/v1", "api_style": "openai_chat", "default_model": "dm-" + id}
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{"id": id, "kind": "model", "label": id, "meta": meta, "value": key})
	e.expectStatus(201, "", code, m, "create secret "+id)
}

// mkPool creates a pool through the API and returns its id.
func (e *llmEnv) mkPool(tok string, body map[string]any) string {
	e.t.Helper()
	code, m := e.do("POST", "/api/pools", tok, body)
	e.expectStatus(201, "", code, m, "create pool")
	return m["pool"].(map[string]any)["id"].(string)
}

func members(pairs ...string) []map[string]any {
	var out []map[string]any
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, map[string]any{"secret_id": pairs[i], "model": pairs[i+1]})
	}
	return out
}

func TestPools_APIAndValidation(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok, other := e.user("pool-a@example.com"), e.user("pool-b@example.com")
	sa, sb := newMemberStub(t, "A"), newMemberStub(t, "B")
	e.poolSecret(tok, "ka", sa, "sk-aaaaaaaaaaaa")
	e.poolSecret(tok, "kb", sb, "sk-bbbbbbbbbbbb")
	e.poolSecret(other, "kx", sa, "sk-xxxxxxxxxxxx")

	bad := []struct {
		name string
		body map[string]any
		code int
		err  string
	}{
		{"reserved", map[string]any{"alias": "auto", "members": members("ka", "m")}, 400, "alias_reserved"},
		{"uppercase", map[string]any{"alias": "Smart!", "members": members("ka", "m")}, 400, "invalid_alias"},
		{"long", map[string]any{"alias": strings.Repeat("a", 33), "members": members("ka", "m")}, 400, "invalid_alias"},
		{"strategy", map[string]any{"alias": "s1", "strategy": "random", "members": members("ka", "m")}, 400, "invalid_strategy"},
		{"empty", map[string]any{"alias": "s1"}, 400, "pool_empty"},
		{"foreign key", map[string]any{"alias": "s1", "members": members("kx", "m")}, 404, "secret_not_found"},
		{"no model", map[string]any{"alias": "s1", "members": members("ka", "")}, 400, "invalid_member"},
		{"dup member", map[string]any{"alias": "s1", "members": members("ka", "m", "ka", "m")}, 400, "invalid_member"},
		{"settings", map[string]any{"alias": "s1", "cooldown_s": 99999, "members": members("ka", "m")}, 400, "invalid_settings"},
	}
	for _, c := range bad {
		code, m := e.do("POST", "/api/pools", tok, c.body)
		if code != c.code || poolErrCode(m) != c.err {
			t.Errorf("%s: got %d %v, want %d %s", c.name, code, m, c.code, c.err)
		}
	}

	id := e.mkPool(tok, map[string]any{"alias": "smart", "strategy": "weighted", "members": []map[string]any{
		{"secret_id": "ka", "model": "gpt-a", "weight": 3}, {"secret_id": "kb", "model": "gpt-b", "enabled": false, "rpm_limit": 20}}})
	if code, m := e.do("POST", "/api/pools", tok, map[string]any{"alias": "smart", "members": members("ka", "m")}); code != 409 || poolErrCode(m) != "alias_taken" {
		t.Fatalf("dup alias: %d %v", code, m)
	}
	// Another user may reuse the alias but cannot see or touch this pool.
	e.mkPool(other, map[string]any{"alias": "smart", "members": members("kx", "m")})
	if code, _ := e.do("PUT", "/api/pools/"+id, other, map[string]any{"alias": "zzz"}); code != 404 {
		t.Fatalf("cross-user update: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/pools/"+id, other, nil); code != 404 {
		t.Fatalf("cross-user delete: %d", code)
	}
	if code, _ := e.do("GET", "/api/pools/"+id+"/health", other, nil); code != 404 {
		t.Fatalf("cross-user health: %d", code)
	}

	code, m := e.do("GET", "/api/pools", tok, nil)
	pools := m["pools"].([]any)
	if code != 200 || len(pools) != 1 {
		t.Fatalf("list: %d %v", code, m)
	}
	p := pools[0].(map[string]any)
	mem := p["members"].([]any)
	if p["strategy"] != "weighted" || p["allowed_fails"].(float64) != 3 || p["cooldown_s"].(float64) != 60 || p["retry_budget"].(float64) != 2 || len(mem) != 2 {
		t.Fatalf("pool = %v", p)
	}
	if m1 := mem[0].(map[string]any); m1["weight"].(float64) != 3 || m1["storage"] != "hub" || m1["enabled"] != true {
		t.Fatalf("member 0 = %v", m1)
	}

	// GET /api/models lists the alias as a virtual entry.
	code, m = e.do("GET", "/api/models", tok, nil)
	found := false
	for _, x := range m["models"].([]any) {
		if en := x.(map[string]any); en["pool"] == true && en["model"] == "smart" {
			found = true
		}
	}
	if code != 200 || !found {
		t.Fatalf("models lacks the pool alias: %d %v", code, m)
	}

	// Update: rename, new members (replaced), scalar kept when omitted.
	code, m = e.do("PUT", "/api/pools/"+id, tok, map[string]any{"alias": "fast", "members": members("kb", "gpt-b")})
	up := m["pool"].(map[string]any)
	if code != 200 || up["alias"] != "fast" || up["strategy"] != "weighted" || len(up["members"].([]any)) != 1 {
		t.Fatalf("update: %d %v", code, m)
	}
	// Deleting a secret drops its member.
	if code, _ := e.do("DELETE", "/api/secrets/kb", tok, nil); code != 204 && code != 200 {
		t.Fatalf("delete secret: %d", code)
	}
	code, m = e.do("GET", "/api/pools", tok, nil)
	if n := len(m["pools"].([]any)[0].(map[string]any)["members"].([]any)); code != 200 || n != 0 {
		t.Fatalf("members after secret delete = %d", n)
	}
	if code, _ := e.do("DELETE", "/api/pools/"+id, tok, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/pools/"+id, tok, nil); code != 404 {
		t.Fatalf("second delete: %d", code)
	}
}

func TestPools_TestAndHealthEndpoints(t *testing.T) {
	e := newLLMEnv(t, nil)
	tok := e.user("pool-t@example.com")
	sa, sb := newMemberStub(t, "A"), newMemberStub(t, "B")
	sb.set("500")
	e.poolSecret(tok, "ka", sa, "sk-aaaaaaaaaaaa")
	e.poolSecret(tok, "kb", sb, "sk-bbbbbbbbbbbb")
	id := e.mkPool(tok, map[string]any{"alias": "smart", "members": members("ka", "gpt-a", "kb", "gpt-b")})
	code, m := e.do("POST", "/api/pools/"+id+"/test", tok, nil)
	if code != 200 {
		t.Fatalf("test: %d %v", code, m)
	}
	rs := m["results"].([]any)
	r0, r1 := rs[0].(map[string]any), rs[1].(map[string]any)
	if r0["ok"] != true || r1["ok"] == true || r1["error"] == "" || r1["error"] == nil {
		t.Fatalf("results = %v", rs)
	}
	if strings.Contains(fmt.Sprint(rs), "sk-") {
		t.Fatal("test results leak a key")
	}
	if sa.lastModel() != "gpt-a" {
		t.Fatalf("test sent model %q", sa.lastModel())
	}
	code, m = e.do("GET", "/api/pools/"+id+"/health", tok, nil)
	hm := m["members"].([]any)
	if code != 200 || len(hm) != 2 || hm[0].(map[string]any)["state"] != "ok" || hm[0].(map[string]any)["successes"].(float64) < 1 {
		t.Fatalf("health: %d %v", code, m)
	}
}

// ---- proxy: alias resolution and failover ----

type poolEnv struct {
	*llmEnv
	tok    string
	uid    string
	nodeID string
	nt     string // legacy LLM token
	a, b   *memberStub
	poolID string
}

func newPoolEnv(t *testing.T, poolBody map[string]any) *poolEnv {
	t.Helper()
	e := newLLMEnv(t, nil)
	p := &poolEnv{llmEnv: e}
	p.tok = e.user("pool-proxy@example.com")
	p.uid = e.uidOf(p.tok)
	p.a, p.b = newMemberStub(t, "from-A"), newMemberStub(t, "from-B")
	e.poolSecret(p.tok, "ka", p.a, "sk-aaaaaaaaaaaa")
	e.poolSecret(p.tok, "kb", p.b, "sk-bbbbbbbbbbbb")
	n, nt := e.node(p.tok, "vps")
	p.nodeID, p.nt = n.id, nt
	body := map[string]any{"alias": "smart", "strategy": "priority", "allowed_fails": 1, "cooldown_s": 300,
		"members": []map[string]any{{"secret_id": "ka", "model": "gpt-a", "priority": 0}, {"secret_id": "kb", "model": "gpt-b", "priority": 1}}}
	for k, v := range poolBody {
		body[k] = v
	}
	p.poolID = e.mkPool(p.tok, body)
	return p
}

func (p *poolEnv) chat(stream bool) (int, string) {
	body := `{"model":"smart","messages":[{"role":"user","content":"hi"}]}`
	if stream {
		body = `{"model":"smart","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	}
	return p.call("POST", pChat, p.nt, nil, body)
}

func TestPoolProxy_AliasRewritesKeyAndModel(t *testing.T) {
	p := newPoolEnv(t, nil)
	code, raw := p.chat(false)
	if code != 200 || !strings.Contains(raw, "from-A") {
		t.Fatalf("%d %s", code, raw)
	}
	if p.a.lastModel() != "gpt-a" || p.a.auths[0] != "Bearer sk-aaaaaaaaaaaa" {
		t.Fatalf("member A saw model=%q auth=%q", p.a.lastModel(), p.a.auths[0])
	}
	if p.b.n() != 0 {
		t.Fatal("priority pool must use the first member while it is healthy")
	}
	if strings.Contains(raw, "sk-aaaa") || strings.Contains(raw, p.nt) {
		t.Fatal("key leaked")
	}
}

func TestPoolProxy_FailsOverBeforeBytesAndCoolsDown(t *testing.T) {
	p := newPoolEnv(t, nil)
	p.a.set("500")
	for _, stream := range []bool{false, true} {
		code, raw := p.chat(stream)
		if code != 200 || !strings.Contains(raw, "from-B") {
			t.Fatalf("stream=%v: %d %s", stream, code, raw)
		}
	}
	// allowed_fails=1: A went into cooldown after the first failure, so the
	// second request never touched it.
	if p.a.n() != 1 {
		t.Fatalf("A calls = %d, want 1 (cooldown)", p.a.n())
	}
	code, m := p.do("GET", "/api/pools/"+p.poolID+"/health", p.tok, nil)
	h0 := m["members"].([]any)[0].(map[string]any)
	if code != 200 || h0["state"] != "cooldown" || h0["last_error"] == "" {
		t.Fatalf("health = %v", h0)
	}
}

func TestPoolProxy_429CoolsDownWithoutFailureAndAuthFailedFlagged(t *testing.T) {
	p := newPoolEnv(t, map[string]any{"allowed_fails": 5})
	p.a.set("429")
	if code, raw := p.chat(false); code != 200 || !strings.Contains(raw, "from-B") {
		t.Fatalf("429 failover: %d %s", code, raw)
	}
	if code, _ := p.chat(false); code != 200 || p.a.n() != 1 {
		t.Fatalf("A must be cooling after a 429 (calls=%d)", p.a.n())
	}
	_, m := p.do("GET", "/api/pools/"+p.poolID+"/health", p.tok, nil)
	h0 := m["members"].([]any)[0].(map[string]any)
	if h0["state"] != "cooldown" || h0["fails"].(float64) != 0 {
		t.Fatalf("429 must not count as a failure: %v", h0)
	}
	// 401 on B flags it auth_failed and takes it out.
	p2 := newPoolEnv(t, nil)
	p2.a.set("401")
	if code, raw := p2.chat(false); code != 200 || !strings.Contains(raw, "from-B") {
		t.Fatalf("401 failover: %d %s", code, raw)
	}
	_, m = p2.do("GET", "/api/pools/"+p2.poolID+"/health", p2.tok, nil)
	if h := m["members"].([]any)[0].(map[string]any); h["state"] != "auth_failed" || h["auth_failed"] != true {
		t.Fatalf("health = %v", h)
	}
}

func TestPoolProxy_EmptyStreamFailsOver(t *testing.T) {
	p := newPoolEnv(t, nil)
	p.a.set("empty")
	for _, stream := range []bool{true, false} {
		p.a.set("empty")
		code, raw := p.chat(stream)
		if code != 200 || !strings.Contains(raw, "from-B") {
			t.Fatalf("stream=%v: %d %s", stream, code, raw)
		}
	}
}

func TestPoolProxy_AllMembersFailReturnsLastError(t *testing.T) {
	p := newPoolEnv(t, nil)
	p.a.set("500")
	p.b.set("500")
	code, raw := p.chat(false)
	if code != 500 || !strings.Contains(raw, "boom") {
		t.Fatalf("%d %s", code, raw)
	}
	// Both are cooling now: the pool answers rate_limited without calling out.
	n := p.a.n() + p.b.n()
	code, raw = p.chat(false)
	if code != 429 || !strings.Contains(raw, "rate_limited") || p.a.n()+p.b.n() != n {
		t.Fatalf("%d %s (calls %d -> %d)", code, raw, n, p.a.n()+p.b.n())
	}
}

func TestPoolProxy_NoSwitchAfterOutputStarted(t *testing.T) {
	p := newPoolEnv(t, nil)
	// A streams real text: the response is committed to the node; B stays idle
	// even though A would fail "later".
	code, raw := p.chat(true)
	if code != 200 || !strings.Contains(raw, "from-A") || p.b.n() != 0 {
		t.Fatalf("%d %s b=%d", code, raw, p.b.n())
	}
}

// ---- scoping ----

func (p *poolEnv) scopedToken(c llmClaims) string {
	s := &server{signer: newTokenSigner(testSecret)}
	if c.User == "" {
		c.User = p.uid
	}
	if c.Node == "" {
		c.Node = p.nodeID
	}
	if c.Exp == 0 {
		c.Exp = time.Now().Add(time.Hour).Unix()
	}
	return s.mintScopedLLMToken(c)
}

func (p *poolEnv) task(id, status, secret, model string) {
	p.t.Helper()
	if _, err := p.st.CreateTask(context.Background(), contracts.Task{ID: id, UserID: p.uid, ThreadID: "t", NodeID: p.nodeID,
		Status: status, StartedAt: time.Now(), ModelSecretID: secret, Model: model}); err != nil {
		p.t.Fatal(err)
	}
}

func TestScopedToken_SecretScope(t *testing.T) {
	p := newPoolEnv(t, nil)
	p.task("task1", contracts.TaskRunning, "ka", "gpt-a")
	tok := p.scopedToken(llmClaims{Task: "task1", Secret: "ka"})
	body := `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`

	// Its own key: with no header, with the task-key header the link writes, and by explicit id.
	for _, hdr := range []map[string]string{nil, {"X-Synus-Secret-Id": "tk_task1"}, {"X-Synus-Secret-Id": "ka"}, {"X-Synus-Task-Id": "task1"}} {
		if code, raw := p.call("POST", pChat, tok, hdr, body); code != 200 || !strings.Contains(raw, "from-A") {
			t.Fatalf("own key %v: %d %s", hdr, code, raw)
		}
	}
	// Another of the owner's keys: refused, and the provider is never called.
	before := p.b.n()
	if code, raw := p.call("POST", pChat, tok, map[string]string{"X-Synus-Secret-Id": "kb"}, body); code != 403 || !strings.Contains(raw, "secret_not_allowed") {
		t.Fatalf("other key: %d %s", code, raw)
	}
	if p.b.n() != before {
		t.Fatal("a refused call reached the provider")
	}
	// Another task's id in the header.
	if code, raw := p.call("POST", pChat, tok, map[string]string{"X-Synus-Task-Id": "other"}, body); code != 403 || !strings.Contains(raw, "task_not_allowed") {
		t.Fatalf("other task: %d %s", code, raw)
	}
	// A pool the token is not scoped to is NOT resolved (the model name is passed to the key as is).
	p.a.mu.Lock()
	p.a.models = nil
	p.a.mu.Unlock()
	if code, _ := p.call("POST", pChat, tok, nil, `{"model":"smart","messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatalf("alias outside scope: %d", code)
	}
	if p.a.lastModel() != "smart" || p.b.n() != before {
		t.Fatalf("alias outside scope was resolved: model=%q b=%d", p.a.lastModel(), p.b.n())
	}
	// Models listing and the legacy token's own routes are unaffected; a scoped token is not a node token.
	if code, _ := p.call("GET", "/api/node/link", tok, nil, ""); code == 200 {
		t.Fatal("scoped token must not open node routes")
	}
}

func TestScopedToken_PoolScope(t *testing.T) {
	p := newPoolEnv(t, nil)
	p.task("task2", contracts.TaskRunning, "ka", "smart")
	tok := p.scopedToken(llmClaims{Task: "task2", Pool: p.poolID})
	p.a.set("500") // force a failover inside the pool
	code, raw := p.call("POST", pChat, tok, map[string]string{"X-Synus-Secret-Id": "tk_task2"}, `{"model":"smart","messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || !strings.Contains(raw, "from-B") || p.b.lastModel() != "gpt-b" {
		t.Fatalf("pool alias: %d %s", code, raw)
	}
	// A member key may be addressed directly; a key outside the pool may not.
	p.a.set("ok")
	if code, _ := p.call("POST", pChat, tok, map[string]string{"X-Synus-Secret-Id": "ka"}, `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatalf("member key: %d", code)
	}
	other := newMemberStub(t, "other")
	p.poolSecret(p.tok, "kz", other, "sk-zzzzzzzzzzzz")
	if code, raw := p.call("POST", pChat, tok, map[string]string{"X-Synus-Secret-Id": "kz"}, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`); code != 403 || !strings.Contains(raw, "secret_not_allowed") {
		t.Fatalf("non-member key: %d %s", code, raw)
	}
	if other.n() != 0 {
		t.Fatal("non-member key reached the provider")
	}
}

func TestScopedToken_RejectsBadTokens(t *testing.T) {
	p := newPoolEnv(t, nil)
	p.task("task3", contracts.TaskRunning, "ka", "gpt-a")
	body := `{"model":"gpt-a","messages":[{"role":"user","content":"hi"}]}`
	good := p.scopedToken(llmClaims{Task: "task3", Secret: "ka"})
	cases := map[string]string{
		"expired":      p.scopedToken(llmClaims{Task: "task3", Secret: "ka", Exp: time.Now().Add(-time.Minute).Unix()}),
		"wrong node":   p.scopedToken(llmClaims{Task: "task3", Secret: "ka", Node: "other-node"}),
		"wrong user":   p.scopedToken(llmClaims{Task: "task3", Secret: "ka", User: "someone-else"}),
		"unknown task": p.scopedToken(llmClaims{Task: "nope", Secret: "ka"}),
		"both scopes":  p.scopedToken(llmClaims{Task: "task3", Secret: "ka", Pool: "x"}),
		"tampered":     good[:len(good)-2] + "AA",
		"truncated":    good[:len(good)/2],
	}
	for name, tok := range cases {
		if code, _ := p.call("POST", pChat, tok, nil, body); code != 401 {
			t.Errorf("%s: %d, want 401", name, code)
		}
	}
	// A token for a task that is no longer running dies with it.
	p.task("task4", contracts.TaskDone, "ka", "gpt-a")
	if code, raw := p.call("POST", pChat, p.scopedToken(llmClaims{Task: "task4", Secret: "ka"}), nil, body); code != 403 {
		t.Errorf("finished task: %d %s", code, raw)
	}
	// Signed with another hub secret: invalid.
	foreign := (&server{signer: newTokenSigner([]byte("another-hub-secret-another-hub-secret"))}).mintScopedLLMToken(llmClaims{User: p.uid, Node: p.nodeID, Task: "task3", Secret: "ka", Exp: time.Now().Add(time.Hour).Unix()})
	if code, _ := p.call("POST", pChat, foreign, nil, body); code != 401 {
		t.Errorf("foreign signature: %d", code)
	}
}

func TestLegacyToken_StrictModeRestrictsToNodeKeys(t *testing.T) {
	p := newPoolEnv(t, nil)
	t.Setenv("SYNUS_NODE_LLM_LEGACY_OPEN", "") // the default: legacy tokens are restricted
	body := `{"messages":[{"role":"user","content":"hi"}]}`

	// The owner's default key (first hub key) works without a header.
	if code, _ := p.call("POST", pChat, p.nt, nil, body); code != 200 {
		t.Fatalf("default key: %d", code)
	}
	// An explicit key the node has no business with is refused...
	if code, raw := p.call("POST", pChat, p.nt, map[string]string{"X-Synus-Secret-Id": "kb"}, body); code != 403 || !strings.Contains(raw, "secret_not_allowed") {
		t.Fatalf("unrelated key: %d %s", code, raw)
	}
	// ...until a task on this node uses it (or a pool it belongs to).
	p.task("legacy1", contracts.TaskRunning, "kb", "gpt-b")
	if code, _ := p.call("POST", pChat, p.nt, map[string]string{"X-Synus-Secret-Id": "kb"}, body); code != 200 {
		t.Fatalf("task key: %d", code)
	}
	// A pool alias is only resolved for pools of this node's tasks.
	p.b.mu.Lock()
	p.b.models = nil
	p.b.mu.Unlock()
	aliasBody := `{"model":"smart","messages":[{"role":"user","content":"hi"}]}`
	if code, _ := p.call("POST", pChat, p.nt, map[string]string{"X-Synus-Secret-Id": "ka"}, aliasBody); code != 200 || p.a.lastModel() != "smart" {
		t.Fatalf("alias without a pool task must fall through as a plain model: model=%q", p.a.lastModel())
	}
	p.task("legacy2", contracts.TaskRunning, "ka", "smart")
	if code, raw := p.call("POST", pChat, p.nt, nil, aliasBody); code != 200 || p.a.lastModel() != "gpt-a" {
		t.Fatalf("alias with a pool task: %d %s model=%q", code, raw, p.a.lastModel())
	}
}

// poolErrCode extracts error.code from an error response.
func poolErrCode(m map[string]any) string {
	if e, ok := m["error"].(map[string]any); ok {
		return fmt.Sprint(e["code"])
	}
	return ""
}
