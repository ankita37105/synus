package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/synus/hub/internal/pvault"
)

var hubMaster = []byte("0123456789abcdef0123456789abcdef-hub")

// withUVK gives the harness a vault whose signing key derives from a real UVK, like the browser's.
func (p *pvH) withUVK() []byte {
	p.t.Helper()
	uvk := make([]byte, 32)
	rand.Read(uvk)
	seed, err := hkdf.Key(sha256.New, uvk, nil, "pv-sign-v1", 32)
	if err != nil {
		p.t.Fatal(err)
	}
	p.signPriv = ed25519.NewKeyFromSeed(seed)
	p.signPub = p.signPriv.Public().(ed25519.PublicKey)
	return uvk
}

func (p *pvH) putHub(tok string, uvk []byte) *httptest.ResponseRecorder {
	p.t.Helper()
	return p.call(tok, "PUT", "/api/pvault/hub-wrap", map[string]any{"uvk": pvault.B64.EncodeToString(uvk)})
}

func TestPVaultHubWrapDepositAndFetchOnAnySession(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	uvk := p.withUVK()
	a := p.setup()
	if st := p.state(a); st["hub_wrap_available"] != true || st["has_hub_wrap"] != false {
		t.Fatalf("state before deposit %v", st)
	}
	// Nothing deposited yet.
	p.want(p.call(a, "GET", "/api/pvault/hub-wrap", nil), http.StatusNotFound, "no_hub_wrap")
	p.want(p.putHub(a, uvk), http.StatusOK, "")
	st := p.state(a)
	if st["has_hub_wrap"] != true || st["keywraps"].(float64) != 1 {
		t.Fatalf("state after deposit %v (the hub wrap must not count as an unlock method)", st)
	}
	// A brand-new browser session, no handshake, no device: it gets the key.
	b := p.session()
	got := p.want(p.call(b, "GET", "/api/pvault/hub-wrap", nil), http.StatusOK, "")
	if got["uvk"] != pvault.B64.EncodeToString(uvk) {
		t.Fatalf("fetched %v", got["uvk"])
	}
	// It is never listed with the wraps a browser unwraps itself, and never stored in the clear.
	kws := p.want(p.call(b, "GET", "/api/pvault/keywraps", nil), http.StatusOK, "")["keywraps"].([]any)
	if len(kws) != 1 || kws[0].(map[string]any)["kind"] != "passphrase" {
		t.Fatalf("keywraps %v", kws)
	}
	rows, _ := p.pv.PVListKeywraps(context.Background(), p.uid)
	var hub string
	for _, r := range rows {
		if r.Kind == "hub" {
			hub = r.WrappedUVK
		}
	}
	if hub == "" || strings.Contains(hub, pvault.B64.EncodeToString(uvk)) {
		t.Fatalf("stored hub wrap %q", hub)
	}
	// The key cannot be posted through the generic wrap route.
	p.want(p.call(b, "POST", "/api/pvault/keywraps", map[string]any{"id": pvault.RandomID(), "kind": "hub", "wrapped_uvk": hub}), http.StatusBadRequest, "invalid_request")
	// A second deposit replaces, never duplicates.
	p.want(p.putHub(b, uvk), http.StatusOK, "")
	rows, _ = p.pv.PVListKeywraps(context.Background(), p.uid)
	n := 0
	for _, r := range rows {
		if r.Kind == "hub" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d hub wraps", n)
	}
}

func TestPVaultHubWrapRejectsWrongKeys(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	p.withUVK()
	tok := p.setup()
	other := make([]byte, 32)
	rand.Read(other)
	// A key that does not derive this vault's signing key cannot replace anything.
	p.want(p.putHub(tok, other), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "PUT", "/api/pvault/hub-wrap", map[string]any{"uvk": "AAAA"}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "PUT", "/api/pvault/hub-wrap", map[string]any{}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "GET", "/api/pvault/hub-wrap", nil), http.StatusNotFound, "no_hub_wrap")
}

func TestPVaultHubWrapNeedsASessionAndAVault(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	uvk := p.withUVK()
	tok := p.session()
	// No vault yet.
	p.want(p.call(tok, "GET", "/api/pvault/hub-wrap", nil), http.StatusNotFound, "not_initialized")
	p.want(p.putHub(tok, uvk), http.StatusNotFound, "not_initialized")
	p.want(p.call(tok, "POST", "/api/pvault/setup", p.setupBody()), http.StatusCreated, "")
	p.want(p.putHub(tok, uvk), http.StatusOK, "")
	// No session, or an API token instead of the cookie: refused.
	p.want(p.do("", "GET", "/api/pvault/hub-wrap", nil, true), http.StatusUnauthorized, "")
	p.want(p.do("", "PUT", "/api/pvault/hub-wrap", map[string]any{"uvk": pvault.B64.EncodeToString(uvk)}, true), http.StatusUnauthorized, "")
	p.want(p.do("", "GET", "/api/pvault/hub-wrap", nil, true, "Authorization", "Bearer "+tok), http.StatusForbidden, "cookie_required")
	// CSRF protection applies like every other vault write.
	p.want(p.do(tok, "PUT", "/api/pvault/hub-wrap", map[string]any{"uvk": pvault.B64.EncodeToString(uvk)}, false), http.StatusForbidden, "csrf_rejected")
}

func TestPVaultHubWrapIsolatedPerUser(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	uvkA := p.withUVK()
	a := p.setup()
	p.want(p.putHub(a, uvkA), http.StatusOK, "")

	// A second account on the same hub with its own vault and key.
	rec := p.do("", "POST", "/api/register", map[string]any{"email": "second@example.com", "password": pvPassword, "name": "B"}, false)
	p.want(rec, http.StatusCreated, "")
	rec = p.do("", "POST", "/api/login", map[string]any{"email": "second@example.com", "password": pvPassword}, false)
	bTok := decodeMap(t, rec)["token"].(string)
	uvkB := make([]byte, 32)
	rand.Read(uvkB)
	seed, _ := hkdf.Key(sha256.New, uvkB, nil, "pv-sign-v1", 32)
	bPub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	body := p.setupBody()
	body["sign_pub"] = pvault.B64.EncodeToString(bPub)
	body["keywrap"].(map[string]any)["id"] = pvault.RandomID()
	p.want(p.call(bTok, "POST", "/api/pvault/setup", body), http.StatusCreated, "")

	// B has nothing yet and cannot read A's key; A's key does not fit B's vault.
	p.want(p.call(bTok, "GET", "/api/pvault/hub-wrap", nil), http.StatusNotFound, "no_hub_wrap")
	p.want(p.putHub(bTok, uvkA), http.StatusBadRequest, "invalid_request")
	p.want(p.putHub(bTok, uvkB), http.StatusOK, "")

	gotA := p.want(p.call(a, "GET", "/api/pvault/hub-wrap", nil), http.StatusOK, "")["uvk"]
	gotB := p.want(p.call(bTok, "GET", "/api/pvault/hub-wrap", nil), http.StatusOK, "")["uvk"]
	if gotA != pvault.B64.EncodeToString(uvkA) || gotB != pvault.B64.EncodeToString(uvkB) || gotA == gotB {
		t.Fatalf("keys crossed: A=%v B=%v", gotA, gotB)
	}
}

func TestPVaultHubWrapWithoutMasterKeyIs503AndOldFlowStillWorks(t *testing.T) {
	p := newPVH(t, false) // no master key configured
	uvk := p.withUVK()
	tok := p.setup()
	st := p.state(tok)
	if st["hub_wrap_available"] != false || st["has_hub_wrap"] != false {
		t.Fatalf("state %v", st)
	}
	p.want(p.call(tok, "GET", "/api/pvault/hub-wrap", nil), http.StatusServiceUnavailable, "hub_wrap_unavailable")
	p.want(p.putHub(tok, uvk), http.StatusServiceUnavailable, "hub_wrap_unavailable")
	// The vault itself is open for the session regardless.
	p.want(p.call(p.session(), "GET", "/api/pvault/items", nil), http.StatusOK, "")
}

func TestPVaultHubWrapDoesNotOpenAfterMasterKeyChange(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	uvk := p.withUVK()
	tok := p.setup()
	p.want(p.putHub(tok, uvk), http.StatusOK, "")
	// Same database and sessions, different master key: the stored wrap is unreadable, so the browser falls back.
	p.h = New(Deps{Store: p.cs, TokenSecret: []byte("0123456789abcdef0123456789abcdef"), PVaultMasterKey: []byte("a-completely-different-master-key-0123")})
	p.want(p.call(tok, "GET", "/api/pvault/hub-wrap", nil), http.StatusNotFound, "no_hub_wrap")
}

// noPassBody is the no-passphrase setup: no key wrap, the raw vault key goes to the hub.
func (p *pvH) noPassBody(uvk []byte) map[string]any {
	b := p.setupBody()
	delete(b, "keywrap")
	b["hub_uvk"] = pvault.B64.EncodeToString(uvk)
	return b
}

func TestPVaultSetupWithoutPassphraseUsesHubWrap(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	uvk := p.withUVK()
	tok := p.session()
	// A key that is not this vault's, or nothing at all, is refused.
	bad := p.noPassBody(make([]byte, 32))
	p.want(p.call(tok, "POST", "/api/pvault/setup", bad), http.StatusBadRequest, "invalid_request")
	nothing := p.setupBody()
	delete(nothing, "keywrap")
	p.want(p.call(tok, "POST", "/api/pvault/setup", nothing), http.StatusBadRequest, "invalid_request")
	m := p.want(p.call(tok, "POST", "/api/pvault/setup", p.noPassBody(uvk)), http.StatusCreated, "")
	if m["keywrap_id"] == nil || m["keywrap_id"] == "" {
		t.Fatalf("%v", m)
	}
	st := p.state(tok)
	if st["initialized"] != true || st["has_hub_wrap"] != true || st["keywraps"].(float64) != 0 {
		t.Fatalf("state %v", st)
	}
	// Any other signed-in browser opens it, and the sole device can be removed (the hub wrap is a way in).
	got := p.want(p.call(p.session(), "GET", "/api/pvault/hub-wrap", nil), http.StatusOK, "")
	if got["uvk"] != pvault.B64.EncodeToString(uvk) {
		t.Fatalf("%v", got)
	}
	p.want(p.call(tok, "DELETE", "/api/pvault/devices/"+p.devID, nil), http.StatusNoContent, "")
}

func TestPVaultSetupWithoutPassphraseNeedsMasterKey(t *testing.T) {
	p := newPVH(t, false)
	uvk := p.withUVK()
	p.want(p.call(p.session(), "POST", "/api/pvault/setup", p.noPassBody(uvk)), http.StatusServiceUnavailable, "hub_wrap_unavailable")
}

func TestPVaultResetDeletesOnlyThisUsersVault(t *testing.T) {
	p := newPVHKey(t, false, hubMaster)
	p.withUVK()
	a := p.setup() // passphrase vault, the locked-out case
	for i := 0; i < 2; i++ {
		id := pvault.RandomID()
		p.want(p.call(a, "PUT", "/api/pvault/items/"+id, map[string]any{"type": "env", "version": 0, "ct": blob("x"), "wrapped_ik": wrappedIK()}), http.StatusOK, "")
	}
	// A second account with its own vault.
	p.want(p.do("", "POST", "/api/register", map[string]any{"email": "second@example.com", "password": pvPassword, "name": "B"}, false), http.StatusCreated, "")
	bTok := decodeMap(t, p.do("", "POST", "/api/login", map[string]any{"email": "second@example.com", "password": pvPassword}, false))["token"].(string)
	uvkB := make([]byte, 32)
	rand.Read(uvkB)
	seed, _ := hkdf.Key(sha256.New, uvkB, nil, "pv-sign-v1", 32)
	body := p.setupBody()
	body["sign_pub"] = pvault.B64.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
	body["keywrap"].(map[string]any)["id"] = pvault.RandomID()
	p.want(p.call(bTok, "POST", "/api/pvault/setup", body), http.StatusCreated, "")

	reset := map[string]any{"confirm": true}
	// Guards: no session, bearer token, missing CSRF, no confirm.
	p.want(p.do("", "POST", "/api/pvault/reset", reset, true), http.StatusUnauthorized, "")
	p.want(p.do("", "POST", "/api/pvault/reset", reset, true, "Authorization", "Bearer "+a), http.StatusForbidden, "cookie_required")
	p.want(p.do(a, "POST", "/api/pvault/reset", reset, false), http.StatusForbidden, "csrf_rejected")
	p.want(p.call(a, "POST", "/api/pvault/reset", map[string]any{}), http.StatusBadRequest, "invalid_request")
	if st := p.state(a); st["initialized"] != true {
		t.Fatal("a refused reset changed something")
	}

	m := p.want(p.call(a, "POST", "/api/pvault/reset", reset), http.StatusOK, "")
	if m["items_deleted"].(float64) != 2 {
		t.Fatalf("%v", m)
	}
	if st := p.state(a); st["initialized"] != false || st["devices"].(float64) != 0 || st["keywraps"].(float64) != 0 {
		t.Fatalf("state after reset %v", st)
	}
	// Nothing left to reset, and the other account is untouched.
	p.want(p.call(a, "POST", "/api/pvault/reset", reset), http.StatusNotFound, "not_initialized")
	if st := p.state(bTok); st["initialized"] != true || st["keywraps"].(float64) != 1 {
		t.Fatalf("other user's vault changed: %v", st)
	}
	// A fresh no-passphrase vault can be created straight away.
	uvk := p.withUVK()
	p.want(p.call(a, "POST", "/api/pvault/setup", p.noPassBody(uvk)), http.StatusCreated, "")
	p.want(p.call(a, "GET", "/api/pvault/hub-wrap", nil), http.StatusOK, "")
	if items := p.want(p.call(a, "GET", "/api/pvault/items", nil), http.StatusOK, "")["items"].([]any); len(items) != 0 {
		t.Fatalf("old items survived: %v", items)
	}
}
