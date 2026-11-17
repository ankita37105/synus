package keyd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/keyd"
)

var (
	testM1  = []byte("0123456789abcdef0123456789abcdef")
	testIKM = []byte("ikm-ikm-ikm-ikm-ikm-ikm-ikm-ikm-")
)

const (
	secretRT = "rt-SECRET-refresh-token"
	bind     = "0123456789012345678901234567890123456789"
)

type clk struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clk) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clk) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeGoogle is a minimal OAuth provider that records what it is asked.
type fakeGoogle struct {
	srv *httptest.Server
	mu  sync.Mutex
	acc int
	// refreshTokens is every refresh_token value the provider received.
	refreshTokens []string
	revoked       []string
	rotate        bool // return a new refresh token on refresh
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	f := &fakeGoogle{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.acc++
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			fmt.Fprintf(w, `{"access_token":"at-%d","refresh_token":%q,"expires_in":3600,"scope":"openid email https://www.googleapis.com/auth/gmail.readonly"}`, f.acc, secretRT)
		case "refresh_token":
			rt := r.PostForm.Get("refresh_token")
			f.refreshTokens = append(f.refreshTokens, rt)
			if !strings.HasPrefix(rt, "rt-SECRET") {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			if f.rotate {
				fmt.Fprintf(w, `{"access_token":"at-%d","refresh_token":"rt-SECRET-rotated-%d","expires_in":3600}`, f.acc, f.acc)
				return
			}
			fmt.Fprintf(w, `{"access_token":"at-%d","expires_in":3600}`, f.acc)
		default:
			w.WriteHeader(400)
		}
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		f.mu.Unlock()
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"email":"alice@example.com"}`)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGoogle) endpoints() *connectors.Endpoints {
	return &connectors.Endpoints{Auth: f.srv.URL + "/auth", Token: f.srv.URL + "/token", Revoke: f.srv.URL + "/revoke", UserInfo: f.srv.URL + "/userinfo"}
}

func (f *fakeGoogle) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.refreshTokens)
}

// recorder wraps a Caller and keeps every result it hands back to the hub side.
type recorder struct {
	inner keyd.Caller
	mu    sync.Mutex
	seen  bytes.Buffer
}

func (r *recorder) Call(ctx context.Context, op, user string, args, result any) error {
	err := r.inner.Call(ctx, op, user, args, result)
	if result != nil {
		b, _ := json.Marshal(result)
		r.mu.Lock()
		r.seen.Write(b)
		r.mu.Unlock()
	}
	return err
}

func (r *recorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen.String()
}

type env struct {
	t     *testing.T
	cl    *clk
	fg    *fakeGoogle
	mem   *connectors.MemStore
	db    *keyd.MemDB
	srv   *keyd.Server
	raw   keyd.LocalCaller
	rec   *recorder
	kd    *keyd.Custody
	hub   *connectors.Manager
	cfg   connectors.Config
	ctx   context.Context
	nodeA string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, cl: &clk{t: time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)}, fg: newFakeGoogle(t), mem: connectors.NewMemStore(), ctx: context.Background()}
	e.db = keyd.NewMemDB(e.mem)
	e.db.TrackUser("u1")
	e.db.TrackUser("u2")
	e.nodeA = "node-a"
	e.db.Nodes[e.nodeA] = "u1"
	e.db.Nodes["node-b"] = "u2"
	e.cfg = connectors.Config{
		PublicURL:      "https://hub.example.com",
		GoogleClientID: "cid", GoogleClientSecret: "csecret",
		Google: e.fg.endpoints(), AllowPrivate: true, Now: e.cl.now,
	}
	e.startServer()
	t.Cleanup(func() { e.srv.Close() })
	return e
}

func (e *env) startServer() {
	srv, err := keyd.NewServer(keyd.Options{
		Master: keyd.Master{IKM: append([]byte(nil), testIKM...), M1: append([]byte(nil), testM1...), Mode: "file"},
		DB:     e.db, Now: e.cl.now, Isolation: "same_uid", Version: "test",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	cust, err := connectors.NewCustodian(keyd.NarrowStore(e.db), srv.Sealer(), e.cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	srv.SetCustodian(cust)
	e.srv = srv
	e.raw = keyd.LocalCaller{S: srv}
	e.rec = &recorder{inner: e.raw}
	e.kd = keyd.NewCustody(e.rec)
	e.hub, err = connectors.NewWithCustody(e.mem, e.kd, e.cfg)
	if err != nil {
		e.t.Fatal(err)
	}
}

// connect runs the Google OAuth flow on mgr for user and returns the connector id.
func connect(t *testing.T, mgr *connectors.Manager, user string) string {
	t.Helper()
	ctx := context.Background()
	authURL, err := mgr.Start(ctx, user, connectors.StartInput{Binding: bind, Type: connectors.TypeGoogle, Scopes: []string{"gmail.readonly"}, Label: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	if _, err := mgr.Callback(ctx, connectors.CallbackInput{State: u.Query().Get("state"), Code: "good", Binding: bind}); err != nil {
		t.Fatalf("callback: %v", err)
	}
	list, err := mgr.List(ctx, user)
	if err != nil || len(list) == 0 {
		t.Fatalf("list: %v %v", list, err)
	}
	return list[len(list)-1].ID
}

func code(err error) string {
	var e *keyd.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func (e *env) rawCall(op, user string, args any) (keyd.TokenResult, error) {
	var res keyd.TokenResult
	err := e.raw.Call(e.ctx, op, user, args, &res)
	return res, err
}

func (e *env) useLog(user string) []keyd.UseLogEntry {
	e.t.Helper()
	e.srv.Flush()
	l, err := e.db.ListUseLog(e.ctx, user, "", 500)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

// ---- crypto: purpose, user, AAD ----

func TestWrapUnwrapBindsPurposeUserAndObject(t *testing.T) {
	e := newEnv(t)
	blob, err := e.kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", []byte("sk-live-key"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if blob[0] != keyd.BlobV2 || bytes.Contains(blob, []byte("sk-live")) {
		t.Fatalf("blob not v2 ciphertext: %x", blob[:8])
	}
	pt, up, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", blob)
	if err != nil || string(pt) != "sk-live-key" || up != nil {
		t.Fatalf("round trip: %q %v %v", pt, up, err)
	}
	for name, f := range map[string]func() error{
		"other user":   func() error { _, _, err := e.kd.Unwrap(e.ctx, "u2", keyd.PurposeHubKey, "sec1", blob); return err },
		"other object": func() error { _, _, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "sec2", blob); return err },
		"other purpose": func() error {
			_, _, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeConnectorClient, "sec1", blob)
			return err
		},
	} {
		if err := f(); !errors.Is(err, connectors.ErrBadBlob) {
			t.Errorf("%s: err = %v, want auth_failed", name, err)
		}
	}
	for i := range blob { // every flipped byte is detected
		bad := append([]byte(nil), blob...)
		bad[i] ^= 1
		if _, _, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", bad); err == nil {
			t.Fatalf("tamper at byte %d not detected", i)
		}
	}
}

func TestPurposeAllowlist(t *testing.T) {
	e := newEnv(t)
	blob, _ := e.kd.Wrap(e.ctx, "u1", keyd.PurposeConnector, "c1", []byte(`{"rt":"x"}`), nil)
	// The hub may wrap a connector bundle but never unwrap one.
	err := e.raw.Call(e.ctx, keyd.OpUnwrap, "u1", keyd.UnwrapArgs{Purpose: keyd.PurposeConnector, ObjectID: "c1", Blob: blob}, nil)
	if code(err) != keyd.CodePurposeDenied {
		t.Fatalf("unwrap connector: %v", err)
	}
	for _, p := range []string{"", "root", keyd.PurposeConnectorZK} {
		err := e.raw.Call(e.ctx, keyd.OpWrap, "u1", keyd.WrapArgs{Purpose: p, ObjectID: "x", Plaintext: []byte("a")}, nil)
		if code(err) != keyd.CodePurposeDenied {
			t.Errorf("wrap purpose %q: %v", p, err)
		}
	}
	if err := e.raw.Call(e.ctx, keyd.OpWrap, "", keyd.WrapArgs{Purpose: keyd.PurposeHubKey, ObjectID: "x", Plaintext: []byte("a")}, nil); code(err) != keyd.CodeBadRequest {
		t.Errorf("missing user: %v", err)
	}
	if err := e.raw.Call(e.ctx, "nope", "u1", nil, nil); code(err) != keyd.CodeBadRequest {
		t.Errorf("unknown op: %v", err)
	}
}

func TestRateLimits(t *testing.T) {
	e := newEnv(t)
	blob, _ := e.kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", []byte("k"), nil)
	args := keyd.UnwrapArgs{Purpose: keyd.PurposeHubKey, ObjectID: "sec1", Blob: blob}
	var denied *keyd.Error
	for i := 0; i < 62; i++ {
		if i%15 == 14 {
			e.cl.add(1100 * time.Millisecond) // stay under the per-user 20 ops/s
		}
		if err := e.raw.Call(e.ctx, keyd.OpUnwrap, "u1", args, nil); err != nil {
			errors.As(err, &denied)
			if i != 60 {
				t.Fatalf("limited at call %d, want 60: %v", i, err)
			}
			break
		}
	}
	if denied == nil || denied.Code != keyd.CodeRateLimited || denied.RetryAfterMS <= 0 {
		t.Fatalf("hubkey unwrap not limited: %+v", denied)
	}
	// Another user is unaffected; the window resets with time.
	if err := e.raw.Call(e.ctx, keyd.OpUnwrap, "u2", keyd.UnwrapArgs{Purpose: keyd.PurposeHubKey, ObjectID: "s", Blob: blob}, nil); code(err) == keyd.CodeRateLimited {
		t.Fatal("limit leaked across users")
	}
	e.cl.add(61 * time.Second)
	if err := e.raw.Call(e.ctx, keyd.OpUnwrap, "u1", args, nil); err != nil {
		t.Fatalf("after window: %v", err)
	}
	// Per-user per-second ceiling (20/s).
	e.cl.add(5 * time.Second)
	n := 0
	for i := 0; i < 80; i++ {
		if err := e.raw.Call(e.ctx, keyd.OpWrap, "u9", keyd.WrapArgs{Purpose: keyd.PurposeHubKey, ObjectID: "o", Plaintext: []byte("a")}, nil); err == nil {
			n++
		}
	}
	if n != 20 {
		t.Fatalf("per-user ceiling let %d ops through, want 20", n)
	}
	// One flooding user does not starve another.
	if err := e.raw.Call(e.ctx, keyd.OpWrap, "u10", keyd.WrapArgs{Purpose: keyd.PurposeHubKey, ObjectID: "o", Plaintext: []byte("a")}, nil); err != nil {
		t.Fatalf("other user starved: %v", err)
	}
	// Global per-second ceiling (200/s) across many users.
	e.cl.add(5 * time.Second)
	n = 0
	for u := 0; u < 15; u++ {
		for i := 0; i < 20; i++ {
			if err := e.raw.Call(e.ctx, keyd.OpWrap, fmt.Sprintf("g%d", u), keyd.WrapArgs{Purpose: keyd.PurposeHubKey, ObjectID: "o", Plaintext: []byte("a")}, nil); err == nil {
				n++
			}
		}
	}
	if n != 200 {
		t.Fatalf("global ceiling let %d ops through, want 200", n)
	}
}

func TestTokenRateLimitPerConnector(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	ok, limited := 0, 0
	for i := 0; i < 125; i++ {
		if i%15 == 14 {
			e.cl.add(1100 * time.Millisecond)
		}
		_, err := e.rawCall(keyd.OpToken, "u1", keyd.TokenArgs{ConnectorID: id, Tool: "send_email", Purpose: keyd.UseMCPCall})
		switch code(err) {
		case "":
			ok++
		case keyd.CodeRateLimited:
			limited++
		default:
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if ok != 120 || limited != 5 {
		t.Fatalf("ok=%d limited=%d, want 120/5", ok, limited)
	}
}

// ---- purpose binding on token ----

func TestTokenPurposeBinding(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	good := keyd.TokenArgs{ConnectorID: id, NodeID: e.nodeA, Tool: "send_email", Purpose: keyd.UseMCPCall, TaskID: "t1"}
	res, err := e.rawCall(keyd.OpToken, "u1", good)
	if err != nil || res.AccessToken == "" || res.TokenType != "Bearer" {
		t.Fatalf("good token: %+v %v", res, err)
	}
	if exp := time.Unix(res.ExpiresAt, 0); exp.After(e.cl.now().Add(time.Hour)) {
		t.Fatalf("token lives past 1h: %v", exp)
	}
	cases := map[string]struct {
		user string
		mod  func(*keyd.TokenArgs)
		want string
	}{
		"other users connector":   {"u2", func(a *keyd.TokenArgs) { a.NodeID = "" }, keyd.CodeNotFound},
		"node of another user":    {"u1", func(a *keyd.TokenArgs) { a.NodeID = "node-b" }, keyd.CodePurposeDenied},
		"unknown node":            {"u1", func(a *keyd.TokenArgs) { a.NodeID = "ghost" }, keyd.CodePurposeDenied},
		"empty tool":              {"u1", func(a *keyd.TokenArgs) { a.Tool = "" }, keyd.CodePurposeDenied},
		"long tool":               {"u1", func(a *keyd.TokenArgs) { a.Tool = strings.Repeat("x", 129) }, keyd.CodePurposeDenied},
		"bad purpose":             {"u1", func(a *keyd.TokenArgs) { a.Purpose = "export" }, keyd.CodePurposeDenied},
		"no such connector":       {"u1", func(a *keyd.TokenArgs) { a.ConnectorID = "nope" }, keyd.CodeNotFound},
		"hub (cloud) is allowed":  {"u1", func(a *keyd.TokenArgs) { a.NodeID = "" }, ""},
		"oauth_refresh is a use":  {"u1", func(a *keyd.TokenArgs) { a.Purpose = keyd.UseOAuthRefresh }, ""},
		"connector_test is a use": {"u1", func(a *keyd.TokenArgs) { a.Purpose = keyd.UseConnectorTest }, ""},
	}
	for name, c := range cases {
		a := good
		c.mod(&a)
		if name == "other users connector" {
			a.ConnectorID = id
		}
		_, err := e.rawCall(keyd.OpToken, c.user, a)
		if code(err) != c.want {
			t.Errorf("%s: code %q (%v), want %q", name, code(err), err, c.want)
		}
	}
}

// ---- audit ----

func TestAuditRows(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	if _, err := e.rawCall(keyd.OpToken, "u1", keyd.TokenArgs{ConnectorID: id, NodeID: e.nodeA, Tool: "send_email", Purpose: keyd.UseMCPCall, TaskID: "task-9"}); err != nil {
		t.Fatal(err)
	}
	_, _ = e.rawCall(keyd.OpToken, "u1", keyd.TokenArgs{ConnectorID: id, NodeID: "node-b", Tool: "send_email", Purpose: keyd.UseMCPCall})
	blob, _ := e.kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", []byte("k"), nil)
	if _, _, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", blob); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kd.Rotate(e.ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	var okTok, badTok, hubkey, rot bool
	for _, r := range e.useLog("u1") {
		switch {
		case r.Purpose == keyd.UseMCPCall && r.OK && r.NodeID == e.nodeA && r.Tool == "send_email" && r.TaskID == "task-9" && r.ConnectorID == id:
			okTok = true
		case r.Purpose == keyd.UseMCPCall && !r.OK && r.Code == keyd.CodePurposeDenied && r.NodeID == "node-b":
			badTok = true
		case r.Purpose == keyd.LogHubKeyUnwrap && r.OK && r.ConnectorID == "sec1":
			hubkey = true
		case r.Purpose == keyd.LogDEKRotate && r.OK:
			rot = true
		}
	}
	if !okTok || !badTok || !hubkey || !rot {
		t.Fatalf("missing audit rows: ok=%v denied=%v hubkey=%v rotate=%v", okTok, badTok, hubkey, rot)
	}
	// Rows are per user.
	if got := e.useLog("u2"); len(got) != 0 {
		t.Fatalf("u2 sees rows: %+v", got)
	}
}

func TestAuditNeverBlocksOnSlowDB(t *testing.T) {
	e := newEnv(t)
	e.db.LogFail = true // writes fail: replies must still succeed
	if _, err := e.kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "s", []byte("k"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kd.Rotate(e.ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	e.srv.Flush()
}

// ---- refresh custody ----

func TestRefreshTokenNeverReachesTheHub(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	rec, _ := e.mem.GetConnector(e.ctx, "u1", id)
	if bytes.Contains(rec.Blob, []byte(secretRT)) || rec.Blob[0] != keyd.BlobV2 {
		t.Fatalf("connector blob is not an opaque v2 blob: %x", rec.Blob[:4])
	}
	tok, err := e.hub.AccessToken(e.ctx, "u1", id)
	if err != nil || tok.AccessToken != "at-1" {
		t.Fatalf("token: %+v %v", tok, err)
	}
	// Past the access token's lifetime: keyd refreshes with the stored refresh
	// token; the hub-side code only ever sees the new access token.
	e.cl.add(2 * time.Hour)
	tok, err = e.hub.AccessToken(e.ctx, "u1", id)
	if err != nil || tok.AccessToken != "at-2" {
		t.Fatalf("refreshed token: %+v %v", tok, err)
	}
	if e.fg.refreshCount() != 1 || e.fg.refreshTokens[0] != secretRT {
		t.Fatalf("provider saw %v", e.fg.refreshTokens)
	}
	if strings.Contains(e.rec.all(), "rt-SECRET") {
		t.Fatalf("refresh token crossed the keyd boundary: %s", e.rec.all())
	}
	// Cached: a second call within the cache window does not hit keyd again.
	before := len(e.useLog("u1"))
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if after := len(e.useLog("u1")); after != before {
		t.Fatalf("cache miss: %d -> %d rows", before, after)
	}
	// A rotated refresh token is stored by keyd, never returned.
	e.fg.rotate = true
	e.cl.add(2 * time.Hour)
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	e.cl.add(2 * time.Hour)
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if got := e.fg.refreshTokens[len(e.fg.refreshTokens)-1]; !strings.HasPrefix(got, "rt-SECRET-rotated-") {
		t.Fatalf("rotated refresh token not used: %q", got)
	}
	if strings.Contains(e.rec.all(), "rt-SECRET") {
		t.Fatal("rotated refresh token crossed the boundary")
	}
}

func TestProviderRejectionExpiresConnector(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	// Break the stored grant: provider now rejects the refresh token.
	e.fg.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
	})
	e.cl.add(2 * time.Hour)
	_, err := e.hub.AccessToken(e.ctx, "u1", id)
	if !errors.Is(err, connectors.ErrExpired) {
		t.Fatalf("err = %v, want ErrExpired", err)
	}
	rec, _ := e.mem.GetConnector(e.ctx, "u1", id)
	if rec.Status != connectors.StatusExpired {
		t.Fatalf("status = %s", rec.Status)
	}
	found := false
	for _, r := range e.useLog("u1") {
		if !r.OK && r.Purpose == keyd.UseMCPCall && r.Code == keyd.CodeProvider {
			found = true
		}
	}
	if !found {
		t.Fatal("failed token use not audited")
	}
}

func TestDeleteRevokesThroughKeyd(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	if err := e.hub.Delete(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if len(e.fg.revoked) != 1 || e.fg.revoked[0] != secretRT {
		t.Fatalf("revoked = %v", e.fg.revoked)
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestReconnectKeepsRefreshTokenInsideKeyd(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	// Google omits the refresh token on re-consent.
	e.fg.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/userinfo"):
			fmt.Fprint(w, `{"email":"alice@example.com"}`)
		case r.PostForm.Get("grant_type") == "authorization_code":
			fmt.Fprint(w, `{"access_token":"at-new","expires_in":3600,"scope":"openid email https://www.googleapis.com/auth/gmail.readonly"}`)
		default:
			fmt.Fprintf(w, `{"access_token":"at-refreshed","expires_in":3600}`)
		}
	})
	id2 := connect(t, e.hub, "u1")
	if id2 != id {
		t.Fatalf("reconnect created a new row: %s vs %s", id2, id)
	}
	e.cl.add(2 * time.Hour)
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatalf("refresh after reconnect (refresh token lost?): %v", err)
	}
}

// ---- v1 -> v2 lazy migration ----

func TestConnectorV1LazyMigration(t *testing.T) {
	e := newEnv(t)
	legacy, err := connectors.New(e.mem, testM1, e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	id := connect(t, legacy, "u1")
	rec, _ := e.mem.GetConnector(e.ctx, "u1", id)
	if !keyd.IsV1(rec.Blob) {
		t.Fatal("legacy manager did not write v1")
	}
	if n, _ := e.db.CountV1Blobs(e.ctx); n != 1 {
		t.Fatalf("v1 count = %d", n)
	}
	tok, err := e.hub.AccessToken(e.ctx, "u1", id)
	if err != nil || tok.AccessToken != "at-1" {
		t.Fatalf("v1 blob must stay readable: %+v %v", tok, err)
	}
	rec, _ = e.mem.GetConnector(e.ctx, "u1", id)
	if rec.Blob[0] != keyd.BlobV2 {
		t.Fatalf("blob not upgraded, first byte %x", rec.Blob[0])
	}
	if n, _ := e.db.CountV1Blobs(e.ctx); n != 0 {
		t.Fatalf("v1 remaining = %d", n)
	}
	// Still works after the upgrade (and refreshes with the same grant).
	e.cl.add(2 * time.Hour)
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundUpgradePass(t *testing.T) {
	e := newEnv(t)
	legacy, _ := connectors.New(e.mem, testM1, e.cfg)
	id := connect(t, legacy, "u1")
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.srv.StartBackground(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rec, _ := e.mem.GetConnector(e.ctx, "u1", id); rec.Blob[0] == keyd.BlobV2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background pass did not upgrade the v1 blob")
}

func TestHubKeyV1UnwrapReturnsUpgrade(t *testing.T) {
	e := newEnv(t)
	v1, err := keyd.SealLegacy(testM1, keyd.PurposeHubKey, "u1", "sec1", []byte("sk-old"))
	if err != nil {
		t.Fatal(err)
	}
	pt, up, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", v1)
	if err != nil || string(pt) != "sk-old" || up == nil || up[0] != keyd.BlobV2 {
		t.Fatalf("v1 unwrap: %q %x %v", pt, up, err)
	}
	pt, up, err = e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "sec1", up)
	if err != nil || string(pt) != "sk-old" || up != nil {
		t.Fatalf("upgraded blob: %q %v %v", pt, up, err)
	}
	// The old blob does not open for another user either.
	if _, _, err := e.kd.Unwrap(e.ctx, "u2", keyd.PurposeHubKey, "sec1", v1); !errors.Is(err, connectors.ErrBadBlob) {
		t.Fatalf("v1 moved to another user: %v", err)
	}
}

func TestRotateKeepsOldBlobsReadable(t *testing.T) {
	e := newEnv(t)
	old, _ := e.kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "s1", []byte("one"), nil)
	ver, err := e.kd.Rotate(e.ctx, "u1")
	if err != nil || ver != 2 {
		t.Fatalf("rotate: %d %v", ver, err)
	}
	fresh, _ := e.kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "s2", []byte("two"), nil)
	if fresh[4] != 2 { // dek_ver is the last byte of the u32 after the version byte
		t.Fatalf("new blob under ver %d", fresh[4])
	}
	pt, up, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "s1", old)
	if err != nil || string(pt) != "one" || up == nil {
		t.Fatalf("old blob after rotate: %q upgrade=%v %v", pt, up != nil, err)
	}
	if pt, _, err := e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "s2", fresh); err != nil || string(pt) != "two" {
		t.Fatalf("new blob: %q %v", pt, err)
	}
	st, _ := e.kd.Stats(e.ctx)
	if st.DEKs != 2 {
		t.Fatalf("deks = %d", st.DEKs)
	}
}

// ---- zero-knowledge (private) mode and leases ----

func TestPrivateModeLeaseExpiryAndRenew(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	dek := bytes.Repeat([]byte{7}, 32)
	if _, err := e.kd.ZKEnable(e.ctx, "u1", id, bytes.Repeat([]byte{1}, 5), time.Minute); err == nil {
		t.Fatal("short key accepted")
	}
	exp, err := e.kd.ZKEnable(e.ctx, "u1", id, dek, time.Hour) // ttl capped at 15 min
	if err != nil {
		t.Fatal(err)
	}
	if exp.Sub(e.cl.now()) > 15*time.Minute {
		t.Fatalf("lease longer than 15 min: %v", exp.Sub(e.cl.now()))
	}
	rec, _ := e.mem.GetConnector(e.ctx, "u1", id)
	if rec.Blob[0] != keyd.BlobZK || bytes.Contains(rec.Blob, []byte(secretRT)) {
		t.Fatalf("not a zk blob: %x", rec.Blob[:2])
	}
	list, _ := e.hub.List(e.ctx, "u1")
	if !list[0].Private {
		t.Fatal("List does not report private")
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatalf("unlocked: %v", err)
	}
	// Lock now: no lease, no token (a scheduled job reports "locked").
	e.hub.ForgetTokens("u1", id)
	if err := e.kd.LeaseDrop(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); !errors.Is(err, connectors.ErrLocked) {
		t.Fatalf("locked connector: %v", err)
	}
	if _, err := e.kd.LeasePut(e.ctx, "u1", id, bytes.Repeat([]byte{9}, 32), 5*time.Minute, "browser"); !errors.Is(err, connectors.ErrBadBlob) {
		t.Fatalf("wrong key accepted: %v", err)
	}
	if _, err := e.kd.LeasePut(e.ctx, "u1", id, dek, 5*time.Minute, "node:node-a"); err != nil {
		t.Fatal(err)
	}
	if on, _, _ := e.kd.LeaseStatus(e.ctx, "u1", id); !on {
		t.Fatal("lease not active")
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	// Expiry: after the ttl, RAM forgets the key.
	e.cl.add(6 * time.Minute)
	if on, _, _ := e.kd.LeaseStatus(e.ctx, "u1", id); on {
		t.Fatal("lease survived its ttl")
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); !errors.Is(err, connectors.ErrLocked) {
		t.Fatalf("expired lease: %v", err)
	}
	// Renewal keeps a long-running unlock alive, and a refresh under the lease
	// keeps the blob private.
	for i := 0; i < 5; i++ {
		if _, err := e.kd.LeasePut(e.ctx, "u1", id, dek, 15*time.Minute, "browser"); err != nil {
			t.Fatal(err)
		}
		e.cl.add(14 * time.Minute)
	}
	if _, err := e.kd.LeasePut(e.ctx, "u1", id, dek, 15*time.Minute, "browser"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatalf("refresh under lease: %v", err)
	}
	if e.fg.refreshCount() == 0 {
		t.Fatal("expected a refresh during the long unlock")
	}
	rec, _ = e.mem.GetConnector(e.ctx, "u1", id)
	if rec.Blob[0] != keyd.BlobZK {
		t.Fatal("refresh downgraded the private connector")
	}
	// Other users cannot lease it.
	if _, err := e.kd.LeasePut(e.ctx, "u2", id, dek, time.Minute, "browser"); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatalf("cross-user lease: %v", err)
	}
	// lease.get needs the connector_zk purpose.
	err = e.raw.Call(e.ctx, keyd.OpLeaseGet, "u1", map[string]string{"connector_id": id}, nil)
	if code(err) != keyd.CodePurposeDenied {
		t.Fatalf("lease.get without purpose: %v", err)
	}
	// Disable returns it to normal custody.
	if err := e.kd.ZKDisable(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	rec, _ = e.mem.GetConnector(e.ctx, "u1", id)
	if rec.Blob[0] != keyd.BlobV2 {
		t.Fatalf("not back to v2: %x", rec.Blob[0])
	}
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	// Lease puts are audited and rate limited per connector.
	var puts int
	for _, r := range e.useLog("u1") {
		if r.Purpose == keyd.LogLeasePut {
			puts++
		}
	}
	if puts == 0 {
		t.Fatal("lease.put not audited")
	}
}

func TestLeasePutRateLimit(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	dek := bytes.Repeat([]byte{7}, 32)
	if _, err := e.kd.ZKEnable(e.ctx, "u1", id, dek, time.Minute); err != nil {
		t.Fatal(err)
	}
	limited := false
	for i := 0; i < 12; i++ {
		if _, err := e.kd.LeasePut(e.ctx, "u1", id, dek, time.Minute, "x"); err != nil && strings.Contains(err.Error(), "too many") {
			limited = true
		}
	}
	if !limited {
		t.Fatal("lease.put not rate limited")
	}
}

// ---- master key resolution ----

func TestResolveMaster(t *testing.T) {
	dir := t.TempDir()
	tokenSecret := "token-secret-token-secret-token-secret-"
	// Only SYNUS_TOKEN_SECRET: file key + M1 derived exactly like the old hub.
	m, err := keyd.ResolveMaster(dir, keyd.MasterEnv{TokenSecret: tokenSecret})
	if err != nil || m.Mode != "file" || len(m.M1) != 32 || len(m.IKM) != 32 {
		t.Fatalf("token only: %+v %v", m, err)
	}
	wantM1, _ := keyd.LegacyMaster(keyd.MasterEnv{TokenSecret: tokenSecret})
	if !bytes.Equal(m.M1, wantM1) || bytes.Equal(m.IKM, m.M1) {
		t.Fatal("M1 must be the token-derived legacy key and differ from the file key")
	}
	if fi, err := os.Stat(filepath.Join(dir, "keyd", "master.key")); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("master.key: %v %v", fi, err)
	}
	// Restart keeps the same file key.
	m2, err := keyd.ResolveMaster(dir, keyd.MasterEnv{TokenSecret: tokenSecret})
	if err != nil || !bytes.Equal(m.IKM, m2.IKM) {
		t.Fatalf("master.key changed across restarts: %v", err)
	}
	// SYNUS_MASTER_KEY set: M1 is that key; IKM mixes in the file.
	env := "master-key-master-key-master-key!"
	m3, err := keyd.ResolveMaster(dir, keyd.MasterEnv{MasterKey: env, TokenSecret: tokenSecret})
	if err != nil || m3.Mode != "env+file" || !bytes.Equal(m3.M1, []byte(env)) || len(m3.IKM) != len(env)+32 {
		t.Fatalf("env: %+v %v", m3, err)
	}
	// Shared database (replicas): every replica must derive the same key.
	m4, err := keyd.ResolveMaster(t.TempDir(), keyd.MasterEnv{MasterKey: env, Shared: true})
	if err != nil || m4.Mode != "env" || !bytes.Equal(m4.IKM, []byte(env)) {
		t.Fatalf("shared env: %+v %v", m4, err)
	}
	// Shared mode without SYNUS_MASTER_KEY must NOT fall back to the token
	// secret (the hub holds it): refused.
	if _, err := keyd.ResolveMaster(t.TempDir(), keyd.MasterEnv{TokenSecret: tokenSecret, Shared: true}); err == nil ||
		!strings.Contains(err.Error(), "SYNUS_MASTER_KEY") {
		t.Fatalf("shared without master key accepted: %v", err)
	}
	// Short explicit key is refused; nothing at all is refused.
	if _, err := keyd.ResolveMaster(t.TempDir(), keyd.MasterEnv{MasterKey: "short"}); err == nil {
		t.Fatal("short master key accepted")
	}
	if _, err := keyd.ResolveMaster(t.TempDir(), keyd.MasterEnv{Shared: true}); err == nil {
		t.Fatal("no key material accepted")
	}
	// Read-only data dir falls back to the derived key instead of failing.
	f := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(f, nil, 0o600)
	m6, err := keyd.ResolveMaster(f, keyd.MasterEnv{TokenSecret: tokenSecret})
	if err != nil || m6.Mode != "derived" {
		t.Fatalf("unwritable dir: %+v %v", m6, err)
	}
}

// ---- transport ----

func TestTCPTransportAndAuth(t *testing.T) {
	e := newEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.srv.Serve(ctx, ln, keyd.ConnAuth{Token: "s3cret-token"}) }()
	defer func() { cancel(); <-done }()

	good, _ := keyd.Dial("tcp:" + ln.Addr().String() + "#s3cret-token")
	defer good.Close()
	kd := keyd.NewCustody(good)
	pi, err := kd.Ping(e.ctx)
	if err != nil || pi.Isolation != "same_uid" || !pi.M1 {
		t.Fatalf("ping: %+v %v", pi, err)
	}
	blob, err := kd.Wrap(e.ctx, "u1", keyd.PurposeHubKey, "s1", []byte("k"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if pt, _, err := kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "s1", blob); err != nil || string(pt) != "k" {
		t.Fatalf("unwrap over socket: %q %v", pt, err)
	}
	// Concurrent calls over the pool.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := kd.Ping(e.ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// Wrong token: rejected.
	bad, _ := keyd.Dial("tcp:" + ln.Addr().String() + "#nope")
	bad.Attempts = 1
	defer bad.Close()
	if _, err := keyd.NewCustody(bad).Ping(e.ctx); code(err) != keyd.CodeAuthFailed {
		t.Fatalf("wrong token: %v", err)
	}
	// No token at all: the first non-auth frame is refused.
	anon, _ := keyd.Dial("tcp:" + ln.Addr().String())
	anon.Attempts = 1
	defer anon.Close()
	if _, err := keyd.NewCustody(anon).Ping(e.ctx); err == nil {
		t.Fatal("unauthenticated ping accepted")
	}
}

func TestKeydDownFailsConnectorCallsClearly(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close() // nothing listens here
	dead, _ := keyd.Dial("tcp:" + addr + "#x")
	dead.Attempts, dead.Backoff = 2, time.Millisecond
	hub, err := connectors.NewWithCustody(e.mem, keyd.NewCustody(dead), e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = hub.AccessToken(e.ctx, "u1", id)
	if !errors.Is(err, connectors.ErrKeyUnavailable) {
		t.Fatalf("err = %v, want ErrKeyUnavailable", err)
	}
	// The rest of the hub keeps working: listing needs no keys.
	if list, err := hub.List(e.ctx, "u1"); err != nil || len(list) != 1 {
		t.Fatalf("list while keyd is down: %v %v", list, err)
	}
}

// ---- no secrets in logs ----

func TestSecretsAbsentFromLogs(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	e.fg.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		fmt.Fprint(w, `{"error":"boom","refresh_token":"rt-SECRET-leak"}`)
	})
	e.cl.add(2 * time.Hour)
	_, _ = e.hub.AccessToken(e.ctx, "u1", id)
	_, _, _ = e.kd.Unwrap(e.ctx, "u1", keyd.PurposeHubKey, "x", []byte("garbage-blob-garbage-blob-garbage"))
	e.srv.Flush()
	for _, s := range []string{"rt-SECRET", "at-1", string(testM1), string(testIKM), "csecret"} {
		if strings.Contains(buf.String(), s) {
			t.Fatalf("log contains %q:\n%s", s, buf.String())
		}
	}
}

// ---- narrow store ----

func TestNarrowStoreRefusesEverythingButBlobAndStatus(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	ns := keyd.NarrowStore(e.db)
	if err := ns.DeleteConnector(e.ctx, "u1", id); err == nil {
		t.Fatal("delete allowed")
	}
	if err := ns.PutConnector(e.ctx, connectors.Record{}); err == nil {
		t.Fatal("put allowed")
	}
	rec, _ := ns.GetConnector(e.ctx, "u1", id)
	prev := rec.Blob
	hacked := rec
	hacked.Label, hacked.Scopes, hacked.Account, hacked.Status = "pwned", []string{"drive"}, "evil@example.com", connectors.StatusError
	hacked.Blob = append([]byte{rec.Blob[0]}, rec.Blob[1:]...)
	if err := ns.UpdateConnector(e.ctx, hacked, prev); err != nil {
		t.Fatal(err)
	}
	got, _ := e.mem.GetConnector(e.ctx, "u1", id)
	if got.Label == "pwned" || got.Account != "alice@example.com" || len(got.Scopes) == 1 && got.Scopes[0] == "drive" {
		t.Fatalf("metadata changed through the narrow store: %+v", got.Connector)
	}
	if got.Status != connectors.StatusError {
		t.Fatalf("status not updatable: %s", got.Status)
	}
}

func TestPingStatsAndIsolationReport(t *testing.T) {
	e := newEnv(t)
	st, err := e.kd.Stats(e.ctx)
	if err != nil || st.Isolation != "same_uid" || st.KEKMode != "file" {
		t.Fatalf("stats: %+v %v", st, err)
	}
}

// ---- leases across replicas ----

// second starts another keyd replica sharing e's database and clock.
func (e *env) second() (*keyd.Server, *keyd.Custody) {
	srv, err := keyd.NewServer(keyd.Options{
		Master: keyd.Master{IKM: append([]byte(nil), testIKM...), M1: append([]byte(nil), testM1...), Mode: "file"},
		DB:     e.db, Now: e.cl.now, Isolation: "same_uid", Version: "test",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(srv.Close)
	return srv, keyd.NewCustody(keyd.LocalCaller{S: srv})
}

func TestLeaseAcrossReplicas(t *testing.T) {
	e := newEnv(t)
	id := connect(t, e.hub, "u1")
	dek := bytes.Repeat([]byte{7}, 32)
	if _, err := e.kd.ZKEnable(e.ctx, "u1", id, dek, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	_, kdB := e.second()
	// Replica B sees the lease granted on A (status, expiry) ...
	on, exp, err := kdB.LeaseStatus(e.ctx, "u1", id)
	if err != nil || !on {
		t.Fatalf("lease not visible on replica B: %v %v", on, err)
	}
	if want := e.cl.now().Add(10 * time.Minute); exp.Sub(want) > time.Second || want.Sub(exp) > time.Second {
		t.Fatalf("expiry differs: %v vs %v", exp, want)
	}
	// ... but never holds the key: the record carries metadata only.
	if err := kdB.C.Call(e.ctx, keyd.OpLeaseGet, "u1", map[string]string{"connector_id": id, "purpose": keyd.PurposeConnectorZK}, nil); err == nil {
		t.Fatal("replica without the key returned a lease")
	}
	// Re-unlock on B makes the key available there too.
	if _, err := kdB.LeasePut(e.ctx, "u1", id, dek, 5*time.Minute, "browser"); err != nil {
		t.Fatal(err)
	}
	if err := kdB.C.Call(e.ctx, keyd.OpLeaseGet, "u1", map[string]string{"connector_id": id, "purpose": keyd.PurposeConnectorZK}, nil); err != nil {
		t.Fatalf("lease.get on B after re-unlock: %v", err)
	}
	// Dropping on B locks A as well.
	if err := kdB.LeaseDrop(e.ctx, "u1", id); err != nil {
		t.Fatal(err)
	}
	if on, _, _ := e.kd.LeaseStatus(e.ctx, "u1", id); on {
		t.Fatal("lease still active on A after drop on B")
	}
	e.hub.ForgetTokens("u1", id)
	if _, err := e.hub.AccessToken(e.ctx, "u1", id); !errors.Is(err, connectors.ErrLocked) {
		t.Fatalf("A still unlocked after drop on B: %v", err)
	}
	// Expiry is shared: grant on A, let it lapse, both agree.
	if _, err := e.kd.LeasePut(e.ctx, "u1", id, dek, time.Minute, "browser"); err != nil {
		t.Fatal(err)
	}
	e.cl.add(2 * time.Minute)
	if on, _, _ := kdB.LeaseStatus(e.ctx, "u1", id); on {
		t.Fatal("expired lease active on B")
	}
	if on, _, _ := e.kd.LeaseStatus(e.ctx, "u1", id); on {
		t.Fatal("expired lease active on A")
	}
}
