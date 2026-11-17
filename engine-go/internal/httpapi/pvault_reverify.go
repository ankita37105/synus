package httpapi

// pvault_reverify.go: re-verification after a lockout / new-device enrollment
// (PVAULT-API 5) and server-side recovery bookkeeping (PVAULT-API 6).

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/accountsec"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/pvault"
	"github.com/synus/hub/internal/wire"
)

// pvStepupMarker is stored in pv_session_open.device_id of an enroll row that
// was granted by the factor-free step-up proof: such a session may fetch only
// the passphrase and recovery wraps.
const pvStepupMarker = "stepup"

// ---- per-account second-factor lockout ----
//
// The 10/10min limiter alone still allows ~1400 guesses a day at a 6-digit TOTP.
// Failed authenticator/backup-code attempts are therefore also counted per user;
// after rvLockAfter failures the account is locked for rvLockBase, doubling with
// every further failure up to rvLockMax. A success resets the counter.
//
// The counter is in memory only (there is no store column for it): a hub restart
// clears it, and each hub replica counts separately.
const (
	rvLockAfter = 5
	rvLockBase  = 15 * time.Minute
	rvLockMax   = 24 * time.Hour
)

type factorLockout struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]*factorFails
}

type factorFails struct {
	n     int
	until time.Time
}

func newFactorLockout() *factorLockout {
	return &factorLockout{now: time.Now, m: map[string]*factorFails{}}
}

// rvLockouts holds one lockout table per pvRuntime.
var rvLockouts sync.Map // *pvRuntime -> *factorLockout

func (rt *pvRuntime) lockout() *factorLockout {
	if v, ok := rvLockouts.Load(rt); ok {
		return v.(*factorLockout)
	}
	v, _ := rvLockouts.LoadOrStore(rt, newFactorLockout())
	return v.(*factorLockout)
}

// locked reports how long the user must still wait (0 when not locked).
func (l *factorLockout) locked(uid string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f := l.m[uid]; f != nil {
		if d := f.until.Sub(l.now()); d > 0 {
			return d
		}
	}
	return 0
}

func (l *factorLockout) fail(uid string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.m[uid]
	if f == nil {
		f = &factorFails{}
		l.m[uid] = f
	}
	f.n++
	if f.n >= rvLockAfter {
		d := rvLockBase
		for i := rvLockAfter; i < f.n && d < rvLockMax; i++ {
			d *= 2
		}
		if d > rvLockMax {
			d = rvLockMax
		}
		f.until = l.now().Add(d)
	}
}

func (l *factorLockout) reset(uid string) {
	l.mu.Lock()
	delete(l.m, uid)
	l.mu.Unlock()
}

func pvAccountLocked(w http.ResponseWriter, wait time.Duration) {
	secs := int(wait.Round(time.Second).Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{
		"error": map[string]any{"code": "account_locked", "message": "too many wrong authenticator codes; try again later", "retry_after": secs},
		"retry_after": secs,
	})
}

func sha256Bytes(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func pvLogPush(uid, nodeID, itemID string, err error) {
	if err != nil && !errors.Is(err, linkhub.ErrOffline) {
		log.Printf("httpapi: vault push user=%s node=%s item=%s: %v", uid, nodeID, itemID, err)
	}
}

// reverifyFactors says which proofs this account can give. An email code needs
// a verified address AND a working mailer (otherwise it could never arrive);
// without any usable factor the signed step-up proof is the way in.
type reverifyFactors struct {
	email, totp bool
}

func (rt *pvRuntime) factors(ctx context.Context, as *accountsec.Service, uid string) (reverifyFactors, error) {
	var f reverifyFactors
	addr, err := as.VerifiedEmail(ctx, uid)
	if err != nil {
		return f, err
	}
	f.email = addr != "" && as.MailerEnabled()
	f.totp, err = as.TOTPEnabled(ctx, uid)
	return f, err
}

func (rt *pvRuntime) needAccountSec(w http.ResponseWriter) *accountsec.Service {
	as := rt.s.accountSec()
	if as == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "account security is not available on this hub")
	}
	return as
}

func (rt *pvRuntime) handleReverifySend(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	as := rt.needAccountSec(w)
	if as == nil {
		return
	}
	var in struct {
		Purpose string `json:"purpose"`
		Method  string `json:"method"`
	}
	if !pvDecode(w, r, &in, 4<<10) {
		return
	}
	if in.Purpose != "reverify" && in.Purpose != "enroll" {
		pvBad(w, "purpose must be reverify or enroll")
		return
	}
	if !rt.rvSendUser.Allow("pvr:"+c.uid) || !rt.rvSendIP.Allow("pvr-ip:"+clientIP(r)) {
		pvRateLimited(w, 10*time.Minute)
		return
	}
	f, err := rt.factors(r.Context(), as, c.uid)
	if err != nil {
		pvInternal(w, "check account factors", err)
		return
	}
	switch in.Method {
	case "email":
		if !as.MailerEnabled() {
			writeErrCode(w, http.StatusServiceUnavailable, "mailer_unavailable", "this hub cannot send email")
			return
		}
		addr, err := as.VerifiedEmail(r.Context(), c.uid)
		if err != nil {
			pvInternal(w, "load the email address", err)
			return
		}
		if addr == "" {
			writeErrCode(w, http.StatusConflict, "no_verified_email", "verify an email address in account security first")
			return
		}
		if err := as.SendCode(r.Context(), c.uid, in.Purpose, addr); err != nil {
			pvInternal(w, "send the code", err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"sent": true, "expires_in": int(accountsec.OTPTTL.Seconds())})
	case "totp":
		if !f.totp {
			writeErrCode(w, http.StatusConflict, "totp_not_enabled", "authenticator codes are not enabled")
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{})
	case "stepup":
		if f.email || f.totp {
			writeErrCode(w, http.StatusConflict, "stepup_not_allowed", "this account has other ways to verify")
			return
		}
		nonce, err := as.StepupIssue(r.Context(), c.uid, in.Purpose)
		if err != nil {
			pvInternal(w, "create the step-up challenge", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"nonce": pvault.B64.EncodeToString(nonce), "expires_in": int(accountsec.StepupTTL.Seconds())})
	default:
		pvBad(w, "method must be email, totp or stepup")
	}
}

func (rt *pvRuntime) codeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accountsec.ErrCodeLocked):
		writeErrCode(w, http.StatusTooManyRequests, "code_locked", "too many wrong tries; request a new code")
	case errors.Is(err, accountsec.ErrCodeExpired):
		writeErrCode(w, http.StatusGone, "code_expired", "no active code; request a new one")
	case errors.Is(err, accountsec.ErrCodeInvalid), errors.Is(err, accountsec.ErrTOTPReplay), errors.Is(err, accountsec.ErrTOTPNotSetup):
		writeErrCode(w, http.StatusForbidden, "invalid_code", "that code is not valid")
	default:
		pvInternal(w, "verify the code", err)
	}
}

func (rt *pvRuntime) handleReverifyVerify(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	as := rt.needAccountSec(w)
	if as == nil {
		return
	}
	var in struct {
		Purpose    string `json:"purpose"`
		EmailCode  string `json:"email_code"`
		TOTPCode   string `json:"totp_code"`
		BackupCode string `json:"backup_code"`
		StepupSig  string `json:"stepup_sig"`
	}
	if !pvDecode(w, r, &in, 8<<10) {
		return
	}
	if in.Purpose != "reverify" && in.Purpose != "enroll" {
		pvBad(w, "purpose must be reverify or enroll")
		return
	}
	if !rt.rvVerify.Allow("pvv:" + c.uid) {
		pvRateLimited(w, 10*time.Minute)
		return
	}
	ctx := r.Context()
	f, err := rt.factors(ctx, as, c.uid)
	if err != nil {
		pvInternal(w, "check account factors", err)
		return
	}
	lk := rt.lockout()
	if f.totp {
		if wait := lk.locked(c.uid); wait > 0 {
			pvAccountLocked(w, wait)
			return
		}
	}
	stepup := false
	switch {
	case f.email || f.totp:
		// Both configured factors are required.
		var emailOTP string
		if f.email {
			if strings.TrimSpace(in.EmailCode) == "" {
				pvBad(w, "email_code is required")
				return
			}
			if emailOTP, err = as.VerifyCode(ctx, c.uid, in.Purpose, in.EmailCode); err != nil {
				rt.codeError(w, err)
				return
			}
		}
		if f.totp {
			if strings.TrimSpace(in.TOTPCode) == "" && strings.TrimSpace(in.BackupCode) == "" {
				pvBad(w, "totp_code or backup_code is required")
				return
			}
			if err := as.VerifySecondFactor(ctx, c.uid, in.TOTPCode, in.BackupCode); err != nil {
				if errors.Is(err, accountsec.ErrCodeInvalid) || errors.Is(err, accountsec.ErrTOTPReplay) || errors.Is(err, accountsec.ErrCodeLocked) {
					lk.fail(c.uid)
					if wait := lk.locked(c.uid); wait > 0 {
						log.Printf("audit: pvault reverify second factor locked user=%s for=%s", c.uid, wait.Round(time.Second))
						pvAccountLocked(w, wait)
						return
					}
				}
				rt.codeError(w, err)
				return
			}
			lk.reset(c.uid)
		}
		if emailOTP != "" {
			if err := as.ConsumeCode(ctx, emailOTP); err != nil {
				rt.codeError(w, err)
				return
			}
		}
	default:
		// No usable factor: prove knowledge of the vault itself (signature by the vault signing key).
		if strings.TrimSpace(in.StepupSig) == "" {
			pvBad(w, "stepup_sig is required")
			return
		}
		nonce, otpID, err := as.StepupTake(ctx, c.uid, in.Purpose)
		if err != nil {
			rt.codeError(w, err)
			return
		}
		if !pvault.VerifyStepup(c.state.SignPub, nonce, in.StepupSig) {
			writeErrCode(w, http.StatusForbidden, "invalid_code", "that proof is not valid")
			return
		}
		if err := as.ConsumeCode(ctx, otpID); err != nil {
			rt.codeError(w, err)
			return
		}
		stepup = true
	}

	resp := map[string]any{"ok": true, "lock_state": contracts.PVLockOK}
	// A complete proof clears the lock for both purposes (an enroll proof is the same proof).
	if c.state.LockState == contracts.PVLockReverify {
		if err := c.st.PVUnlockVault(ctx, c.uid, c.now); err != nil {
			pvInternal(w, "unlock the vault", err)
			return
		}
		log.Printf("audit: pvault unlocked user=%s purpose=%s", c.uid, in.Purpose)
	}
	if in.Purpose == "enroll" {
		until := c.now + pvault.OpenWindow
		marker := ""
		if stepup {
			marker = pvStepupMarker
		}
		if err := c.st.PVSetOpen(ctx, contracts.PVOpen{
			SessionID: c.sid, UserID: c.uid, Scope: contracts.PVScopeEnroll, OpenUntil: until, DeviceID: marker,
		}); err != nil {
			pvInternal(w, "grant enrollment", err)
			return
		}
		resp["enroll_until"] = until
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- recovery ----

func recoveryJSON(rec contracts.PVRecovery) map[string]any {
	out := map[string]any{"recovery_id": rec.ID, "status": rec.Status, "ready_at": rec.ReadyAt}
	if rec.Status == contracts.PVRecPending || rec.Status == contracts.PVRecFailed {
		out["attempts_left"] = rec.AttemptsLeft
	}
	if rec.Status == contracts.PVRecReady && rec.SealedUVK != "" {
		out["sealed_uvk"] = rec.SealedUVK
	}
	return out
}

func (rt *pvRuntime) handleRecoveryStatus(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	rec, err := c.st.PVLatestRecovery(r.Context(), c.uid)
	if errors.Is(err, contracts.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "none"})
		return
	}
	if err != nil {
		pvInternal(w, "load the recovery", err)
		return
	}
	// The delay runs on the node's clock; once the advisory time passed, ask it.
	if rec.Status == contracts.PVRecPending && c.now >= rec.ReadyAt && rt.s.deps.Link != nil {
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			_ = rt.s.deps.Link.PVRecover(bg, c.uid, rec.NodeID, wire.PVRecoverData{Action: "poll", RecoveryID: rec.ID})
		}()
	}
	writeJSON(w, http.StatusOK, recoveryJSON(rec))
}

func (rt *pvRuntime) handleRecoveryStart(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		NodeID        string `json:"node_id"`
		SealedRequest string `json:"sealed_request"`
	}
	if !pvDecode(w, r, &in, 16<<10) {
		return
	}
	sealed, err := pvault.DecodeB64(in.SealedRequest)
	if err != nil || len(sealed) < 48 || len(sealed) > 4096 {
		pvBad(w, "sealed_request must be a sealed box (URL-safe base64)")
		return
	}
	if !rt.recStart.Allow("pvrec:" + c.uid) {
		pvRateLimited(w, 24*time.Hour)
		return
	}
	ctx := r.Context()
	if _, err := rt.s.deps.Store.GetNode(ctx, c.uid, in.NodeID); err != nil {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return
	}
	if prev, err := c.st.PVLatestRecovery(ctx, c.uid); err == nil && prev.Status == contracts.PVRecPending {
		writeErrCode(w, http.StatusConflict, "recovery_in_progress", "a recovery is already pending; cancel it first")
		return
	}
	// The node wrap proving this server may hold the UVK for recovery.
	kws, err := c.st.PVListKeywraps(ctx, c.uid)
	if err != nil {
		pvInternal(w, "load key wraps", err)
		return
	}
	nodeWrap := ""
	for _, k := range kws {
		if k.Kind == "node" && strings.Contains(k.Params, `"`+in.NodeID+`"`) {
			nodeWrap = k.WrappedUVK
		}
	}
	if nodeWrap == "" {
		writeErrCode(w, http.StatusConflict, "no_node_wrap", "that server does not hold a recovery wrap")
		return
	}
	if rt.s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "server links are not available")
		return
	}
	id := pvault.RandomID()
	tokenRaw := make([]byte, 32)
	if _, err := rand.Read(tokenRaw); err != nil {
		pvInternal(w, "create the cancel token", err)
		return
	}
	token := c.uidTokenPrefix() + "." + pvault.B64.EncodeToString(tokenRaw)
	ready := c.now + 24*3600
	rec := contracts.PVRecovery{
		ID: id, NodeID: in.NodeID, Status: contracts.PVRecPending, SealedRequest: in.SealedRequest,
		AttemptsLeft: 5, ReadyAt: ready, CancelHash: pvCancelHash(token), CreatedAt: c.now,
	}
	if err := rt.s.deps.Link.PVRecover(ctx, c.uid, in.NodeID, wire.PVRecoverData{
		Action: "start", RecoveryID: id, SealedRequest: in.SealedRequest, NodeWrap: nodeWrap,
	}); err != nil {
		switch {
		case errors.Is(err, linkhub.ErrOffline), errors.Is(err, linkhub.ErrTimeout):
			writeErrCode(w, http.StatusConflict, "node_offline", "that server is not reachable right now")
		case errors.Is(err, linkhub.ErrNotSupported):
			writeErrCode(w, http.StatusConflict, "node_unsupported", "that server's link is too old for vault recovery")
		default:
			writeErrCode(w, http.StatusBadGateway, "node_refused", "that server refused the recovery request")
		}
		return
	}
	if err := c.st.PVCreateRecovery(ctx, c.uid, rec); err != nil {
		pvInternal(w, "record the recovery", err)
		return
	}
	log.Printf("audit: pvault recovery_start user=%s node=%s recovery=%s", c.uid, in.NodeID, id)
	rt.mailRecoveryNotice(c.uid, id, token)
	writeJSON(w, http.StatusAccepted, map[string]any{"recovery_id": id, "status": contracts.PVRecPending, "ready_at": ready})
}

// uidTokenPrefix lets the emailed cancel link identify the account without a session.
func (c *pvCtx) uidTokenPrefix() string { return pvault.B64.EncodeToString([]byte(c.uid)) }

func pvCancelHash(t string) string {
	h := sha256.Sum256([]byte("pv-cancel|" + t))
	return hex.EncodeToString(h[:])
}

func (rt *pvRuntime) mailRecoveryNotice(uid, recoveryID, token string) {
	as := rt.s.accountSec()
	if as == nil || !as.MailerEnabled() {
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		addr, err := as.VerifiedEmail(bg, uid)
		if err != nil || addr == "" {
			return
		}
		link := strings.TrimRight(rt.s.deps.PublicURL, "/") + "/settings/vault?cancel_recovery=" + recoveryID + "&token=" + token
		body := "A recovery of your Synus Private Vault was requested. It becomes ready after 24 hours on your own server's clock.\n\n" +
			"If this was not you, cancel it now:\n" + link + "\n\n" +
			"Or send the recovery id and this token to POST /api/pvault/recovery/cancel:\nrecovery_id: " + recoveryID + "\ntoken: " + token + "\n"
		if err := as.Mail.Send(bg, addr, "Synus Private Vault recovery requested", body); err != nil {
			log.Printf("httpapi: recovery notice email failed for %s: %v", uid, err)
		}
	}()
}

// handleRecoveryCancel cancels with either a logged-in browser session or the
// emailed token (no session needed: the token is the secret).
func (rt *pvRuntime) handleRecoveryCancel(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	if err != nil {
		pvBad(w, "invalid JSON body")
		return
	}
	var in struct {
		RecoveryID string `json:"recovery_id"`
		Token      string `json:"token"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		pvBad(w, "invalid JSON body")
		return
	}
	if in.Token == "" {
		// Session path.
		r.Body = io.NopCloser(bytes.NewReader(body))
		rt.gate(gExemptInit, func(w http.ResponseWriter, r *http.Request, c *pvCtx) {
			rt.cancelRecovery(w, r, c.st, c.uid, in.RecoveryID, "")
		}).ServeHTTP(w, r)
		return
	}
	if !rt.recCancel.Allow("pvcancel:" + clientIP(r)) {
		pvRateLimited(w, time.Hour)
		return
	}
	prefix, _, ok := strings.Cut(in.Token, ".")
	uidRaw, err := pvault.DecodeB64(prefix)
	if !ok || err != nil || !validUserID.Match(uidRaw) {
		writeErrCode(w, http.StatusForbidden, "invalid_token", "that cancel link is not valid")
		return
	}
	st := rt.s.pvStore(r.Context())
	if st == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "this hub has no Private Vault tables")
		return
	}
	rt.cancelRecovery(w, r, st, string(uidRaw), in.RecoveryID, in.Token)
}

func (rt *pvRuntime) cancelRecovery(w http.ResponseWriter, r *http.Request, st contracts.PVaultStore, uid, recoveryID, token string) {
	ctx := r.Context()
	rec, err := st.PVGetRecovery(ctx, uid, recoveryID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "no such recovery")
		return
	}
	if err != nil {
		pvInternal(w, "load the recovery", err)
		return
	}
	if token != "" && subtle.ConstantTimeCompare([]byte(pvCancelHash(token)), []byte(rec.CancelHash)) != 1 {
		writeErrCode(w, http.StatusForbidden, "invalid_token", "that cancel link is not valid")
		return
	}
	if rec.Status == contracts.PVRecCancelled {
		writeJSON(w, http.StatusOK, map[string]any{"status": contracts.PVRecCancelled})
		return
	}
	if err := st.PVUpdateRecovery(ctx, uid, recoveryID, contracts.PVRecCancelled, "", -1, 0, time.Now().Unix()); err != nil {
		pvInternal(w, "cancel the recovery", err)
		return
	}
	log.Printf("audit: pvault recovery_cancel user=%s recovery=%s", uid, recoveryID)
	if rt.s.deps.Link != nil {
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			if err := rt.s.deps.Link.PVRecover(bg, uid, rec.NodeID, wire.PVRecoverData{Action: "cancel", RecoveryID: recoveryID}); err != nil {
				log.Printf("httpapi: tell node %s to cancel recovery: %v", rec.NodeID, err)
			}
		}()
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": contracts.PVRecCancelled})
}

// handleRecoveryPin forwards the recovery PIN to a server as a pv.recover
// set_pin action (PVAULT-NODE 6). The browser seals {"pin":"<10+ digits>"} to
// the server's vault key (crypto_box_seal), so the hub never sees the PIN. The
// vault must be open: only the user at their unlocked browser may set it.
func (rt *pvRuntime) handleRecoveryPin(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		NodeID        string `json:"node_id"`
		SealedRequest string `json:"sealed_request"`
		RecoveryID    string `json:"recovery_id"`
		Ts            int64  `json:"ts"`
		Sig           string `json:"sig"`
	}
	if !pvDecode(w, r, &in, 16<<10) {
		return
	}
	sealed, err := pvault.DecodeB64(in.SealedRequest)
	if err != nil || len(sealed) < 48 || len(sealed) > 1024 {
		pvBad(w, "sealed_request must be a sealed box (URL-safe base64)")
		return
	}
	if _, err := rt.s.deps.Store.GetNode(r.Context(), c.uid, in.NodeID); err != nil {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return
	}
	if rt.s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "server links are not available")
		return
	}
	if !rt.recPin.Allow("pvpin:" + c.uid) {
		pvRateLimited(w, time.Hour)
		return
	}
	err = rt.s.deps.Link.PVRecover(r.Context(), c.uid, in.NodeID, wire.PVRecoverData{
		Action: "set_pin", SealedRequest: in.SealedRequest, RecoveryID: in.RecoveryID, Ts: in.Ts, Sig: in.Sig, // signed by the browser; the node verifies
	})
	var ne *linkhub.NodeError
	switch {
	case err == nil:
		log.Printf("audit: pvault recovery_pin_set user=%s node=%s", c.uid, in.NodeID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case errors.Is(err, linkhub.ErrOffline), errors.Is(err, linkhub.ErrTimeout):
		writeErrCode(w, http.StatusConflict, "node_offline", "that server is not reachable right now")
	case errors.Is(err, linkhub.ErrNotSupported):
		writeErrCode(w, http.StatusConflict, "node_unsupported", "that server's link is too old for vault recovery")
	case errors.As(err, &ne) && ne.Code == "pin_weak":
		writeErrCode(w, http.StatusUnprocessableEntity, "pin_weak", "choose a longer PIN (10 or more digits)")
	case errors.As(err, &ne):
		writeErrCode(w, http.StatusBadGateway, "node_refused", "that server refused the PIN ("+ne.Code+")")
	default:
		pvInternal(w, "forward the PIN", err)
	}
}

// handleTrust relays the browser's signed confirmation of a node's pending signing key (pv.trust,
// PVAULT-NODE 6.1). The hub cannot forge it, but it also cannot tell whether the key was swapped before
// the first roster: that is what install-time --vault-fp is for.
func (rt *pvRuntime) handleTrust(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		NodeID string `json:"node_id"`
		Ts     int64  `json:"ts"`
		Sig    string `json:"sig"`
	}
	if !pvDecode(w, r, &in, 4<<10) {
		return
	}
	if sig, err := pvault.DecodeB64(in.Sig); err != nil || len(sig) != 64 {
		pvBad(w, "sig must be a 64-byte signature (URL-safe base64)")
		return
	}
	if _, err := rt.s.deps.Store.GetNode(r.Context(), c.uid, in.NodeID); err != nil {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return
	}
	if rt.s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "server links are not available")
		return
	}
	if !rt.recPin.Allow("pvtrust:" + c.uid) {
		pvRateLimited(w, time.Hour)
		return
	}
	err := rt.s.deps.Link.PVTrust(r.Context(), c.uid, in.NodeID, wire.PVTrustData{Ts: in.Ts, Sig: in.Sig})
	var ne *linkhub.NodeError
	switch {
	case err == nil:
		log.Printf("audit: pvault trust_confirmed user=%s node=%s", c.uid, in.NodeID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case errors.Is(err, linkhub.ErrOffline), errors.Is(err, linkhub.ErrTimeout):
		writeErrCode(w, http.StatusConflict, "node_offline", "that server is not reachable right now")
	case errors.Is(err, linkhub.ErrNotSupported):
		writeErrCode(w, http.StatusConflict, "node_unsupported", "that server's link is too old for this")
	case errors.As(err, &ne):
		writeErrCode(w, http.StatusBadGateway, "node_refused", "that server refused the confirmation ("+ne.Code+")")
	default:
		pvInternal(w, "forward the confirmation", err)
	}
}
