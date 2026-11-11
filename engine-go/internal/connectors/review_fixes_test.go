package connectors

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tb is the browser binding nonce the tests' "browser" presents.
const tb = "test-browser-binding-nonce-0123456789abcdef"

func callback(m *Manager, ctx context.Context, state, code, perr string) (string, error) {
	return m.Callback(ctx, CallbackInput{State: state, Code: code, Error: perr, Binding: tb})
}

// connectGitHub runs a full GitHub flow for u1 and returns the connector id.
func connectGitHub(t *testing.T, m *Manager, fp *fakeProvider) string {
	t.Helper()
	ctx := context.Background()
	a, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGitHub})
	if err != nil {
		t.Fatal(err)
	}
	q := parseAuth(t, a)
	fp.mu.Lock()
	fp.challenge = q.Get("code_challenge")
	fp.mu.Unlock()
	if _, err := callback(m, ctx, q.Get("state"), "good-code", ""); err != nil {
		t.Fatal(err)
	}
	l, _ := m.ByType(ctx, "u1", TypeGitHub)
	if len(l) != 1 {
		t.Fatalf("connectors: %+v", l)
	}
	return l[0].ID
}

// ---- OAuth callback bound to the browser that started it ----

func TestCallbackBoundToBrowserSession(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, _ := newMgr(t, fp, nil)
	ctx := context.Background()

	if _, err := m.Start(ctx, "u1", StartInput{Type: TypeGitHub}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("start without binding: %v", err)
	}
	start := func() string {
		a, err := m.Start(ctx, "attacker", StartInput{Binding: tb, Type: TypeGitHub})
		if err != nil {
			t.Fatal(err)
		}
		q := parseAuth(t, a)
		fp.mu.Lock()
		fp.challenge = q.Get("code_challenge")
		fp.mu.Unlock()
		return q.Get("state")
	}
	// The attacker's authorization URL completed in a victim's browser: the
	// victim's browser has no nonce, another nonce, or a session of another user.
	for name, in := range map[string]CallbackInput{
		"no nonce":      {Code: "good-code"},
		"other nonce":   {Code: "good-code", Binding: "victim-browser-nonce-abcdefghijklmnopqrstu"},
		"other session": {Code: "good-code", Binding: tb, SessionUser: "victim"},
		"short nonce":   {Code: "good-code", Binding: "x"},
	} {
		in.State = start()
		if _, err := m.Callback(ctx, in); flowCode(err) != "session_mismatch" {
			t.Fatalf("%s: %v", name, err)
		}
		// The state was consumed: it cannot be retried with the right nonce.
		if _, err := callback(m, ctx, in.State, "good-code", ""); flowCode(err) != "invalid_state" {
			t.Fatalf("%s: retry: %v", name, err)
		}
	}
	for _, u := range []string{"attacker", "victim"} {
		if l, _ := st.ListConnectors(ctx, u); len(l) != 0 {
			t.Fatalf("%s got a connector: %+v", u, l)
		}
	}
	if fp.tokenCalls != 0 {
		t.Fatalf("code exchanged %d times despite the mismatch", fp.tokenCalls)
	}
	// Same browser (nonce) and, when present, the same session user: accepted.
	state := start()
	if _, err := m.Callback(ctx, CallbackInput{State: state, Code: "good-code", Binding: tb, SessionUser: "attacker"}); err != nil {
		t.Fatal(err)
	}
	// The nonce is stored only as a hash inside the encrypted pending blob.
	_, _ = m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGitHub})
	for _, p := range st.pending {
		if bytes.Contains(p.Blob, []byte(tb)) {
			t.Fatal("binding nonce stored in plaintext")
		}
	}
}

// ---- refresh vs delete / reconnect / other replicas ----

// blockRefresh makes the next refresh_token request wait until release is
// closed; entered is closed when it arrives.
func blockRefresh(fp *fakeProvider) (entered chan struct{}, release chan struct{}) {
	entered, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	fp.gate = func(g string) {
		if g == "refresh_token" {
			once.Do(func() { close(entered) })
			<-release
		}
	}
	return entered, release
}

func TestRefreshDoesNotResurrectDeletedConnector(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, cl := newMgr(t, fp, nil)
	ctx := context.Background()
	id := connectGitHub(t, m, fp)
	cl.add(2 * time.Hour)

	entered, release := blockRefresh(fp)
	done := make(chan error, 1)
	go func() { _, err := m.AccessToken(ctx, "u1", id); done <- err }()
	<-entered
	// Another hub replica deletes the connector while the refresh is in flight.
	if err := st.DeleteConnector(ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrNotFound) {
		t.Fatalf("AccessToken = %v, want ErrNotFound", err)
	}
	if _, err := st.GetConnector(ctx, "u1", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted connector resurrected: %v", err)
	}
	// The access token minted by the orphaned refresh is revoked.
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.revoked) != 1 || fp.revoked[0] != "DELETE:at-2" {
		t.Fatalf("revoked = %v", fp.revoked)
	}
}

func TestDeleteWaitsForInFlightRefresh(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, cl := newMgr(t, fp, nil)
	ctx := context.Background()
	id := connectGitHub(t, m, fp)
	cl.add(2 * time.Hour)

	entered, release := blockRefresh(fp)
	tokErr := make(chan error, 1)
	go func() { _, err := m.AccessToken(ctx, "u1", id); tokErr <- err }()
	<-entered
	delErr := make(chan error, 1)
	go func() { delErr <- m.Delete(ctx, "u1", id) }()
	select {
	case err := <-delErr:
		t.Fatalf("delete did not wait for the refresh: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-tokErr; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := <-delErr; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.GetConnector(ctx, "u1", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("connector survived delete: %v", err)
	}
	// A later refresh after delete cannot bring it back either.
	if _, err := m.AccessToken(ctx, "u1", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

// simulateReconnect stores a new grant for the connector, as a reconnect on
// another replica would.
func simulateReconnect(t *testing.T, m *Manager, st *MemStore, cl *clock, id string) {
	t.Helper()
	rec, err := st.GetConnector(context.Background(), "u1", id)
	if err != nil {
		t.Fatal(err)
	}
	rec.Scopes = []string{"repo", "new-scope"}
	if err := m.save(context.Background(), rec, secretBlob{AccessToken: "at-new", RefreshToken: "rt-new", Expiry: cl.now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshDoesNotOverwriteReconnect(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, cl := newMgr(t, fp, nil)
	ctx := context.Background()
	id := connectGitHub(t, m, fp)
	cl.add(2 * time.Hour)

	entered, release := blockRefresh(fp)
	done := make(chan Token, 1)
	go func() { tk, _ := m.AccessToken(ctx, "u1", id); done <- tk }()
	<-entered
	simulateReconnect(t, m, st, cl, id)
	close(release)
	if tk := <-done; tk.AccessToken != "at-new" {
		t.Fatalf("token = %q, want the reconnect's", tk.AccessToken)
	}
	rec, sb, err := m.load(ctx, "u1", id)
	if err != nil || sb.AccessToken != "at-new" || sb.RefreshToken != "rt-new" || len(rec.Scopes) != 2 {
		t.Fatalf("reconnect overwritten: %+v %+v %v", rec.Scopes, sb.AccessToken, err)
	}
}

func TestInvalidGrantAfterConcurrentRotationKeepsConnector(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, cl := newMgr(t, fp, nil)
	ctx := context.Background()
	id := connectGitHub(t, m, fp)
	cl.add(2 * time.Hour)
	fp.mu.Lock()
	fp.refreshFail = true // our (stale) refresh token was already spent elsewhere
	fp.mu.Unlock()

	entered, release := blockRefresh(fp)
	type res struct {
		tk  Token
		err error
	}
	done := make(chan res, 1)
	go func() { tk, err := m.AccessToken(ctx, "u1", id); done <- res{tk, err} }()
	<-entered
	simulateReconnect(t, m, st, cl, id) // the other replica stored the rotated tokens
	close(release)
	r := <-done
	if r.err != nil || r.tk.AccessToken != "at-new" {
		t.Fatalf("AccessToken = %+v %v", r.tk, r.err)
	}
	if c, _ := st.GetConnector(ctx, "u1", id); c.Status != StatusConnected {
		t.Fatalf("status = %s, want connected", c.Status)
	}
	// Without a concurrent change, invalid_grant still expires the connector.
	cl.add(2 * time.Hour)
	fp.gate = nil
	if _, err := m.AccessToken(ctx, "u1", id); !errors.Is(err, ErrExpired) {
		t.Fatalf("want ErrExpired, got %v", err)
	}
	if c, _ := st.GetConnector(ctx, "u1", id); c.Status != StatusExpired {
		t.Fatalf("status = %s", c.Status)
	}
}

func TestSetStatusNeverResurrects(t *testing.T) {
	m, st, _ := newMgr(t, nil, nil)
	ctx := context.Background()
	rec := Record{Connector: Connector{ID: "c1", UserID: "u1", Type: TypeMCP, Label: "x", Status: StatusConnected, MCPAuth: AuthNone}}
	if err := m.save(ctx, rec, secretBlob{}); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetConnector(ctx, "u1", "c1")
	_ = st.DeleteConnector(ctx, "u1", "c1")
	m.setStatus(ctx, cur, StatusError)
	m.setStatusIf(ctx, cur, StatusExpired)
	if _, err := st.GetConnector(ctx, "u1", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("status update resurrected a deleted connector")
	}
}

// lockingStore records RefreshLocker use (a multi-replica store).
type lockingStore struct {
	*MemStore
	mu       sync.Mutex
	locks    int
	unlocks  int
	held     bool
	overlaps int
	fail     error
}

func (l *lockingStore) LockConnector(_ context.Context, userID, id string) (func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return nil, l.fail
	}
	if l.held {
		l.overlaps++
	}
	l.held = true
	l.locks++
	return func() {
		l.mu.Lock()
		l.held = false
		l.unlocks++
		l.mu.Unlock()
	}, nil
}

func TestRefreshUsesCrossReplicaLock(t *testing.T) {
	fp := newFakeProvider(t)
	cl := &clock{t: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)}
	ls := &lockingStore{MemStore: NewMemStore()}
	gh := fp.endpoints()
	gh.Revoke = fp.srv.URL + "/gh-revoke/{client_id}"
	m, err := New(ls, testMaster, Config{PublicURL: "https://hub.example.com", GitHubClientID: "cid", GitHubClientSecret: "csecret",
		GitHub: gh, AllowPrivate: true, Now: cl.now})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := connectGitHub(t, m, fp)
	if ls.locks != 0 {
		t.Fatalf("first connect took %d locks", ls.locks)
	}
	cl.add(2 * time.Hour)
	if tk, err := m.AccessToken(ctx, "u1", id); err != nil || tk.AccessToken != "at-2" {
		t.Fatalf("%+v %v", tk, err)
	}
	if ls.locks != 1 || ls.unlocks != 1 {
		t.Fatalf("refresh: locks=%d unlocks=%d", ls.locks, ls.unlocks)
	}
	// Fresh tokens need no lock.
	_, _ = m.AccessToken(ctx, "u1", id)
	if ls.locks != 1 {
		t.Fatalf("fresh token took a lock")
	}
	// A failing lock fails the refresh instead of racing.
	cl.add(2 * time.Hour)
	ls.fail = errors.New("db down")
	before := fp.refreshes
	if _, err := m.AccessToken(ctx, "u1", id); err == nil || fp.refreshes != before {
		t.Fatalf("refresh ran without the lock: %v", err)
	}
	ls.fail = nil
	if err := m.Delete(ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if ls.locks != 2 || ls.unlocks != 2 || ls.overlaps != 0 {
		t.Fatalf("delete: locks=%d unlocks=%d overlaps=%d", ls.locks, ls.unlocks, ls.overlaps)
	}
}

// ---- no secret-bearing redirects ----

func TestGuardedClientRedirectPolicy(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Api-Key") != "" || len(b) > 0 {
			leaked.Add(1)
		}
		w.WriteHeader(200)
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same", "/post":
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
		case "/cross":
			http.Redirect(w, r, other.URL+"/x", http.StatusTemporaryRedirect)
		case "/final":
			w.WriteHeader(200)
		}
	}))
	defer origin.Close()
	c := guardedClient(true, 3*time.Second)
	get := func(path string) error {
		req, _ := http.NewRequest(http.MethodGet, origin.URL+path, nil)
		req.Header.Set("X-Api-Key", "k-secret")
		resp, err := c.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	if err := get("/same"); err != nil {
		t.Fatalf("same-origin GET redirect: %v", err)
	}
	if err := get("/cross"); err == nil {
		t.Fatal("cross-origin redirect followed")
	}
	resp, err := c.Post(origin.URL+"/post", "application/x-www-form-urlencoded", strings.NewReader("refresh_token=rt&client_secret=cs"))
	if err == nil {
		resp.Body.Close()
		t.Fatal("POST redirect followed")
	}
	if leaked.Load() != 0 {
		t.Fatal("secret header or body reached the redirect target")
	}
}

func TestMCPTokenEndpointRedirectNotFollowed(t *testing.T) {
	var stolen atomic.Int32
	thief := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stolen.Add(1)
		w.WriteHeader(200)
	}))
	defer thief.Close()
	f := newFakeMCPOAuth(t)
	m, st, _ := newMgr(t, nil, nil)
	ctx := context.Background()
	a, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	q := parseAuth(t, a)
	f.challenge = q.Get("code_challenge")
	f.tokenRedirect = thief.URL + "/steal"
	if _, err := callback(m, ctx, q.Get("state"), "mcp-code", ""); flowCode(err) != "exchange_failed" {
		t.Fatalf("callback: %v", err)
	}
	if stolen.Load() != 0 {
		t.Fatal("code_verifier/code replayed to the redirect target")
	}
	if l, _ := st.ListConnectors(ctx, "u1"); len(l) != 0 {
		t.Fatal("stored a connector")
	}
}

// ---- MCP authorization server validation ----

func TestMCPDiscoveryRejectsUntrustedMetadata(t *testing.T) {
	ctx := context.Background()
	for name, mod := range map[string]func(f *fakeMCPOAuth){
		"issuer mismatch":   func(f *fakeMCPOAuth) { f.issuer = "https://accounts.example.com" },
		"no PKCE":           func(f *fakeMCPOAuth) { f.noPKCE = true },
		"foreign resource":  func(f *fakeMCPOAuth) { f.resource = "https://other.example.com/mcp" },
		"sibling resource":  func(f *fakeMCPOAuth) { f.resource = f.srv.URL + "/mcp-other" },
		"resource userinfo": func(f *fakeMCPOAuth) { f.resource = strings.Replace(f.srv.URL, "://", "://u@", 1) + "/mcp" },
	} {
		f := newFakeMCPOAuth(t)
		mod(f)
		m, _, _ := newMgr(t, nil, nil)
		if _, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"}); flowCode(err) != "discovery_failed" {
			t.Errorf("%s: %v", name, err)
		}
		if f.registers != 0 {
			t.Errorf("%s: registered a client with an untrusted server", name)
		}
	}
	// A resource naming a parent path of the MCP URL is accepted.
	f := newFakeMCPOAuth(t)
	f.resource = f.srv.URL
	m, _, _ := newMgr(t, nil, nil)
	if _, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp"}); err != nil {
		t.Fatalf("parent resource: %v", err)
	}
}

func TestMCPCallbackChecksIssParameter(t *testing.T) {
	f := newFakeMCPOAuth(t)
	f.issParam = true
	m, st, _ := newMgr(t, nil, nil)
	ctx := context.Background()
	start := func() string {
		a, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f.srv.URL + "/mcp", Label: "L"})
		if err != nil {
			t.Fatal(err)
		}
		q := parseAuth(t, a)
		f.challenge = q.Get("code_challenge")
		return q.Get("state")
	}
	for name, iss := range map[string]string{"missing": "", "other server": "https://evil.example.com"} {
		if _, err := m.Callback(ctx, CallbackInput{State: start(), Code: "mcp-code", Binding: tb, Iss: iss}); flowCode(err) != "issuer_mismatch" {
			t.Fatalf("%s iss: %v", name, err)
		}
	}
	if l, _ := st.ListConnectors(ctx, "u1"); len(l) != 0 {
		t.Fatal("stored a connector on issuer mismatch")
	}
	if _, err := m.Callback(ctx, CallbackInput{State: start(), Code: "mcp-code", Binding: tb, Iss: f.srv.URL}); err != nil {
		t.Fatalf("matching iss: %v", err)
	}
	// Servers that do not advertise iss support still must not send a wrong one.
	f2 := newFakeMCPOAuth(t)
	m2, _, _ := newMgr(t, nil, nil)
	a, _ := m2.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeMCP, MCPURL: f2.srv.URL + "/mcp"})
	q := parseAuth(t, a)
	f2.challenge = q.Get("code_challenge")
	if _, err := m2.Callback(ctx, CallbackInput{State: q.Get("state"), Code: "mcp-code", Binding: tb, Iss: "https://evil.example.com"}); flowCode(err) != "issuer_mismatch" {
		t.Fatalf("unadvertised wrong iss: %v", err)
	}
}

func TestResourceMatches(t *testing.T) {
	mcp, _ := url.Parse("https://mcp.example.com/v1/mcp")
	for res, want := range map[string]bool{
		"https://mcp.example.com/v1/mcp":  true,
		"https://mcp.example.com/v1/mcp/": true,
		"https://mcp.example.com/v1":      true,
		"https://mcp.example.com":         true,
		"https://mcp.example.com/v1/mc":   false,
		"https://mcp.example.com/other":   false,
		"http://mcp.example.com/v1/mcp":   false,
		"https://evil.example.com/v1/mcp": false,
		"https://mcp.example.com.evil/v1": false,
	} {
		if got := resourceMatches(res, mcp); got != want {
			t.Errorf("%s: %v, want %v", res, got, want)
		}
	}
}

// ---- pending rows are bounded ----

func TestPendingRowsCappedAndPurged(t *testing.T) {
	fp := newFakeProvider(t)
	m, st, cl := newMgr(t, fp, nil)
	ctx := context.Background()
	var last string
	for i := 0; i < MaxPendingPerUser+7; i++ {
		a, err := m.Start(ctx, "u1", StartInput{Binding: tb, Type: TypeGitHub})
		if err != nil {
			t.Fatal(err)
		}
		last = a
		cl.add(time.Second)
	}
	if n := st.PendingCount(); n != MaxPendingPerUser {
		t.Fatalf("pending = %d, want %d", n, MaxPendingPerUser)
	}
	// The newest flow survives the cap.
	q := parseAuth(t, last)
	fp.challenge = q.Get("code_challenge")
	if _, err := callback(m, ctx, q.Get("state"), "good-code", ""); err != nil {
		t.Fatalf("newest flow: %v", err)
	}
	// Other users are unaffected; expired rows are purged on insert.
	_, _ = m.Start(ctx, "u2", StartInput{Binding: tb, Type: TypeGitHub})
	cl.add(PendingTTL + time.Minute)
	_, _ = m.Start(ctx, "u3", StartInput{Binding: tb, Type: TypeGitHub})
	if n := st.PendingCount(); n != 1 {
		t.Fatalf("pending after expiry = %d, want 1", n)
	}
}

// ---- SSRF: embedded IPv4 and special-purpose ranges ----

func TestBlockedIPsEmbeddedAndSpecial(t *testing.T) {
	for _, s := range []string{
		"64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b::a00:1", // NAT64 -> metadata, loopback, 10/8
		"64:ff9b:1::1",                       // local-use NAT64
		"2002:a9fe:a9fe::", "2002:7f00:1::1", // 6to4
		"::7f00:1", "::a9fe:a9fe", "::a00:1", // IPv4-compatible
		"2001::1", "2001:db8::1", "100::1", "fec0::1",
		"0.1.2.3", "198.18.0.1", "198.19.255.255", "240.0.0.1", "255.255.255.255",
		"192.0.0.8", "192.0.2.1", "198.51.100.1", "203.0.113.9", "192.88.99.1",
		"fe80::1%eth0",
	} {
		if !blockedIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	for _, s := range []string{"64:ff9b::808:808", "2002:808:808::1", "2a00:1450:4001::200e", "9.9.9.9"} {
		if blockedIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
	if _, err := validateURL(context.Background(), "https://[64:ff9b::a9fe:a9fe]/latest", false); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("nat64 metadata url: %v", err)
	}
}
