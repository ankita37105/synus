package httpapi

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/pvault"
	"github.com/synus/hub/internal/store"
)

const pvPassword = "correct-horse"

type capMail struct {
	mu   sync.Mutex
	sent []struct{ to, subject, body string }
}

func (m *capMail) Enabled() bool { return true }
func (m *capMail) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, struct{ to, subject, body string }{to, subject, body})
	return nil
}
func (m *capMail) count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.sent) }

var otp6 = regexp.MustCompile(`\b\d{6}\b`)

func (m *capMail) lastCode(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("no email was sent")
	}
	c := otp6.FindString(m.sent[len(m.sent)-1].subject)
	if c == "" {
		t.Fatalf("no code in %q", m.sent[len(m.sent)-1].subject)
	}
	return c
}

type pvH struct {
	t    *testing.T
	h    http.Handler
	cs   contracts.Store
	pv   contracts.PVaultStore
	mail *capMail
	// the vault owner's device and signing keys
	dev      *ecdsa.PrivateKey
	devID    string
	signPub  ed25519.PublicKey
	signPriv ed25519.PrivateKey
	inbox    []byte
	email    string
	uid      string
}

func newPVH(t *testing.T, withMailer bool) *pvH { return newPVHKey(t, withMailer, nil) }

// newPVHKey is newPVH with a master key for the hub key wrap (nil: none configured).
func newPVHKey(t *testing.T, withMailer bool, masterKey []byte) *pvH {
	t.Helper()
	cs, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	pv, err := cs.(contracts.PVaultProvider).PVault(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p := &pvH{t: t, cs: cs, pv: pv, mail: &capMail{}, email: "owner@example.com"}
	deps := Deps{Store: cs, TokenSecret: []byte("0123456789abcdef0123456789abcdef"), PVaultMasterKey: masterKey}
	if withMailer {
		deps.Mailer = p.mail
	}
	p.h = New(deps)
	p.dev, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p.devID = pvault.RandomID()
	p.signPub, p.signPriv, _ = ed25519.GenerateKey(rand.Reader)
	p.inbox = make([]byte, 32)
	rand.Read(p.inbox)
	rec := p.do("", "POST", "/api/register", map[string]any{"email": p.email, "password": pvPassword, "name": "N"}, false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	p.uid = decodeMap(t, rec)["user"].(map[string]any)["id"].(string)
	return p
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("bad json (%d) %q: %v", rec.Code, rec.Body.String(), err)
	}
	return m
}

// do issues a request. cookie is a session token ("" = none); browser adds the
// CSRF header and a same-origin Origin like the web panel does.
func (p *pvH) do(cookie, method, path string, body any, browser bool, hdr ...string) *httptest.ResponseRecorder {
	p.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			p.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: cookie})
	}
	if browser {
		req.Header.Set("X-Synus-CSRF", "1")
		req.Header.Set("Origin", "http://example.com")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	return rec
}

// session logs in and returns a fresh session token (a new "browser").
func (p *pvH) session() string {
	p.t.Helper()
	rec := p.do("", "POST", "/api/login", map[string]any{"email": p.email, "password": pvPassword}, false)
	if rec.Code != http.StatusOK {
		p.t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	return decodeMap(p.t, rec)["token"].(string)
}

// call is a browser request with the given session.
func (p *pvH) call(tok, method, path string, body any) *httptest.ResponseRecorder {
	p.t.Helper()
	return p.do(tok, method, path, body, true)
}

func (p *pvH) want(rec *httptest.ResponseRecorder, status int, code string) map[string]any {
	p.t.Helper()
	if rec.Code != status {
		p.t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	m := map[string]any{}
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
	}
	if code != "" {
		e, _ := m["error"].(map[string]any)
		if e == nil || e["code"] != code {
			p.t.Fatalf("error code %v, want %s (%s)", m["error"], code, rec.Body)
		}
	}
	return m
}

// ---- client-side crypto stand-ins ----

func spki(pub *ecdsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	return pvault.B64.EncodeToString(der)
}

func pvSignRaw(k *ecdsa.PrivateKey, msg string) string {
	h := sha256.Sum256([]byte(msg))
	r, s, _ := ecdsa.Sign(rand.Reader, k, h[:])
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	s.FillBytes(raw[32:])
	return pvault.B64.EncodeToString(raw)
}

// blob is a real pv1 blob of plaintext, as the browser produces it.
func blob(plaintext string) string {
	key := make([]byte, 32)
	rand.Read(key)
	a, _ := chacha20poly1305.NewX(key)
	nonce := make([]byte, 24)
	rand.Read(nonce)
	raw := append(append([]byte{1}, nonce...), a.Seal(nil, nonce, []byte(plaintext), []byte("aad"))...)
	return pvault.B64.EncodeToString(raw)
}

func wrappedIK() string {
	b := make([]byte, 73)
	rand.Read(b)
	b[0] = 1
	return pvault.B64.EncodeToString(b)
}

func (p *pvH) setupBody() map[string]any {
	salt := make([]byte, 16)
	rand.Read(salt)
	wrapped := make([]byte, 73)
	rand.Read(wrapped)
	wrapped[0] = 1
	return map[string]any{
		"sign_pub":  pvault.B64.EncodeToString(p.signPub),
		"inbox_pub": pvault.B64.EncodeToString(p.inbox),
		"strict":    false,
		"device":    map[string]any{"id": p.devID, "name": "Chrome on Windows", "pub_spki": spki(&p.dev.PublicKey)},
		"keywrap": map[string]any{
			"id": pvault.RandomID(), "kind": "passphrase",
			"params":      map[string]any{"alg": "argon2id13", "opslimit": 3, "memlimit": 268435456, "salt": pvault.B64.EncodeToString(salt)},
			"wrapped_uvk": pvault.B64.EncodeToString(wrapped),
		},
	}
}

// setup creates the vault from a fresh session (which ends up open) and returns the token.
func (p *pvH) setup() string {
	p.t.Helper()
	tok := p.session()
	m := p.want(p.call(tok, "POST", "/api/pvault/setup", p.setupBody()), http.StatusCreated, "")
	if m["device_id"] != p.devID {
		p.t.Fatalf("setup response %v", m)
	}
	return tok
}

// handshake runs begin+complete with the owner's device and returns the complete response.
func (p *pvH) handshake(tok string) *httptest.ResponseRecorder {
	p.t.Helper()
	b := p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	ch := b["challenge"].(string)
	return p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{
		"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(p.dev, ch),
	})
}

func (p *pvH) open() string {
	p.t.Helper()
	tok := p.session()
	p.want(p.handshake(tok), http.StatusOK, "")
	return tok
}

func (p *pvH) state(tok string) map[string]any {
	p.t.Helper()
	return p.want(p.call(tok, "GET", "/api/pvault/state", nil), http.StatusOK, "")
}

// ---- tests ----

func TestPVaultSetupAndState(t *testing.T) {
	p := newPVH(t, false)
	tok := p.session()
	st := p.state(tok)
	if st["initialized"] != false || st["lock_state"] != "ok" || st["idle_lock_s"].(float64) != 0 || st["mailer"] != false {
		t.Fatalf("pre-setup state %v", st)
	}
	p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusNotFound, "not_initialized")

	p.want(p.call(tok, "POST", "/api/pvault/setup", p.setupBody()), http.StatusCreated, "")
	st = p.state(tok)
	if st["initialized"] != true || st["devices"].(float64) != 1 || st["keywraps"].(float64) != 1 ||
		st["sign_pub"] != pvault.B64.EncodeToString(p.signPub) || st["open_until"] == nil || st["strict"] != false {
		t.Fatalf("state %v", st)
	}
	// Setup opened this session: items are readable without a handshake.
	p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	// Second setup is refused.
	p.want(p.call(tok, "POST", "/api/pvault/setup", p.setupBody()), http.StatusConflict, "already_initialized")
	// Owner decision: any signed-in session is open, with no handshake and no window.
	tok2 := p.session()
	p.want(p.call(tok2, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	if st := p.state(tok2); st["open_until"] == nil || st["initialized"] != true || st["lock_state"] != "ok" || st["idle_lock_s"].(float64) != 0 {
		t.Fatalf("other session state %v", st)
	}
}

func TestPVaultSetupValidation(t *testing.T) {
	p := newPVH(t, false)
	tok := p.session()
	mut := func(f func(m map[string]any)) map[string]any { b := p.setupBody(); f(b); return b }
	bad := map[string]map[string]any{
		"short sign_pub":  mut(func(m map[string]any) { m["sign_pub"] = "AAAA" }),
		"padded inbox":    mut(func(m map[string]any) { m["inbox_pub"] = pvault.B64.EncodeToString(p.inbox) + "=" }),
		"strict at setup": mut(func(m map[string]any) { m["strict"] = true }),
		"bad device id":   mut(func(m map[string]any) { m["device"].(map[string]any)["id"] = "short" }),
		"bad spki":        mut(func(m map[string]any) { m["device"].(map[string]any)["pub_spki"] = "AAAA" }),
		"node first wrap": mut(func(m map[string]any) { m["keywrap"].(map[string]any)["kind"] = "node" }),
		"weak argon": mut(func(m map[string]any) {
			m["keywrap"].(map[string]any)["params"].(map[string]any)["memlimit"] = 1 << 20
		}),
		"short wrap": mut(func(m map[string]any) { m["keywrap"].(map[string]any)["wrapped_uvk"] = "AAAA" }),
	}
	for name, body := range bad {
		rec := p.call(tok, "POST", "/api/pvault/setup", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d %s", name, rec.Code, rec.Body)
		}
	}
	// An RSA/ed25519 key is not a P-256 device key.
	edpub, _, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(edpub)
	b := p.setupBody()
	b["device"].(map[string]any)["pub_spki"] = pvault.B64.EncodeToString(der)
	if rec := p.call(tok, "POST", "/api/pvault/setup", b); rec.Code != http.StatusBadRequest {
		t.Errorf("ed25519 device key accepted: %d", rec.Code)
	}
	p.want(p.call(tok, "POST", "/api/pvault/setup", p.setupBody()), http.StatusCreated, "")
}

func TestPVaultRefusesBearerTokensAndEnforcesCSRF(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setup()
	// A script with a bearer token cannot drive the vault, even a read.
	rec := p.do("", "GET", "/api/pvault/state", nil, false, "Authorization", "Bearer "+tok)
	p.want(rec, http.StatusForbidden, "cookie_required")
	rec = p.do("", "GET", "/api/pvault/items", nil, false, "Authorization", "Bearer "+tok)
	p.want(rec, http.StatusForbidden, "cookie_required")
	// Cookie-authenticated mutations need the CSRF header and a same-origin Origin.
	p.want(p.do(tok, "POST", "/api/pvault/lock", nil, false), http.StatusForbidden, "csrf_rejected")
	p.want(p.do(tok, "POST", "/api/pvault/lock", nil, true, "Origin", "https://evil.example"), http.StatusForbidden, "csrf_rejected")
	p.want(p.do(tok, "POST", "/api/pvault/lock", nil, true, "Sec-Fetch-Site", "cross-site"), http.StatusForbidden, "csrf_rejected")
	// No session at all.
	p.want(p.do("", "GET", "/api/pvault/state", nil, true), http.StatusUnauthorized, "")
	// Every route is behind the same gate.
	for _, r := range []struct{ m, path string }{
		{"GET", "/api/pvault/keywraps"}, {"GET", "/api/pvault/devices"}, {"GET", "/api/pvault/node-keys"},
		{"GET", "/api/pvault/roster"}, {"GET", "/api/pvault/inbox"}, {"GET", "/api/pvault/node-grants"},
		{"POST", "/api/pvault/handshake/begin"}, {"POST", "/api/pvault/reverify/send"}, {"GET", "/api/pvault/recovery/status"},
	} {
		rec := p.do("", r.m, r.path, map[string]any{}, true, "Authorization", "Bearer "+tok)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with a bearer: %d", r.m, r.path, rec.Code)
		}
	}
}

func TestPVaultHandshakeStillWorksAndLockClosesNothing(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	// begin: documented shape, bound to this origin and session.
	b := p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	if b["strict"] != false || b["passkey_request"] != nil || len(b["handshake_id"].(string)) != 22 {
		t.Fatalf("begin %v", b)
	}
	var ch map[string]any
	if err := json.Unmarshal([]byte(b["challenge"].(string)), &ch); err != nil {
		t.Fatal(err)
	}
	if ch["origin"] != "http://example.com" || ch["user_id"] != p.uid || ch["v"].(float64) != 1 || ch["device_id"] != p.devID {
		t.Fatalf("challenge %v", ch)
	}
	canon, _ := pvault.CanonicalizeJSON([]byte(b["challenge"].(string)))
	if string(canon) != b["challenge"].(string) {
		t.Fatal("challenge is not canonical JSON")
	}
	sig := pvSignRaw(p.dev, b["challenge"].(string))
	body := map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": sig}
	first := p.want(p.call(tok, "POST", "/api/pvault/handshake/complete", body), http.StatusOK, "")
	if first["lock_state"] != "ok" || first["device_id"] != p.devID || first["open_until"].(float64) == 0 {
		t.Fatalf("complete %v", first)
	}
	// Double tap: the identical request within the grace window is idempotent.
	again := p.want(p.call(tok, "POST", "/api/pvault/handshake/complete", body), http.StatusOK, "")
	if again["open_until"] != first["open_until"] {
		t.Fatalf("retry opened a new window: %v vs %v", again, first)
	}
	p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	if st := p.state(tok); st["open_until"] == nil || st["lock_state"] != "ok" {
		t.Fatalf("state %v", st)
	}
	devs := p.want(p.call(tok, "GET", "/api/pvault/devices", nil), http.StatusOK, "")
	if devs["current_device_id"] != p.devID {
		t.Fatalf("devices %v", devs)
	}
	// The old lock endpoint is harmless: a signed-in session stays open.
	other := p.open()
	p.want(p.call(tok, "POST", "/api/pvault/lock", nil), http.StatusOK, "")
	p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	p.want(p.call(other, "GET", "/api/pvault/items", nil), http.StatusOK, "")
}

// lockedOut forges a signature and asserts the full lockout fallout; it returns
// a fresh logged-in session (the old ones are dead).
func (p *pvH) lockedOut(tok string, forge func(begin map[string]any) map[string]any) string {
	p.t.Helper()
	b := p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	rec := p.call(tok, "POST", "/api/pvault/handshake/complete", forge(b))
	p.want(rec, http.StatusLocked, "vault_locked")
	// Every session of the user was revoked.
	p.want(p.call(tok, "GET", "/api/pvault/state", nil), http.StatusUnauthorized, "")
	fresh := p.session()
	// The failure is still recorded and alerted, but it no longer gates anything:
	// the stored lock is not reported and a signed-in session stays open.
	if got := p.dbLock(); got != "reverify" {
		p.t.Fatalf("stored lock_state after lockout = %q", got)
	}
	st := p.state(fresh)
	if st["lock_state"] != "ok" || st["open_until"] == nil {
		p.t.Fatalf("state after lockout %v", st)
	}
	for _, r := range []struct{ m, path string }{
		{"GET", "/api/pvault/items"}, {"GET", "/api/pvault/devices"}, {"GET", "/api/pvault/node-keys"},
		{"GET", "/api/pvault/roster"}, {"GET", "/api/pvault/inbox"}, {"GET", "/api/pvault/node-grants"},
	} {
		rec := p.call(fresh, r.m, r.path, nil)
		if rec.Code != http.StatusOK && rec.Code != http.StatusNotFound { // roster: 404 "no roster yet" is fine
			p.t.Errorf("%s %s after a hard failure: %d %s", r.m, r.path, rec.Code, rec.Body)
		}
	}
	return fresh
}

func TestPVaultForgedSignatureLocksEverything(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	// Make sure the alert email goes out: verify an address first.
	tok := p.verifyEmail()
	p.want(p.handshake(tok), http.StatusOK, "")
	before := p.mail.count()
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other2 := p.session() // a second browser, also revoked
	fresh := p.lockedOut(tok, func(b map[string]any) map[string]any {
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(other, b["challenge"].(string))}
	})
	p.want(p.call(other2, "GET", "/api/pvault/state", nil), http.StatusUnauthorized, "")
	_ = fresh
	waitFor(t, func() bool { return p.mail.count() > before })
	m := p.mail.sent[len(p.mail.sent)-1]
	if m.to != "owner@example.com" || !strings.Contains(m.subject, "locked") {
		t.Fatalf("alert mail %+v", m)
	}
	// The reason is recorded.
	st, _ := p.pv.PVGetState(context.Background(), p.uid)
	if st.LockReason != pvault.ReasonBadSignature {
		t.Fatalf("lock reason %q", st.LockReason)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		sleepMs(10)
	}
	t.Fatal("timed out")
}

func TestPVaultReplayedHandshakeLocks(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	b := p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	ch := b["challenge"].(string)
	p.want(p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(p.dev, ch)}), http.StatusOK, "")
	// A second, differently-signed completion of the same challenge is a replay.
	p.lockedOutAfter(tok, func() *httptest.ResponseRecorder {
		return p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(p.dev, ch)})
	})
}

func (p *pvH) lockedOutAfter(tok string, f func() *httptest.ResponseRecorder) {
	p.t.Helper()
	p.want(f(), http.StatusLocked, "vault_locked")
	p.want(p.call(tok, "GET", "/api/pvault/state", nil), http.StatusUnauthorized, "")
	if got := p.dbLock(); got != "reverify" {
		p.t.Fatalf("stored lock_state %q", got)
	}
}

// dbLock is the stored lock state (the API no longer reports or enforces it).
func (p *pvH) dbLock() string {
	p.t.Helper()
	s, err := p.pv.PVGetState(context.Background(), p.uid)
	if err != nil {
		p.t.Fatal(err)
	}
	return s.LockState
}

func TestPVaultWrongSessionLocks(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	a, b := p.session(), p.session()
	begin := p.want(p.call(a, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	sig := pvSignRaw(p.dev, begin["challenge"].(string))
	// Session B (e.g. a stolen cookie) presents A's challenge with a valid signature.
	rec := p.call(b, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": begin["handshake_id"], "device_id": p.devID, "sig": sig})
	p.want(rec, http.StatusLocked, "vault_locked")
	p.want(p.call(a, "GET", "/api/pvault/state", nil), http.StatusUnauthorized, "")
	if got := p.dbLock(); got != "reverify" {
		t.Fatalf("stored lock_state %q", got)
	}
	if s, _ := p.pv.PVGetState(context.Background(), p.uid); s.LockReason != pvault.ReasonSessionMismatch {
		t.Fatalf("reason %q", s.LockReason)
	}
}

func TestPVaultWrongDeviceLocks(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	p.lockedOut(tok, func(b map[string]any) map[string]any {
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": pvault.RandomID(), "sig": pvSignRaw(p.dev, b["challenge"].(string))}
	})
	if s, _ := p.pv.PVGetState(context.Background(), p.uid); s.LockReason != pvault.ReasonDeviceMismatch {
		t.Fatalf("reason %q", s.LockReason)
	}
}

func TestPVaultWrongOriginLocks(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	b := p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	// Same-origin check passes in s.auth (Origin == Host), but the challenge was minted for another origin
	// when SYNUS_PUBLIC_URL pins one; simulate by completing from a different (still matching-host) origin scheme.
	rec := p.do(tok, "POST", "/api/pvault/handshake/complete",
		map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(p.dev, b["challenge"].(string))},
		true, "Origin", "https://example.com")
	// https://example.com has the same Host, so CSRF passes; the challenge says http://example.com.
	p.want(rec, http.StatusLocked, "vault_locked")
	if s, _ := p.pv.PVGetState(context.Background(), p.uid); s.LockReason != pvault.ReasonOriginMismatch {
		t.Fatalf("reason %q", s.LockReason)
	}
}

func TestPVaultSoftFailuresDoNotLock(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	// Unknown handshake id: 404, vault stays usable.
	rec := p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": pvault.RandomID(), "device_id": p.devID, "sig": "AAAA"})
	p.want(rec, http.StatusNotFound, "handshake_unknown")
	// Malformed id: also soft.
	p.want(p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": "x", "device_id": p.devID, "sig": "AAAA"}), http.StatusNotFound, "handshake_unknown")
	// Expired: create a stale row directly (the real clock cannot be moved here).
	hid := pvault.RandomID()
	sid := sessionIDOf(t, p, tok)
	_ = p.pv.PVCreateHandshake(context.Background(), contracts.PVHandshake{ID: hid, UserID: p.uid, SessionID: sid, DeviceID: p.devID, Challenge: "{}", Origin: "http://example.com", CreatedAt: 1, ExpiresAt: 31})
	p.want(p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": hid, "device_id": p.devID, "sig": "AAAA"}), http.StatusGone, "handshake_expired")
	// Enrolling a new browser is not a handshake.
	p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": nil, "mode": "enroll"}), http.StatusUnprocessableEntity, "use_enroll_flow")
	// Unknown device on begin.
	p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": pvault.RandomID()}), http.StatusNotFound, "device_unknown")
	// The session is still valid and the vault is not locked.
	if st := p.state(tok); st["lock_state"] != "ok" {
		t.Fatalf("state %v", st)
	}
	p.want(p.handshake(tok), http.StatusOK, "")
}

func sessionIDOf(t *testing.T, p *pvH, tok string) string {
	t.Helper()
	_, _, sid, err := newTokenSigner([]byte("0123456789abcdef0123456789abcdef")).verifySession(tok)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestPVaultUnknownHandshakeFailuresAreRateLimited(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	var limited bool
	for i := 0; i < 14; i++ {
		rec := p.call(tok, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": pvault.RandomID(), "device_id": p.devID, "sig": "AAAA"})
		if rec.Code == http.StatusTooManyRequests {
			limited = true
			if rec.Header().Get("Retry-After") == "" {
				t.Error("429 without Retry-After")
			}
			break
		}
	}
	if !limited {
		t.Fatal("unknown handshake ids were never limited")
	}
}

func TestPVaultHandshakeBeginIsRateLimited(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	var n int
	for i := 0; i < 40; i++ {
		rec := p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID})
		if rec.Code == http.StatusTooManyRequests {
			break
		}
		n++
	}
	if n != 30 {
		t.Fatalf("allowed %d begins per minute, want 30", n)
	}
}
