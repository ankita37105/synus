package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/accountsec"
	"github.com/synus/hub/internal/accountsec/softauth"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/pvault"
)

func sleepMs(n int) { time.Sleep(time.Duration(n) * time.Millisecond) }

// verifyEmail verifies the owner's address through the account endpoints and
// returns a session token.
func (p *pvH) verifyEmail() string {
	p.t.Helper()
	tok := p.session()
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": pvPassword}), http.StatusAccepted, "")
	m := p.want(p.call(tok, "POST", "/api/account/email/verify", map[string]any{"code": p.mail.lastCode(p.t)}), http.StatusOK, "")
	if m["verified"] != true || m["email"] != p.email {
		p.t.Fatalf("verify %v", m)
	}
	return tok
}

// enableTOTP turns on 2FA and returns the secret (so tests can compute codes).
func (p *pvH) enableTOTP(tok string) (secret string, backup []any) {
	p.t.Helper()
	b := p.want(p.call(tok, "POST", "/api/account/2fa/totp/begin", map[string]any{"password": pvPassword}), http.StatusOK, "")
	secret = b["secret"].(string)
	code, _ := accountsec.TOTPCode(secret, accountsec.TOTPStep(time.Now()))
	c := p.want(p.call(tok, "POST", "/api/account/2fa/totp/confirm", map[string]any{"code": code}), http.StatusOK, "")
	return secret, c["backup_codes"].([]any)
}

// Without a mailer the state must say so and never offer an email code.
func TestPVaultStateNoMailer(t *testing.T) {
	p := newPVH(t, false)
	tok := p.session()
	if st := p.state(tok); st["mailer"] != false || st["has_email"] != false {
		t.Fatalf("no-mailer state %v", st)
	}
	p2 := newPVH(t, true)
	if st := p2.state(p2.session()); st["mailer"] != true {
		t.Fatalf("mailer state %v", st)
	}
}

func TestAccountEmailNeedsMailer(t *testing.T) {
	p := newPVH(t, false)
	tok := p.session()
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": pvPassword}), http.StatusServiceUnavailable, "mailer_unavailable")
	sum := p.want(p.call(tok, "GET", "/api/account/security", nil), http.StatusOK, "")
	if sum["mailer"] != false || sum["totp"] != false || sum["passkeys"].(float64) != 0 || sum["backup_codes_left"].(float64) != 0 {
		t.Fatalf("summary %v", sum)
	}
	em := sum["email"].(map[string]any)
	if em["address"] != p.email || em["verified"] != false {
		t.Fatalf("email %v", em)
	}
}

func TestAccountEmailVerificationAndRateLimit(t *testing.T) {
	p := newPVH(t, true)
	tok := p.session()
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": pvPassword, "email": "not an address"}), http.StatusBadRequest, "")
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": pvPassword, "email": "new@example.org"}), http.StatusAccepted, "")
	if got := p.mail.sent[0].to; got != "new@example.org" {
		t.Fatalf("code sent to %q", got)
	}
	// A wrong code does not verify; the right one does.
	p.want(p.call(tok, "POST", "/api/account/email/verify", map[string]any{"code": "000000"}), http.StatusForbidden, "invalid_code")
	m := p.want(p.call(tok, "POST", "/api/account/email/verify", map[string]any{"code": p.mail.lastCode(t)}), http.StatusOK, "")
	if m["email"] != "new@example.org" || m["verified"] != true {
		t.Fatalf("%v", m)
	}
	sum := p.want(p.call(tok, "GET", "/api/account/security", nil), http.StatusOK, "")
	if em := sum["email"].(map[string]any); em["address"] != "new@example.org" || em["verified"] != true || sum["mailer"] != true {
		t.Fatalf("summary %v", sum)
	}
	// 5 per hour per user across set+verify (3 used above).
	var limited bool
	for i := 0; i < 5; i++ {
		if p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": pvPassword}).Code == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Fatal("email set was never rate limited")
	}
}

func TestAccountEmailOTPFiveTriesThenDead(t *testing.T) {
	p := newPVH(t, true)
	tok := p.session()
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": pvPassword}), http.StatusAccepted, "")
	good := p.mail.lastCode(t)
	wrong := "000000"
	if wrong == good {
		wrong = "111111"
	}
	// The email limiter (5/hour) is separate from the per-code cap: use the service directly for the cap.
	svc := p.srvAccountSec()
	for i := 1; i <= 4; i++ {
		if err := svc.CheckCode(context.Background(), p.uid, accountsec.PurposeEmailVerify, wrong); err != accountsec.ErrCodeInvalid {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if err := svc.CheckCode(context.Background(), p.uid, accountsec.PurposeEmailVerify, wrong); err != accountsec.ErrCodeLocked {
		t.Fatalf("5th: %v", err)
	}
	m := p.want(p.call(tok, "POST", "/api/account/email/verify", map[string]any{"code": good}), http.StatusTooManyRequests, "code_locked")
	_ = m
}

// srvAccountSec builds a service over the same store the handler uses.
func (p *pvH) srvAccountSec() *accountsec.Service {
	st, err := p.cs.(contracts.AccountSecProvider).AccountSec(context.Background())
	if err != nil {
		p.t.Fatal(err)
	}
	// The handler derives its key from the token secret; mirror that exactly.
	s := &server{deps: Deps{Store: p.cs, Mailer: p.mail}, signer: newTokenSigner([]byte("0123456789abcdef0123456789abcdef"))}
	s.deps.TokenSecret = []byte("0123456789abcdef0123456789abcdef")
	_ = st
	return s.asRT().svc
}

func TestAccountTOTPLifecycleOverHTTP(t *testing.T) {
	p := newPVH(t, false)
	tok := p.session()
	b := p.want(p.call(tok, "POST", "/api/account/2fa/totp/begin", map[string]any{"password": pvPassword}), http.StatusOK, "")
	secret := b["secret"].(string)
	uri := b["otpauth_uri"].(string)
	for _, w := range []string{"otpauth://totp/Synus:" + p.email, "secret=" + secret, "issuer=Synus", "digits=6", "period=30", "algorithm=SHA1"} {
		if !strings.Contains(uri, w) {
			t.Errorf("uri %s misses %s", uri, w)
		}
	}
	sum := p.want(p.call(tok, "GET", "/api/account/security", nil), http.StatusOK, "")
	if sum["totp"] != false {
		t.Fatal("totp reported on before confirmation")
	}
	p.want(p.call(tok, "POST", "/api/account/2fa/totp/confirm", map[string]any{"code": "000000"}), http.StatusForbidden, "invalid_code")
	step := accountsec.TOTPStep(time.Now())
	code, _ := accountsec.TOTPCode(secret, step)
	c := p.want(p.call(tok, "POST", "/api/account/2fa/totp/confirm", map[string]any{"code": code}), http.StatusOK, "")
	codes := c["backup_codes"].([]any)
	if len(codes) != 10 {
		t.Fatalf("%d backup codes", len(codes))
	}
	if sum := p.want(p.call(tok, "GET", "/api/account/security", nil), http.StatusOK, ""); sum["totp"] != true || sum["backup_codes_left"].(float64) != 10 {
		t.Fatalf("summary %v", sum)
	}
	if n := p.want(p.call(tok, "GET", "/api/account/2fa/backup-codes", nil), http.StatusOK, ""); n["remaining"].(float64) != 10 {
		t.Fatalf("%v", n)
	}
	// Begin again is refused while enabled; the confirm step is a replay.
	p.want(p.call(tok, "POST", "/api/account/2fa/totp/begin", map[string]any{"password": pvPassword}), http.StatusConflict, "totp_enabled")
	p.want(p.call(tok, "POST", "/api/account/2fa/backup-codes", map[string]any{"code": code}), http.StatusForbidden, "invalid_code")
	// Disable needs the password and a second factor.
	p.want(p.call(tok, "POST", "/api/account/2fa/totp/disable", map[string]any{"backup_code": codes[0], "password": "wrong"}), http.StatusForbidden, "invalid_password")
	p.want(p.call(tok, "POST", "/api/account/2fa/totp/disable", map[string]any{"backup_code": "ZZZZZ-ZZZZZ", "password": pvPassword}), http.StatusForbidden, "invalid_code")
	if rec := p.call(tok, "POST", "/api/account/2fa/totp/disable", map[string]any{"backup_code": codes[0], "password": pvPassword}); rec.Code != http.StatusNoContent {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body)
	}
	if sum := p.want(p.call(tok, "GET", "/api/account/security", nil), http.StatusOK, ""); sum["totp"] != false || sum["backup_codes_left"].(float64) != 0 {
		t.Fatalf("summary after disable %v", sum)
	}
}

func TestAccountPasskeyEndpoints(t *testing.T) {
	p := newPVH(t, false)
	tok := p.session()
	rec := p.call(tok, "POST", "/api/account/passkeys/register/begin", map[string]any{"password": pvPassword, "name": "My key"})
	m := p.want(rec, http.StatusOK, "")
	opts := m["options"].(map[string]any)
	if opts["challenge"] == nil || opts["rp"].(map[string]any)["id"] != "example.com" {
		t.Fatalf("options %v", opts)
	}
	ext, _ := opts["extensions"].(map[string]any)
	if _, ok := ext["prf"]; !ok {
		t.Fatalf("prf extension missing: %v", opts["extensions"])
	}
	p.want(p.call(tok, "POST", "/api/account/passkeys/register/begin", map[string]any{"password": pvPassword, "name": ""}), http.StatusBadRequest, "")
	// A forged attestation does not register anything.
	p.want(p.call(tok, "POST", "/api/account/passkeys/register/complete", map[string]any{
		"name": "My key", "credential": map[string]any{"id": "AAAA", "response": map[string]any{"clientDataJSON": "AAAA", "attestationObject": "AAAA"}}, "prf_enabled": true,
	}), http.StatusBadRequest, "passkey_invalid")
	list := p.want(p.call(tok, "GET", "/api/account/passkeys", nil), http.StatusOK, "")
	if len(list["passkeys"].([]any)) != 0 {
		t.Fatal("a passkey was stored")
	}
	p.want(p.call(tok, "DELETE", "/api/account/passkeys/nope", map[string]any{"password": pvPassword}), http.StatusNotFound, "not_found")
	// Strict mode needs a passkey.
	open := p.setupAndOpen()
	p.want(p.call(open, "PUT", "/api/pvault/state", map[string]any{"strict": true}), http.StatusConflict, "passkey_required")
	if st := p.want(p.call(open, "PUT", "/api/pvault/state", map[string]any{"strict": false}), http.StatusOK, ""); st["strict"] != false {
		t.Fatalf("%v", st)
	}
}

func (p *pvH) setupAndOpen() string {
	p.setup()
	return p.open()
}

func TestPVaultReverifyWithEmailAndTOTP(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	tok := p.verifyEmail()
	secret, _ := p.enableTOTP(tok)
	p.want(p.handshake(tok), http.StatusOK, "")
	st := p.state(tok)
	if st["has_email"] != true || st["has_2fa"] != true || st["mailer"] != true {
		t.Fatalf("state %v", st)
	}
	fresh := p.lockedOut(tok, func(b map[string]any) map[string]any {
		other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(other, b["challenge"].(string))}
	})
	// Both factors are required: an email code alone is not enough.
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"}), http.StatusAccepted, "")
	code := p.mail.lastCode(t)
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "reverify", "email_code": code}), http.StatusBadRequest, "invalid_request")
	// A wrong TOTP does not unlock, and does not burn the (still valid) email code.
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "reverify", "email_code": code, "totp_code": "000000"}), http.StatusForbidden, "invalid_code")
	if st := p.state(fresh); st["lock_state"] != "reverify" {
		t.Fatalf("unlocked by a wrong TOTP: %v", st)
	}
	totp, _ := accountsec.TOTPCode(secret, accountsec.TOTPStep(time.Now())+1) // a step newer than the one used to confirm
	m := p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "reverify", "email_code": code, "totp_code": totp}), http.StatusOK, "")
	if m["ok"] != true || m["lock_state"] != "ok" || m["enroll_until"] != nil {
		t.Fatalf("verify %v", m)
	}
	st = p.state(fresh)
	if st["lock_state"] != "ok" || st["open_until"] != nil {
		t.Fatalf("after reverify the session must be unlocked but not open: %v", st)
	}
	p.want(p.call(fresh, "GET", "/api/pvault/items", nil), http.StatusForbidden, "vault_closed")
	p.want(p.handshake(fresh), http.StatusOK, "")
	p.want(p.call(fresh, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	// The code is single use.
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "reverify", "email_code": code, "totp_code": totp}), http.StatusGone, "code_expired")
}

func TestPVaultReverifyEmailCodeDiesAfterFiveTries(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	tok := p.verifyEmail()
	fresh := p.lockedOut(tok, func(b map[string]any) map[string]any {
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": pvault.RandomID(), "sig": "AAAA"}
	})
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"}), http.StatusAccepted, "")
	good := p.mail.lastCode(t)
	wrong := "000000"
	if wrong == good {
		wrong = "111111"
	}
	body := func(c string) map[string]any { return map[string]any{"purpose": "reverify", "email_code": c} }
	for i := 1; i <= 4; i++ {
		p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", body(wrong)), http.StatusForbidden, "invalid_code")
	}
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", body(wrong)), http.StatusTooManyRequests, "code_locked")
	// The right code no longer works...
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", body(good)), http.StatusTooManyRequests, "code_locked")
	if st := p.state(fresh); st["lock_state"] != "reverify" {
		t.Fatal("unlocked with a dead code")
	}
	// ...a fresh one does (the 10-per-10-minutes verify limiter has room left).
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"}), http.StatusAccepted, "")
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", body(p.mail.lastCode(t))), http.StatusOK, "")
	if st := p.state(fresh); st["lock_state"] != "ok" {
		t.Fatal("still locked")
	}
}

func TestPVaultReverifySendLimits(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	tok := p.verifyEmail()
	var n int
	for i := 0; i < 8; i++ {
		rec := p.call(tok, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"})
		if rec.Code == http.StatusTooManyRequests {
			break
		}
		n++
	}
	if n != 5 {
		t.Fatalf("allowed %d reverify sends per window, want 5", n)
	}
	// Methods that make no sense are refused up front.
	p2 := newPVH(t, false)
	p2.setup()
	t2 := p2.session()
	p2.want(p2.call(t2, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"}), http.StatusServiceUnavailable, "mailer_unavailable")
	p2.want(p2.call(t2, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "totp"}), http.StatusConflict, "totp_not_enabled")
	p2.want(p2.call(t2, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "bogus", "method": "email"}), http.StatusBadRequest, "invalid_request")
}

func TestPVaultStepupWhenNoFactors(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	fresh := p.lockedOut(tok, func(b map[string]any) map[string]any {
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": "AAAA"}
	})
	// With no email and no 2FA, a fresh session may read the passphrase wraps (only those kinds), even while locked.
	p.addRecoveryWrapDirect()
	kws := p.want(p.call(fresh, "GET", "/api/pvault/keywraps", nil), http.StatusOK, "")["keywraps"].([]any)
	if len(kws) != 2 {
		t.Fatalf("step-up keywraps %v", kws)
	}
	for _, k := range kws {
		if kind := k.(map[string]any)["kind"]; kind != "passphrase" && kind != "recovery" {
			t.Fatalf("step-up mode leaked a %v wrap", kind)
		}
	}
	// Reverify without a proof is refused; a wrong signature too.
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll"}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll", "stepup_sig": "AAAA"}), http.StatusGone, "code_expired")
	n := p.want(p.call(fresh, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "enroll", "method": "stepup"}), http.StatusOK, "")
	nonce, err := pvault.DecodeB64Len(n["nonce"].(string), 32)
	if err != nil || n["expires_in"].(float64) != 120 {
		t.Fatalf("nonce %v %v", n, err)
	}
	// A signature by someone without the vault key fails.
	_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
	bad := pvault.B64.EncodeToString(ed25519.Sign(wrongPriv, append([]byte(pvault.StepupPrefix), nonce...)))
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll", "stepup_sig": bad}), http.StatusForbidden, "invalid_code")
	// The real signing key passes (a second nonce: the first one burned a try).
	n = p.want(p.call(fresh, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "enroll", "method": "stepup"}), http.StatusOK, "")
	nonce, _ = pvault.DecodeB64Len(n["nonce"].(string), 32)
	good := pvault.B64.EncodeToString(ed25519.Sign(p.signPriv, append([]byte(pvault.StepupPrefix), nonce...)))
	m := p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll", "stepup_sig": good}), http.StatusOK, "")
	if m["enroll_until"] == nil || m["lock_state"] != "ok" {
		t.Fatalf("verify %v", m)
	}
	// The nonce is single use.
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll", "stepup_sig": good}), http.StatusGone, "code_expired")
	// Enroll scope: keywraps (filtered) and device registration work; items stay closed.
	kws = p.want(p.call(fresh, "GET", "/api/pvault/keywraps", nil), http.StatusOK, "")["keywraps"].([]any)
	if len(kws) != 2 {
		t.Fatalf("keywraps in step-up enroll scope: %v", kws)
	}
	newDev, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ndID := pvault.RandomID()
	p.want(p.call(fresh, "POST", "/api/pvault/devices", map[string]any{"id": ndID, "name": "New laptop", "pub_spki": spki(&newDev.PublicKey)}), http.StatusCreated, "")
	p.want(p.call(fresh, "GET", "/api/pvault/items", nil), http.StatusForbidden, "vault_closed")
	p.want(p.call(fresh, "GET", "/api/pvault/devices", nil), http.StatusForbidden, "vault_closed")
	// The new device can now open the vault.
	b := p.want(p.call(fresh, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": ndID}), http.StatusOK, "")
	p.want(p.call(fresh, "POST", "/api/pvault/handshake/complete", map[string]any{"handshake_id": b["handshake_id"], "device_id": ndID, "sig": pvSignRaw(newDev, b["challenge"].(string))}), http.StatusOK, "")
	p.want(p.call(fresh, "GET", "/api/pvault/items", nil), http.StatusOK, "")
}

// addRecoveryWrapDirect plants a recovery wrap (and a node wrap) so the
// step-up filter has something to filter.
func (p *pvH) addRecoveryWrapDirect() {
	p.t.Helper()
	raw := append([]byte{1}, make([]byte, 72)...)
	if err := p.pv.PVPutKeywrap(context.Background(), p.uid, contracts.PVKeywrap{ID: pvault.RandomID(), Kind: "recovery", Params: "{}", WrappedUVK: pvault.B64.EncodeToString(raw), CreatedAt: 1}); err != nil {
		p.t.Fatal(err)
	}
	if err := p.pv.PVPutKeywrap(context.Background(), p.uid, contracts.PVKeywrap{ID: pvault.RandomID(), Kind: "node", Params: `{"node_id":"n","fp":"f"}`, WrappedUVK: pvault.B64.EncodeToString(make([]byte, 80)), CreatedAt: 1}); err != nil {
		p.t.Fatal(err)
	}
}

func TestPVaultStepupNotAllowedWithFactorsAndKeywrapsGated(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	tok := p.verifyEmail() // a verified email + working mailer is a usable factor
	p.want(p.call(tok, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "enroll", "method": "stepup"}), http.StatusConflict, "stepup_not_allowed")
	// With a factor, a closed session gets no wraps at all.
	p.want(p.call(tok, "GET", "/api/pvault/keywraps", nil), http.StatusForbidden, "vault_closed")
	// An open session sees everything including node wraps.
	p.addRecoveryWrapDirect()
	open := p.open()
	kws := p.want(p.call(open, "GET", "/api/pvault/keywraps", nil), http.StatusOK, "")["keywraps"].([]any)
	if len(kws) != 3 {
		t.Fatalf("open keywraps %v", kws)
	}
}

func TestPVaultEnrollWithEmailCode(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	tok := p.verifyEmail()
	p.want(p.call(tok, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "enroll", "method": "email"}), http.StatusAccepted, "")
	m := p.want(p.call(tok, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll", "email_code": p.mail.lastCode(t)}), http.StatusOK, "")
	if m["enroll_until"] == nil {
		t.Fatalf("%v", m)
	}
	if st := p.state(tok); st["enroll_until"] == nil || st["open_until"] != nil {
		t.Fatalf("state %v", st)
	}
	// Enroll scope: keywraps and devices only.
	p.want(p.call(tok, "GET", "/api/pvault/keywraps", nil), http.StatusOK, "")
	p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusForbidden, "vault_closed")
	p.want(p.call(tok, "PUT", "/api/pvault/items/"+pvault.RandomID(), map[string]any{}), http.StatusForbidden, "vault_closed")
	p.want(p.call(tok, "GET", "/api/pvault/inbox", nil), http.StatusForbidden, "vault_closed")
	// A reverify code does not work as an enroll proof and vice versa.
	p.want(p.call(tok, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"}), http.StatusAccepted, "")
	rc := p.mail.lastCode(t)
	p.want(p.call(tok, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "enroll", "email_code": rc}), http.StatusGone, "code_expired")
}

func TestPVaultDevicesAndKeywraps(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	// Add and list devices; a malformed one is refused.
	d2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	id2 := pvault.RandomID()
	p.want(p.call(tok, "POST", "/api/pvault/devices", map[string]any{"id": id2, "name": "Phone", "pub_spki": spki(&d2.PublicKey)}), http.StatusCreated, "")
	p.want(p.call(tok, "POST", "/api/pvault/devices", map[string]any{"id": id2, "name": "Phone", "pub_spki": spki(&d2.PublicKey)}), http.StatusConflict, "conflict")
	p.want(p.call(tok, "POST", "/api/pvault/devices", map[string]any{"id": pvault.RandomID(), "name": "", "pub_spki": spki(&d2.PublicKey)}), http.StatusBadRequest, "")
	devs := p.want(p.call(tok, "GET", "/api/pvault/devices", nil), http.StatusOK, "")["devices"].([]any)
	if len(devs) != 2 {
		t.Fatalf("devices %v", devs)
	}
	for _, d := range devs {
		m := d.(map[string]any)
		if _, leaked := m["pub_spki"]; leaked {
			t.Error("device list leaks key material fields")
		}
		if m["revoked_at"] != nil {
			t.Errorf("fresh device revoked: %v", m)
		}
	}
	// Revoking a device kills its ability to handshake.
	p.want(p.call(tok, "DELETE", "/api/pvault/devices/"+id2, nil), http.StatusNoContent, "")
	p.want(p.call(tok, "DELETE", "/api/pvault/devices/"+id2, nil), http.StatusNotFound, "not_found")
	p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": id2}), http.StatusNotFound, "device_unknown")
	// The last device can be removed only because a passphrase wrap exists.
	// Keywraps: add a recovery wrap (replaces), refuse bad ones, protect the last unlock wrap.
	rec := func(id string) map[string]any {
		return map[string]any{"id": id, "kind": "recovery", "params": map[string]any{}, "wrapped_uvk": wrappedIK()}
	}
	r1 := pvault.RandomID()
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", rec(r1)), http.StatusCreated, "")
	r2 := pvault.RandomID()
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", rec(r2)), http.StatusCreated, "")
	kws := p.want(p.call(tok, "GET", "/api/pvault/keywraps", nil), http.StatusOK, "")["keywraps"].([]any)
	if len(kws) != 2 {
		t.Fatalf("recovery wrap was not replaced: %v", kws)
	}
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", map[string]any{"id": pvault.RandomID(), "kind": "node", "params": map[string]any{"node_id": "nope", "fp": "x"}, "wrapped_uvk": pvault.B64.EncodeToString(make([]byte, 80))}), http.StatusNotFound, "node_not_found")
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", map[string]any{"id": "bad", "kind": "recovery", "params": map[string]any{}, "wrapped_uvk": wrappedIK()}), http.StatusBadRequest, "")
	var passID string
	for _, k := range kws {
		if k.(map[string]any)["kind"] == "passphrase" {
			passID = k.(map[string]any)["id"].(string)
		}
	}
	p.want(p.call(tok, "DELETE", "/api/pvault/keywraps/"+passID, nil), http.StatusNoContent, "")
	p.want(p.call(tok, "DELETE", "/api/pvault/keywraps/"+r2, nil), http.StatusConflict, "last_keywrap")
	p.want(p.call(tok, "DELETE", "/api/pvault/keywraps/"+pvault.RandomID(), nil), http.StatusNotFound, "not_found")
}

func TestPVaultItemsLifecycleAndVersionConflict(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	id := pvault.RandomID()
	put := func(typ string, version int, ct, ik string) *httptest.ResponseRecorder {
		return p.call(tok, "PUT", "/api/pvault/items/"+id, map[string]any{"type": typ, "version": version, "ct": ct, "wrapped_ik": ik})
	}
	// Create at version 0 -> stored version 1.
	it := p.want(put("env", 0, blob("v1"), wrappedIK()), http.StatusOK, "")
	if it["version"].(float64) != 1 || it["type"] != "env" || it["id"] != id || it["blind_site"] != nil {
		t.Fatalf("created %v", it)
	}
	// Expected+1 exactly.
	it = p.want(put("env", 1, blob("v2"), wrappedIK()), http.StatusOK, "")
	if it["version"].(float64) != 2 {
		t.Fatalf("updated %v", it)
	}
	// Stale writer: 409 with current_version.
	rec := put("env", 1, blob("stale"), wrappedIK())
	m := p.want(rec, http.StatusConflict, "version_conflict")
	if cv := m["error"].(map[string]any)["current_version"]; cv.(float64) != 2 {
		t.Fatalf("current_version %v", cv)
	}
	// Creating over an existing id with 0 conflicts too.
	m = p.want(put("env", 0, blob("again"), wrappedIK()), http.StatusConflict, "version_conflict")
	if m["error"].(map[string]any)["current_version"].(float64) != 2 {
		t.Fatalf("%v", m)
	}
	// Type is immutable.
	p.want(put("note", 2, blob("x"), wrappedIK()), http.StatusConflict, "type_immutable")
	// Validation.
	p.want(put("bogus", 2, blob("x"), wrappedIK()), http.StatusBadRequest, "invalid_request")
	p.want(put("env", 2, "AA==", wrappedIK()), http.StatusBadRequest, "invalid_request")
	p.want(put("env", 2, blob("x"), "AAAA"), http.StatusBadRequest, "invalid_request")
	p.want(put("env", 2, pvault.B64.EncodeToString(make([]byte, 100)), wrappedIK()), http.StatusBadRequest, "invalid_request") // not a pv1 blob (version byte 0)
	big := append([]byte{1}, make([]byte, 64*1024)...)
	p.want(put("env", 2, pvault.B64.EncodeToString(big), wrappedIK()), http.StatusBadRequest, "invalid_request") // > 64 KiB
	p.want(p.call(tok, "PUT", "/api/pvault/items/short", map[string]any{"type": "env", "version": 0, "ct": blob("x"), "wrapped_ik": wrappedIK()}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "PUT", "/api/pvault/items/"+pvault.RandomID(), map[string]any{"type": "env", "ct": blob("x"), "wrapped_ik": wrappedIK()}), http.StatusBadRequest, "invalid_request") // no version
	// Session items may be 1 MiB.
	sid := pvault.RandomID()
	bigSession := append([]byte{1}, make([]byte, 200*1024)...)
	p.want(p.call(tok, "PUT", "/api/pvault/items/"+sid, map[string]any{"type": "session", "version": 0, "ct": pvault.B64.EncodeToString(bigSession), "wrapped_ik": wrappedIK()}), http.StatusOK, "")

	// Blind site and sites are stored and returned.
	site := pvault.B64.EncodeToString(make([]byte, 32))
	lid := pvault.RandomID()
	p.want(p.call(tok, "PUT", "/api/pvault/items/"+lid, map[string]any{"type": "login", "version": 0, "ct": blob("l"), "wrapped_ik": wrappedIK(), "blind_site": site, "sites": []string{site}}), http.StatusOK, "")
	list := p.want(p.call(tok, "GET", "/api/pvault/items?type=login", nil), http.StatusOK, "")["items"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["blind_site"] != site || len(list[0].(map[string]any)["sites"].([]any)) != 1 {
		t.Fatalf("login list %v", list)
	}
	p.want(p.call(tok, "GET", "/api/pvault/items?type=bogus", nil), http.StatusBadRequest, "invalid_request")

	// Delete: version-checked, leaves a tombstone visible through since=.
	p.want(p.call(tok, "DELETE", "/api/pvault/items/"+id+"?version=1", nil), http.StatusConflict, "version_conflict")
	p.want(p.call(tok, "DELETE", "/api/pvault/items/"+id, nil), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "DELETE", "/api/pvault/items/"+id+"?version=2", nil), http.StatusNoContent, "")
	all := p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusOK, "")["items"].([]any)
	for _, x := range all {
		if x.(map[string]any)["id"] == id {
			t.Fatal("deleted item still listed")
		}
	}
	since := p.want(p.call(tok, "GET", "/api/pvault/items?since=1", nil), http.StatusOK, "")["items"].([]any)
	var tomb map[string]any
	for _, x := range since {
		if x.(map[string]any)["id"] == id {
			tomb = x.(map[string]any)
		}
	}
	if tomb == nil || tomb["deleted"] != true || tomb["version"].(float64) != 3 || tomb["ct"] != nil {
		t.Fatalf("tombstone %v", tomb)
	}
	p.want(p.call(tok, "DELETE", "/api/pvault/items/"+pvault.RandomID()+"?version=1", nil), http.StatusNotFound, "not_found")
	// An id that was deleted cannot be silently recreated at version 0.
	p.want(put("env", 0, blob("zombie"), wrappedIK()), http.StatusConflict, "version_conflict")
}

func TestPVaultNoEndpointReturnsPlaintext(t *testing.T) {
	p := newPVH(t, true)
	tok := p.setupAndOpen()
	markers := []string{"hunter2-MARKER-password", "sk-live-MARKER-apikey", "bank-MARKER-user", "MARKER-totp-secret", "MARKER-note-body"}
	var ids []string
	for i, m := range markers {
		id := pvault.RandomID()
		ids = append(ids, id)
		typ := []string{"login", "env", "login", "login", "note"}[i]
		p.want(p.call(tok, "PUT", "/api/pvault/items/"+id, map[string]any{
			"type": typ, "version": 0, "ct": blob(fmt.Sprintf(`{"v":1,"label":"L%d","value":%q}`, i, m)), "wrapped_ik": wrappedIK(),
		}), http.StatusOK, "")
	}
	// Exercise every read endpoint the vault and account security expose.
	tok2 := p.verifyEmail()
	p.enableTOTP(tok2)
	p.want(p.call(tok2, "POST", "/api/account/passkeys/register/begin", map[string]any{"password": pvPassword, "name": "k"}), http.StatusOK, "")
	paths := []string{
		"/api/pvault/state", "/api/pvault/keywraps", "/api/pvault/items", "/api/pvault/items?since=0", "/api/pvault/devices",
		"/api/pvault/node-grants", "/api/pvault/node-keys", "/api/pvault/inbox", "/api/pvault/recovery/status",
		"/api/account/security", "/api/account/passkeys", "/api/account/2fa/backup-codes",
	}
	p.want(p.call(tok, "GET", "/api/pvault/devices", nil), http.StatusOK, "")
	for _, path := range paths {
		for _, session := range []string{tok, tok2} {
			rec := p.call(session, "GET", path, nil)
			body := rec.Body.String()
			for _, m := range markers {
				if strings.Contains(body, m) {
					t.Errorf("GET %s leaked plaintext marker %q", path, m)
				}
			}
			// Nor does the body carry a plaintext password or stored TOTP secret field.
			for _, f := range []string{`"password"`, `"plaintext"`, `"totp_secret"`, `"dek"`} {
				if strings.Contains(body, f) {
					t.Errorf("GET %s returns a %s field", path, f)
				}
			}
		}
	}
	// Item reads return opaque base64 only: decoding ct never reveals a marker either.
	items := p.want(p.call(tok, "GET", "/api/pvault/items", nil), http.StatusOK, "")["items"].([]any)
	if len(items) != len(ids) {
		t.Fatalf("items %d", len(items))
	}
	for _, x := range items {
		raw, err := pvault.DecodeB64(x.(map[string]any)["ct"].(string))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range markers {
			if strings.Contains(string(raw), m) {
				t.Errorf("stored ciphertext contains %q", m)
			}
		}
	}
}

func TestPVaultRosterGrantsAndInbox(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	ctx := context.Background()
	node, err := p.cs.CreateNode(ctx, contracts.Node{UserID: p.uid, Name: "vps", Status: contracts.NodeStatusOffline, PubKey: "pk"})
	if err != nil {
		t.Fatal(err)
	}
	// A foreign node (another user's) cannot be rostered or granted.
	other, _ := p.cs.CreateUser(ctx, "other@example.com", "O", "h")
	foreign, _ := p.cs.CreateNode(ctx, contracts.Node{UserID: other.ID, Name: "theirs", Status: contracts.NodeStatusOffline, PubKey: "pk2"})

	inboxB64 := pvault.B64.EncodeToString(p.inbox)
	nodePub := pvault.B64.EncodeToString(make([]byte, 32))
	roster := func(ts int, ids ...string) (string, string) {
		var nodes []any
		for _, id := range ids {
			nodes = append(nodes, map[string]any{"fp": "AAAA-BBBB", "id": id, "pub_b64": nodePub})
		}
		c, _ := pvault.Canonical(map[string]any{"inbox_pub": inboxB64, "nodes": nodes, "ts": ts, "user_id": p.uid, "v": 1})
		sig := pvault.B64.EncodeToString(ed25519.Sign(p.signPriv, append([]byte(pvault.RosterPrefix), c...)))
		return string(c), sig
	}
	p.want(p.call(tok, "GET", "/api/pvault/roster", nil), http.StatusNotFound, "not_found")
	r, sig := roster(100, node.ID)
	// A tampered signature is refused.
	p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": r, "sig": pvault.B64.EncodeToString(make([]byte, 64))}), http.StatusForbidden, "roster_signature_invalid")
	// A roster naming someone else's node is refused even when correctly signed.
	rf, sf := roster(100, foreign.ID)
	p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": rf, "sig": sf}), http.StatusBadRequest, "invalid_request")
	// A signed roster with a swapped inbox key is refused.
	p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": strings.Replace(r, inboxB64, pvault.B64.EncodeToString(make([]byte, 32)), 1), "sig": sig}), http.StatusForbidden, "roster_signature_invalid")
	m := p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": r, "sig": sig}), http.StatusOK, "")
	if m["ts"].(float64) != 100 {
		t.Fatalf("%v", m)
	}
	got := p.want(p.call(tok, "GET", "/api/pvault/roster", nil), http.StatusOK, "")
	if got["roster"] != r || got["sig"] != sig || got["sign_pub"] != pvault.B64.EncodeToString(p.signPub) || got["ts"].(float64) != 100 {
		t.Fatalf("roster %v", got)
	}
	// Rollback and replay are refused.
	p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": r, "sig": sig}), http.StatusConflict, "roster_rollback")
	r0, s0 := roster(50, node.ID)
	p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": r0, "sig": s0}), http.StatusConflict, "roster_rollback")

	// Node keys come from pv.hello (simulated).
	_ = p.pv.PVUpsertNodeKey(ctx, p.uid, contracts.PVNodeKey{NodeID: node.ID, VaultPub: nodePub, FP: "AAAA-BBBB", UpdatedAt: 5})
	keys := p.want(p.call(tok, "GET", "/api/pvault/node-keys", nil), http.StatusOK, "")["keys"].([]any)
	if len(keys) != 1 || keys[0].(map[string]any)["fp"] != "AAAA-BBBB" || keys[0].(map[string]any)["vault_pub"] != nodePub {
		t.Fatalf("keys %v", keys)
	}
	// A node wrap needs the fingerprint the node reported.
	nodeWrap := func(fp string) map[string]any {
		return map[string]any{"id": pvault.RandomID(), "kind": "node", "params": map[string]any{"node_id": node.ID, "fp": fp}, "wrapped_uvk": pvault.B64.EncodeToString(make([]byte, 80))}
	}
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", nodeWrap("WRONG-FP")), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", nodeWrap("AAAA-BBBB")), http.StatusCreated, "")

	// Grants.
	iid := pvault.RandomID()
	it := p.want(p.call(tok, "PUT", "/api/pvault/items/"+iid, map[string]any{"type": "env", "version": 0, "ct": blob("v"), "wrapped_ik": wrappedIK()}), http.StatusOK, "")
	sealed := pvault.B64.EncodeToString(make([]byte, 80))
	grant := func(item, nodeID, sealedIK string, version float64) map[string]any {
		return map[string]any{"grants": []any{map[string]any{"item_id": item, "node_id": nodeID, "sealed_ik": sealedIK, "version": version}}}
	}
	res := func(body map[string]any) map[string]any {
		return p.want(p.call(tok, "PUT", "/api/pvault/node-grants", body), http.StatusOK, "")["results"].([]any)[0].(map[string]any)
	}
	if r := res(grant(iid, node.ID, sealed, it["version"].(float64))); r["state"] != "queued" {
		t.Fatalf("grant result %v", r)
	}
	if r := res(grant(iid, node.ID, sealed, 7)); r["state"] != "failed" || r["error"] != "version_conflict" {
		t.Fatalf("wrong version %v", r)
	}
	if r := res(grant(iid, foreign.ID, sealed, 1)); r["state"] != "failed" || r["error"] != "node_not_found" {
		t.Fatalf("foreign node %v", r)
	}
	if r := res(grant(iid, node.ID, "AAAA", 1)); r["state"] != "failed" || r["error"] != "bad_sealed_ik" {
		t.Fatalf("short sealed_ik %v", r)
	}
	// A browser-signed grant is the 80-byte box followed by a 64-byte signature; other lengths are refused.
	if r := res(grant(iid, node.ID, pvault.B64.EncodeToString(make([]byte, 144)), it["version"].(float64))); r["state"] != "queued" {
		t.Fatalf("signed grant %v", r)
	}
	if r := res(grant(iid, node.ID, pvault.B64.EncodeToString(make([]byte, 100)), 1)); r["error"] != "bad_sealed_ik" {
		t.Fatalf("odd sealed_ik %v", r)
	}
	if r := res(grant(pvault.RandomID(), node.ID, sealed, 1)); r["state"] != "failed" || r["error"] != "item_not_found" {
		t.Fatalf("unknown item %v", r)
	}
	// A node outside the roster cannot be granted.
	n2, _ := p.cs.CreateNode(ctx, contracts.Node{UserID: p.uid, Name: "unrostered", Status: contracts.NodeStatusOffline, PubKey: "pk3"})
	if r := res(grant(iid, n2.ID, sealed, 1)); r["state"] != "failed" || r["error"] != "not_in_roster" {
		t.Fatalf("unrostered node %v", r)
	}
	gl := p.want(p.call(tok, "GET", "/api/pvault/node-grants", nil), http.StatusOK, "")["grants"].([]any)
	if len(gl) != 1 {
		t.Fatalf("grants %v", gl)
	}
	g := gl[0].(map[string]any)
	if g["item_id"] != iid || g["node_id"] != node.ID || g["state"] != "queued" || g["sealed_ik"] != nil {
		t.Fatalf("grant listing %v (sealed_ik must not be listed)", g)
	}
	p.want(p.call(tok, "DELETE", "/api/pvault/node-grants/"+iid+"/"+node.ID, nil), http.StatusNoContent, "")
	p.want(p.call(tok, "DELETE", "/api/pvault/node-grants/"+iid+"/"+node.ID, nil), http.StatusNotFound, "not_found")

	// Inbox: rows arrive via pv.inbox frames (simulated); the browser lists and deletes them.
	inboxID := pvault.RandomID()
	_ = p.pv.PVInboxPut(ctx, p.uid, contracts.PVInboxItem{ID: inboxID, NodeID: node.ID, Sealed: pvault.B64.EncodeToString([]byte("sealed-bytes")), CreatedAt: 9})
	rows := p.want(p.call(tok, "GET", "/api/pvault/inbox", nil), http.StatusOK, "")["items"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["id"] != inboxID || rows[0].(map[string]any)["node_id"] != node.ID {
		t.Fatalf("inbox %v", rows)
	}
	p.want(p.call(tok, "DELETE", "/api/pvault/inbox/"+inboxID, nil), http.StatusNoContent, "")
	p.want(p.call(tok, "DELETE", "/api/pvault/inbox/"+inboxID, nil), http.StatusNotFound, "not_found")
}

func TestPVaultRotatedItemKeyWaitsForRegrant(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	ctx := context.Background()
	node, _ := p.cs.CreateNode(ctx, contracts.Node{UserID: p.uid, Name: "vps", Status: contracts.NodeStatusOffline, PubKey: "pk"})
	inboxB64 := pvault.B64.EncodeToString(p.inbox)
	c, _ := pvault.Canonical(map[string]any{"inbox_pub": inboxB64, "nodes": []any{map[string]any{"fp": "A-B", "id": node.ID, "pub_b64": pvault.B64.EncodeToString(make([]byte, 32))}}, "ts": 5, "user_id": p.uid, "v": 1})
	sig := pvault.B64.EncodeToString(ed25519.Sign(p.signPriv, append([]byte(pvault.RosterPrefix), c...)))
	p.want(p.call(tok, "PUT", "/api/pvault/roster", map[string]any{"roster": string(c), "sig": sig}), http.StatusOK, "")
	iid := pvault.RandomID()
	p.want(p.call(tok, "PUT", "/api/pvault/items/"+iid, map[string]any{"type": "env", "version": 0, "ct": blob("v"), "wrapped_ik": wrappedIK()}), http.StatusOK, "")
	sealed := pvault.B64.EncodeToString(make([]byte, 80))
	p.want(p.call(tok, "PUT", "/api/pvault/node-grants", map[string]any{"grants": []any{map[string]any{"item_id": iid, "node_id": node.ID, "sealed_ik": sealed, "version": 1}}}), http.StatusOK, "")
	// Rotation: new IK -> grant waits for a re-grant instead of pushing a stale key.
	p.want(p.call(tok, "PUT", "/api/pvault/items/"+iid, map[string]any{"type": "env", "version": 1, "ct": blob("v2"), "wrapped_ik": wrappedIK()}), http.StatusOK, "")
	gl := p.want(p.call(tok, "GET", "/api/pvault/node-grants", nil), http.StatusOK, "")["grants"].([]any)
	if g := gl[0].(map[string]any); g["state"] != "queued" || g["error"] != contracts.PVGrantRekeyPending {
		t.Fatalf("grant after rotation %v", g)
	}
	// The re-grant (version 2) clears it.
	p.want(p.call(tok, "PUT", "/api/pvault/node-grants", map[string]any{"grants": []any{map[string]any{"item_id": iid, "node_id": node.ID, "sealed_ik": sealed, "version": 2}}}), http.StatusOK, "")
	gl = p.want(p.call(tok, "GET", "/api/pvault/node-grants", nil), http.StatusOK, "")["grants"].([]any)
	if g := gl[0].(map[string]any); g["error"] != nil {
		t.Fatalf("grant after re-grant %v", g)
	}
}

func TestPVaultRecoveryEndpoints(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	ctx := context.Background()
	node, _ := p.cs.CreateNode(ctx, contracts.Node{UserID: p.uid, Name: "vps", Status: contracts.NodeStatusOffline, PubKey: "pk"})
	if st := p.want(p.call(tok, "GET", "/api/pvault/recovery/status", nil), http.StatusOK, ""); st["status"] != "none" {
		t.Fatalf("%v", st)
	}
	body := map[string]any{"node_id": node.ID, "sealed_request": pvault.B64.EncodeToString(make([]byte, 100))}
	// Start needs a fresh enroll proof, not just an open vault.
	p.want(p.call(tok, "POST", "/api/pvault/recovery/start", body), http.StatusForbidden, "vault_closed")
	// The PIN route needs the vault open, a real server and a sealed box.
	p.want(p.call(tok, "POST", "/api/pvault/recovery/pin", map[string]any{"node_id": node.ID, "sealed_request": "AAAA"}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "POST", "/api/pvault/recovery/pin", map[string]any{"node_id": "nope", "sealed_request": body["sealed_request"]}), http.StatusNotFound, "node_not_found")
	p.want(p.call(p.session(), "POST", "/api/pvault/recovery/pin", body), http.StatusForbidden, "vault_closed")
	p.want(p.call(tok, "POST", "/api/pvault/recovery/pin", body), http.StatusServiceUnavailable, "unavailable") // no link hub in this harness

	// Cancel by session and by emailed token.
	mk := func() (string, string) {
		id := pvault.RandomID()
		token := pvault.B64.EncodeToString([]byte(p.uid)) + "." + pvault.B64.EncodeToString(make([]byte, 32))
		if err := p.pv.PVCreateRecovery(ctx, p.uid, contracts.PVRecovery{ID: id, NodeID: node.ID, Status: "pending", SealedRequest: "r", AttemptsLeft: 5, ReadyAt: time.Now().Unix() + 86400, CancelHash: pvCancelHash(token), CreatedAt: time.Now().Unix()}); err != nil {
			t.Fatal(err)
		}
		return id, token
	}
	id, token := mk()
	st := p.want(p.call(tok, "GET", "/api/pvault/recovery/status", nil), http.StatusOK, "")
	if st["recovery_id"] != id || st["status"] != "pending" || st["attempts_left"].(float64) != 5 || st["sealed_uvk"] != nil {
		t.Fatalf("status %v", st)
	}
	if st := p.state(tok); st["recovery_pending"] != true {
		t.Fatalf("state %v", st)
	}
	// Wrong token, wrong recovery.
	p.want(p.do("", "POST", "/api/pvault/recovery/cancel", map[string]any{"recovery_id": id, "token": token + "x"}, false), http.StatusForbidden, "invalid_token")
	p.want(p.do("", "POST", "/api/pvault/recovery/cancel", map[string]any{"recovery_id": pvault.RandomID(), "token": token}, false), http.StatusNotFound, "not_found")
	p.want(p.do("", "POST", "/api/pvault/recovery/cancel", map[string]any{"recovery_id": id, "token": "garbage"}, false), http.StatusForbidden, "invalid_token")
	// The right token cancels without any session.
	m := p.want(p.do("", "POST", "/api/pvault/recovery/cancel", map[string]any{"recovery_id": id, "token": token}, false), http.StatusOK, "")
	if m["status"] != "cancelled" {
		t.Fatalf("%v", m)
	}
	if st := p.want(p.call(tok, "GET", "/api/pvault/recovery/status", nil), http.StatusOK, ""); st["status"] != "cancelled" {
		t.Fatalf("%v", st)
	}
	// Session path: needs a session, no token.
	id2, _ := mk()
	p.want(p.do("", "POST", "/api/pvault/recovery/cancel", map[string]any{"recovery_id": id2}, false), http.StatusUnauthorized, "")
	p.want(p.call(tok, "POST", "/api/pvault/recovery/cancel", map[string]any{"recovery_id": id2}), http.StatusOK, "")
	if r, _ := p.pv.PVGetRecovery(ctx, p.uid, id2); r.Status != "cancelled" {
		t.Fatalf("%+v", r)
	}
}

func TestPVaultStatusWhileLockedAndRecoveryExempt(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session()
	fresh := p.lockedOut(tok, func(b map[string]any) map[string]any {
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": "AAAA"}
	})
	// Recovery status and state work while locked.
	p.want(p.call(fresh, "GET", "/api/pvault/recovery/status", nil), http.StatusOK, "")
	st := p.state(fresh)
	b, _ := json.Marshal(st)
	if !strings.Contains(string(b), `"lock_state":"reverify"`) {
		t.Fatal(string(b))
	}
}

func TestPVaultRequiresOpenForWrites(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.session() // not open
	id := pvault.RandomID()
	for _, r := range []struct {
		m, path string
		body    any
	}{
		{"PUT", "/api/pvault/items/" + id, map[string]any{"type": "env", "version": 0, "ct": blob("x"), "wrapped_ik": wrappedIK()}},
		{"DELETE", "/api/pvault/items/" + id + "?version=1", nil},
		{"POST", "/api/pvault/keywraps", map[string]any{}},
		{"DELETE", "/api/pvault/keywraps/" + id, nil},
		{"PUT", "/api/pvault/state", map[string]any{"strict": false}},
		{"PUT", "/api/pvault/node-grants", map[string]any{"grants": []any{}}},
		{"PUT", "/api/pvault/roster", map[string]any{}},
		{"POST", "/api/pvault/lock", nil},
		{"DELETE", "/api/pvault/devices/" + id, nil},
		{"DELETE", "/api/pvault/inbox/" + id, nil},
	} {
		rec := p.call(tok, r.m, r.path, r.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "vault_closed") {
			t.Errorf("%s %s on a closed vault: %d %s", r.m, r.path, rec.Code, rec.Body)
		}
	}
}

// registerSoftPasskey registers a software passkey through the HTTP endpoints.
func (p *pvH) registerSoftPasskey(tok string) *softauth.Authenticator {
	p.t.Helper()
	m := p.want(p.call(tok, "POST", "/api/account/passkeys/register/begin", map[string]any{"password": pvPassword, "name": "Soft key"}), http.StatusOK, "")
	opts, _ := json.Marshal(m["options"])
	au := softauth.New()
	cred, err := au.Register(opts, "http://example.com", "example.com")
	if err != nil {
		p.t.Fatal(err)
	}
	var credObj any
	_ = json.Unmarshal(cred, &credObj)
	r := p.want(p.call(tok, "POST", "/api/account/passkeys/register/complete", map[string]any{"name": "Soft key", "credential": credObj, "prf_enabled": true}), http.StatusCreated, "")
	if r["id"] != au.CredIDB64() || r["prf"] != true || r["name"] != "Soft key" {
		p.t.Fatalf("complete %v", r)
	}
	return au
}

func TestAccountPasskeyRegistrationOverHTTP(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	au := p.registerSoftPasskey(tok)
	list := p.want(p.call(tok, "GET", "/api/account/passkeys", nil), http.StatusOK, "")["passkeys"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != au.CredIDB64() || list[0].(map[string]any)["prf"] != true {
		t.Fatalf("list %v", list)
	}
	if sum := p.want(p.call(tok, "GET", "/api/account/security", nil), http.StatusOK, ""); sum["passkeys"].(float64) != 1 {
		t.Fatalf("summary %v", sum)
	}
	// A passkey vault wrap pins the credential: it cannot be deleted until the wrap is removed.
	wrapID := pvault.RandomID()
	prf := make([]byte, 32)
	rand.Read(prf)
	p.want(p.call(tok, "POST", "/api/pvault/keywraps", map[string]any{
		"id": wrapID, "kind": "passkey", "params": map[string]any{"cred_id": au.CredIDB64(), "prf_salt": pvault.B64.EncodeToString(prf)}, "wrapped_uvk": wrappedIK(),
	}), http.StatusCreated, "")
	p.want(p.call(tok, "DELETE", "/api/account/passkeys/"+au.CredIDB64(), map[string]any{"password": pvPassword}), http.StatusConflict, "passkey_in_use")
	p.want(p.call(tok, "DELETE", "/api/pvault/keywraps/"+wrapID, nil), http.StatusNoContent, "")
	// Strict mode pins the last passkey too.
	p.want(p.call(tok, "PUT", "/api/pvault/state", map[string]any{"strict": true}), http.StatusOK, "")
	p.want(p.call(tok, "DELETE", "/api/account/passkeys/"+au.CredIDB64(), map[string]any{"password": pvPassword}), http.StatusConflict, "passkey_in_use")
	p.want(p.call(tok, "PUT", "/api/pvault/state", map[string]any{"strict": false}), http.StatusOK, "")
	p.want(p.call(tok, "DELETE", "/api/account/passkeys/"+au.CredIDB64(), map[string]any{"password": pvPassword}), http.StatusNoContent, "")
}

func TestPVaultStrictHandshakeNeedsValidPasskeyAssertion(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	au := p.registerSoftPasskey(tok)
	st := p.want(p.call(tok, "PUT", "/api/pvault/state", map[string]any{"strict": true}), http.StatusOK, "")
	if st["strict"] != true {
		t.Fatalf("%v", st)
	}
	begin := func(tok string) (map[string]any, string, []byte) {
		b := p.want(p.call(tok, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
		if b["strict"] != true || b["passkey_request"] == nil {
			t.Fatalf("begin %v", b)
		}
		req := b["passkey_request"].(map[string]any)
		want := sha256.Sum256([]byte(b["challenge"].(string)))
		if req["challenge"] != base64.RawURLEncoding.EncodeToString(want[:]) {
			t.Fatalf("passkey challenge %v is not SHA-256 of the canonical challenge", req["challenge"])
		}
		return b, req["challenge"].(string), want[:]
	}
	complete := func(tok string, b map[string]any, assertion json.RawMessage) *httptest.ResponseRecorder {
		body := map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(p.dev, b["challenge"].(string))}
		if assertion != nil {
			var v any
			_ = json.Unmarshal(assertion, &v)
			body["passkey_assertion"] = v
		}
		return p.call(tok, "POST", "/api/pvault/handshake/complete", body)
	}
	// Valid device signature plus valid assertion: open.
	t1 := p.session()
	b, ch, _ := begin(t1)
	good, _ := au.Assert(ch, "http://example.com", "example.com")
	p.want(complete(t1, b, good), http.StatusOK, "")
	p.want(p.call(t1, "GET", "/api/pvault/items", nil), http.StatusOK, "")
	// Valid device signature but no assertion: hard failure.
	t2 := p.session()
	b, _, _ = begin(t2)
	p.want(complete(t2, b, nil), http.StatusLocked, "vault_locked")
	if s, _ := p.pv.PVGetState(context.Background(), p.uid); s.LockState != "reverify" || s.LockReason != pvault.ReasonPasskeyFailed {
		t.Fatalf("state %+v", s)
	}
}

func TestPVaultStrictHandshakeWrongAssertionLocks(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setupAndOpen()
	au := p.registerSoftPasskey(tok)
	p.want(p.call(tok, "PUT", "/api/pvault/state", map[string]any{"strict": true}), http.StatusOK, "")
	t1 := p.session()
	b := p.want(p.call(t1, "POST", "/api/pvault/handshake/begin", map[string]any{"device_id": p.devID}), http.StatusOK, "")
	// An assertion over some other challenge (e.g. captured earlier) must fail.
	other := sha256.Sum256([]byte("older challenge"))
	stale, _ := au.Assert(base64.RawURLEncoding.EncodeToString(other[:]), "http://example.com", "example.com")
	var v any
	_ = json.Unmarshal(stale, &v)
	rec := p.call(t1, "POST", "/api/pvault/handshake/complete", map[string]any{
		"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(p.dev, b["challenge"].(string)), "passkey_assertion": v,
	})
	p.want(rec, http.StatusLocked, "vault_locked")
	if s, _ := p.pv.PVGetState(context.Background(), p.uid); s.LockReason != pvault.ReasonPasskeyFailed {
		t.Fatalf("reason %q", s.LockReason)
	}
}

func TestPVaultReverifyTOTPLockout(t *testing.T) {
	p := newPVH(t, true)
	p.setup()
	tok := p.verifyEmail()
	secret, _ := p.enableTOTP(tok)
	p.want(p.handshake(tok), http.StatusOK, "")
	fresh := p.lockedOut(tok, func(b map[string]any) map[string]any {
		other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return map[string]any{"handshake_id": b["handshake_id"], "device_id": p.devID, "sig": pvSignRaw(other, b["challenge"].(string))}
	})
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/send", map[string]any{"purpose": "reverify", "method": "email"}), http.StatusAccepted, "")
	code := p.mail.lastCode(t)
	bad := map[string]any{"purpose": "reverify", "email_code": code, "totp_code": "000000"}
	for i := 0; i < rvLockAfter-1; i++ {
		p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", bad), http.StatusForbidden, "invalid_code")
	}
	m := p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", bad), http.StatusTooManyRequests, "account_locked")
	if ra, _ := m["retry_after"].(float64); ra < 14*60 || ra > 15*60 {
		t.Fatalf("retry_after %v", m["retry_after"])
	}
	// Even the right code is refused while locked.
	totp, _ := accountsec.TOTPCode(secret, accountsec.TOTPStep(time.Now())+1)
	p.want(p.call(fresh, "POST", "/api/pvault/reverify/verify", map[string]any{"purpose": "reverify", "email_code": code, "totp_code": totp}), http.StatusTooManyRequests, "account_locked")
}

func TestFactorLockoutBackoff(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newFactorLockout()
	l.now = func() time.Time { return now }
	for i := 0; i < rvLockAfter-1; i++ {
		l.fail("u")
		if l.locked("u") != 0 {
			t.Fatalf("locked after %d failures", i+1)
		}
	}
	l.fail("u")
	if d := l.locked("u"); d != rvLockBase {
		t.Fatalf("first lock %v", d)
	}
	now = now.Add(rvLockBase + time.Second)
	if l.locked("u") != 0 {
		t.Fatal("lock did not expire")
	}
	l.fail("u")
	if d := l.locked("u"); d != 2*rvLockBase {
		t.Fatalf("second lock %v", d)
	}
	for i := 0; i < 20; i++ {
		l.fail("u")
	}
	if d := l.locked("u"); d != rvLockMax {
		t.Fatalf("cap %v", d)
	}
	l.reset("u")
	if l.locked("u") != 0 {
		t.Fatal("reset did not clear")
	}
	if l.locked("other") != 0 {
		t.Fatal("unrelated user locked")
	}
}
