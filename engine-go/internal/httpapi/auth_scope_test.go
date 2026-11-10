package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// signRaw builds a correctly signed token over an arbitrary raw payload, so we
// can exercise verify()'s payload validation independent of issue().
func signRaw(raw string) string {
	s := newTokenSigner(testSecret)
	payload := base64.RawURLEncoding.EncodeToString([]byte(raw))
	return payload + "." + s.sign(payload)
}

func workerTokenFor(uid string) string {
	return newTokenSigner(testSecret).issueScoped(uid, scopeWorker)
}

func bearerReq(method, path, token, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// ---- (1) token scope ----

func TestTokenScopeRoundTrip(t *testing.T) {
	s := newTokenSigner(testSecret)
	for _, sc := range []string{scopeUser, scopeWorker} {
		uid, got, err := s.verifyScoped(s.issueScoped("u1", sc))
		if err != nil || uid != "u1" || got != sc {
			t.Fatalf("scope %q: got (%q,%q,%v)", sc, uid, got, err)
		}
	}
	if _, sc, _ := s.verifyScoped(s.issue("u1")); sc != scopeUser {
		t.Fatalf("issue() scope = %q, want u", sc)
	}
}

func TestTokenRejectsUnknownOrMissingScope(t *testing.T) {
	exp := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	s := newTokenSigner(testSecret)
	for _, raw := range []string{
		"u1|" + exp,              // legacy, no scope
		"u1|" + exp + "|admin",   // unknown scope
		"u1|" + exp + "|",        // empty scope
		"u1|" + exp + "|u|extra", // extra field
	} {
		if _, _, err := s.verifyScoped(signRaw(raw)); err == nil {
			t.Errorf("raw %q: accepted, want rejection", raw)
		}
	}
}

func TestWorkerTokenRejectedOnUserRoutes(t *testing.T) {
	hs := newHarness()
	wt := workerTokenFor("u1")
	routes := []struct{ method, path string }{
		{"GET", "/api/keys"},
		{"POST", "/api/keys"},
		{"DELETE", "/api/keys/abc"},
		{"GET", "/api/threads"},
		{"GET", "/api/events"},
		{"GET", "/api/billing/balance"},
		{"GET", "/api/billing/key"},
		{"POST", "/api/billing/key"},
		{"POST", "/api/billing/checkout"},
		{"POST", "/api/agents/run"},
		{"GET", "/api/vps"},
		{"POST", "/api/vps"},
		{"POST", "/v1/chat/completions"},
		{"GET", "/ws"},
	}
	for _, rt := range routes {
		rec := serve(hs.h, bearerReq(rt.method, rt.path, wt, `{}`))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with worker token: got %d want 403", rt.method, rt.path, rec.Code)
		}
	}
}

func TestWorkerRoutesRequireWorkerScope(t *testing.T) {
	hs := newHarness()
	ut := tokenFor("u1")
	routes := []struct{ method, path, body string }{
		{"GET", "/api/worker/tasks/next?wait=0", ""},
		{"POST", "/api/worker/events", `{"kind":"status"}`},
		{"POST", "/api/worker/heartbeat", `{"name":"w1"}`},
	}
	for _, rt := range routes {
		rec := serve(hs.h, bearerReq(rt.method, rt.path, ut, rt.body))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with user token: got %d want 403", rt.method, rt.path, rec.Code)
		}
		rec = serve(hs.h, bearerReq(rt.method, rt.path, workerTokenFor("u1"), rt.body))
		if rec.Code != http.StatusNoContent {
			t.Errorf("%s %s with worker token: got %d want 204 (%s)", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}
}

func TestWorkerLoginIssuesWorkerScope(t *testing.T) {
	t.Setenv("NX_WORKER_TOKEN", "wtok-secret")
	t.Setenv("NX_WORKER_USER_ID", "worker_1")
	hs := newHarness()
	rec := serve(hs.h, bearerReq("POST", "/api/worker/login", "x", `{"token":"wtok-secret","name":"w1"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("worker login: %d %s", rec.Code, rec.Body.String())
	}
	tok, _ := decode(t, rec)["access_token"].(string)
	uid, sc, err := newTokenSigner(testSecret).verifyScoped(tok)
	if err != nil || uid != "worker_1" || sc != scopeWorker {
		t.Fatalf("worker token = (%q,%q,%v), want (worker_1,w,nil)", uid, sc, err)
	}
	if rec := serve(hs.h, bearerReq("GET", "/api/keys", tok, "")); rec.Code != http.StatusForbidden {
		t.Fatalf("worker login token on /api/keys: got %d want 403", rec.Code)
	}
}

// ---- (2) userID validation in verify ----

func TestVerifyRejectsUnsafeUserIDs(t *testing.T) {
	exp := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	s := newTokenSigner(testSecret)
	for _, uid := range []string{
		"../etc/passwd", "a/b", `a\b`, "a b", "a.b", "", "é", strings.Repeat("a", 129),
	} {
		if _, err := s.verify(signRaw(uid + "|" + exp + "|u")); err == nil {
			t.Errorf("uid %q accepted, want rejection", uid)
		}
	}
	ok := strings.Repeat("A", 128)
	if got, err := s.verify(signRaw(ok + "|" + exp + "|u")); err != nil || got != ok {
		t.Errorf("128-char uid rejected: %v", err)
	}
	if got, err := s.verify(signRaw("user_A-9|" + exp + "|u")); err != nil || got != "user_A-9" {
		t.Errorf("valid uid rejected: %v", err)
	}
}

// ---- (3) login rate limiting ----

func TestRateLimiterWindowAndBound(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newRateLimiter(3, time.Minute, 5)
	l.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.allow("k") {
			t.Fatalf("attempt %d denied", i+1)
		}
	}
	if l.allow("k") {
		t.Fatal("4th attempt allowed")
	}
	now = now.Add(time.Minute)
	if !l.allow("k") {
		t.Fatal("attempt after window denied")
	}
	for i := 0; i < 50; i++ {
		l.allow("x" + strconv.Itoa(i))
	}
	if n := l.size(); n > 5 {
		t.Fatalf("limiter holds %d keys, bound is 5", n)
	}
}

// loginStore adds a UserByEmail that never finds the account, so every login
// attempt is a failed one.
type loginStore struct{ *fakeStore }

func (loginStore) UserByEmail(context.Context, string) (contracts.User, string, error) {
	return contracts.User{}, "", errors.New("not found")
}

func newLoginHandler() http.Handler {
	return New(Deps{Store: loginStore{newFakeStore()}, TokenSecret: testSecret})
}

func loginReq(ip, email string) *http.Request {
	req := httptest.NewRequest("POST", "/api/login",
		strings.NewReader(`{"email":"`+email+`","password":"wrong-password"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":1234"
	return req
}

func TestLoginRateLimitedPerAccount(t *testing.T) {
	hs := struct{ h http.Handler }{newLoginHandler()}
	for i := 0; i < loginMaxAttempts; i++ {
		// Rotate IPs so only the account bucket fills up.
		rec := serve(hs.h, loginReq("10.0.0."+strconv.Itoa(i+1), "victim@example.com"))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d want 401", i+1, rec.Code)
		}
	}
	if rec := serve(hs.h, loginReq("10.0.1.1", "victim@example.com")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-limit account: got %d want 429", rec.Code)
	}
	if rec := serve(hs.h, loginReq("10.0.1.2", "other@example.com")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other account: got %d want 401", rec.Code)
	}
}

func TestLoginRateLimitedPerIP(t *testing.T) {
	hs := struct{ h http.Handler }{newLoginHandler()}
	for i := 0; i < loginMaxAttempts; i++ {
		serve(hs.h, loginReq("192.0.2.7", "a"+strconv.Itoa(i)+"@example.com"))
	}
	if rec := serve(hs.h, loginReq("192.0.2.7", "fresh@example.com")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-limit IP: got %d want 429", rec.Code)
	}
}

func TestWorkerLoginRateLimited(t *testing.T) {
	t.Setenv("NX_WORKER_TOKEN", "wtok-secret")
	t.Setenv("NX_WORKER_USER_ID", "worker_1")
	hs := newHarness()
	for i := 0; i < loginMaxAttempts; i++ {
		req := httptest.NewRequest("POST", "/api/worker/login", strings.NewReader(`{"token":"guess"}`))
		req.RemoteAddr = "198.51.100.1:5555"
		if rec := serve(hs.h, req); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d want 401", i+1, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", "/api/worker/login", strings.NewReader(`{"token":"guess"}`))
	req.RemoteAddr = "198.51.100.1:5555"
	if rec := serve(hs.h, req); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit: got %d want 429", rec.Code)
	}
}

// ---- (4) CSRF for cookie-authenticated requests ----

func cookieReq(method, path, ctype, origin string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(`{"kind":"byok","provider":"openai","secret":"sk-test"}`))
	req.Host = "app.example.com"
	req.AddCookie(&http.Cookie{Name: "nx_session", Value: tokenFor("u1")})
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	return req
}

func TestCSRFCookieRequests(t *testing.T) {
	hs := newHarness()
	cases := []struct {
		name, method, ctype, origin string
		want                        int
	}{
		{"get needs nothing", "GET", "", "https://evil.example", http.StatusOK},
		{"form post rejected", "POST", "application/x-www-form-urlencoded", "", http.StatusForbidden},
		{"text/plain rejected", "POST", "text/plain", "", http.StatusForbidden},
		{"no content-type rejected", "POST", "", "", http.StatusForbidden},
		{"cross origin rejected", "POST", "application/json", "https://evil.example", http.StatusForbidden},
		{"bad origin rejected", "POST", "application/json", "null", http.StatusForbidden},
		{"same origin ok", "POST", "application/json; charset=utf-8", "https://app.example.com", http.StatusCreated},
		{"no origin ok", "POST", "application/json", "", http.StatusCreated},
	}
	for _, c := range cases {
		path := "/api/keys"
		rec := serve(hs.h, cookieReq(c.method, path, c.ctype, c.origin))
		if rec.Code != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
	// DELETE via cookie without JSON content-type is also blocked.
	if rec := serve(hs.h, cookieReq("DELETE", "/api/keys/abc", "", "")); rec.Code != http.StatusForbidden {
		t.Errorf("cookie DELETE without json: got %d want 403", rec.Code)
	}
}

func TestCSRFBearerExempt(t *testing.T) {
	hs := newHarness()
	req := httptest.NewRequest("POST", "/api/keys",
		bytes.NewBufferString(`{"kind":"byok","provider":"openai","secret":"sk-test"}`))
	req.Header.Set("Authorization", "Bearer "+tokenFor("u1"))
	req.Header.Set("Origin", "https://evil.example")
	if rec := serve(hs.h, req); rec.Code != http.StatusCreated {
		t.Fatalf("bearer request: got %d want 201 (%s)", rec.Code, rec.Body.String())
	}
}

// ---- (5) handleWS does not write after upgrade ----

type fakeWS struct {
	hijack bool
	write  bool
	err    error
}

func (f *fakeWS) ServeWS(w http.ResponseWriter, _ *http.Request, _ string, _ contracts.Store) error {
	if f.hijack {
		if _, _, err := w.(http.Hijacker).Hijack(); err != nil {
			return err
		}
	}
	if f.write {
		http.Error(w, "handshake rejected", http.StatusUpgradeRequired)
	}
	return f.err
}

// hijackRecorder is a ResponseRecorder that supports Hijack and fails the test
// if anything is written after hijacking.
type hijackRecorder struct {
	*httptest.ResponseRecorder
	t        *testing.T
	hijacked bool
}

func (h *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	c1, c2 := net.Pipe()
	_ = c2.Close()
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}

func (h *hijackRecorder) WriteHeader(code int) {
	if h.hijacked {
		h.t.Errorf("WriteHeader(%d) after hijack", code)
	}
	h.ResponseRecorder.WriteHeader(code)
}

func (h *hijackRecorder) Write(b []byte) (int, error) {
	if h.hijacked {
		h.t.Errorf("Write(%q) after hijack", b)
	}
	return h.ResponseRecorder.Write(b)
}

func wsServer(ws WSServer) http.Handler {
	return New(Deps{Store: newFakeStore(), WS: ws, TokenSecret: testSecret})
}

func TestHandleWSNoWriteAfterHijack(t *testing.T) {
	h := wsServer(&fakeWS{hijack: true, err: errors.New("conn closed")})
	req := httptest.NewRequest("GET", "/ws", nil)
	req.Header.Set("Authorization", "Bearer "+tokenFor("u1"))
	rec := &hijackRecorder{ResponseRecorder: httptest.NewRecorder(), t: t}
	h.ServeHTTP(rec, req)
	if !rec.hijacked {
		t.Fatal("hijack was not passed through the wrapper")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("body written after hijack: %q", rec.Body.String())
	}
}

func TestHandleWSNoDoubleWriteAfterRejection(t *testing.T) {
	h := wsServer(&fakeWS{write: true, err: errors.New("bad handshake")})
	req := httptest.NewRequest("GET", "/ws", nil)
	req.Header.Set("Authorization", "Bearer "+tokenFor("u1"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUpgradeRequired || strings.Contains(rec.Body.String(), "websocket error") {
		t.Fatalf("got %d %q, want only the hub's 426 response", rec.Code, rec.Body.String())
	}
}

func TestHandleWSErrorBeforeAnyWrite(t *testing.T) {
	h := wsServer(&fakeWS{err: errors.New("early failure")})
	req := httptest.NewRequest("GET", "/ws", nil)
	req.Header.Set("Authorization", "Bearer "+tokenFor("u1"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d want 400", rec.Code)
	}
}

func TestClientIPTrustProxy(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:5555"
	r.Header.Add("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	old := trustProxy
	t.Cleanup(func() { trustProxy = old })

	trustProxy = false
	if got := clientIP(r); got != "10.0.0.2" {
		t.Errorf("untrusted: got %s want peer 10.0.0.2", got)
	}
	trustProxy = true
	if got := clientIP(r); got != "203.0.113.9" {
		t.Errorf("trusted: got %s want rightmost 203.0.113.9 (not spoofed 6.6.6.6)", got)
	}
	r.Header.Set("X-Forwarded-For", "garbage")
	if got := clientIP(r); got != "10.0.0.2" {
		t.Errorf("garbage XFF: got %s want peer", got)
	}
}
