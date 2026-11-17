package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

// acctHarness drives the full handler over a real SQLite store (which
// implements accountstore.Store), so sessions are server-side.
type acctHarness struct {
	t   *testing.T
	h   http.Handler
	st  contracts.Store
	dir string
}

func newAcctHarness(t *testing.T, adminEmails ...string) *acctHarness {
	t.Helper()
	dir := t.TempDir()
	st, err := store.New(dir, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if adminEmails == nil {
		adminEmails = []string{}
	}
	h := New(Deps{Store: st, TokenSecret: testSecret, AdminEmails: adminEmails})
	return &acctHarness{t: t, h: h, st: st, dir: dir}
}

type reqOpt func(*http.Request)

func withCookie(tok string) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok}) }
}
func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

func (a *acctHarness) call(method, path, bearer string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func (a *acctHarness) register(email string) string {
	a.t.Helper()
	rec := a.call("POST", "/api/register", "", map[string]any{"email": email, "password": "correct-horse", "name": "N"})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("register %s: %d %s", email, rec.Code, rec.Body.String())
	}
	return decode(a.t, rec)["token"].(string)
}

func (a *acctHarness) login(email, pw string) *httptest.ResponseRecorder {
	return a.call("POST", "/api/login", "", map[string]any{"email": email, "password": pw})
}

func (a *acctHarness) mustLogin(email, pw string) string {
	a.t.Helper()
	rec := a.login(email, pw)
	if rec.Code != http.StatusOK {
		a.t.Fatalf("login %s: %d %s", email, rec.Code, rec.Body.String())
	}
	return decode(a.t, rec)["token"].(string)
}

func (a *acctHarness) uid(tok string) string {
	a.t.Helper()
	rec := a.call("GET", "/api/me", tok, nil)
	if rec.Code != 200 {
		a.t.Fatalf("me: %d %s", rec.Code, rec.Body.String())
	}
	return decode(a.t, rec)["user"].(map[string]any)["id"].(string)
}

func (a *acctHarness) expect(rec *httptest.ResponseRecorder, status int, code, what string) {
	a.t.Helper()
	if rec.Code != status {
		a.t.Fatalf("%s: got %d want %d (%s)", what, rec.Code, status, rec.Body.String())
	}
	if code != "" {
		if got := errCode(a.t, rec); got != code {
			a.t.Fatalf("%s: code %q want %q", what, got, code)
		}
	}
}

func sessionCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", SessionCookie, rec.Header().Values("Set-Cookie"))
	return nil
}

// ---- cookie flags ----

func TestSessionCookieFlags(t *testing.T) {
	a := newAcctHarness(t)
	rec := a.call("POST", "/api/register", "", map[string]any{"email": "c@example.com", "password": "correct-horse"})
	a.expect(rec, 201, "", "register")
	c := sessionCookieOf(t, rec)
	// plain-HTTP request to a non-localhost host: cookie must still work (no Secure)
	if !c.HttpOnly || c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge <= 0 {
		t.Fatalf("register cookie flags wrong: %+v", c)
	}
	raw := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(raw, want) {
			t.Errorf("Set-Cookie %q lacks %s", raw, want)
		}
	}
}

func TestSessionCookieSecureOnHTTPS(t *testing.T) {
	r := httptest.NewRequest("POST", "https://hub.example.com/api/login", nil) // sets r.TLS
	if c := sessionCookie(r, "v", 60); !c.Secure {
		t.Fatalf("https request: cookie not Secure: %+v", c)
	}
	r = httptest.NewRequest("POST", "http://localhost:8642/api/login", nil)
	if c := sessionCookie(r, "v", 60); !c.Secure {
		t.Fatalf("localhost request: cookie not Secure: %+v", c)
	}
	r = httptest.NewRequest("POST", "http://hub.example.com/api/login", nil)
	if c := sessionCookie(r, "v", 60); c.Secure {
		t.Fatalf("plain http request: Secure cookie would be dropped by browsers: %+v", c)
	}
}

// ---- CSRF on cookie-authenticated mutations (real store) ----

func TestCookieCSRFRealStore(t *testing.T) {
	a := newAcctHarness(t)
	tok := a.register("csrf@example.com")

	// Cookie GET works without the header.
	a.expect(a.call("GET", "/api/me", "", nil, withCookie(tok)), 200, "", "cookie GET")
	// Cookie mutation without the header is rejected...
	a.expect(a.call("POST", "/api/threads", "", map[string]any{"title": "x"}, withCookie(tok)), 403, "csrf_rejected", "cookie POST no header")
	// ...even from the same origin.
	a.expect(a.call("POST", "/api/threads", "", map[string]any{"title": "x"}, withCookie(tok),
		withHeader("Origin", "http://example.com")), 403, "csrf_rejected", "cookie POST same origin no header")
	// Header + cross origin still rejected.
	a.expect(a.call("POST", "/api/threads", "", map[string]any{"title": "x"}, withCookie(tok),
		withHeader("X-Synus-CSRF", "1"), withHeader("Origin", "https://evil.example")), 403, "csrf_rejected", "cross origin")
	// Header + same origin passes.
	a.expect(a.call("POST", "/api/threads", "", map[string]any{"title": "x"}, withCookie(tok),
		withHeader("X-Synus-CSRF", "1"), withHeader("Origin", "http://example.com")), 201, "", "same origin with header")

	// Session revocation and account routes are covered too.
	sid := listSessions(t, a, tok)[0]["id"].(string)
	a.expect(a.call("DELETE", "/api/sessions/"+sid, "", nil, withCookie(tok)), 403, "csrf_rejected", "cookie DELETE session")
	a.expect(a.call("DELETE", "/api/account", "", map[string]any{"password": "correct-horse"}, withCookie(tok)), 403, "csrf_rejected", "cookie DELETE account")
	a.expect(a.call("POST", "/api/account/password", "", map[string]any{"current_password": "correct-horse", "new_password": "another-horse"},
		withCookie(tok)), 403, "csrf_rejected", "cookie password change")
	// Cookie logout without the header must not sign the user out.
	a.expect(a.call("POST", "/api/logout", "", nil, withCookie(tok)), 403, "csrf_rejected", "cookie logout")
	a.expect(a.call("GET", "/api/me", tok, nil), 200, "", "still logged in")
	// Cross-site login attempts are rejected.
	a.expect(a.call("POST", "/api/login", "", map[string]any{"email": "csrf@example.com", "password": "correct-horse"},
		withHeader("Origin", "https://evil.example")), 403, "csrf_rejected", "cross-site login")
	// Logout with cookie + header works and revokes.
	a.expect(a.call("POST", "/api/logout", "", nil, withCookie(tok), withHeader("X-Synus-CSRF", "1")), 204, "", "cookie logout ok")
	a.expect(a.call("GET", "/api/me", tok, nil), 401, "unauthorized", "after logout")
}

// ---- revocation ----

func listSessions(t *testing.T, a *acctHarness, tok string) []map[string]any {
	t.Helper()
	rec := a.call("GET", "/api/sessions", tok, nil)
	a.expect(rec, 200, "", "list sessions")
	var out struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Sessions
}

func TestSessionRevocation(t *testing.T) {
	a := newAcctHarness(t)
	a.register("rev@example.com")
	tA := a.mustLogin("rev@example.com", "correct-horse")
	tB := a.call("POST", "/api/login", "", map[string]any{"email": "rev@example.com", "password": "correct-horse"},
		withHeader("User-Agent", "script/1.0"))
	a.expect(tB, 200, "", "login B")
	tokB := decode(t, tB)["token"].(string)

	ss := listSessions(t, a, tA)
	if len(ss) != 3 { // register + 2 logins
		t.Fatalf("sessions = %d, want 3: %v", len(ss), ss)
	}
	var bID string
	current := 0
	for _, s := range ss {
		if s["current"] == true {
			current++
		}
		if s["user_agent"] == "script/1.0" {
			bID = s["id"].(string)
		}
		if s["created_at"].(float64) == 0 || s["last_seen_at"].(float64) == 0 {
			t.Errorf("session timestamps missing: %v", s)
		}
	}
	if current != 1 || bID == "" {
		t.Fatalf("current=%d bID=%q in %v", current, bID, ss)
	}

	// Another user cannot revoke B's session.
	other := a.register("other@example.com")
	a.expect(a.call("DELETE", "/api/sessions/"+bID, other, nil), 404, "not_found", "foreign revoke")
	a.expect(a.call("GET", "/api/me", tokB, nil), 200, "", "B still valid")

	// A revokes B: B's (validly signed, unexpired) token dies immediately.
	a.expect(a.call("DELETE", "/api/sessions/"+bID, tA, nil), 204, "", "revoke B")
	a.expect(a.call("GET", "/api/me", tokB, nil), 401, "unauthorized", "B after revoke")
	a.expect(a.call("DELETE", "/api/sessions/"+bID, tA, nil), 404, "not_found", "revoke twice")

	// Bearer logout revokes A server-side too.
	a.expect(a.call("POST", "/api/logout", tA, nil), 204, "", "logout A")
	a.expect(a.call("GET", "/api/me", tA, nil), 401, "unauthorized", "A after logout")

	// Stateless (session-less) tokens are not accepted when sessions exist.
	uid := a.uid(other)
	a.expect(a.call("GET", "/api/me", tokenFor(uid), nil), 401, "unauthorized", "stateless token")
	// A token naming another user's session is rejected.
	otherSID := listSessions(t, a, other)[0]["id"].(string)
	forged := newTokenSigner(testSecret).issueSession("someone-else", otherSID)
	a.expect(a.call("GET", "/api/me", forged, nil), 401, "unauthorized", "session/user mismatch")
}

// ---- password change ----

func TestChangePassword(t *testing.T) {
	a := newAcctHarness(t)
	cur := a.register("pw@example.com")
	other := a.mustLogin("pw@example.com", "correct-horse")

	a.expect(a.call("POST", "/api/account/password", cur, map[string]any{"current_password": "wrong-wrong", "new_password": "brand-new-pass"}),
		403, "invalid_password", "wrong current")
	a.expect(a.call("POST", "/api/account/password", cur, map[string]any{"current_password": "correct-horse", "new_password": "short"}),
		400, "weak_password", "weak new")
	a.expect(a.call("GET", "/api/me", other, nil), 200, "", "other alive before change")

	rec := a.call("POST", "/api/account/password", cur, map[string]any{"current_password": "correct-horse", "new_password": "brand-new-pass"})
	a.expect(rec, 200, "", "change")
	if n := decode(t, rec)["revoked_sessions"].(float64); n != 1 {
		t.Errorf("revoked_sessions = %v, want 1", n)
	}
	a.expect(a.call("GET", "/api/me", cur, nil), 200, "", "current session kept")
	a.expect(a.call("GET", "/api/me", other, nil), 401, "unauthorized", "other session revoked")
	a.expect(a.login("pw@example.com", "correct-horse"), 401, "invalid_credentials", "old password")
	a.mustLogin("pw@example.com", "brand-new-pass")
}

func TestReauthRateLimited(t *testing.T) {
	a := newAcctHarness(t)
	tok := a.register("rl@example.com")
	var last *httptest.ResponseRecorder
	for i := 0; i < loginMaxAttempts+1; i++ {
		last = a.call("POST", "/api/account/password", tok, map[string]any{"current_password": "nope-nope", "new_password": "brand-new-pass"})
	}
	a.expect(last, 429, "rate_limited", "reauth brute force")
}

// ---- account deletion ----

func TestDeleteAccountPurgesData(t *testing.T) {
	a := newAcctHarness(t)
	ctx := context.Background()
	tok := a.register("del@example.com")
	keep := a.register("keep@example.com")
	uid, keepUID := a.uid(tok), a.uid(keep)

	// Populate everything the user can own.
	a.expect(a.call("POST", "/api/threads", tok, map[string]any{"title": "mine"}), 201, "", "thread")
	a.expect(a.call("PUT", "/api/agent", tok, map[string]any{"name": "Bot"}), 200, "", "agent")
	a.expect(a.call("POST", "/api/threads", keep, map[string]any{"title": "theirs"}), 201, "", "keep thread")
	n, err := a.st.CreateNode(ctx, contracts.Node{UserID: uid, Name: "vps", Status: contracts.NodeStatusOffline})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.st.CreateJoinToken(ctx, uid, n.ID, hashToken("join-1"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.RedeemJoinToken(ctx, hashToken("join-1"), time.Now(), contracts.NodeRegistration{
		NodeTokenHash: hashToken("node-tok-1"), PubKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), AgentVersion: "1", Hostname: "h",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.CreateSecret(ctx, contracts.Secret{ID: "sec_del_1", UserID: uid, Kind: "model", Label: "k", Meta: json.RawMessage(`{}`)},
		map[string]string{n.ID: "c2VhbGVk"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.CreateTask(ctx, contracts.Task{ID: "task_del_1", UserID: uid, ThreadID: "t", NodeID: n.ID, Status: contracts.TaskQueued, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SaveRules(ctx, uid, []contracts.Rule{{ID: "r1", Action: "x", Mode: "ask"}}); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(a.dir, "vaults", uid+".db")
	if _, err := os.Stat(vault); err != nil {
		t.Fatalf("vault should exist before deletion: %v", err)
	}

	a.expect(a.call("DELETE", "/api/account", tok, map[string]any{"password": "wrong-wrong"}), 403, "invalid_password", "wrong password")
	a.expect(a.call("DELETE", "/api/account", tok, map[string]any{}), 403, "invalid_password", "no password")
	rec := a.call("DELETE", "/api/account", tok, map[string]any{"password": "correct-horse"})
	a.expect(rec, 204, "", "delete account")
	if c := sessionCookieOf(t, rec); c.MaxAge >= 0 {
		t.Errorf("cookie not cleared: %+v", c)
	}

	a.expect(a.call("GET", "/api/me", tok, nil), 401, "unauthorized", "token after deletion")
	a.expect(a.login("del@example.com", "correct-horse"), 401, "invalid_credentials", "login after deletion")
	if _, _, err := a.st.UserByEmail(ctx, "del@example.com"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("user row survives: %v", err)
	}
	if _, err := a.st.NodeByTokenHash(ctx, hashToken("node-tok-1")); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("node token survives: %v", err)
	}
	if ns, err := a.st.ListNodes(ctx, uid); err != nil || len(ns) != 0 {
		t.Errorf("nodes survive: %v %v", ns, err)
	}
	if ss, err := a.st.ListSecrets(ctx, uid); err != nil || len(ss) != 0 {
		t.Errorf("secrets survive: %v %v", ss, err)
	}
	if ps, err := a.st.PendingSecrets(ctx, n.ID); err != nil || len(ps) != 0 {
		t.Errorf("sealed blobs survive: %v %v", ps, err)
	}
	if ts, err := a.st.ListTasks(ctx, uid, ""); err != nil || len(ts) != 0 {
		t.Errorf("tasks survive: %v %v", ts, err)
	}
	if rs, err := a.st.GetRules(ctx, uid); err != nil || len(rs) != 0 {
		t.Errorf("rules survive: %v %v", rs, err)
	}
	if p, err := a.st.GetAgentProfile(ctx, uid); err != nil || p.Exists {
		t.Errorf("agent profile survives: %+v %v", p, err)
	}
	if _, err := os.Stat(vault); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("vault file survives: %v", err)
	}

	// Other users are untouched.
	if ts, err := a.st.ListThreads(ctx, keepUID); err != nil || len(ts) != 1 {
		t.Errorf("other user's threads affected: %v %v", ts, err)
	}
	a.expect(a.call("GET", "/api/me", keep, nil), 200, "", "other user still works")

	// The email is free again.
	a.register("del@example.com")
}

// ---- admin authz ----

func TestAdminAuthz(t *testing.T) {
	a := newAcctHarness(t, "Boss@Example.com")
	first := a.register("first@example.com")
	user := a.register("user@example.com")
	boss := a.register("boss@example.com")

	isAdmin := func(tok string) bool {
		return decode(t, a.call("GET", "/api/me", tok, nil))["is_admin"] == true
	}
	if !isAdmin(first) || isAdmin(user) || !isAdmin(boss) {
		t.Fatalf("is_admin: first=%v user=%v boss=%v", isAdmin(first), isAdmin(user), isAdmin(boss))
	}

	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/admin/stats", nil},
		{"GET", "/api/admin/users", nil},
		{"GET", "/api/admin/users?q=first", nil},
		{"POST", "/api/admin/users/x/suspend", nil},
		{"POST", "/api/admin/users/x/unsuspend", nil},
		{"GET", "/api/admin/announcements", nil},
		{"POST", "/api/admin/announcements", map[string]any{"title": "t", "body": "b"}},
		{"PUT", "/api/admin/announcements/x", map[string]any{"title": "t"}},
		{"DELETE", "/api/admin/announcements/x", nil},
	}
	for _, r := range routes {
		a.expect(a.call(r.method, r.path, "", r.body), 401, "unauthorized", "anon "+r.method+" "+r.path)
		a.expect(a.call(r.method, r.path, user, r.body), 403, "forbidden", "non-admin "+r.method+" "+r.path)
	}

	// Admins (bootstrap and env-listed) get through.
	for _, tok := range []string{first, boss} {
		rec := a.call("GET", "/api/admin/stats", tok, nil)
		a.expect(rec, 200, "", "admin stats")
		m := decode(t, rec)
		if m["users"].(float64) != 3 || m["tasks_today"].(float64) != 0 {
			t.Errorf("stats = %v", m)
		}
		if _, ok := m["email_codes"].(bool); !ok {
			t.Errorf("stats lacks email_codes flag: %v", m)
		}
		if nodes := m["nodes"].(map[string]any); nodes["total"].(float64) != 0 || nodes["online"].(float64) != 0 {
			t.Errorf("stats nodes = %v", nodes)
		}
	}
	rec := a.call("GET", "/api/admin/users?q=USER@", first, nil)
	a.expect(rec, 200, "", "search")
	m := decode(t, rec)
	us := m["users"].([]any)
	if m["total"].(float64) != 1 || len(us) != 1 || us[0].(map[string]any)["email"] != "user@example.com" {
		t.Fatalf("search = %v", m)
	}
	for k := range us[0].(map[string]any) {
		if strings.Contains(k, "hash") || strings.Contains(k, "secret") || strings.Contains(k, "token") {
			t.Errorf("admin user view leaks %q", k)
		}
	}
	rec = a.call("GET", "/api/admin/users?limit=2", first, nil)
	if m := decode(t, rec); m["total"].(float64) != 3 || len(m["users"].([]any)) != 2 {
		t.Fatalf("paging = %v", m)
	}
	a.expect(a.call("GET", "/api/admin/users?limit=0", first, nil), 400, "", "bad limit")
	// The literal-% search does not act as a wildcard.
	if m := decode(t, a.call("GET", "/api/admin/users?q=%25", first, nil)); m["total"].(float64) != 0 {
		t.Errorf("%% search matched: %v", m)
	}
}

func TestBootstrapAdminOnlyOnce(t *testing.T) {
	a := newAcctHarness(t)
	first := a.register("a1@example.com")
	second := a.register("a2@example.com")
	a.expect(a.call("DELETE", "/api/account", first, map[string]any{"password": "correct-horse"}), 204, "", "admin deletes self")
	// The remaining user is NOT auto-promoted, even after logging in again.
	tok := a.mustLogin("a2@example.com", "correct-horse")
	if decode(t, a.call("GET", "/api/me", tok, nil))["is_admin"] == true {
		t.Fatal("second user was auto-promoted after the bootstrap admin left")
	}
	a.expect(a.call("GET", "/api/admin/stats", second, nil), 403, "forbidden", "not admin")
}

// ---- suspension ----

func TestSuspension(t *testing.T) {
	a := newAcctHarness(t)
	ctx := context.Background()
	adm := a.register("adm@example.com")
	victim := a.register("victim@example.com")
	vid, aid := a.uid(victim), a.uid(adm)

	// Give the victim a registered node so we can check the link is refused.
	n, err := a.st.CreateNode(ctx, contracts.Node{UserID: vid, Name: "vps", Status: contracts.NodeStatusOffline})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.st.CreateJoinToken(ctx, vid, n.ID, hashToken("join-s"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.RedeemJoinToken(ctx, hashToken("join-s"), time.Now(), contracts.NodeRegistration{
		NodeTokenHash: hashToken("node-tok-s"), PubKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), AgentVersion: "1", Hostname: "h",
	}); err != nil {
		t.Fatal(err)
	}
	// Before suspension the node token authenticates (503: no link hub wired).
	if rec := a.call("GET", "/api/node/link", "node-tok-s", nil); rec.Code == 401 || rec.Code == 403 {
		t.Fatalf("node link before suspension: %d %s", rec.Code, rec.Body.String())
	}

	a.expect(a.call("POST", "/api/admin/users/"+aid+"/suspend", adm, nil), 409, "cannot_suspend_admin", "self suspend")
	a.expect(a.call("POST", "/api/admin/users/nope/suspend", adm, nil), 404, "not_found", "unknown user")
	rec := a.call("POST", "/api/admin/users/"+vid+"/suspend", adm, nil)
	a.expect(rec, 200, "", "suspend")
	if decode(t, rec)["suspended"] != true {
		t.Fatalf("suspend view = %s", rec.Body.String())
	}

	a.expect(a.call("GET", "/api/me", victim, nil), 401, "unauthorized", "suspended user's session revoked")
	a.expect(a.login("victim@example.com", "correct-horse"), 403, "account_suspended", "suspended login")
	a.expect(a.login("victim@example.com", "wrong-wrong"), 401, "invalid_credentials", "wrong pw does not reveal suspension")
	a.expect(a.call("GET", "/api/node/link", "node-tok-s", nil), 403, "account_suspended", "suspended owner's node link")

	stats := decode(t, a.call("GET", "/api/admin/stats", adm, nil))
	if stats["suspended_users"].(float64) != 1 {
		t.Errorf("stats = %v", stats)
	}

	a.expect(a.call("POST", "/api/admin/users/"+vid+"/unsuspend", adm, nil), 200, "", "unsuspend")
	tok := a.mustLogin("victim@example.com", "correct-horse")
	a.expect(a.call("GET", "/api/me", tok, nil), 200, "", "after unsuspend")
	if rec := a.call("GET", "/api/node/link", "node-tok-s", nil); rec.Code == 401 || rec.Code == 403 {
		t.Fatalf("node link after unsuspend: %d %s", rec.Code, rec.Body.String())
	}
}

// ---- announcements ----

func TestAnnouncements(t *testing.T) {
	a := newAcctHarness(t)
	adm := a.register("adm@example.com")
	user := a.register("u@example.com")

	a.expect(a.call("GET", "/api/announcements", "", nil), 401, "unauthorized", "anon announcements")
	a.expect(a.call("POST", "/api/admin/announcements", adm, map[string]any{"title": "", "body": "b"}), 400, "invalid_title", "empty title")
	a.expect(a.call("POST", "/api/admin/announcements", adm, map[string]any{"title": "t", "level": "panic"}), 400, "invalid_level", "bad level")
	a.expect(a.call("POST", "/api/admin/announcements", adm, map[string]any{"title": "t", "evil": 1}), 400, "invalid_json", "unknown field")

	rec := a.call("POST", "/api/admin/announcements", adm, map[string]any{"title": "Maintenance", "body": "Tonight", "level": "warn"})
	a.expect(rec, 201, "", "create")
	ann := decode(t, rec)
	if ann["level"] != "warn" || ann["active"] != true || ann["id"] == "" {
		t.Fatalf("created = %v", ann)
	}
	id := ann["id"].(string)
	rec = a.call("POST", "/api/admin/announcements", adm, map[string]any{"title": "Draft", "active": false})
	a.expect(rec, 201, "", "create inactive")
	if decode(t, rec)["level"] != "info" {
		t.Errorf("default level not info")
	}

	pub := decode(t, a.call("GET", "/api/announcements", user, nil))["announcements"].([]any)
	if len(pub) != 1 || pub[0].(map[string]any)["title"] != "Maintenance" {
		t.Fatalf("public = %v", pub)
	}
	all := decode(t, a.call("GET", "/api/admin/announcements", adm, nil))["announcements"].([]any)
	if len(all) != 2 {
		t.Fatalf("admin list = %v", all)
	}

	rec = a.call("PUT", "/api/admin/announcements/"+id, adm, map[string]any{"active": false, "body": "Moved"})
	a.expect(rec, 200, "", "update")
	if m := decode(t, rec); m["active"] != false || m["body"] != "Moved" || m["title"] != "Maintenance" {
		t.Fatalf("updated = %v", m)
	}
	if pub := decode(t, a.call("GET", "/api/announcements", user, nil))["announcements"].([]any); len(pub) != 0 {
		t.Fatalf("inactive still public: %v", pub)
	}
	a.expect(a.call("PUT", "/api/admin/announcements/nope", adm, map[string]any{"active": true}), 404, "not_found", "update missing")
	a.expect(a.call("DELETE", "/api/admin/announcements/"+id, user, nil), 403, "forbidden", "user delete")
	a.expect(a.call("DELETE", "/api/admin/announcements/"+id, adm, nil), 204, "", "delete")
	a.expect(a.call("DELETE", "/api/admin/announcements/"+id, adm, nil), 404, "not_found", "delete twice")
}

// ---- security headers ----

func TestSecurityHeadersAPI(t *testing.T) {
	a := newAcctHarness(t)
	rec := a.call("GET", "/api/health", "", nil)
	h := rec.Header()
	want := map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "strict-origin-when-cross-origin",
		"Cross-Origin-Opener-Policy": "same-origin",
		"Cache-Control":              "no-store",
		"Content-Security-Policy":    apiCSP,
		"X-Frame-Options":            "DENY",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("%s = %q want %q", k, got, v)
		}
	}
	if !strings.Contains(h.Get("Permissions-Policy"), "camera=()") {
		t.Errorf("Permissions-Policy = %q", h.Get("Permissions-Policy"))
	}
	if h.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS sent over plain HTTP")
	}
	// Error responses carry the headers too.
	if rec := a.call("GET", "/api/me", "", nil); rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("401 lacks no-store")
	}

	req := httptest.NewRequest("GET", "/api/health", nil)
	req.TLS = &tls.ConnectionState{}
	rec = httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Strict-Transport-Security"); got != hstsValue {
		t.Errorf("HSTS over TLS = %q", got)
	}

	// Forwarded proto is honoured only behind a trusted proxy.
	req = httptest.NewRequest("GET", "/api/health", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS from untrusted X-Forwarded-Proto")
	}
	old := trustProxy
	trustProxy = true
	defer func() { trustProxy = old }()
	rec = httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	if rec.Header().Get("Strict-Transport-Security") != hstsValue {
		t.Error("no HSTS behind trusted proxy with https")
	}
}

func TestSecurityHeadersSPA(t *testing.T) {
	a := newAcctHarness(t)
	if _, ok := webHandler(); !ok {
		t.Skip("no embedded web build")
	}
	rec := a.call("GET", "/", "", nil)
	csp := rec.Header().Get("Content-Security-Policy")
	for _, d := range []string{
		"default-src 'self'", "style-src 'self' 'unsafe-inline'", "img-src 'self' data: blob:", "font-src 'self'",
		"connect-src 'self' wss: https:", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'self'", "object-src 'none'",
	} {
		if !strings.Contains(csp, d) {
			t.Errorf("CSP %q lacks %q", csp, d)
		}
	}
	if strings.Contains(csp, "'unsafe-inline'") && strings.Contains(strings.SplitN(strings.Split(csp, "script-src")[1], ";", 2)[0], "unsafe-inline") {
		t.Errorf("script-src allows unsafe-inline: %q", csp)
	}
	for _, h := range scriptHashes(rec.Body.Bytes()) {
		if !strings.Contains(csp, "'"+h+"'") {
			t.Errorf("CSP lacks hash of served inline script %s", h)
		}
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("index Cache-Control = %q", cc)
	}

	entries, _ := webdist.ReadDir("webdist/_app/immutable/entry")
	if len(entries) == 0 {
		t.Skip("no immutable assets in build")
	}
	rec = a.call("GET", "/_app/immutable/entry/"+entries[0].Name(), "", nil)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("immutable asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestScriptHashes(t *testing.T) {
	body := "\n\t\t\tvar x = 1;\n\t\t"
	html := []byte(`<head><script src="/a.js"></script><script>` + body + `</script><SCRIPT type="module">y()</SCRIPT></head>`)
	sum := sha256.Sum256([]byte(body))
	want := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	got := scriptHashes(html)
	if len(got) != 2 {
		t.Fatalf("hashes = %v (src script must be skipped)", got)
	}
	found := false
	for _, h := range got {
		found = found || h == want
	}
	if !found {
		t.Fatalf("hashes %v lack %s", got, want)
	}
	csp := buildSPACSP(got)
	if !strings.Contains(csp, "script-src 'self' 'wasm-unsafe-eval' '"+got[0]+"' '"+got[1]+"';") {
		t.Fatalf("csp = %q", csp)
	}
}

// ---- token format ----

func TestSessionTokenFormat(t *testing.T) {
	s := newTokenSigner(testSecret)
	sid := newSessionID()
	uid, sc, gotSID, err := s.verifySession(s.issueSession("u1", sid))
	if err != nil || uid != "u1" || sc != scopeUser || gotSID != sid {
		t.Fatalf("round trip: %q %q %q %v", uid, sc, gotSID, err)
	}
	exp := time.Now().Add(time.Hour).Unix()
	for _, bad := range []string{"short", "has space in it 12345", "a/b/c/d/e/f/g/h/i/j", strings.Repeat("a", 65)} {
		raw := "u1|" + strconv.FormatInt(exp, 10) + "|u|" + bad
		if _, _, _, err := s.verifySession(signRaw(raw)); err == nil {
			t.Errorf("sid %q accepted", bad)
		}
	}
}
