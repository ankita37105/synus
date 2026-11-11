package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/store"
)

const hubTestKey = "sk-hub-SUPERSECRET-0123456789"

type hubEnv struct {
	t     *testing.T
	st    contracts.Store
	api   *httptest.Server
	logs  *syncBuffer
	calls atomic.Int32
}

func newHubEnv(t *testing.T, withKeys bool, provider http.Handler) (*hubEnv, string) {
	t.Helper()
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	logs := &syncBuffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	master := []byte("0123456789abcdef0123456789abcdef")
	st, err := store.New(t.TempDir(), master)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	deps := Deps{Store: st, TokenSecret: testSecret}
	if withKeys {
		deps.HubKeys, err = hubkeys.New(st, master)
		if err != nil {
			t.Fatal(err)
		}
	}
	e := &hubEnv{t: t, st: st, logs: logs}
	api := httptest.NewServer(New(deps))
	t.Cleanup(api.Close)
	e.api = api
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.calls.Add(1)
		provider.ServeHTTP(w, r)
	}))
	t.Cleanup(prov.Close)
	return e, prov.URL + "/v1"
}

func (e *hubEnv) req(method, path, tok string, body any) (int, string) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, e.api.URL+path, rd)
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (e *hubEnv) user(email string) string {
	e.t.Helper()
	code, raw := e.req("POST", "/api/register", "", map[string]any{"email": email, "password": "correct-horse", "name": email})
	if code != 201 {
		e.t.Fatalf("register: %d %s", code, raw)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	return m["token"].(string)
}

func jsonOf(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("bad json %q", raw)
	}
	return m
}

func TestHubSecrets_CreateTestModelsNeverEchoValue(t *testing.T) {
	var gotAuth string
	e, base := newHubEnv(t, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != "Bearer "+hubTestKey {
			w.WriteHeader(401)
			fmt.Fprintf(w, `{"error":{"message":"bad key %s"}}`, gotAuth)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"gpt-a"},{"id":"gpt-b"}]}`)
	}))
	tok := e.user("a@example.com")
	meta := map[string]any{"storage": "hub", "provider": "custom", "base_url": base, "default_model": "gpt-a"}

	// value is required for storage hub.
	code, raw := e.req("POST", "/api/secrets", tok, map[string]any{"id": "k1", "kind": "model", "label": "mine", "meta": meta})
	if code != 400 || !strings.Contains(raw, "invalid_value") {
		t.Fatalf("missing value: %d %s", code, raw)
	}
	// sealed is rejected for storage hub.
	code, raw = e.req("POST", "/api/secrets", tok, map[string]any{"id": "k1", "kind": "model", "label": "mine", "meta": meta, "value": hubTestKey, "sealed": map[string]string{"n": "AAAA"}})
	if code != 400 {
		t.Fatalf("sealed+hub: %d %s", code, raw)
	}
	// custom needs a base_url.
	code, _ = e.req("POST", "/api/secrets", tok, map[string]any{"id": "k1", "kind": "model", "label": "mine", "value": hubTestKey,
		"meta": map[string]any{"storage": "hub", "provider": "custom"}})
	if code != 400 {
		t.Fatalf("custom without base_url: %d", code)
	}

	code, raw = e.req("POST", "/api/secrets", tok, map[string]any{"id": "k1", "kind": "model", "label": "mine", "meta": meta, "value": hubTestKey})
	if code != 201 {
		t.Fatalf("create: %d %s", code, raw)
	}
	if strings.Contains(raw, hubTestKey) || strings.Contains(raw, "SUPERSECRET") {
		t.Fatalf("create echoed the value: %s", raw)
	}
	sec := jsonOf(t, raw)["secret"].(map[string]any)
	m := sec["meta"].(map[string]any)
	if m["storage"] != "hub" || m["api_style"] != "openai_chat" || m["default_model"] != "gpt-a" {
		t.Fatalf("meta %v", m)
	}
	if _, has := sec["value"]; has {
		t.Fatal("value field in response")
	}

	// Never in list / get-ish responses either, and not in stored metadata.
	code, raw = e.req("GET", "/api/secrets", tok, nil)
	if code != 200 || strings.Contains(raw, "SUPERSECRET") || !strings.Contains(raw, `"k1"`) {
		t.Fatalf("list: %d %s", code, raw)
	}
	stored, _ := e.st.GetSecret(t.Context(), userOf(t, e, tok), "k1")
	if strings.Contains(string(stored.Meta), "SUPERSECRET") {
		t.Fatal("key leaked into meta")
	}

	// Test endpoint.
	code, raw = e.req("POST", "/api/secrets/k1/test", tok, nil)
	tr := jsonOf(t, raw)
	if code != 200 || tr["ok"] != true || len(tr["models"].([]any)) != 2 || strings.Contains(raw, "SUPERSECRET") {
		t.Fatalf("test: %d %s", code, raw)
	}
	// GET /api/models lists the live models.
	code, raw = e.req("GET", "/api/models", tok, nil)
	ms := jsonOf(t, raw)["models"].([]any)
	if code != 200 || len(ms) != 2 || ms[0].(map[string]any)["secret_id"] != "k1" || ms[0].(map[string]any)["storage"] != "hub" ||
		ms[0].(map[string]any)["provider"] != "custom" || ms[0].(map[string]any)["label"] != "mine" {
		t.Fatalf("models: %d %s", code, raw)
	}

	// PUT with a wrong new key: the test reports the provider error with the key redacted.
	code, raw = e.req("PUT", "/api/secrets/k1", tok, map[string]any{"value": "sk-wrong-KEYKEYKEY12345"})
	if code != 200 || strings.Contains(raw, "KEYKEY") {
		t.Fatalf("put value: %d %s", code, raw)
	}
	code, raw = e.req("POST", "/api/secrets/k1/test", tok, nil)
	tr = jsonOf(t, raw)
	if code != 200 || tr["ok"] != false || strings.Contains(raw, "KEYKEY") || !strings.Contains(fmt.Sprint(tr["error"]), "401") {
		t.Fatalf("bad key test: %d %s", code, raw)
	}
	// Restore, label-only update keeps working, storage cannot change.
	e.req("PUT", "/api/secrets/k1", tok, map[string]any{"value": hubTestKey})
	code, _ = e.req("PUT", "/api/secrets/k1", tok, map[string]any{"label": "renamed"})
	if code != 200 {
		t.Fatalf("label update: %d", code)
	}
	code, raw = e.req("PUT", "/api/secrets/k1", tok, map[string]any{"meta": map[string]any{"storage": "node", "provider": "openai"}})
	if code != 400 {
		t.Fatalf("storage change: %d %s", code, raw)
	}
	code, raw = e.req("POST", "/api/secrets/k1/test", tok, nil)
	if jsonOf(t, raw)["ok"] != true {
		t.Fatalf("test after restore: %d %s", code, raw)
	}

	// Other users cannot see, test or update it.
	tokB := e.user("b@example.com")
	if code, _ = e.req("POST", "/api/secrets/k1/test", tokB, nil); code != 404 {
		t.Fatalf("cross-user test: %d", code)
	}
	if code, _ = e.req("PUT", "/api/secrets/k1", tokB, map[string]any{"value": "x"}); code != 404 {
		t.Fatalf("cross-user put: %d", code)
	}
	if _, raw = e.req("GET", "/api/models", tokB, nil); strings.Contains(raw, "k1") {
		t.Fatalf("cross-user models: %s", raw)
	}

	// Auth required.
	if code, _ = e.req("GET", "/api/models", "", nil); code != 401 {
		t.Fatalf("unauth models: %d", code)
	}

	// Delete removes the blob.
	if code, _ = e.req("DELETE", "/api/secrets/k1", tok, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := e.st.(contracts.HubSecretStore).GetHubSecret(t.Context(), userOf(t, e, tok), "k1"); err == nil {
		t.Fatal("blob survived delete")
	}

	// Nothing logged contains the key.
	if strings.Contains(e.logs.String(), "SUPERSECRET") {
		t.Fatalf("key in logs: %s", e.logs.String())
	}
}

func userOf(t *testing.T, e *hubEnv, tok string) string {
	t.Helper()
	uid, _, _, err := newTokenSigner(testSecret).verifySession(tok)
	if err != nil {
		t.Fatalf("cannot resolve user: %v", err)
	}
	return uid
}

func TestHubSecrets_ValueOnlyForHubStorage(t *testing.T) {
	e, _ := newHubEnv(t, true, http.NotFoundHandler())
	tok := e.user("a@example.com")
	code, raw := e.req("POST", "/api/secrets", tok, map[string]any{"id": "n1", "kind": "model", "label": "x",
		"meta": map[string]any{"provider": "openai"}, "value": "sk-abc", "sealed": map[string]string{"n": "AAAA"}})
	if code != 400 || !strings.Contains(raw, "invalid_value") || strings.Contains(raw, "sk-abc") {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestHubSecrets_BaseURLValidation(t *testing.T) {
	e, _ := newHubEnv(t, true, http.NotFoundHandler())
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	tok := e.user("a@example.com")
	for _, u := range []string{"http://api.example.com/v1", "https://u:p@api.example.com/v1", "https://api.example.com/v1?k=1", "https://127.0.0.1/v1"} {
		code, raw := e.req("POST", "/api/secrets", tok, map[string]any{"id": "c1", "kind": "model", "label": "x", "value": "sk-abc",
			"meta": map[string]any{"storage": "hub", "provider": "custom", "base_url": u}})
		if code != 400 {
			t.Errorf("%s accepted: %d %s", u, code, raw)
		}
	}
	// extra_headers must not carry credentials.
	code, _ := e.req("POST", "/api/secrets", tok, map[string]any{"id": "c2", "kind": "model", "label": "x", "value": "sk-abc",
		"meta": map[string]any{"storage": "hub", "provider": "openai", "extra_headers": map[string]string{"Authorization": "Bearer z"}}})
	if code != 400 {
		t.Errorf("auth header accepted: %d", code)
	}
}

func TestHubSecrets_Unavailable503WithoutHubKeys(t *testing.T) {
	e, _ := newHubEnv(t, false, http.NotFoundHandler())
	tok := e.user("a@example.com")
	code, _ := e.req("POST", "/api/secrets", tok, map[string]any{"id": "u1", "kind": "model", "label": "x", "value": "sk-abc",
		"meta": map[string]any{"storage": "hub", "provider": "openai"}})
	if code != 503 {
		t.Fatalf("got %d", code)
	}
	// /api/models still works (empty).
	if code, raw := e.req("GET", "/api/models", tok, nil); code != 200 || !strings.Contains(raw, `"models":[]`) {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestHubSecrets_NodeStoredModelsListDefaultModel(t *testing.T) {
	e, _ := newHubEnv(t, true, http.NotFoundHandler())
	tok := e.user("a@example.com")
	uid := userOf(t, e, tok)
	if _, err := e.st.CreateSecret(t.Context(), contracts.Secret{ID: "nd1", UserID: uid, Kind: "model", Label: "srv",
		Meta: json.RawMessage(`{"provider":"openai","default_model":"gpt-x"}`)}, nil); err != nil {
		t.Fatal(err)
	}
	_, raw := e.req("GET", "/api/models", tok, nil)
	ms := jsonOf(t, raw)["models"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["model"] != "gpt-x" || ms[0].(map[string]any)["storage"] != "node" {
		t.Fatalf("%s", raw)
	}
	// Test on a node-stored secret explains instead of calling out.
	_, raw = e.req("POST", "/api/secrets/nd1/test", tok, nil)
	if jsonOf(t, raw)["ok"] != false {
		t.Fatalf("%s", raw)
	}
}
