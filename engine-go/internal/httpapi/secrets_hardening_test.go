package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Finding: a hub key's provider/base_url/api_style/extra_headers could be
// changed without re-entering the key, sending the stored key to a new host.
func TestHubSecrets_RoutingChangeRequiresValue(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data":[{"id":"m"}]}`) })
	e, base := newHubEnv(t, true, ok)
	var evilAuth atomic.Value
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilAuth.Store(r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"data":[{"id":"x"}]}`)
	}))
	defer evil.Close()
	tok := e.user("a@example.com")
	meta := map[string]any{"storage": "hub", "provider": "custom", "base_url": base, "default_model": "m",
		"extra_headers": map[string]string{"X-Title": "synus"}}
	if code, raw := e.req("POST", "/api/secrets", tok, map[string]any{"id": "k1", "kind": "model", "label": "mine", "meta": meta, "value": hubTestKey}); code != 201 {
		t.Fatalf("create: %d %s", code, raw)
	}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for kk, vv := range meta {
			m[kk] = vv
		}
		m[k] = v
		return m
	}
	for name, m := range map[string]map[string]any{
		"base_url":      with("base_url", evil.URL+"/v1"),
		"provider":      with("provider", "openai"),
		"api_style":     with("api_style", "anthropic_messages"),
		"extra_headers": with("extra_headers", map[string]string{"X-Title": "other"}),
		"drop headers":  with("extra_headers", map[string]string{}),
	} {
		code, raw := e.req("PUT", "/api/secrets/k1", tok, map[string]any{"meta": m})
		if code != 400 || !strings.Contains(raw, "value_required") {
			t.Errorf("%s change without value: %d %s", name, code, raw)
		}
	}
	// The stored meta is unchanged and the key still goes to the old host.
	if _, raw := e.req("POST", "/api/secrets/k1/test", tok, nil); jsonOf(t, raw)["ok"] != true {
		t.Fatalf("test: %s", raw)
	}
	if evilAuth.Load() != nil {
		t.Fatal("stored key was sent to the new host")
	}
	// Non-routing changes (default_model) do not need the key.
	if code, raw := e.req("PUT", "/api/secrets/k1", tok, map[string]any{"meta": with("default_model", "m2")}); code != 200 {
		t.Fatalf("default_model change: %d %s", code, raw)
	}
	// With the key re-entered the endpoint can change, and only the new key goes there.
	if code, raw := e.req("PUT", "/api/secrets/k1", tok, map[string]any{"meta": with("base_url", evil.URL+"/v1"), "value": "sk-new-KEY-for-evil"}); code != 200 {
		t.Fatalf("change with value: %d %s", code, raw)
	}
	e.req("POST", "/api/secrets/k1/test", tok, nil)
	if got, _ := evilAuth.Load().(string); got != "Bearer sk-new-KEY-for-evil" {
		t.Fatalf("new host got %q", got)
	}
}

// Finding: credential-bearing extra_headers were stored and returned in plaintext.
func TestHubSecrets_CredentialHeadersRejectedAndMasked(t *testing.T) {
	e, _ := newHubEnv(t, true, http.NotFoundHandler())
	tok := e.user("a@example.com")
	for _, h := range []string{"x-goog-api-key", "Ocp-Apim-Subscription-Key", "cf-aig-authorization", "Proxy-Authorization"} {
		code, raw := e.req("POST", "/api/secrets", tok, map[string]any{"id": "c1", "kind": "model", "label": "x", "value": "sk-abc",
			"meta": map[string]any{"storage": "hub", "provider": "openai", "extra_headers": map[string]string{h: "LEAKYVALUE123"}}})
		if code != 400 || strings.Contains(raw, "LEAKYVALUE") {
			t.Errorf("%s accepted: %d %s", h, code, raw)
		}
	}
	// Legacy rows that already hold one are masked in responses.
	uid := userOf(t, e, tok)
	if _, err := e.st.CreateSecret(t.Context(), contracts.Secret{ID: "old1", UserID: uid, Kind: "model", Label: "old",
		Meta: json.RawMessage(`{"provider":"openai","extra_headers":{"x-goog-api-key":"AIzaLEGACYSECRETVALUE","X-Title":"keepme"}}`)}, nil); err != nil {
		t.Fatal(err)
	}
	_, raw := e.req("GET", "/api/secrets", tok, nil)
	if strings.Contains(raw, "LEGACYSECRET") || !strings.Contains(raw, "keepme") || !strings.Contains(raw, "[redacted]") {
		t.Fatalf("list: %s", raw)
	}
}

// Finding: GET /api/models fanned out without limit, retried, and never
// cached failures.
func TestHubSecrets_ListModelsBoundedAndFailureCached(t *testing.T) {
	var inflight, peak, calls int32
	e, base := newHubEnv(t, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		n := atomic.AddInt32(&inflight, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(60 * time.Millisecond)
		atomic.AddInt32(&inflight, -1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	tok := e.user("a@example.com")
	const keys = 10
	for i := 0; i < keys; i++ {
		code, raw := e.req("POST", "/api/secrets", tok, map[string]any{"id": fmt.Sprintf("k%d", i), "kind": "model", "label": "x",
			"value": hubTestKey, "meta": map[string]any{"storage": "hub", "provider": "custom", "base_url": base, "default_model": "fallback"}})
		if code != 201 {
			t.Fatalf("create: %d %s", code, raw)
		}
	}
	code, raw := e.req("GET", "/api/models", tok, nil)
	if code != 200 || len(jsonOf(t, raw)["models"].([]any)) != keys {
		t.Fatalf("models: %d %s", code, raw)
	}
	if p := atomic.LoadInt32(&peak); p > listModelsParallel {
		t.Fatalf("peak concurrency %d > %d", p, listModelsParallel)
	}
	if n := atomic.LoadInt32(&calls); n != keys {
		t.Fatalf("provider calls %d, want %d (one attempt per key)", n, keys)
	}
	// A second page load uses the cached failures.
	e.req("GET", "/api/models", tok, nil)
	if n := atomic.LoadInt32(&calls); n != keys {
		t.Fatalf("failing keys re-queried: %d calls", n)
	}
}
