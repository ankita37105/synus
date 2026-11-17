package httpapi

// account_security.go: verified email (OTP), TOTP 2FA with backup codes and
// passkeys (docs/specs/PVAULT-API.md section 8). Secrets at rest are hashed or
// sealed by internal/accountsec; no endpoint returns a stored secret.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/accountsec"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/pvault"
)

// asRuntime is the per-server account security state.
type asRuntime struct {
	svc          *accountsec.Service // nil when the store has no account security tables
	emailLimit   Limiter             // 5 / hour per user (email set + verify)
	totpLimit    Limiter             // 10 / 10 min per user (totp/*, backup-codes)
	passkeyLimit Limiter             // 20 / 10 min per user
}

var asRuntimes sync.Map // *server -> *asRuntime

func (s *server) asRT() *asRuntime {
	if v, ok := asRuntimes.Load(s); ok {
		return v.(*asRuntime)
	}
	rt := &asRuntime{
		emailLimit:   s.pvLimiter("acct_email", 5, time.Hour),
		totpLimit:    s.pvLimiter("acct_totp", 10, 10*time.Minute),
		passkeyLimit: s.pvLimiter("acct_passkey", 20, 10*time.Minute),
	}
	if p, ok := s.deps.Store.(contracts.AccountSecProvider); ok {
		if st, err := p.AccountSec(context.Background()); err == nil {
			key := s.deps.HubKey
			if len(key) == 0 {
				// No hub key wired (tests, minimal deploys): derive one from the signing secret.
				m := hmac.New(sha256.New, s.signer.secret)
				m.Write([]byte("synus-hub/accountsec/fallback-key/v1"))
				key = m.Sum(nil)
			}
			if svc, err := accountsec.New(st, s.deps.Mailer, key); err == nil {
				rt.svc = svc
			} else {
				log.Printf("httpapi: account security disabled: %v", err)
			}
		} else {
			log.Printf("httpapi: account security store: %v", err)
		}
	}
	actual, _ := asRuntimes.LoadOrStore(s, rt)
	return actual.(*asRuntime)
}

// accountSec returns the account security service (nil when unavailable).
func (s *server) accountSec() *accountsec.Service { return s.asRT().svc }

// registerAccountSecurity mounts the account security routes.
func (s *server) registerAccountSecurity(mux *http.ServeMux) {
	a := func(h http.HandlerFunc) http.Handler { return s.auth(s.needAcct(s.needAS(h))) }
	mux.Handle("POST /api/account/email/set", a(s.handleEmailSet))
	mux.Handle("POST /api/account/email/verify", a(s.handleEmailVerify))
	mux.Handle("GET /api/account/security", a(s.handleSecuritySummary))
	mux.Handle("POST /api/account/2fa/totp/begin", a(s.handleTOTPBegin))
	mux.Handle("POST /api/account/2fa/totp/confirm", a(s.handleTOTPConfirm))
	mux.Handle("POST /api/account/2fa/totp/disable", a(s.handleTOTPDisable))
	mux.Handle("POST /api/account/2fa/backup-codes", a(s.handleBackupRegenerate))
	mux.Handle("GET /api/account/2fa/backup-codes", a(s.handleBackupCount))
	mux.Handle("POST /api/account/passkeys/register/begin", a(s.handlePasskeyBegin))
	mux.Handle("POST /api/account/passkeys/register/complete", a(s.handlePasskeyComplete))
	mux.Handle("GET /api/account/passkeys", a(s.handleListPasskeys))
	mux.Handle("DELETE /api/account/passkeys/{id}", a(s.handleDeletePasskey))
}

func (s *server) needAS(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.accountSec() == nil {
			writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "account security is not available on this hub")
			return
		}
		h(w, r)
	}
}

func (s *server) asRateLimited(w http.ResponseWriter, l Limiter, key string, window time.Duration) bool {
	if l.Allow(key) {
		return false
	}
	pvRateLimited(w, window)
	return true
}

func (s *server) loginEmail(ctx context.Context, uid string) string {
	u, err := s.deps.Store.UserByID(ctx, uid)
	if err != nil {
		return ""
	}
	return u.Email
}

func (s *server) asCodeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accountsec.ErrCodeLocked):
		writeErrCode(w, http.StatusTooManyRequests, "code_locked", "too many wrong tries; request a new code")
	case errors.Is(err, accountsec.ErrCodeExpired):
		writeErrCode(w, http.StatusGone, "code_expired", "no active code; request a new one")
	case errors.Is(err, accountsec.ErrTOTPReplay):
		writeErrCode(w, http.StatusForbidden, "invalid_code", "that code was already used; wait for the next one")
	case errors.Is(err, accountsec.ErrCodeInvalid):
		writeErrCode(w, http.StatusForbidden, "invalid_code", "that code is not valid")
	case errors.Is(err, accountsec.ErrTOTPNotSetup):
		writeErrCode(w, http.StatusConflict, "totp_not_enabled", "authenticator codes are not enabled")
	case errors.Is(err, accountsec.ErrTOTPEnabled):
		writeErrCode(w, http.StatusConflict, "totp_enabled", "authenticator codes are already enabled")
	case errors.Is(err, accountsec.ErrMailerDisabled):
		writeErrCode(w, http.StatusServiceUnavailable, "mailer_unavailable", "this hub cannot send email")
	default:
		log.Printf("httpapi: account security: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not complete that")
	}
}

// ---- email ----

func (s *server) handleEmailSet(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Email string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !as.MailerEnabled() {
		writeErrCode(w, http.StatusServiceUnavailable, "mailer_unavailable", "this hub cannot send email")
		return
	}
	if !s.reauth(w, r, in.Password) {
		return
	}
	email := strings.TrimSpace(in.Email)
	if email == "" {
		email = s.loginEmail(r.Context(), uid)
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || len(email) > 254 || strings.ContainsAny(email, "\r\n") {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "that is not a valid email address")
		return
	}
	if s.asRateLimited(w, s.asRT().emailLimit, "acct-email:"+uid, time.Hour) {
		return
	}
	if err := as.SetEmail(r.Context(), uid, strings.ToLower(addr.Address)); err != nil {
		s.asCodeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_in": int(accountsec.OTPTTL.Seconds())})
}

func (s *server) handleEmailVerify(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.asRateLimited(w, s.asRT().emailLimit, "acct-email:"+uid, time.Hour) {
		return
	}
	oldEmail, _ := as.VerifiedEmail(r.Context(), uid)
	email, err := as.VerifyEmail(r.Context(), uid, in.Code)
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	// Tell the previous verified address its sign-in email was replaced, so a
	// hijacked session cannot swap it silently.
	if oldEmail != "" && !strings.EqualFold(oldEmail, email) && as.MailerEnabled() {
		go func(old, now string) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := as.Mail.Send(ctx, old, "Your Synus verified email was changed",
				"The verified email on your Synus account was changed to "+now+".\n\n"+
					"If this was not you, sign in and change your password now, then sign out other sessions."); err != nil {
				log.Printf("httpapi: email-change notice: %v", err)
			}
		}(oldEmail, email)
	}
	log.Printf("audit: account email_changed user=%s", uid)
	writeJSON(w, http.StatusOK, map[string]any{"email": email, "verified": true})
}

func (s *server) handleSecuritySummary(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	sum, err := as.Summarize(r.Context(), uid, s.loginEmail(r.Context(), uid))
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"email":             map[string]any{"address": sum.Email, "verified": sum.Verified},
		"totp":              sum.TOTP,
		"backup_codes_left": sum.BackupLeft,
		"passkeys":          sum.Passkeys,
		"mailer":            sum.MailerReady,
	})
}

// ---- TOTP and backup codes ----

func (s *server) handleTOTPBegin(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.asRateLimited(w, s.asRT().totpLimit, "acct-totp:"+uid, 10*time.Minute) {
		return
	}
	if !s.reauth(w, r, in.Password) {
		return
	}
	secret, uri, err := as.TOTPBegin(r.Context(), uid, s.loginEmail(r.Context(), uid))
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": secret, "otpauth_uri": uri})
}

func (s *server) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.asRateLimited(w, s.asRT().totpLimit, "acct-totp:"+uid, 10*time.Minute) {
		return
	}
	codes, err := as.TOTPConfirm(r.Context(), uid, in.Code)
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	log.Printf("audit: account totp_enabled user=%s", uid)
	writeJSON(w, http.StatusOK, map[string]any{"backup_codes": codes})
}

func (s *server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Code       string `json:"code"`
		BackupCode string `json:"backup_code"`
		Password   string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.asRateLimited(w, s.asRT().totpLimit, "acct-totp:"+uid, 10*time.Minute) {
		return
	}
	if on, err := as.TOTPEnabled(r.Context(), uid); err != nil || !on {
		writeErrCode(w, http.StatusConflict, "totp_not_enabled", "authenticator codes are not enabled")
		return
	}
	if !s.reauth(w, r, in.Password) {
		return
	}
	if err := as.VerifySecondFactor(r.Context(), uid, in.Code, in.BackupCode); err != nil {
		s.asCodeError(w, err)
		return
	}
	if err := as.DisableTOTP(r.Context(), uid); err != nil {
		s.asCodeError(w, err)
		return
	}
	log.Printf("audit: account totp_disabled user=%s", uid)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleBackupRegenerate(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.asRateLimited(w, s.asRT().totpLimit, "acct-totp:"+uid, 10*time.Minute) {
		return
	}
	if err := as.VerifyTOTP(r.Context(), uid, in.Code); err != nil {
		s.asCodeError(w, err)
		return
	}
	codes, err := as.RegenerateBackupCodes(r.Context(), uid)
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"backup_codes": codes})
}

func (s *server) handleBackupCount(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	n, err := as.Store.ASBackupCodesLeft(r.Context(), uid)
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"remaining": n})
}

// ---- passkeys ----

// passkeyOrigin is the origin WebAuthn ceremonies are checked against: the
// browser's own Origin header, else SYNUS_PUBLIC_URL, else scheme://Host.
func (s *server) passkeyOrigin(r *http.Request) string {
	if o := pvault.NormOrigin(r.Header.Get("Origin")); o != "" {
		return o
	}
	return s.challengeOrigin(r)
}

func (s *server) handlePasskeyBegin(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validName(in.Name) {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "give the passkey a name (1-64 characters)")
		return
	}
	if s.asRateLimited(w, s.asRT().passkeyLimit, "acct-passkey:"+uid, 10*time.Minute) {
		return
	}
	if !s.reauth(w, r, in.Password) {
		return
	}
	label := s.loginEmail(r.Context(), uid)
	if label == "" {
		label = uid
	}
	opts, err := as.PasskeyBegin(r.Context(), uid, label, s.passkeyOrigin(r))
	if err != nil {
		log.Printf("httpapi: passkey begin: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not start passkey registration")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": json.RawMessage(opts)})
}

func (s *server) handlePasskeyComplete(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	var in struct {
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
		PRFEnabled bool            `json:"prf_enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if !validName(in.Name) || len(in.Credential) == 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "name and credential are required")
		return
	}
	if s.asRateLimited(w, s.asRT().passkeyLimit, "acct-passkey:"+uid, 10*time.Minute) {
		return
	}
	label := s.loginEmail(r.Context(), uid)
	id, err := as.PasskeyFinish(r.Context(), uid, label, s.passkeyOrigin(r), in.Name, in.Credential, in.PRFEnabled)
	switch {
	case errors.Is(err, accountsec.ErrPasskeyInvalid):
		writeErrCode(w, http.StatusBadRequest, "passkey_invalid", "the passkey could not be verified; start again")
		return
	case errors.Is(err, contracts.ErrConflict):
		writeErrCode(w, http.StatusConflict, "conflict", "that passkey is already registered")
		return
	case err != nil:
		log.Printf("httpapi: passkey complete: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not save the passkey")
		return
	}
	log.Printf("audit: account passkey_added user=%s", uid)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": in.Name, "prf": in.PRFEnabled})
}

func (s *server) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	rows, err := as.Store.ASListPasskeys(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, p := range rows {
		out = append(out, map[string]any{"id": p.ID, "name": p.Name, "prf": p.PRF,
			"created_at": p.CreatedAt, "last_used_at": nullIfZero(p.LastUsedAt)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": out})
}

func (s *server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	as := s.accountSec()
	uid := userIDFrom(r.Context())
	id := r.PathValue("id")
	if _, err := url.PathUnescape(id); err != nil || id == "" || len(id) > 1400 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "bad passkey id")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !s.reauth(w, r, in.Password) {
		return
	}
	pks, err := as.Store.ASListPasskeys(r.Context(), uid)
	if err != nil {
		s.asCodeError(w, err)
		return
	}
	found := false
	for _, p := range pks {
		if p.ID == id {
			found = true
		}
	}
	if !found {
		writeErrCode(w, http.StatusNotFound, "not_found", "no such passkey")
		return
	}
	// A passkey that a vault key wrap (or strict mode) depends on cannot go.
	if st := s.pvStore(r.Context()); st != nil {
		if kws, err := st.PVListKeywraps(r.Context(), uid); err == nil {
			for _, k := range kws {
				if k.Kind == "passkey" && strings.Contains(k.Params, `"`+id+`"`) {
					writeErrCode(w, http.StatusConflict, "passkey_in_use", "remove its vault key wrap first")
					return
				}
			}
		}
		if state, err := st.PVGetState(r.Context(), uid); err == nil && state.Strict && len(pks) <= 1 {
			writeErrCode(w, http.StatusConflict, "passkey_in_use", "strict mode needs at least one passkey")
			return
		}
	}
	if err := as.Store.ASDeletePasskey(r.Context(), uid, id); err != nil {
		s.asCodeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
