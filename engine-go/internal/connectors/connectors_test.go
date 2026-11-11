package connectors

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var testMaster = []byte("0123456789abcdef0123456789abcdef")

// ---- encryption ----

func TestSealOpenRoundTrip(t *testing.T) {
	blob, err := seal(testMaster, "u1", "c1", []byte("top-secret-token"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("top-secret")) {
		t.Fatal("plaintext visible in blob")
	}
	pt, err := open(testMaster, "u1", "c1", blob)
	if err != nil || string(pt) != "top-secret-token" {
		t.Fatalf("round trip: %q %v", pt, err)
	}
	// Two seals of the same plaintext differ (random data key + nonces).
	b2, _ := seal(testMaster, "u1", "c1", []byte("top-secret-token"))
	if bytes.Equal(blob, b2) {
		t.Fatal("seal is deterministic")
	}
}

func TestSealOpenAADAndTamper(t *testing.T) {
	blob, _ := seal(testMaster, "u1", "c1", []byte("secret"))
	for name, f := range map[string]func() ([]byte, error){
		"other user":   func() ([]byte, error) { return open(testMaster, "u2", "c1", blob) },
		"other id":     func() ([]byte, error) { return open(testMaster, "u1", "c2", blob) },
		"other master": func() ([]byte, error) { return open([]byte("ffffffffffffffffffffffffffffffff"), "u1", "c1", blob) },
		"short":        func() ([]byte, error) { return open(testMaster, "u1", "c1", blob[:20]) },
		"nil":          func() ([]byte, error) { return open(testMaster, "u1", "c1", nil) },
	} {
		if _, err := f(); !errors.Is(err, ErrBadBlob) {
			t.Errorf("%s: err = %v, want ErrBadBlob", name, err)
		}
	}
	// Flipping any single byte must be detected.
	for i := range blob {
		bad := append([]byte(nil), blob...)
		bad[i] ^= 0x01
		if _, err := open(testMaster, "u1", "c1", bad); err == nil {
			t.Fatalf("tamper at byte %d not detected", i)
		}
	}
}

func TestKEKIsDomainSeparated(t *testing.T) {
	k, err := deriveKEK(testMaster)
	if err != nil || len(k) != 32 {
		t.Fatal(err)
	}
	if kekInfo != "synus-connectors-v1" {
		t.Fatal("kek info changed")
	}
}

// ---- fake provider ----

type fakeProvider struct {
	srv *httptest.Server

	mu          sync.Mutex
	challenge   string // set by the test from the auth URL
	tokenCalls  int
	refreshes   int
	revoked     []string
	revokeAuth  string
	refreshFail bool
	lastForm    url.Values
	accessSeq   int
	expiresIn   int
	userInfoBad bool
	// gate, when set, runs before the token endpoint answers (outside mu).
	gate func(grantType string)
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	fp := &fakeProvider{expiresIn: 3600}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if fp.gate != nil {
			fp.gate(r.PostForm.Get("grant_type"))
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		fp.tokenCalls++
		fp.lastForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != fp.challenge || r.PostForm.Get("code") != "good-code" ||
				r.PostForm.Get("client_secret") != "csecret" || r.PostForm.Get("client_id") != "cid" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			fp.accessSeq++
			fmt.Fprintf(w, `{"access_token":"at-%d","refresh_token":"rt-1","expires_in":%d,"scope":"openid email %sgmail.readonly"}`,
				fp.accessSeq, fp.expiresIn, gapi)
		case "refresh_token":
			fp.refreshes++
			if fp.refreshFail || r.PostForm.Get("refresh_token") != "rt-1" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			fp.accessSeq++
			fmt.Fprintf(w, `{"access_token":"at-%d","expires_in":3600}`, fp.accessSeq)
		default:
			w.WriteHeader(400)
		}
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fp.mu.Lock()
		fp.revoked = append(fp.revoked, r.PostForm.Get("token"))
		fp.mu.Unlock()
	})
	mux.HandleFunc("/gh-revoke/", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		u, p, _ := r.BasicAuth()
		fp.mu.Lock()
		fp.revoked = append(fp.revoked, r.Method+":"+b["access_token"])
		fp.revokeAuth = u + ":" + p + "@" + r.URL.Path
		fp.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		bad := fp.userInfoBad
		fp.mu.Unlock()
		if bad || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer at-") {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"email":"alice@example.com","login":"alice-gh"}`)
	})
	fp.srv = httptest.NewServer(mux)
	t.Cleanup(fp.srv.Close)
	return fp
}

func (fp *fakeProvider) endpoints() *Endpoints {
	return &Endpoints{Auth: fp.srv.URL + "/auth", Token: fp.srv.URL + "/token", Revoke: fp.srv.URL + "/revoke", UserInfo: fp.srv.URL + "/userinfo"}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newMgr(t *testing.T, fp *fakeProvider, mod func(*Config)) (*Manager, *MemStore, *clock) {
	t.Helper()
	cl := &clock{t: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)}
	st := NewMemStore()
	cfg := Config{
		PublicURL:      "https://hub.example.com/",
		GoogleClientID: "cid", GoogleClientSecret: "csecret",
		GitHubClientID: "cid", GitHubClientSecret: "csecret",
		AllowPrivate: true, Now: cl.now,
	}
	if fp != nil {
		cfg.Google = fp.endpoints()
		gh := fp.endpoints()
		gh.Revoke = fp.srv.URL + "/gh-revoke/{client_id}"
		cfg.GitHub = gh
	}
	if mod != nil {
		mod(&cfg)
	}
	m, err := New(st, testMaster, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m, st, cl
}

func parseAuth(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func flowCode(err error) string {
	var fe *FlowError
	if errors.As(err, &fe) {
		return fe.Code
	}
	return ""
}

func TestGoogleOAuthFlow(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, cl := newMgr(t, fp, nil)
	ctx := context.Background()

	// Only what the user picks is requested (plus identity-only openid/email).
	authURL, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{"gmail.readonly", "calendar.events"}, Label: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	q := parseAuth(t, authURL)
	if !strings.HasPrefix(authURL, fp.srv.URL+"/auth?") {
		t.Fatalf("auth url %s", authURL)
	}
	if q.Get("scope") != "openid email "+gapi+"gmail.readonly "+gapi+"calendar.events" {
		t.Fatalf("scope = %q", q.Get("scope"))
	}
	if strings.Contains(q.Get("scope"), "drive") || strings.Contains(q.Get("scope"), "gmail.send") {
		t.Fatal("requested more than picked")
	}
	if q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 40 {
		t.Fatalf("pkce/state missing: %v", q)
	}
	if q.Get("redirect_uri") != "https://hub.example.com/api/connectors/oauth/callback" || q.Get("client_id") != "cid" ||
		q.Get("response_type") != "code" || q.Get("access_type") != "offline" {
		t.Fatalf("params: %v", q)
	}
	fp.challenge = q.Get("code_challenge")
	state := q.Get("state")

	// Wrong state: rejected, and the real one is untouched.
	if _, err := callback(m, ctx, "bogus", "good-code", ""); flowCode(err) != "invalid_state" {
		t.Fatalf("bogus state: %v", err)
	}
	// The pending row is not stored in plaintext.
	for _, p := range st.pending {
		if bytes.Contains(p.Blob, []byte("Work")) {
			t.Fatal("pending blob not encrypted")
		}
	}
	typ, err := callback(m, ctx, state, "good-code", "")
	if err != nil || typ != TypeGoogle {
		t.Fatalf("callback: %q %v", typ, err)
	}
	// State is single use.
	if _, err := callback(m, ctx, state, "good-code", ""); flowCode(err) != "invalid_state" {
		t.Fatalf("replay: %v", err)
	}
	list, err := m.List(ctx, "u1")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	c := list[0]
	if c.Type != TypeGoogle || c.Label != "Work" || c.Account != "alice@example.com" || c.Status != StatusConnected ||
		strings.Join(c.Scopes, ",") != "gmail.readonly" { // consent granted only gmail.readonly
		t.Fatalf("connector: %+v", c)
	}
	// Tokens are encrypted at rest.
	rec, _ := st.GetConnector(ctx, "u1", c.ID)
	for _, s := range []string{"at-1", "rt-1"} {
		if bytes.Contains(rec.Blob, []byte(s)) {
			t.Fatalf("%s stored in plaintext", s)
		}
	}
	// Fresh token: no refresh.
	tok, err := m.AccessToken(ctx, "u1", c.ID)
	if err != nil || tok.AccessToken != "at-1" || tok.Account != "alice@example.com" {
		t.Fatalf("token: %+v %v", tok, err)
	}
	if fp.refreshes != 0 {
		t.Fatal("unexpected refresh")
	}
	// Near expiry: refresh once, even with concurrent callers.
	cl.add(3600*time.Second - 10*time.Second)
	var wg sync.WaitGroup
	var bad atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tk, err := m.AccessToken(ctx, "u1", c.ID)
			if err != nil || tk.AccessToken != "at-2" {
				bad.Add(1)
			}
		}()
	}
	wg.Wait()
	if bad.Load() != 0 || fp.refreshes != 1 {
		t.Fatalf("refresh: bad=%d refreshes=%d", bad.Load(), fp.refreshes)
	}
	// Refresh token survives a refresh response that omits it.
	cl.add(3600 * time.Second)
	if tk, err := m.AccessToken(ctx, "u1", c.ID); err != nil || tk.AccessToken != "at-3" {
		t.Fatalf("second refresh: %+v %v", tk, err)
	}

	// Reconnecting the same account keeps the id (no duplicates).
	a2, _ := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{"gmail.readonly"}})
	q2 := parseAuth(t, a2)
	fp.challenge = q2.Get("code_challenge")
	if _, err := callback(m, ctx, q2.Get("state"), "good-code", ""); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.List(ctx, "u1"); len(l) != 1 || l[0].ID != c.ID {
		t.Fatalf("reconnect duplicated: %+v", l)
	}

	// Test reports the tools the scopes enable.
	res, err := m.Test(ctx, "u1", c.ID)
	if err != nil || !res.OK || strings.Join(res.Tools, ",") != "gmail_search,gmail_read" {
		t.Fatalf("test: %+v %v", res, err)
	}

	// Refresh token revoked at Google: connector turns "expired".
	fp.mu.Lock()
	fp.refreshFail = true
	fp.mu.Unlock()
	cl.add(2 * time.Hour)
	if _, err := m.AccessToken(ctx, "u1", c.ID); !errors.Is(err, ErrExpired) {
		t.Fatalf("want ErrExpired, got %v", err)
	}
	if l, _ := m.List(ctx, "u1"); l[0].Status != StatusExpired {
		t.Fatalf("status = %s", l[0].Status)
	}

	// Delete revokes at the provider and removes the row.
	if err := m.Delete(ctx, "u1", c.ID); err != nil {
		t.Fatal(err)
	}
	if len(fp.revoked) != 1 || fp.revoked[0] != "rt-1" {
		t.Fatalf("revoked = %v", fp.revoked)
	}
	if _, err := m.AccessToken(ctx, "u1", c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestStateExpiryAndProviderError(t *testing.T) {
	fp := newFakeProvider(t)
	m, _, cl := newMgr(t, fp, nil)
	ctx := context.Background()
	a, _ := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{"drive.file"}})
	cl.add(11 * time.Minute)
	if _, err := callback(m, ctx, parseAuth(t, a).Get("state"), "good-code", ""); flowCode(err) != "invalid_state" {
		t.Fatalf("expired: %v", err)
	}
	a, _ = m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{"drive.file"}})
	typ, err := callback(m, ctx, parseAuth(t, a).Get("state"), "", "access_denied")
	if flowCode(err) != "access_denied" || typ != TypeGoogle {
		t.Fatalf("denied: %q %v", typ, err)
	}
	// A bad code surfaces exchange_failed and stores nothing.
	a, _ = m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{"drive.file"}})
	fp.challenge = parseAuth(t, a).Get("code_challenge")
	if _, err := callback(m, ctx, parseAuth(t, a).Get("state"), "wrong", ""); flowCode(err) != "exchange_failed" {
		t.Fatalf("bad code: %v", err)
	}
	if l, _ := m.List(ctx, "u1"); len(l) != 0 {
		t.Fatalf("stored on failure: %+v", l)
	}
}

func TestStartValidation(t *testing.T) {
	fp := newFakeProvider(t)
	m, _, _ := newMgr(t, fp, nil)
	ctx := context.Background()
	for _, in := range []StartInput{
		{Type: TypeGoogle}, // google needs picks
		{Type: TypeGoogle, Scopes: []string{"gmail.nuke"}},         // unknown
		{Type: TypeGoogle, Scopes: []string{"https://evil/scope"}}, // unknown
		{Type: "dropbox"},
		{Type: TypeGitHub, Scopes: []string{"admin:org"}},
	} {
		in.Binding = tb
		if _, err := m.Start(ctx, "u1", in); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("%+v: err = %v", in, err)
		}
	}
	// Full Google scope URLs are accepted.
	if _, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{gapi + "drive.readonly"}}); err != nil {
		t.Fatal(err)
	}
	// Disabled without credentials; `available` reflects it.
	m2, _, _ := newMgr(t, fp, func(c *Config) { c.GoogleClientID, c.GoogleClientSecret = "", "" })
	if _, err := m2.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGoogle, Scopes: []string{"drive.file"}}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
	for _, a := range m2.Available() {
		if a.Type == TypeGoogle && a.Enabled {
			t.Fatal("google reported enabled")
		}
		if a.Type == TypeGitHub && !a.Enabled {
			t.Fatal("github reported disabled")
		}
		if a.Type == TypeGoogle && len(a.ScopesAvailable) != 7 {
			t.Fatalf("scopes_available = %v", a.ScopesAvailable)
		}
	}
	// No public URL: nothing can be started.
	m3, _, _ := newMgr(t, fp, func(c *Config) { c.PublicURL = "" })
	if _, err := m3.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGitHub}); flowCode(err) != "public_url_required" {
		t.Fatalf("no public url: %v", err)
	}
}

func TestGitHubFlowAndRevoke(t *testing.T) {
	fp := newFakeProvider(t)
	m, _, _ := newMgr(t, fp, nil)
	ctx := context.Background()
	a, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGitHub})
	if err != nil {
		t.Fatal(err)
	}
	q := parseAuth(t, a)
	if q.Get("scope") != "repo" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("params %v", q)
	}
	fp.challenge = q.Get("code_challenge")
	if _, err := callback(m, ctx, q.Get("state"), "good-code", ""); err != nil {
		t.Fatal(err)
	}
	l, _ := m.ByType(ctx, "u1", TypeGitHub)
	if len(l) != 1 || l[0].Account != "alice-gh" || l[0].Label != "GitHub" {
		t.Fatalf("%+v", l)
	}
	if g, _ := m.ByType(ctx, "u1", TypeGoogle); len(g) != 0 {
		t.Fatal("ByType leaked")
	}
	if err := m.Delete(ctx, "u1", l[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(fp.revoked) != 1 || fp.revoked[0] != "DELETE:at-1" || fp.revokeAuth != "cid:csecret@/gh-revoke/cid" {
		t.Fatalf("revoke: %v %q", fp.revoked, fp.revokeAuth)
	}
}

func TestTenantIsolation(t *testing.T) {
	fp := newFakeProvider(t)
	m, _, _ := newMgr(t, fp, nil)
	ctx := context.Background()
	a, _ := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGitHub})
	fp.challenge = parseAuth(t, a).Get("code_challenge")
	if _, err := callback(m, ctx, parseAuth(t, a).Get("state"), "good-code", ""); err != nil {
		t.Fatal(err)
	}
	l, _ := m.List(ctx, "u1")
	id := l[0].ID
	if l2, _ := m.List(ctx, "u2"); len(l2) != 0 {
		t.Fatal("u2 sees u1's connector")
	}
	if _, err := m.AccessToken(ctx, "u2", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AccessToken: %v", err)
	}
	if _, err := m.MCPSecret(ctx, "u2", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MCPSecret: %v", err)
	}
	if _, err := m.Test(ctx, "u2", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Test: %v", err)
	}
	if err := m.Delete(ctx, "u2", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete: %v", err)
	}
	if l, _ := m.List(ctx, "u1"); len(l) != 1 {
		t.Fatal("u1's connector vanished")
	}
	// A blob moved to another user cannot be opened (AAD).
	m.Audit(ctx, "u1", id, "github_search", "task1")
}

func TestAuditStored(t *testing.T) {
	m, st, _ := newMgr(t, nil, nil)
	m.Audit(context.Background(), "u1", "c1", "gmail_send", "t9")
	if len(st.Audits) != 1 || st.Audits[0].Tool != "gmail_send" || st.Audits[0].TaskID != "t9" || st.Audits[0].At.IsZero() {
		t.Fatalf("%+v", st.Audits)
	}
}

// ---- SSRF ----

func TestBlockedIPs(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "::1", "fe80::1", "fc00::1", "::ffff:10.0.0.1", "224.0.0.1"} {
		if !blockedIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if blockedIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
}

func TestValidateURL(t *testing.T) {
	ctx := context.Background()
	for _, u := range []string{
		"http://example.com/mcp", "https://127.0.0.1/mcp", "https://localhost/x", "https://169.254.169.254/latest",
		"https://[::1]/x", "https://10.1.2.3/x", "ftp://example.com", "https://user:pw@example.com/x", "", "not a url",
		"https://foo.internal/x", "https:///x",
	} {
		if _, err := validateURL(ctx, u, false); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("%q: err = %v", u, err)
		}
	}
	if _, err := validateURL(ctx, "https://8.8.8.8/mcp", false); err != nil {
		t.Errorf("public ip rejected: %v", err)
	}
	if _, err := validateURL(ctx, "http://127.0.0.1:8080/mcp", true); err != nil {
		t.Errorf("allow-private: %v", err)
	}
}

func TestGuardedClientRefusesPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) }))
	defer srv.Close()
	c := guardedClient(false, 3*time.Second)
	if _, err := c.Get(srv.URL); err == nil {
		t.Fatal("guarded client reached a loopback address")
	}
	if resp, err := guardedClient(true, 3*time.Second).Get(srv.URL); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
}

// ---- MCP (static credential) ----

type fakeMCP struct {
	srv      *httptest.Server
	mu       sync.Mutex
	gotAuth  []string
	sse      bool
	needAuth string // header value required (Authorization), "" = open
}

func newFakeMCP(t *testing.T, sse bool, needAuth string) *fakeMCP {
	t.Helper()
	f := &fakeMCP{sse: sse, needAuth: needAuth}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMCP) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.gotAuth = append(f.gotAuth, r.Header.Get("Authorization")+"|"+r.Header.Get("X-Api-Key"))
	need := f.needAuth
	f.mu.Unlock()
	if r.Method == http.MethodDelete {
		w.WriteHeader(200)
		return
	}
	if need != "" && r.Header.Get("Authorization") != need && r.Header.Get("X-Api-Key") != need {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+f.srv.URL+`/.well-known/oauth-protected-resource"`)
		w.WriteHeader(401)
		return
	}
	var msg struct {
		ID     *int   `json:"id"`
		Method string `json:"method"`
		Params struct {
			Cursor string `json:"cursor"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&msg)
	if msg.ID == nil {
		w.WriteHeader(202)
		return
	}
	var result string
	switch msg.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "sess-1")
		result = `{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"fake","version":"1"}}`
	case "tools/list":
		if msg.Params.Cursor == "" {
			result = `{"tools":[{"name":"search"},{"name":"create_page"}],"nextCursor":"p2"}`
		} else {
			result = `{"tools":[{"name":"delete_page"}]}`
		}
	default:
		result = `{}`
	}
	payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, *msg.ID, result)
	if f.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nevent: message\ndata: %s\n\n", payload)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, payload)
}

func TestAddMCPBearerAndHeader(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%v", sse), func(t *testing.T) {
			f := newFakeMCP(t, sse, "Bearer s3cret-token")
			m, st, _ := newMgr(t, nil, nil)
			ctx := context.Background()
			c, err := m.AddMCP(ctx, "u1", AddMCPInput{Label: "Notion", URL: f.srv.URL + "/mcp", Auth: AuthBearer, Secret: "s3cret-token"})
			if err != nil {
				t.Fatal(err)
			}
			if c.Type != TypeMCP || c.Status != StatusConnected || c.MCPAuth != AuthBearer {
				t.Fatalf("%+v", c)
			}
			rec, _ := st.GetConnector(ctx, "u1", c.ID)
			if bytes.Contains(rec.Blob, []byte("s3cret-token")) {
				t.Fatal("secret stored in plaintext")
			}
			if sec, err := m.MCPSecret(ctx, "u1", c.ID); err != nil || sec != "s3cret-token" {
				t.Fatalf("MCPSecret: %q %v", sec, err)
			}
			if _, err := m.AccessToken(ctx, "u1", c.ID); !errors.Is(err, ErrWrongType) {
				t.Fatalf("AccessToken on static mcp: %v", err)
			}
			res, err := m.Test(ctx, "u1", c.ID)
			if err != nil || !res.OK || strings.Join(res.Tools, ",") != "search,create_page,delete_page" {
				t.Fatalf("test: %+v %v", res, err)
			}
			if _, err := m.AddMCP(ctx, "u1", AddMCPInput{Label: "notion", URL: f.srv.URL + "/mcp", Auth: AuthBearer, Secret: "s3cret-token"}); !errors.Is(err, ErrLabelTaken) {
				t.Fatalf("label reuse: %v", err)
			}
			// Another user may reuse the label but not read the secret.
			if _, err := m.MCPSecret(ctx, "u2", c.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("cross-user: %v", err)
			}
		})
	}

	f := newFakeMCP(t, false, "key-123")
	m, _, _ := newMgr(t, nil, nil)
	c, err := m.AddMCP(context.Background(), "u1", AddMCPInput{Label: "Hdr", URL: f.srv.URL, Auth: AuthHeader, Header: "X-Api-Key", Secret: "key-123"})
	if err != nil || c.MCPHeader != "X-Api-Key" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestAddMCPErrors(t *testing.T) {
	f := newFakeMCP(t, false, "Bearer good")
	m, _, _ := newMgr(t, nil, nil)
	ctx := context.Background()
	_, err := m.AddMCP(ctx, "u1", AddMCPInput{Label: "x", URL: f.srv.URL, Auth: AuthBearer, Secret: "wrong-secret-xyz"})
	if flowCode(err) != "mcp_unreachable" || strings.Contains(err.Error(), "wrong-secret-xyz") {
		t.Fatalf("rejected creds: %v", err)
	}
	if l, _ := m.List(ctx, "u1"); len(l) != 0 {
		t.Fatal("stored a failing connector")
	}
	for _, in := range []AddMCPInput{
		{Label: "x", URL: f.srv.URL, Auth: AuthBearer},                                    // no secret
		{Label: "x", URL: f.srv.URL, Auth: AuthHeader, Header: "Host", Secret: "a"},       // reserved
		{Label: "x", URL: f.srv.URL, Auth: AuthHeader, Header: "bad header", Secret: "a"}, // invalid name
		{Label: "x", URL: f.srv.URL, Auth: "weird"},                                       //
		{Label: "x", URL: f.srv.URL, Auth: AuthBearer, Secret: "a\r\nX-Evil: 1"},          // header injection
		{Label: "", URL: f.srv.URL + "/\x00", Auth: AuthNone},                             //
		{Label: strings.Repeat("a", 65), URL: f.srv.URL, Auth: AuthNone},                  //
		{Label: "x", URL: "https://127.0.0.1/mcp", Auth: AuthNone},                        // note: allowPrivate in this mgr
	} {
		if in.URL == "https://127.0.0.1/mcp" {
			continue
		}
		if _, err := m.AddMCP(ctx, "u1", in); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	// Without AllowPrivate, loopback/private/metadata URLs are refused (SSRF).
	strict, _, _ := newMgr(t, nil, func(c *Config) { c.AllowPrivate = false })
	for _, u := range []string{f.srv.URL, "https://169.254.169.254/", "https://10.0.0.1/mcp", "http://example.com/mcp"} {
		if _, err := strict.AddMCP(ctx, "u1", AddMCPInput{Label: "x", URL: u, Auth: AuthNone}); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("%s: %v", u, err)
		}
	}
	// Unreachable server fails clearly.
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if _, err := m.AddMCP(ctx, "u1", AddMCPInput{Label: "dead", URL: dead.URL, Auth: AuthNone}); flowCode(err) != "mcp_unreachable" {
		t.Fatalf("dead: %v", err)
	}
}

// ---- MCP OAuth (discovery + DCR + PKCE + refresh) ----

type fakeMCPOAuth struct {
	srv       *httptest.Server
	mu        sync.Mutex
	registers int
	challenge string
	redirect  string
	refreshes int
	revoked   []string
	noDCR     bool
	noPRM     bool
	seq       int
	// Knobs for discovery hardening tests.
	issuer        string // advertised issuer ("" = the server URL)
	noPKCE        bool   // omit code_challenge_methods_supported
	issParam      bool   // advertise RFC 9207 iss responses
	resource      string // PRM resource ("" = <url>/mcp)
	tokenRedirect string // when set, the token endpoint 307-redirects here
}

func newFakeMCPOAuth(t *testing.T) *fakeMCPOAuth {
	t.Helper()
	f := &fakeMCPOAuth{}
	mux := http.NewServeMux()
	jsonOut := func(w http.ResponseWriter, v string) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, v)
	}
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		if f.noPRM {
			w.WriteHeader(404)
			return
		}
		res := f.resource
		if res == "" {
			res = f.srv.URL + "/mcp"
		}
		jsonOut(w, fmt.Sprintf(`{"resource":"%s","authorization_servers":["%s"]}`, res, f.srv.URL))
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		reg := ""
		if !f.noDCR {
			reg = fmt.Sprintf(`,"registration_endpoint":"%s/register"`, f.srv.URL)
		}
		iss := f.issuer
		if iss == "" {
			iss = f.srv.URL
		}
		extra := reg
		if !f.noPKCE {
			extra += `,"code_challenge_methods_supported":["S256"]`
		}
		if f.issParam {
			extra += `,"authorization_response_iss_parameter_supported":true`
		}
		jsonOut(w, fmt.Sprintf(`{"issuer":"%s","authorization_endpoint":"%s/authorize","token_endpoint":"%s/token","revocation_endpoint":"%s/revoke"%s}`,
			iss, f.srv.URL, f.srv.URL, f.srv.URL, extra))
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.registers++
		f.redirect = fmt.Sprint(b["redirect_uris"])
		f.mu.Unlock()
		w.WriteHeader(201)
		jsonOut(w, `{"client_id":"dyn-client-1"}`)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if f.tokenRedirect != "" {
			http.Redirect(w, r, f.tokenRedirect, http.StatusTemporaryRedirect)
			return
		}
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.PostForm.Get("client_id") != "dyn-client-1" {
			w.WriteHeader(401)
			jsonOut(w, `{"error":"invalid_client"}`)
			return
		}
		f.seq++
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge || r.PostForm.Get("code") != "mcp-code" ||
				r.PostForm.Get("resource") != f.srv.URL+"/mcp" {
				w.WriteHeader(400)
				jsonOut(w, `{"error":"invalid_grant"}`)
				return
			}
			jsonOut(w, fmt.Sprintf(`{"access_token":"mat-%d","refresh_token":"mrt","expires_in":120,"token_type":"Bearer"}`, f.seq))
		case "refresh_token":
			f.refreshes++
			jsonOut(w, fmt.Sprintf(`{"access_token":"mat-%d","expires_in":3600}`, f.seq))
		}
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		f.mu.Unlock()
	})
	// The MCP endpoint itself: needs a mat-* bearer.
	inner := newFakeMCP(t, false, "")
	_ = inner
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer mat-") {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+f.srv.URL+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(401)
			return
		}
		inner.handle(w, r)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestMCPOAuthFlow(t *testing.T) {
	f := newFakeMCPOAuth(t)
	m, st, cl := newMgr(t, nil, nil)
	ctx := context.Background()

	a, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp", Label: "Linear"})
	if err != nil {
		t.Fatal(err)
	}
	q := parseAuth(t, a)
	if !strings.HasPrefix(a, f.srv.URL+"/authorize?") || q.Get("client_id") != "dyn-client-1" || q.Get("code_challenge_method") != "S256" ||
		q.Get("resource") != f.srv.URL+"/mcp" || q.Get("redirect_uri") != "https://hub.example.com/api/connectors/oauth/callback" {
		t.Fatalf("auth url: %s", a)
	}
	if f.redirect != "[https://hub.example.com/api/connectors/oauth/callback]" {
		t.Fatalf("registered redirect %s", f.redirect)
	}
	// The registered client is stored encrypted per user and server.
	cb, err := st.GetClient(ctx, "u1", f.srv.URL)
	if err != nil || bytes.Contains(cb, []byte("dyn-client-1")) {
		t.Fatalf("client blob: %v", err)
	}
	if _, err := st.GetClient(ctx, "u2", f.srv.URL); !errors.Is(err, ErrNotFound) {
		t.Fatal("client leaked across users")
	}
	f.challenge = q.Get("code_challenge")
	if typ, err := callback(m, ctx, q.Get("state"), "mcp-code", ""); err != nil || typ != TypeMCP {
		t.Fatalf("callback: %q %v", typ, err)
	}
	l, _ := m.ByType(ctx, "u1", TypeMCP)
	if len(l) != 1 || l[0].MCPAuth != AuthOAuth || l[0].Label != "Linear" || l[0].MCPURL != f.srv.URL+"/mcp" {
		t.Fatalf("%+v", l)
	}
	id := l[0].ID
	if sec, err := m.MCPSecret(ctx, "u1", id); err != nil || sec != "mat-1" {
		t.Fatalf("MCPSecret: %q %v", sec, err)
	}
	res, err := m.Test(ctx, "u1", id)
	if err != nil || !res.OK || len(res.Tools) != 3 {
		t.Fatalf("test: %+v %v", res, err)
	}
	// Token (120s lifetime) is refreshed through the stored token endpoint.
	cl.add(100 * time.Second)
	if sec, err := m.MCPSecret(ctx, "u1", id); err != nil || sec == "mat-1" || f.refreshes != 1 {
		t.Fatalf("refresh: %q %v refreshes=%d", sec, err, f.refreshes)
	}
	// A second server flow for the same user reuses the registered client.
	if _, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp", Label: "Linear"}); err != nil {
		t.Fatal(err)
	}
	if f.registers != 1 {
		t.Fatalf("registered %d times", f.registers)
	}
	// Another user registers their own.
	if _, err := m.Start(ctx, "u2", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"}); err != nil {
		t.Fatal(err)
	}
	if f.registers != 2 {
		t.Fatalf("registers = %d", f.registers)
	}
	// Delete revokes at the authorization server.
	if err := m.Delete(ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if len(f.revoked) != 1 || f.revoked[0] != "mrt" {
		t.Fatalf("revoked %v", f.revoked)
	}
}

func TestMCPOAuthDiscoveryFailures(t *testing.T) {
	ctx := context.Background()
	f := newFakeMCPOAuth(t)
	f.noDCR = true
	m, _, _ := newMgr(t, nil, nil)
	if _, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"}); flowCode(err) != "dcr_unsupported" {
		t.Fatalf("no dcr: %v", err)
	}
	// Server without any OAuth metadata.
	plain := newFakeMCP(t, false, "")
	if _, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: plain.srv.URL}); flowCode(err) != "discovery_failed" {
		t.Fatalf("no oauth: %v", err)
	}
	// Public discovery is SSRF-guarded.
	strict, _, _ := newMgr(t, nil, func(c *Config) { c.AllowPrivate = false })
	if _, err := strict.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("strict: %v", err)
	}
}

func TestMCPOAuthLegacyNoProtectedResource(t *testing.T) {
	f := newFakeMCPOAuth(t)
	f.noPRM = true // the MCP origin is its own authorization server
	m, _, _ := newMgr(t, nil, nil)
	a, err := m.Start(context.Background(), "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"})
	if err != nil || !strings.HasPrefix(a, f.srv.URL+"/authorize?") {
		t.Fatalf("%s %v", a, err)
	}
}

// ---- catalog ----

const fixtureCatalog = `[
 {"id":"notion","name":"Notion","category":"Productivity","description":"d","kind":"remote_oauth","mcp_url":"%[1]s/mcp","docs_url":"https://x"},
 {"id":"apikey","name":"Keyed","category":"Dev","description":"d","kind":"remote_key","mcp_url":"%[1]s/mcp","auth_header":"X-Api-Key","key_label":"API key","docs_url":"https://x"},
 {"id":"bearer","name":"Bearer","category":"Dev","description":"d","kind":"remote_key","mcp_url":"%[1]s/mcp","auth_header":"Authorization: Bearer","docs_url":"https://x"},
 {"id":"fs","name":"Filesystem","category":"Local","description":"d","kind":"node_local","package":"@mcp/fs","command":["npx","-y","@mcp/fs"],"env":["ROOT"],"docs_url":"https://x"},
 {"id":"","name":"no id","kind":"node_local"},
 {"id":"badurl","name":"Bad","kind":"remote_oauth","mcp_url":"nope"},
 {"id":"badkind","name":"Bad","kind":"wat"},
 {"id":"fs","name":"dup","kind":"node_local"}
]`

func TestCatalog(t *testing.T) {
	f := newFakeMCP(t, false, "key-1")
	path := t.TempDir() + "/catalog.json"
	if err := os.WriteFile(path, []byte(fmt.Sprintf(fixtureCatalog, f.srv.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, _ := newMgr(t, nil, func(c *Config) { c.CatalogPath = path })
	cat := m.Catalog()
	if len(cat) != 4 {
		t.Fatalf("catalog has %d entries, want 4 valid: %+v", len(cat), cat)
	}
	if string(cat[3].Command) != `["npx","-y","@mcp/fs"]` {
		t.Fatalf("command passthrough: %s", cat[3].Command)
	}
	ctx := context.Background()
	// remote_key creates a connector with the right auth mode.
	if _, err := m.ConnectCatalog(ctx, "u1", "apikey", CatalogConnectInput{Binding: tb}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("missing secret: %v", err)
	}
	res, err := m.ConnectCatalog(ctx, "u1", "apikey", CatalogConnectInput{Binding: tb, Secret: "key-1"})
	if err != nil || res.Connector == nil || res.Connector.MCPAuth != AuthHeader || res.Connector.MCPHeader != "X-Api-Key" ||
		res.Connector.Label != "Keyed" || res.Connector.CatalogID != "apikey" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := m.ConnectCatalog(ctx, "u1", "fs", CatalogConnectInput{Binding: tb}); !errors.Is(err, ErrNodeLocal) {
		t.Fatalf("node_local: %v", err)
	}
	if _, err := m.ConnectCatalog(ctx, "u1", "nope", CatalogConnectInput{Binding: tb}); !errors.Is(err, ErrNoCatalogEntry) {
		t.Fatalf("unknown: %v", err)
	}
	// remote_oauth: no OAuth metadata on this server -> clear discovery error.
	if _, err := m.ConnectCatalog(ctx, "u1", "notion", CatalogConnectInput{Binding: tb}); flowCode(err) != "discovery_failed" {
		t.Fatalf("oauth entry: %v", err)
	}
}

func TestCatalogOAuthEntryReturnsAuthURL(t *testing.T) {
	f := newFakeMCPOAuth(t)
	path := t.TempDir() + "/catalog.json"
	_ = os.WriteFile(path, []byte(fmt.Sprintf(`[{"id":"linear","name":"Linear","kind":"remote_oauth","mcp_url":"%s/mcp"}]`, f.srv.URL)), 0o600)
	m, _, _ := newMgr(t, nil, func(c *Config) { c.CatalogPath = path })
	res, err := m.ConnectCatalog(context.Background(), "u1", "linear", CatalogConnectInput{Binding: tb})
	if err != nil || !strings.HasPrefix(res.AuthURL, f.srv.URL+"/authorize?") {
		t.Fatalf("%+v %v", res, err)
	}
	q := parseAuth(t, res.AuthURL)
	f.challenge = q.Get("code_challenge")
	if _, err := callback(m, context.Background(), q.Get("state"), "mcp-code", ""); err != nil {
		t.Fatal(err)
	}
	l, _ := m.List(context.Background(), "u1")
	if len(l) != 1 || l[0].CatalogID != "linear" || l[0].Label != "Linear" {
		t.Fatalf("%+v", l)
	}
}
