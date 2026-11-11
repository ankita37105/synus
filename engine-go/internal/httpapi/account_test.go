package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/synus/hub/internal/store"
)

// realHarness drives the full handler over a real SQLite store.
type realHarness struct {
	t *testing.T
	h http.Handler
}

func newRealHarness(t *testing.T) *realHarness {
	t.Helper()
	st, err := store.New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &realHarness{t: t, h: New(Deps{Store: st, TokenSecret: testSecret})}
}

func (r *realHarness) call(method, path, token string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *realHarness) register(email string) string {
	r.t.Helper()
	rec := r.call("POST", "/api/register", "", map[string]any{"email": email, "password": "correct-horse", "name": "Ann"})
	if rec.Code != http.StatusCreated {
		r.t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	return decode(r.t, rec)["token"].(string)
}

func TestRegisterLoginLogoutMe(t *testing.T) {
	r := newRealHarness(t)
	rec := r.call("POST", "/api/register", "", map[string]any{"email": "Ann@Example.com", "password": "correct-horse", "name": "Ann"})
	if rec.Code != 201 {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	var sawCookie bool
	for _, c := range rec.Result().Cookies() {
		if c.Name == "synus_session" && c.HttpOnly {
			sawCookie = true
		}
	}
	if !sawCookie {
		t.Error("register did not set synus_session cookie")
	}
	user := decode(t, rec)["user"].(map[string]any)
	if user["email"] != "ann@example.com" || user["name"] != "Ann" || user["id"] == "" || user["created_at"].(float64) == 0 {
		t.Fatalf("user = %v", user)
	}

	if rec := r.call("POST", "/api/register", "", map[string]any{"email": "ann@example.com", "password": "correct-horse", "name": "x"}); rec.Code != 409 || errCode(t, rec) != "email_taken" {
		t.Errorf("duplicate: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.call("POST", "/api/register", "", map[string]any{"email": "b@example.com", "password": "short", "name": "x"}); rec.Code != 400 || errCode(t, rec) != "weak_password" {
		t.Errorf("weak pw: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.call("POST", "/api/login", "", map[string]any{"email": "ann@example.com", "password": "nope-nope-nope"}); rec.Code != 401 || errCode(t, rec) != "invalid_credentials" {
		t.Errorf("bad login: %d %s", rec.Code, rec.Body.String())
	}
	rec = r.call("POST", "/api/login", "", map[string]any{"email": "ann@example.com", "password": "correct-horse"})
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	tok := decode(t, rec)["token"].(string)

	me := r.call("GET", "/api/me", tok, nil)
	m := decode(t, me)
	ob := m["onboarding"].(map[string]any)
	if me.Code != 200 || ob["has_model"] != false || ob["has_node"] != false || ob["has_agent_name"] != false {
		t.Fatalf("me = %d %v", me.Code, m)
	}

	out := r.call("POST", "/api/logout", "", nil)
	if out.Code != 204 {
		t.Fatalf("logout: %d", out.Code)
	}
	if cs := out.Result().Cookies(); len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Errorf("logout cookie not cleared: %v", cs)
	}
}

func TestAgentProfileRoutes(t *testing.T) {
	r := newRealHarness(t)
	tok := r.register("a@example.com")

	rec := r.call("GET", "/api/agent", tok, nil)
	m := decode(t, rec)
	av := m["avatar"].(map[string]any)
	if rec.Code != 200 || m["name"] != "" || av["shape"] != "orb" || av["color"] != "#2f7bff" {
		t.Fatalf("default agent = %d %v", rec.Code, m)
	}

	bad := []map[string]any{
		{"name": ""},
		{"name": "Sy", "avatar": map[string]any{"shape": "star", "color": "#112233"}},
		{"name": "Sy", "avatar": map[string]any{"shape": "orb", "color": "red"}},
	}
	for _, b := range bad {
		if rec := r.call("PUT", "/api/agent", tok, b); rec.Code != 400 {
			t.Errorf("PUT %v: got %d want 400", b, rec.Code)
		} else {
			errCode(t, rec)
		}
	}

	rec = r.call("PUT", "/api/agent", tok, map[string]any{"name": " Nova ", "avatar": map[string]any{"shape": "spark", "color": "#AABBCC"}})
	if rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	m = decode(t, rec)
	if m["name"] != "Nova" || m["avatar"].(map[string]any)["color"] != "#aabbcc" {
		t.Fatalf("PUT result = %v", m)
	}
	// Name-only update keeps the avatar.
	r.call("PUT", "/api/agent", tok, map[string]any{"name": "Nova2"})
	m = decode(t, r.call("GET", "/api/agent", tok, nil))
	if m["name"] != "Nova2" || m["avatar"].(map[string]any)["shape"] != "spark" {
		t.Fatalf("after name-only PUT = %v", m)
	}
	me := decode(t, r.call("GET", "/api/me", tok, nil))
	if me["onboarding"].(map[string]any)["has_agent_name"] != true {
		t.Fatalf("has_agent_name not set: %v", me)
	}
}

func TestThreadRoutes(t *testing.T) {
	r := newRealHarness(t)
	tok := r.register("a@example.com")
	other := r.register("b@example.com")

	if rec := r.call("POST", "/api/threads", tok, map[string]any{"title": "x", "bogus": 1}); rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}
	rec := r.call("POST", "/api/threads", tok, map[string]any{"title": "Tetris", "node_id": "node-1"})
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	th := decode(t, rec)["thread"].(map[string]any)
	id := th["id"].(string)
	if id == "" || th["title"] != "Tetris" || th["node_id"] != "node-1" {
		t.Fatalf("thread = %v", th)
	}
	rec = r.call("POST", "/api/threads", tok, map[string]any{"node_id": "node-1"})
	if decode(t, rec)["thread"].(map[string]any)["title"] != "New chat" {
		t.Errorf("untitled thread: %s", rec.Body.String())
	}

	list := decode(t, r.call("GET", "/api/threads", tok, nil))["threads"].([]any)
	if len(list) != 2 {
		t.Fatalf("list = %v", list)
	}

	rec = r.call("GET", "/api/threads/"+id+"/messages", tok, nil)
	msgs, ok := decode(t, rec)["messages"].([]any)
	if rec.Code != 200 || !ok || len(msgs) != 0 {
		t.Fatalf("messages = %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.call("GET", "/api/threads/"+id+"/messages", other, nil); rec.Code != 404 || errCode(t, rec) != "not_found" {
		t.Errorf("cross-tenant messages: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.call("DELETE", "/api/threads/"+id, other, nil); rec.Code != 404 {
		t.Errorf("cross-tenant delete: %d", rec.Code)
	}
	if rec := r.call("DELETE", "/api/threads/"+id, tok, nil); rec.Code != 204 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.call("DELETE", "/api/threads/"+id, tok, nil); rec.Code != 404 {
		t.Errorf("second delete: %d", rec.Code)
	}
	if rec := r.call("GET", "/api/threads/"+id+"/messages", tok, nil); rec.Code != 404 {
		t.Errorf("messages after delete: %d", rec.Code)
	}
}
