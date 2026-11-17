package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/store"
)

const (
	cnAccessToken  = "at-SECRET-access-1"
	cnRefreshToken = "rt-SECRET-refresh-1"
	cnClientSecret = "client-SECRET-xyz"
	cnMCPSecret    = "mcp-SECRET-key-42"
)

type connEnv struct {
	*hubEnv
	mgr     *connectors.Manager
	mu      sync.Mutex
	revoked []string
	prov    *httptest.Server
	mcp     *httptest.Server
}

func newConnEnv(t *testing.T, allowPrivate bool, withMgr bool) *connEnv {
	t.Helper()
	master := []byte("0123456789abcdef0123456789abcdef")
	st, err := store.New(t.TempDir(), master)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ce := &connEnv{}

	pm := http.NewServeMux()
	pm.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.PostForm.Get("code") != "good-code" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"expires_in":3600,"scope":"https://www.googleapis.com/auth/gmail.readonly"}`, cnAccessToken, cnRefreshToken)
	})
	pm.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+cnAccessToken {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"email":"alice@example.com"}`)
	})
	pm.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ce.mu.Lock()
		ce.revoked = append(ce.revoked, r.PostForm.Get("token"))
		ce.mu.Unlock()
	})
	ce.prov = httptest.NewServer(pm)
	t.Cleanup(ce.prov.Close)

	ce.mcp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(200)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+cnMCPSecret {
			w.WriteHeader(401)
			return
		}
		var msg struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(202)
			return
		}
		res := `{}`
		if msg.Method == "tools/list" {
			res = `{"tools":[{"name":"search"},{"name":"fetch"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, *msg.ID, res)
	}))
	t.Cleanup(ce.mcp.Close)

	deps := Deps{Store: st, TokenSecret: testSecret, PublicURL: "https://hub.example.com"}
	if withMgr {
		cs := st.(connectors.Store)
		ep := &connectors.Endpoints{Auth: ce.prov.URL + "/auth", Token: ce.prov.URL + "/token", Revoke: ce.prov.URL + "/revoke", UserInfo: ce.prov.URL + "/userinfo"}
		path := t.TempDir() + "/catalog.json"
		cat := fmt.Sprintf(`{"version":"t1","connectors":[
		 {"id":"keyed","name":"Keyed","category":"Dev","kind":"remote_key","mcp_url":"%s/mcp","auth_header":"Authorization","key_label":"Bearer"},
		 {"id":"tmpl","name":"Tmpl","category":"Dev","kind":"remote_key","mcp_url":"https://<sub>.example.com/mcp","auth_header":"Authorization","key_label":"Bearer"},
		 {"id":"local","name":"Local","category":"Dev","kind":"node_local","package":"p","command":"npx p"}]}`, ce.mcp.URL)
		if err := os.WriteFile(path, []byte(cat), 0o600); err != nil {
			t.Fatal(err)
		}
		ce.mgr, err = connectors.New(cs, master, connectors.Config{
			PublicURL:      "https://hub.example.com",
			GoogleClientID: "cid", GoogleClientSecret: cnClientSecret,
			AllowPrivate: allowPrivate, Google: ep, CatalogPath: path,
		})
		if err != nil {
			t.Fatal(err)
		}
		deps.ConnectorManager = ce.mgr
	}
	ce.hubEnv = &hubEnv{t: t, st: st, logs: &syncBuffer{}}
	ce.api = httptest.NewServer(New(deps))
	t.Cleanup(ce.api.Close)
	return ce
}

// noRedirect GETs path without following redirects.
func (ce *connEnv) noRedirect(path string) (int, string) {
	ce.t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(ce.api.URL + path)
	if err != nil {
		ce.t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

// start POSTs an OAuth start route like the web app does and returns the
// response status, body, auth_url state and the browser-binding cookie.
// cookies are sent along (e.g. an existing binding cookie).
func (ce *connEnv) start(path, tok string, body any, cookies ...*http.Cookie) (int, string, string, *http.Cookie) {
	ce.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest("POST", ce.api.URL+path, bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+tok)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		ce.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var bind *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == oauthBindingCookieSecure || c.Name == oauthBindingCookie {
			bind = c
		}
	}
	state := ""
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		if a, ok := m["auth_url"].(string); ok {
			if au, err := url.Parse(a); err == nil {
				state = au.Query().Get("state")
			}
		}
	}
	return resp.StatusCode, string(raw), state, bind
}

// callback GETs the OAuth callback (not following the redirect) with cookies.
func (ce *connEnv) callback(query string, cookies ...*http.Cookie) (int, string) {
	ce.t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, _ := http.NewRequest("GET", ce.api.URL+"/api/connectors/oauth/callback?"+query, nil)
	for _, ck := range cookies {
		if ck != nil {
			r.AddCookie(&http.Cookie{Name: ck.Name, Value: ck.Value})
		}
	}
	resp, err := c.Do(r)
	if err != nil {
		ce.t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

func (ce *connEnv) connectGoogle(tok string) string {
	ce.t.Helper()
	code, raw, state, bind := ce.start("/api/connectors/google/start", tok, map[string]any{"scopes": []string{"gmail.readonly"}, "label": "Work"})
	if code != 200 || bind == nil {
		ce.t.Fatalf("start: %d %s (cookie %v)", code, raw, bind)
	}
	st, loc := ce.callback("code=good-code&state="+url.QueryEscape(state), bind)
	if st != http.StatusFound || loc != "/settings/connectors?connected=google" {
		ce.t.Fatalf("callback: %d %q", st, loc)
	}
	_, raw = ce.req("GET", "/api/connectors", tok, nil)
	l := jsonOf(ce.t, raw)["connectors"].([]any)
	if len(l) == 0 {
		ce.t.Fatalf("no connector after callback: %s", raw)
	}
	for i := len(l) - 1; i >= 0; i-- {
		if c := l[i].(map[string]any); c["type"] == "google" {
			return c["id"].(string)
		}
	}
	return l[len(l)-1].(map[string]any)["id"].(string)
}

func TestConnectorsRequireAuth(t *testing.T) {
	ce := newConnEnv(t, true, true)
	for _, rt := range [][2]string{
		{"GET", "/api/connectors"}, {"GET", "/api/connectors/catalog"}, {"POST", "/api/connectors/google/start"},
		{"POST", "/api/connectors/mcp"}, {"DELETE", "/api/connectors/x"}, {"POST", "/api/connectors/x/test"},
		{"POST", "/api/connectors/catalog/keyed/connect"},
	} {
		if code, raw := ce.req(rt[0], rt[1], "", nil); code != 401 {
			t.Errorf("%s %s: %d %s", rt[0], rt[1], code, raw)
		}
	}
}

func TestConnectorsDisabled(t *testing.T) {
	ce := newConnEnv(t, true, false)
	tok := ce.user("a@example.com")
	for _, rt := range [][2]string{{"GET", "/api/connectors"}, {"GET", "/api/connectors/catalog"}, {"POST", "/api/connectors/google/start"}, {"DELETE", "/api/connectors/x"}} {
		code, raw := ce.req(rt[0], rt[1], tok, nil)
		if code != 503 || !strings.Contains(raw, "connectors_unavailable") {
			t.Errorf("%s %s: %d %s", rt[0], rt[1], code, raw)
		}
	}
	if st, loc := ce.noRedirect("/api/connectors/oauth/callback?state=x&code=y"); st != 302 || loc != "/settings/connectors?error=connectors_unavailable" {
		t.Fatalf("callback: %d %q", st, loc)
	}
}

func TestConnectorsOAuthRoutesNeverReturnTokens(t *testing.T) {
	ce := newConnEnv(t, true, true)
	a := ce.user("a@example.com")

	code, raw := ce.req("GET", "/api/connectors", a, nil)
	if code != 200 {
		t.Fatalf("list: %d %s", code, raw)
	}
	var avail map[string]bool
	avail = map[string]bool{}
	for _, x := range jsonOf(t, raw)["available"].([]any) {
		m := x.(map[string]any)
		avail[m["type"].(string)] = m["enabled"].(bool)
		if m["scopes_available"] == nil {
			t.Fatalf("scopes_available must be an array: %s", raw)
		}
	}
	if !avail["google"] || avail["github"] || !avail["mcp"] {
		t.Fatalf("available = %v", avail)
	}

	// Start: bad input and disabled providers.
	if code, raw := ce.req("POST", "/api/connectors/google/start", a, map[string]any{}); code != 400 || !strings.Contains(raw, "invalid_request") {
		t.Fatalf("no scopes: %d %s", code, raw)
	}
	if code, _ := ce.req("POST", "/api/connectors/google/start", a, map[string]any{"scopes": []string{"gmail.nuke"}}); code != 400 {
		t.Fatalf("bad scope: %d", code)
	}
	if code, raw := ce.req("POST", "/api/connectors/github/start", a, nil); code != 503 || !strings.Contains(raw, "provider_disabled") {
		t.Fatalf("github disabled: %d %s", code, raw)
	}
	if code, _ := ce.req("POST", "/api/connectors/dropbox/start", a, nil); code != 400 {
		t.Fatalf("unknown type: %d", code)
	}
	code, raw, _, bind := ce.start("/api/connectors/google/start", a, map[string]any{"scopes": []string{"gmail.readonly"}})
	if code != 200 {
		t.Fatalf("start: %d %s", code, raw)
	}
	au, _ := url.Parse(jsonOf(t, raw)["auth_url"].(string))
	q := au.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("redirect_uri") != "https://hub.example.com/api/connectors/oauth/callback" ||
		strings.Contains(raw, cnClientSecret) {
		t.Fatalf("auth url: %s", raw)
	}

	// Callback redirects: errors never leak details.
	if st, loc := ce.noRedirect("/api/connectors/oauth/callback?code=good-code&state=bogus"); st != 302 || loc != "/settings/connectors?error=invalid_state" {
		t.Fatalf("bad state: %d %q", st, loc)
	}
	if st, loc := ce.callback("error=access_denied&state="+url.QueryEscape(q.Get("state")), bind); st != 302 || loc != "/settings/connectors?error=access_denied" {
		t.Fatalf("denied: %d %q", st, loc)
	}
	// ... and the state was consumed by the denial.
	if st, loc := ce.callback("code=good-code&state="+url.QueryEscape(q.Get("state")), bind); st != 302 || loc != "/settings/connectors?error=invalid_state" {
		t.Fatalf("reused state: %d %q", st, loc)
	}

	id := ce.connectGoogle(a)

	// No response ever carries tokens or the client secret.
	for _, path := range []string{"/api/connectors"} {
		_, raw := ce.req("GET", path, a, nil)
		for _, secret := range []string{cnAccessToken, cnRefreshToken, cnClientSecret, "SECRET"} {
			if strings.Contains(raw, secret) {
				t.Fatalf("%s leaked %q: %s", path, secret, raw)
			}
		}
		c := jsonOf(t, raw)["connectors"].([]any)[0].(map[string]any)
		if c["type"] != "google" || c["status"] != "connected" || c["account"] != "alice@example.com" || c["label"] != "Work" {
			t.Fatalf("connector: %v", c)
		}
		for _, banned := range []string{"access_token", "refresh_token", "token", "secret", "blob", "user_id"} {
			if _, ok := c[banned]; ok {
				t.Fatalf("connector exposes %q", banned)
			}
		}
	}
	code, raw = ce.req("POST", "/api/connectors/"+id+"/test", a, nil)
	if code != 200 || strings.Contains(raw, "SECRET") || !strings.Contains(raw, `"ok":true`) || !strings.Contains(raw, "gmail_search") {
		t.Fatalf("test: %d %s", code, raw)
	}

	// Tenant isolation: another user sees nothing and cannot touch it.
	b := ce.user("b@example.com")
	_, raw = ce.req("GET", "/api/connectors", b, nil)
	if l := jsonOf(t, raw)["connectors"].([]any); len(l) != 0 {
		t.Fatalf("b sees a's connectors: %s", raw)
	}
	if code, _ := ce.req("POST", "/api/connectors/"+id+"/test", b, nil); code != 404 {
		t.Fatalf("b test: %d", code)
	}
	if code, _ := ce.req("DELETE", "/api/connectors/"+id, b, nil); code != 404 {
		t.Fatalf("b delete: %d", code)
	}
	if _, raw := ce.req("GET", "/api/connectors", a, nil); len(jsonOf(t, raw)["connectors"].([]any)) != 1 {
		t.Fatal("a's connector disappeared")
	}
	// Another user cannot complete a's flow with their own session: state is per user and single use.

	// Delete revokes at the provider and removes it.
	if code, _ := ce.req("DELETE", "/api/connectors/"+id, a, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	ce.mu.Lock()
	revoked := append([]string(nil), ce.revoked...)
	ce.mu.Unlock()
	if len(revoked) != 1 || revoked[0] != cnRefreshToken {
		t.Fatalf("revoked = %v", revoked)
	}
	if code, _ := ce.req("DELETE", "/api/connectors/"+id, a, nil); code != 404 {
		t.Fatalf("second delete: %d", code)
	}
}

func TestConnectorsMCPRoutes(t *testing.T) {
	ce := newConnEnv(t, true, true)
	a, b := ce.user("a@example.com"), ce.user("b@example.com")

	body := map[string]any{"label": "Notion", "url": ce.mcp.URL + "/mcp?key=in-url-secret", "auth": "bearer", "secret": cnMCPSecret}
	code, raw := ce.req("POST", "/api/connectors/mcp", a, body)
	if code != 201 {
		t.Fatalf("add: %d %s", code, raw)
	}
	if strings.Contains(raw, cnMCPSecret) || strings.Contains(raw, "in-url-secret") {
		t.Fatalf("response leaked a secret: %s", raw)
	}
	c := jsonOf(t, raw)
	id := c["id"].(string)
	if c["type"] != "mcp" || c["status"] != "connected" || c["mcp_auth"] != "bearer" || c["mcp_url"] != ce.mcp.URL+"/mcp" {
		t.Fatalf("connector: %v", c)
	}
	_, raw = ce.req("GET", "/api/connectors", a, nil)
	if strings.Contains(raw, cnMCPSecret) || strings.Contains(raw, "in-url-secret") {
		t.Fatalf("list leaked a secret: %s", raw)
	}
	code, raw = ce.req("POST", "/api/connectors/"+id+"/test", a, nil)
	if code != 200 || !strings.Contains(raw, `"tools":["search","fetch"]`) {
		t.Fatalf("test: %d %s", code, raw)
	}
	// Wrong secret fails clearly and stores nothing.
	body["label"], body["secret"] = "Bad", "wrong"
	code, raw = ce.req("POST", "/api/connectors/mcp", a, body)
	if code != 502 || !strings.Contains(raw, "mcp_unreachable") || strings.Contains(raw, "wrong") && strings.Contains(raw, "secret\":\"wrong") {
		t.Fatalf("bad secret: %d %s", code, raw)
	}
	// Duplicate label, validation errors, unknown fields.
	body["label"], body["secret"] = "notion", cnMCPSecret
	if code, raw := ce.req("POST", "/api/connectors/mcp", a, body); code != 409 || !strings.Contains(raw, "label_taken") {
		t.Fatalf("dup: %d %s", code, raw)
	}
	if code, _ := ce.req("POST", "/api/connectors/mcp", a, map[string]any{"label": "x", "url": ce.mcp.URL, "auth": "bearer"}); code != 400 {
		t.Fatalf("no secret: %d", code)
	}
	if code, _ := ce.req("POST", "/api/connectors/mcp", a, map[string]any{"label": "x", "url": ce.mcp.URL, "bogus": 1}); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}
	// Isolation.
	if _, raw := ce.req("GET", "/api/connectors", b, nil); len(jsonOf(t, raw)["connectors"].([]any)) != 0 {
		t.Fatal("b sees a's mcp connector")
	}
	if code, _ := ce.req("POST", "/api/connectors/"+id+"/test", b, nil); code != 404 {
		t.Fatalf("b test: %d", code)
	}
	if code, _ := ce.req("DELETE", "/api/connectors/"+id, a, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
}

func TestConnectorsMCPSSRFGuard(t *testing.T) {
	ce := newConnEnv(t, false, true) // production mode: no private hosts
	a := ce.user("a@example.com")
	for _, u := range []string{ce.mcp.URL, "https://169.254.169.254/latest", "https://10.0.0.8/mcp", "http://example.com/mcp", "https://localhost/mcp"} {
		code, raw := ce.req("POST", "/api/connectors/mcp", a, map[string]any{"label": "x", "url": u, "auth": "none"})
		if code != 400 || !strings.Contains(raw, "invalid_request") {
			t.Errorf("%s: %d %s", u, code, raw)
		}
	}
	if code, _ := ce.req("POST", "/api/connectors/mcp/start", a, map[string]any{"url": "https://10.0.0.8/mcp"}); code != 400 {
		t.Fatalf("mcp oauth start: %d", code)
	}
}

func TestConnectorsCatalogRoutes(t *testing.T) {
	ce := newConnEnv(t, true, true)
	a := ce.user("a@example.com")
	code, raw := ce.req("GET", "/api/connectors/catalog", a, nil)
	if code != 200 {
		t.Fatalf("catalog: %d %s", code, raw)
	}
	m := jsonOf(t, raw)
	if m["version"] != "t1" || len(m["catalog"].([]any)) != 3 {
		t.Fatalf("catalog body: %s", raw)
	}
	tmpl := m["catalog"].([]any)[1].(map[string]any)
	if tmpl["url_template"] != true || tmpl["params"].([]any)[0] != "sub" {
		t.Fatalf("template entry: %v", tmpl)
	}
	// remote_key entry: secret required, then created, never echoed.
	if code, _ := ce.req("POST", "/api/connectors/catalog/keyed/connect", a, nil); code != 400 {
		t.Fatalf("no secret: %d", code)
	}
	code, raw = ce.req("POST", "/api/connectors/catalog/keyed/connect", a, map[string]any{"secret": cnMCPSecret})
	if code != 201 || strings.Contains(raw, cnMCPSecret) || jsonOf(t, raw)["catalog_id"] != "keyed" {
		t.Fatalf("connect: %d %s", code, raw)
	}
	// Template params are validated; node_local and unknown ids.
	if code, _ := ce.req("POST", "/api/connectors/catalog/tmpl/connect", a, map[string]any{"secret": "k", "params": map[string]string{"sub": "evil.com/"}}); code != 400 {
		t.Fatalf("bad param: %d", code)
	}
	if code, _ := ce.req("POST", "/api/connectors/catalog/tmpl/connect", a, map[string]any{"secret": "k"}); code != 400 {
		t.Fatalf("missing param: %d", code)
	}
	if code, raw := ce.req("POST", "/api/connectors/catalog/local/connect", a, nil); code != 400 || !strings.Contains(raw, "node_required") {
		t.Fatalf("node_local: %d %s", code, raw)
	}
	if code, _ := ce.req("POST", "/api/connectors/catalog/nope/connect", a, nil); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
}

// TestConnectorCallbackBoundToStartingBrowser: an authorization URL started
// by one account cannot be completed in another browser (connected-account
// CSRF): the callback needs the binding cookie set by /start, and a session
// cookie of a different user on the callback is refused too.
func TestConnectorCallbackBoundToStartingBrowser(t *testing.T) {
	ce := newConnEnv(t, true, true)
	attacker, victim := ce.user("attacker@example.com"), ce.user("victim@example.com")
	body := map[string]any{"scopes": []string{"gmail.readonly"}}

	code, raw, state, bind := ce.start("/api/connectors/google/start", attacker, body)
	if code != 200 || bind == nil {
		t.Fatalf("start: %d %s", code, raw)
	}
	if bind.Name != oauthBindingCookieSecure || !bind.HttpOnly || bind.SameSite != http.SameSiteLaxMode || bind.Path != "/" ||
		bind.MaxAge != 600 || !bind.Secure || len(bind.Value) != oauthBindingLen {
		t.Fatalf("binding cookie: %+v", bind)
	}
	if strings.Contains(raw, bind.Value) {
		t.Fatal("binding nonce leaked in the body")
	}
	// The victim's browser: no binding cookie.
	if st, loc := ce.callback("code=good-code&state=" + url.QueryEscape(state)); st != 302 || loc != "/settings/connectors?error=session_mismatch" {
		t.Fatalf("no cookie: %d %q", st, loc)
	}
	// The victim's browser with its own binding cookie (it started a flow too).
	_, _, _, victimBind := ce.start("/api/connectors/google/start", victim, body)
	_, _, state, _ = ce.start("/api/connectors/google/start", attacker, body, bind)
	if st, loc := ce.callback("code=good-code&state="+url.QueryEscape(state), victimBind); loc != "/settings/connectors?error=session_mismatch" {
		t.Fatalf("other browser: %d %q", st, loc)
	}
	// The right nonce but the session cookie of another user.
	_, _, state, _ = ce.start("/api/connectors/google/start", attacker, body, bind)
	sess := &http.Cookie{Name: SessionCookie, Value: victim}
	if st, loc := ce.callback("code=good-code&state="+url.QueryEscape(state), bind, sess); loc != "/settings/connectors?error=session_mismatch" {
		t.Fatalf("other session: %d %q", st, loc)
	}
	for _, tok := range []string{attacker, victim} {
		if _, raw := ce.req("GET", "/api/connectors", tok, nil); len(jsonOf(t, raw)["connectors"].([]any)) != 0 {
			t.Fatalf("a connector was created: %s", raw)
		}
	}
	// Starting again from the same browser reuses its nonce (parallel tabs),
	// and the browser that started the flow completes it.
	_, _, state, again := ce.start("/api/connectors/google/start", attacker, body, bind)
	if again == nil || again.Value != bind.Value {
		t.Fatalf("binding not reused: %+v", again)
	}
	if st, loc := ce.callback("code=good-code&state="+url.QueryEscape(state), bind, &http.Cookie{Name: SessionCookie, Value: attacker}); loc != "/settings/connectors?connected=google" {
		t.Fatalf("own browser: %d %q", st, loc)
	}
}

func TestConnectorStartIsRateLimited(t *testing.T) {
	ce := newConnEnv(t, true, true)
	a := ce.user("a@example.com")
	limited := false
	for i := 0; i < secretTestMax+2; i++ {
		code, raw, _, _ := ce.start("/api/connectors/google/start", a, map[string]any{"scopes": []string{"gmail.readonly"}})
		if code == http.StatusTooManyRequests {
			if !strings.Contains(raw, "rate_limited") {
				t.Fatalf("429 body: %s", raw)
			}
			limited = true
			break
		}
		if code != 200 {
			t.Fatalf("start %d: %d %s", i, code, raw)
		}
	}
	if !limited {
		t.Fatal("/start is not rate limited")
	}
	// Another user has their own budget.
	if code, raw, _, _ := ce.start("/api/connectors/google/start", ce.user("b@example.com"), map[string]any{"scopes": []string{"gmail.readonly"}}); code != 200 {
		t.Fatalf("other user: %d %s", code, raw)
	}
}

func TestConnectorsPatchReadOnly(t *testing.T) {
	ce := newConnEnv(t, true, true)
	a, b := ce.user("a@example.com"), ce.user("b@example.com")
	if code, _ := ce.req("PATCH", "/api/connectors/x", "", map[string]any{"read_only": true}); code != 401 {
		t.Fatalf("unauth: %d", code)
	}
	code, raw := ce.req("POST", "/api/connectors/mcp", a, map[string]any{"label": "Notion", "url": ce.mcp.URL + "/mcp", "auth": "bearer", "secret": cnMCPSecret})
	if code != 201 {
		t.Fatalf("add: %d %s", code, raw)
	}
	id := jsonOf(t, raw)["id"].(string)
	code, raw = ce.req("PATCH", "/api/connectors/"+id, a, map[string]any{"read_only": true})
	if code != 200 || !strings.Contains(raw, `"read_only"`) || strings.Contains(raw, cnMCPSecret) {
		t.Fatalf("on: %d %s", code, raw)
	}
	_, raw = ce.req("GET", "/api/connectors", a, nil)
	if !strings.Contains(raw, `"scopes":["read_only"]`) {
		t.Fatalf("list after on: %s", raw)
	}
	// Still usable after the toggle (blob intact).
	if code, raw = ce.req("POST", "/api/connectors/"+id+"/test", a, nil); code != 200 {
		t.Fatalf("test after toggle: %d %s", code, raw)
	}
	code, raw = ce.req("PATCH", "/api/connectors/"+id, a, map[string]any{"read_only": false})
	if code != 200 || strings.Contains(raw, "read_only") {
		t.Fatalf("off: %d %s", code, raw)
	}
	if code, _ := ce.req("PATCH", "/api/connectors/"+id, a, map[string]any{}); code != 400 {
		t.Fatalf("missing field: %d", code)
	}
	if code, _ := ce.req("PATCH", "/api/connectors/"+id, b, map[string]any{"read_only": true}); code != 404 {
		t.Fatalf("other user: %d", code)
	}
	gid := ce.connectGoogle(a)
	if code, raw := ce.req("PATCH", "/api/connectors/"+gid, a, map[string]any{"read_only": true}); code != 400 || !strings.Contains(raw, "read_only_unsupported") {
		t.Fatalf("google: %d %s", code, raw)
	}
}
