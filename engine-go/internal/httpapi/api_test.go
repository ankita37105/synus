package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// ---- hand-written fakes ----

// fakeStore is a tiny in-memory contracts.Store. Unused methods fall through
// to the embedded nil interface (they would panic, failing a test loudly).
type fakeStore struct {
	contracts.Store
	mu      sync.Mutex
	threads []contracts.Thread
}

func newFakeStore() *fakeStore { return &fakeStore{} }

func (f *fakeStore) ListThreads(_ context.Context, _ string) ([]contracts.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contracts.Thread(nil), f.threads...), nil
}

func (f *fakeStore) CreateThread(_ context.Context, uid string, t contracts.Thread) (contracts.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t.ID = "t" + string(rune('0'+len(f.threads)))
	t.UserID = uid
	f.threads = append(f.threads, t)
	return t, nil
}

// ---- harness ----

var testSecret = []byte("test-secret-test-secret-test-1234")

type harness struct {
	h     http.Handler
	store *fakeStore
}

func newHarness() *harness {
	st := newFakeStore()
	return &harness{h: New(Deps{Store: st, TokenSecret: testSecret}), store: st}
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

// errCode asserts the contract error shape and returns its code.
func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m := decode(t, rec)
	e, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("body %q lacks {\"error\":{...}}", rec.Body.String())
	}
	code, _ := e["code"].(string)
	msg, _ := e["message"].(string)
	if code == "" || msg == "" {
		t.Fatalf("error object %v missing code/message", e)
	}
	return code
}

// ---- auth middleware ----

func TestAuthRequired(t *testing.T) {
	hs := newHarness()
	cases := []struct{ method, path string }{
		{"GET", "/api/me"},
		{"GET", "/api/agent"},
		{"PUT", "/api/agent"},
		{"GET", "/api/threads"},
		{"POST", "/api/threads"},
		{"DELETE", "/api/threads/abc"},
		{"GET", "/api/threads/abc/messages"},
		{"GET", "/api/events"},
		{"GET", "/api/sync"},
	}
	for _, c := range cases {
		rec := hs.do(c.method, c.path, "", map[string]any{})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: got %d want 401", c.method, c.path, rec.Code)
			continue
		}
		if code := errCode(t, rec); code != "unauthorized" {
			t.Errorf("%s %s: code %q", c.method, c.path, code)
		}
	}
}

func TestRemovedRoutesAreGone(t *testing.T) {
	hs := newHarness()
	for _, c := range []struct{ method, path string }{
		{"POST", "/v1/chat/completions"},
		{"GET", "/api/billing/balance"},
		{"POST", "/api/billing/checkout"},
		{"POST", "/api/agents/run"},
		{"GET", "/api/keys"},
		{"GET", "/api/vps"},
		{"POST", "/api/worker/login"},
	} {
		rec := hs.do(c.method, c.path, "u1", map[string]any{})
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: got %d want 404", c.method, c.path, rec.Code)
		}
	}
	if rec := hs.do("GET", "/api/nope", "u1", nil); rec.Code != http.StatusNotFound || errCode(t, rec) != "not_found" {
		t.Errorf("unknown api path: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAuthRejectsBadToken(t *testing.T) {
	hs := newHarness()
	forged := newTokenSigner([]byte("another-secret-another-secret-00")).issue("u1")
	for _, tok := range []string{"garbage", "a.b", tokenFor("u1") + "x", forged} {
		req := httptest.NewRequest("GET", "/api/threads", nil)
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
	rec := hs.do("GET", "/api/threads", "u1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHealth(t *testing.T) {
	rec := newHarness().do("GET", "/api/health", "", nil)
	m := decode(t, rec)
	if rec.Code != 200 || m["ok"] != true || m["version"] == "" {
		t.Fatalf("health = %d %v", rec.Code, m)
	}
}

func TestVersionEndpointIsPublic(t *testing.T) {
	oldV, oldC, oldB := Version, Commit, BuildTime
	defer func() { Version, Commit, BuildTime = oldV, oldC, oldB }()
	Version, Commit, BuildTime = "build-abc123", "", "2026-01-02T03:04:05Z"
	rec := newHarness().do("GET", "/api/version", "", nil)
	m := decode(t, rec)
	if rec.Code != 200 || m["version"] != "build-abc123" || m["commit"] != "" || m["built_at"] != "2026-01-02T03:04:05Z" || len(m) != 3 {
		t.Fatalf("version = %d %v", rec.Code, m)
	}
}

func TestInvalidJSONUsesContractShape(t *testing.T) {
	hs := newHarness()
	req := httptest.NewRequest("POST", "/api/register", bytes.NewBufferString(`{nope`))
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	if rec.Code != 400 || errCode(t, rec) != "invalid_json" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}
