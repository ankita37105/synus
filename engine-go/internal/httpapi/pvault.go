package httpapi

// pvault.go: the Private Vault REST surface (docs/specs/PVAULT-API.md). The hub
// only ever stores and returns ciphertext, public keys and bookkeeping. Every
// route sits behind s.auth (session cookie + CSRF + Origin) and additionally
// refuses Bearer tokens: the vault is driven by a browser session because the
// handshake binds to that session id.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/accountsec"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/pvault"
)

// pvIdleLockSeconds is state.idle_lock_s: 0 = no idle lock. A valid login session
// opens the vault on any browser (owner decision, docs/specs/PVAULT-API.md "Hub wrap").
const pvIdleLockSeconds = 0

// pvOpenForever is the open_until a session reports: the window no longer exists.
const pvOpenForever = int64(4102444800) // 2100-01-01

// pvRuntime is the per-server vault state (limiters, handshake service).
type pvRuntime struct {
	s    *server
	svc  *pvault.Service
	hubW *pvault.HubWrapper // nil: no master key, hub wrap routes answer 503

	general     Limiter // 60 / min per user
	itemWrite   Limiter // 120 / min per user
	keywrapsGet Limiter // 20 / min per user
	hsBegin     Limiter // 30 / min per session
	hsComplete  Limiter // 20 / min per session
	hsUnknown   Limiter // 10 / min per user (unknown handshake ids)
	rvSendUser  Limiter // 5 / 10 min per user
	rvSendIP    Limiter // 20 / hour per IP
	rvVerify    Limiter // 10 / 10 min per user
	recStart    Limiter // 3 / day per user
	recCancel   Limiter // 10 / hour per IP (emailed-token path)
	recPin      Limiter // 10 / hour per user
}

var pvRuntimes sync.Map // *server -> *pvRuntime

func (s *server) pvLimiter(name string, limit int, window time.Duration) Limiter {
	if s.deps.NewLimiter != nil {
		if l := s.deps.NewLimiter(name, limit, window); l != nil {
			return l
		}
	}
	return newRateLimiter(limit, window, loginMaxKeys)
}

// pvStore returns the vault store (nil when the backing store has no vault tables).
func (s *server) pvStore(ctx context.Context) contracts.PVaultStore {
	p, ok := s.deps.Store.(contracts.PVaultProvider)
	if !ok {
		return nil
	}
	st, err := p.PVault(ctx)
	if err != nil {
		log.Printf("httpapi: vault store: %v", err)
		return nil
	}
	return st
}

// registerPVault mounts the pvault routes.
func (s *server) registerPVault(mux *http.ServeMux) {
	rt := &pvRuntime{s: s,
		general:     s.pvLimiter("pv_general", 60, time.Minute),
		itemWrite:   s.pvLimiter("pv_item_write", 120, time.Minute),
		keywrapsGet: s.pvLimiter("pv_keywraps_get", 20, time.Minute),
		hsBegin:     s.pvLimiter("pv_hs_begin", 30, time.Minute),
		hsComplete:  s.pvLimiter("pv_hs_complete", 20, time.Minute),
		hsUnknown:   s.pvLimiter("pv_hs_unknown", 10, time.Minute),
		rvSendUser:  s.pvLimiter("pv_reverify_send_user", 5, 10*time.Minute),
		rvSendIP:    s.pvLimiter("pv_reverify_send_ip", 20, time.Hour),
		rvVerify:    s.pvLimiter("pv_reverify_verify", 10, 10*time.Minute),
		recStart:    s.pvLimiter("pv_recovery_start", 3, 24*time.Hour),
		recCancel:   s.pvLimiter("pv_recovery_cancel", 10, time.Hour),
		recPin:      s.pvLimiter("pv_recovery_pin", 10, time.Hour),
	}
	rt.svc = &pvault.Service{OnHardFail: s.pvOnHardFail}
	rt.hubW = pvault.NewHubWrapper(s.deps.PVaultMasterKey)
	if st := s.pvStore(context.Background()); st != nil {
		rt.svc.St = st // set once here: handlers only read it
	}
	pvRuntimes.Store(s, rt)

	// state and setup
	mux.Handle("GET /api/pvault/state", rt.gate(gExempt, rt.handleState))
	mux.Handle("POST /api/pvault/setup", rt.gate(gAny, rt.handleSetup))
	mux.Handle("PUT /api/pvault/state", rt.gate(gOpen, rt.handlePutState))
	// hub wrap: the hub-sealed UVK that opens the vault for every signed-in browser
	// reset: delete the whole vault so a locked-out account can start a fresh one
	mux.Handle("POST /api/pvault/reset", rt.gate(gInit, rt.handleReset))
	mux.Handle("PUT /api/pvault/hub-wrap", rt.gate(gInit, rt.handlePutHubWrap))
	mux.Handle("GET /api/pvault/hub-wrap", rt.gate(gInit, rt.handleGetHubWrap))
	// key wraps
	mux.Handle("GET /api/pvault/keywraps", rt.gate(gExemptInit, rt.handleListKeywraps))
	mux.Handle("POST /api/pvault/keywraps", rt.gate(gOpen, rt.handlePostKeywrap))
	mux.Handle("DELETE /api/pvault/keywraps/{id}", rt.gate(gOpen, rt.handleDeleteKeywrap))
	// items
	mux.Handle("GET /api/pvault/items", rt.gate(gOpen, rt.handleListItems))
	mux.Handle("PUT /api/pvault/items/{id}", rt.gate(gOpen, rt.handlePutItem))
	mux.Handle("DELETE /api/pvault/items/{id}", rt.gate(gOpen, rt.handleDeleteItem))
	// devices and handshake
	mux.Handle("POST /api/pvault/devices", rt.gate(gOpenOrEnroll, rt.handlePostDevice))
	mux.Handle("GET /api/pvault/devices", rt.gate(gOpen, rt.handleListDevices))
	mux.Handle("DELETE /api/pvault/devices/{id}", rt.gate(gOpen, rt.handleDeleteDevice))
	mux.Handle("POST /api/pvault/handshake/begin", rt.gate(gInit, rt.handleHandshakeBegin))
	mux.Handle("POST /api/pvault/handshake/complete", rt.gate(gInit, rt.handleHandshakeComplete))
	mux.Handle("POST /api/pvault/lock", rt.gate(gOpen, rt.handleLock))
	// reverify (works while locked)
	mux.Handle("POST /api/pvault/reverify/send", rt.gate(gExemptInit, rt.handleReverifySend))
	mux.Handle("POST /api/pvault/reverify/verify", rt.gate(gExemptInit, rt.handleReverifyVerify))
	// server-side recovery
	mux.Handle("POST /api/pvault/recovery/start", rt.gate(gExemptEnroll, rt.handleRecoveryStart))
	mux.Handle("POST /api/pvault/recovery/pin", rt.gate(gOpen, rt.handleRecoveryPin))
	mux.Handle("POST /api/pvault/trust", rt.gate(gOpen, rt.handleTrust))
	mux.Handle("GET /api/pvault/recovery/status", rt.gate(gExemptInit, rt.handleRecoveryStatus))
	mux.Handle("POST /api/pvault/recovery/cancel", http.HandlerFunc(rt.handleRecoveryCancel))
	rt.registerSessions(mux)
	// node grants, roster, inbox
	mux.Handle("PUT /api/pvault/node-grants", rt.gate(gOpen, rt.handlePutGrants))
	mux.Handle("GET /api/pvault/node-grants", rt.gate(gOpen, rt.handleListGrants))
	mux.Handle("DELETE /api/pvault/node-grants/{item_id}/{node_id}", rt.gate(gOpen, rt.handleDeleteGrant))
	mux.Handle("GET /api/pvault/node-keys", rt.gate(gInit, rt.handleNodeKeys))
	mux.Handle("PUT /api/pvault/roster", rt.gate(gOpen, rt.handlePutRoster))
	mux.Handle("GET /api/pvault/roster", rt.gate(gInit, rt.handleGetRoster))
	mux.Handle("GET /api/pvault/inbox", rt.gate(gOpen, rt.handleListInbox))
	mux.Handle("DELETE /api/pvault/inbox/{id}", rt.gate(gOpen, rt.handleDeleteInbox))

	// Maintenance: handshakes, tombstones and expired open rows. Only with a
	// link hub (production), where Done() bounds the goroutine's life.
	if s.deps.Link != nil {
		go rt.cleanupLoop(s.deps.Link.Done())
	}
}

func (rt *pvRuntime) cleanupLoop(done <-chan struct{}) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if st := rt.s.pvStore(ctx); st != nil {
				_ = st.PVCleanup(ctx, time.Now().Unix())
			}
			if as := rt.s.accountSec(); as != nil {
				_ = as.Store.ASCleanup(ctx, time.Now().Unix())
			}
			cancel()
		}
	}
}

// ---- gating ----

type pvGate int

const (
	gAny          pvGate = iota // setup: session only, no vault state needed
	gExempt                     // session only, works locked or not initialised (GET /state)
	gExemptInit                 // session, initialised, works while locked
	gExemptEnroll               // session, initialised, works while locked, needs a fresh enroll proof
	gInit                       // session, initialised, not locked
	gOpenOrEnroll               // + open or enroll scope
	gOpen                       // + open scope
)

// pvCtx is what a vault handler receives.
type pvCtx struct {
	uid   string
	sid   string
	st    contracts.PVaultStore
	state *contracts.PVState // nil until /setup
	// open is always set once the vault exists: a valid session is an open
	// session. It carries the device id of a real open row when there is one.
	open *contracts.PVOpen
	// raw is the session's real open/enroll row (only the recovery enroll proof
	// still looks at it), or nil.
	raw *contracts.PVOpen
	now int64
}

type pvHandler func(w http.ResponseWriter, r *http.Request, c *pvCtx)

func (rt *pvRuntime) gate(g pvGate, h pvHandler) http.Handler {
	return rt.s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, fromCookie := requestToken(r); !fromCookie {
			writeErrCode(w, http.StatusForbidden, "cookie_required", "the vault is driven by a browser session, not an API token")
			return
		}
		c, ok := rt.context(w, r)
		if !ok {
			return
		}
		switch g {
		case gAny, gExempt:
		default:
			if c.state == nil {
				writeErrCode(w, http.StatusNotFound, "not_initialized", "the Private Vault is not set up yet")
				return
			}
			// Owner decision: a valid login session opens the vault. No lock_state
			// (423 vault_locked) and no open window (403 vault_closed) gate remain.
		}
		if g == gExemptEnroll && (c.raw == nil || c.raw.Scope != contracts.PVScopeEnroll) {
			writeErrCode(w, http.StatusForbidden, "vault_closed", "verify your identity first (reverify, purpose enroll)")
			return
		}
		if g != gExempt && !rt.general.Allow("pv:"+c.uid) {
			pvRateLimited(w, time.Minute)
			return
		}
		h(w, r, c)
	}))
}

func (rt *pvRuntime) context(w http.ResponseWriter, r *http.Request) (*pvCtx, bool) {
	if rt.s.acct == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "the vault needs server-side sessions on this hub")
		return nil, false
	}
	st := rt.s.pvStore(r.Context())
	if st == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "this hub's database has no Private Vault tables")
		return nil, false
	}
	c := &pvCtx{uid: userIDFrom(r.Context()), sid: sessionIDFrom(r.Context()), st: st, now: time.Now().Unix()}
	state, err := st.PVGetState(r.Context(), c.uid)
	switch {
	case err == nil:
		c.state = &state
	case !errors.Is(err, contracts.ErrNotFound):
		writeErr(w, http.StatusInternalServerError, "could not load vault state")
		return nil, false
	}
	o, err := st.PVGetOpen(r.Context(), c.sid)
	if err == nil && o.UserID == c.uid && o.OpenUntil > c.now {
		c.raw = &o
	} else if err != nil && !errors.Is(err, contracts.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, "could not load vault state")
		return nil, false
	}
	if c.state != nil {
		open := contracts.PVOpen{SessionID: c.sid, UserID: c.uid, Scope: contracts.PVScopeOpen, OpenUntil: pvOpenForever}
		if c.raw != nil {
			open.DeviceID = c.raw.DeviceID
		}
		c.open = &open
	}
	return c, true
}

func pvRateLimited(w http.ResponseWriter, window time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(window.Seconds())))
	writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many requests; slow down")
}

func pvBad(w http.ResponseWriter, msg string) {
	writeErrCode(w, http.StatusBadRequest, "invalid_request", msg)
}

func pvInternal(w http.ResponseWriter, what string, err error) {
	log.Printf("httpapi: vault %s: %v", what, err)
	writeErr(w, http.StatusInternalServerError, "could not "+what)
}

// pvDecode reads a JSON body of at most limit bytes. Unknown fields are
// ignored (forward compatible).
func pvDecode(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		pvBad(w, "invalid JSON body")
		return false
	}
	return true
}

// pvOnHardFail runs after a failed handshake locked the vault: revoke every
// session, alert by email (async) and write an audit line.
func (s *server) pvOnHardFail(ctx context.Context, userID, reason string) {
	if s.acct != nil {
		if _, err := s.acct.DeleteUserSessions(ctx, userID, ""); err != nil {
			log.Printf("httpapi: vault lockout could not revoke sessions of %s: %v", userID, err)
		}
	}
	log.Printf("audit: pvault hard_fail user=%s reason=%s", userID, reason)
	as := s.accountSec()
	if as == nil || !as.MailerEnabled() {
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		addr, err := as.VerifiedEmail(bg, userID)
		if err != nil || addr == "" {
			return
		}
		body := "Someone or something failed the identity check that opens your Synus Private Vault " +
			"(" + reason + ").\n\nFor your safety the vault is locked and every browser was signed out. " +
			"Sign in again and verify with an email code (and your authenticator, if enabled) to unlock it. " +
			"Your secrets were not exposed: the hub only holds encrypted data.\n\nIf this was not you, change your password after signing in."
		if err := as.Mail.Send(bg, addr, "Synus Private Vault locked", body); err != nil {
			log.Printf("httpapi: vault alert email failed for %s: %v", userID, err)
		}
	}()
}

// ---- state and setup ----

func nullIfZero(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func (rt *pvRuntime) stateJSON(ctx context.Context, c *pvCtx) (map[string]any, error) {
	out := map[string]any{
		"initialized": c.state != nil, "lock_state": contracts.PVLockOK, "strict": false,
		"has_hub_wrap": false, "hub_wrap_available": rt.hubW != nil, "open_until": nil, "enroll_until": nil, "sign_pub": nil, "inbox_pub": nil,
		"devices": 0, "keywraps": 0, "has_email": false, "has_2fa": false,
		"mailer": false, "recovery_pending": false, "idle_lock_s": pvIdleLockSeconds,
	}
	as := rt.s.accountSec()
	if as != nil {
		out["mailer"] = as.MailerEnabled()
		// has_email means "an emailed code can be a proof": it needs a working
		// mailer too, or the UI would ask for a code that can never arrive.
		if addr, err := as.VerifiedEmail(ctx, c.uid); err == nil && addr != "" && as.MailerEnabled() {
			out["has_email"] = true
		}
		if on, err := as.TOTPEnabled(ctx, c.uid); err == nil && on {
			out["has_2fa"] = true
		}
	}
	if c.state == nil {
		return out, nil
	}
	// lock_state is stored but gates nothing: always report ok. strict is reported as stored
	// (only a handshake still looks at it; the web panel no longer offers it).
	out["strict"] = c.state.Strict
	out["sign_pub"] = c.state.SignPub
	out["inbox_pub"] = c.state.InboxPub
	out["open_until"] = pvOpenForever
	if c.raw != nil && c.raw.Scope == contracts.PVScopeEnroll {
		out["enroll_until"] = c.raw.OpenUntil
	}
	devs, err := c.st.PVListDevices(ctx, c.uid)
	if err != nil {
		return nil, err
	}
	active := 0
	for _, d := range devs {
		if d.RevokedAt == 0 {
			active++
		}
	}
	out["devices"] = active
	kws, err := c.st.PVListKeywraps(ctx, c.uid)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, k := range kws {
		if k.Kind == pvHubKind {
			out["has_hub_wrap"] = true
			continue
		}
		n++
	}
	out["keywraps"] = n
	if rec, err := c.st.PVLatestRecovery(ctx, c.uid); err == nil {
		out["recovery_pending"] = rec.Status == contracts.PVRecPending || rec.Status == contracts.PVRecReady
	}
	return out, nil
}

func (rt *pvRuntime) handleState(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	out, err := rt.stateJSON(r.Context(), c)
	if err != nil {
		pvInternal(w, "load vault state", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func validName(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

type pvKeywrapIn struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Label      string          `json:"label"`
	Params     json.RawMessage `json:"params"`
	WrappedUVK string          `json:"wrapped_uvk"`
}

func (k pvKeywrapIn) check() error {
	if !pvault.ValidID(k.ID) {
		return errors.New("keywrap id must be 22 URL-safe characters")
	}
	if len(k.Label) > 64 {
		return errors.New("label too long")
	}
	return pvault.CheckKeywrap(k.Kind, string(k.Params), k.WrappedUVK)
}

func (k pvKeywrapIn) row(now int64) contracts.PVKeywrap {
	p := strings.TrimSpace(string(k.Params))
	if p == "" || p == "null" {
		p = "{}"
	}
	return contracts.PVKeywrap{ID: k.ID, Kind: k.Kind, Label: k.Label, Params: p, WrappedUVK: k.WrappedUVK, CreatedAt: now}
}

func pvKeywrapJSON(k contracts.PVKeywrap) map[string]any {
	var params any = map[string]any{}
	_ = json.Unmarshal([]byte(k.Params), &params)
	return map[string]any{"id": k.ID, "kind": k.Kind, "label": k.Label, "params": params, "wrapped_uvk": k.WrappedUVK, "created_at": k.CreatedAt}
}

func pvDeviceJSON(d contracts.PVDevice) map[string]any {
	return map[string]any{"id": d.ID, "name": d.Name, "created_at": d.CreatedAt,
		"last_used_at": nullIfZero(d.LastUsedAt), "revoked_at": nullIfZero(d.RevokedAt)}
}

func (rt *pvRuntime) handleSetup(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if c.state != nil {
		writeErrCode(w, http.StatusConflict, "already_initialized", "the vault is already set up")
		return
	}
	var in struct {
		SignPub  string `json:"sign_pub"`
		InboxPub string `json:"inbox_pub"`
		Strict   bool   `json:"strict"`
		Device   struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			PubSPKI string `json:"pub_spki"`
		} `json:"device"`
		Keywrap pvKeywrapIn `json:"keywrap"`
		// HubUVK is the no-passphrase setup: the raw vault key, sealed by the hub as the
		// vault's only wrap. Used when no keywrap is sent (needs a master key on the hub).
		HubUVK string `json:"hub_uvk"`
	}
	if !pvDecode(w, r, &in, 64<<10) {
		return
	}
	if _, err := pvault.DecodeB64Len(in.SignPub, 32); err != nil {
		pvBad(w, "sign_pub must be 32 bytes (URL-safe base64)")
		return
	}
	if _, err := pvault.DecodeB64Len(in.InboxPub, 32); err != nil {
		pvBad(w, "inbox_pub must be 32 bytes (URL-safe base64)")
		return
	}
	if in.Strict {
		pvBad(w, "strict mode needs a registered passkey; enable it after setup")
		return
	}
	if !pvault.ValidID(in.Device.ID) || !validName(in.Device.Name) {
		pvBad(w, "device needs a 22-character id and a name")
		return
	}
	if err := validSPKI(in.Device.PubSPKI); err != nil {
		pvBad(w, err.Error())
		return
	}
	var first contracts.PVKeywrap
	if in.Keywrap.ID == "" && in.Keywrap.Kind == "" && in.HubUVK != "" {
		if rt.hubW == nil {
			writeErrCode(w, http.StatusServiceUnavailable, "hub_wrap_unavailable", "this hub has no master key, so a vault without a passphrase cannot be created")
			return
		}
		uvk, err := pvault.DecodeB64Len(in.HubUVK, 32)
		if err != nil || !pvault.UVKMatchesSignPub(uvk, in.SignPub) {
			pvBad(w, "hub_uvk must be the 32-byte key that derives sign_pub")
			return
		}
		sealed, err := rt.hubW.Seal(c.uid, uvk)
		clear(uvk)
		if err != nil {
			pvInternal(w, "seal the vault key", err)
			return
		}
		first = contracts.PVKeywrap{ID: pvault.RandomID(), Kind: pvHubKind, Params: "{}", WrappedUVK: sealed, CreatedAt: c.now}
	} else {
		if in.Keywrap.Kind == "node" {
			pvBad(w, "the first key wrap must be a passphrase, passkey or recovery wrap")
			return
		}
		if err := in.Keywrap.check(); err != nil {
			pvBad(w, err.Error())
			return
		}
		first = in.Keywrap.row(c.now)
	}
	err := c.st.PVSetupVault(r.Context(), contracts.PVSetup{
		State:   contracts.PVState{UserID: c.uid, SignPub: in.SignPub, InboxPub: in.InboxPub, CreatedAt: c.now},
		Device:  contracts.PVDevice{ID: in.Device.ID, Name: in.Device.Name, PubSPKI: in.Device.PubSPKI},
		Keywrap: first,
	})
	if errors.Is(err, contracts.ErrConflict) {
		writeErrCode(w, http.StatusConflict, "already_initialized", "the vault is already set up")
		return
	}
	if err != nil {
		pvInternal(w, "set up the vault", err)
		return
	}
	// The creating session is open for the usual window.
	if err := c.st.PVSetOpen(r.Context(), contracts.PVOpen{
		SessionID: c.sid, UserID: c.uid, Scope: contracts.PVScopeOpen, OpenUntil: c.now + pvault.OpenWindow, DeviceID: in.Device.ID,
	}); err != nil {
		pvInternal(w, "open the vault", err)
		return
	}
	log.Printf("audit: pvault setup user=%s", c.uid)
	writeJSON(w, http.StatusCreated, map[string]any{"device_id": in.Device.ID, "keywrap_id": first.ID})
}

func validSPKI(b64 string) error {
	raw, err := pvault.DecodeB64(b64)
	if err != nil {
		return errors.New("pub_spki is not URL-safe base64")
	}
	if _, err := pvault.ParseSPKI(raw); err != nil {
		return fmt.Errorf("pub_spki: %v", err)
	}
	return nil
}

func (rt *pvRuntime) handlePutState(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		Strict *bool `json:"strict"`
	}
	if !pvDecode(w, r, &in, 4<<10) {
		return
	}
	if in.Strict == nil {
		pvBad(w, "strict is required")
		return
	}
	if *in.Strict {
		as := rt.s.accountSec()
		n := 0
		if as != nil {
			if pks, err := as.Store.ASListPasskeys(r.Context(), c.uid); err == nil {
				n = len(pks)
			}
		}
		if n == 0 {
			writeErrCode(w, http.StatusConflict, "passkey_required", "register a passkey before turning on strict mode")
			return
		}
	}
	if err := c.st.PVSetStrict(r.Context(), c.uid, *in.Strict, c.now); err != nil {
		pvInternal(w, "update the vault", err)
		return
	}
	st, err := c.st.PVGetState(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "load vault state", err)
		return
	}
	c.state = &st
	out, err := rt.stateJSON(r.Context(), c)
	if err != nil {
		pvInternal(w, "load vault state", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- key wraps ----

func (rt *pvRuntime) handleListKeywraps(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if !rt.keywrapsGet.Allow("pv:" + c.uid) {
		pvRateLimited(w, time.Minute)
		return
	}
	// Every signed-in session sees every wrap (the vault is open for it). A
	// step-up enrollment still only sees the wraps a person can open by knowledge.
	onlyUnlockWraps := c.raw != nil && c.raw.Scope == contracts.PVScopeEnroll && c.raw.DeviceID == pvStepupMarker
	kws, err := c.st.PVListKeywraps(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list key wraps", err)
		return
	}
	out := make([]map[string]any, 0, len(kws))
	for _, k := range kws {
		if k.Kind == pvHubKind {
			continue // fetched through GET /hub-wrap, never listed
		}
		if onlyUnlockWraps && k.Kind != "passphrase" && k.Kind != "recovery" {
			continue
		}
		out = append(out, pvKeywrapJSON(k))
	}
	writeJSON(w, http.StatusOK, map[string]any{"keywraps": out})
}

// pvHubKind is the key wrap kind of the hub-sealed UVK.
const pvHubKind = "hub"

// handlePutHubWrap stores the UVK sealed under the master-key-derived key. The
// browser sends the raw UVK (over the authenticated session) once it has opened
// the vault by any other means; later PUTs replace the wrap.
func (rt *pvRuntime) handlePutHubWrap(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if rt.hubW == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "hub_wrap_unavailable", "this hub has no master key, so the vault cannot open automatically")
		return
	}
	var in struct {
		UVK string `json:"uvk"`
	}
	if !pvDecode(w, r, &in, 4<<10) {
		return
	}
	uvk, err := pvault.DecodeB64Len(in.UVK, 32)
	if err != nil {
		pvBad(w, "uvk must be 32 bytes (URL-safe base64)")
		return
	}
	defer clear(uvk)
	if !pvault.UVKMatchesSignPub(uvk, c.state.SignPub) {
		pvBad(w, "uvk does not belong to this vault")
		return
	}
	sealed, err := rt.hubW.Seal(c.uid, uvk)
	if err != nil {
		pvInternal(w, "seal the vault key", err)
		return
	}
	row := contracts.PVKeywrap{ID: pvault.RandomID(), Kind: pvHubKind, Label: "", Params: "{}", WrappedUVK: sealed, CreatedAt: c.now}
	if err := c.st.PVPutKeywrap(r.Context(), c.uid, row); err != nil {
		pvInternal(w, "store the vault key", err)
		return
	}
	log.Printf("audit: pvault hub_wrap_set user=%s", c.uid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleReset deletes the user's vault (items, wraps, devices, state) so setup can run
// again. Logins already delivered to servers stay on those servers (node-side data and
// server-reported node keys are untouched). Body {"confirm":true} guards against stray calls.
func (rt *pvRuntime) handleReset(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !pvDecode(w, r, &in, 1<<10) {
		return
	}
	if !in.Confirm {
		pvBad(w, "confirm must be true")
		return
	}
	n, err := c.st.PVResetVault(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "reset the vault", err)
		return
	}
	log.Printf("audit: pvault reset user=%s items=%d", c.uid, n)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items_deleted": n})
}

// handleGetHubWrap returns the plain UVK to the owner's own session.
func (rt *pvRuntime) handleGetHubWrap(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if rt.hubW == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "hub_wrap_unavailable", "this hub has no master key, so the vault cannot open automatically")
		return
	}
	kws, err := c.st.PVListKeywraps(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "load the vault key", err)
		return
	}
	for _, k := range kws {
		if k.Kind != pvHubKind {
			continue
		}
		uvk, err := rt.hubW.Open(c.uid, k.WrappedUVK)
		if err != nil {
			// master key changed or row damaged: the browser falls back to its own unlock
			log.Printf("httpapi: vault hub wrap of %s does not open: %v", c.uid, err)
			writeErrCode(w, http.StatusNotFound, "no_hub_wrap", "the stored vault key can no longer be opened; open the vault with your passphrase once")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"uvk": pvault.B64.EncodeToString(uvk)})
		clear(uvk)
		return
	}
	writeErrCode(w, http.StatusNotFound, "no_hub_wrap", "the vault has not been opened on this account yet")
}

func (rt *pvRuntime) handlePostKeywrap(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in pvKeywrapIn
	if !pvDecode(w, r, &in, 64<<10) {
		return
	}
	if err := in.check(); err != nil {
		pvBad(w, err.Error())
		return
	}
	if in.Kind == "node" {
		var p struct {
			NodeID string `json:"node_id"`
			FP     string `json:"fp"`
		}
		_ = json.Unmarshal(in.Params, &p)
		if _, err := rt.s.deps.Store.GetNode(r.Context(), c.uid, p.NodeID); err != nil {
			writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
			return
		}
		keys, err := c.st.PVListNodeKeys(r.Context(), c.uid)
		if err != nil {
			pvInternal(w, "load server keys", err)
			return
		}
		match := false
		for _, k := range keys {
			if k.NodeID == p.NodeID && k.FP == p.FP {
				match = true
			}
		}
		if !match {
			pvBad(w, "params.fp does not match the vault key that server reported")
			return
		}
	}
	row := in.row(c.now)
	err := c.st.PVPutKeywrap(r.Context(), c.uid, row)
	switch {
	case errors.Is(err, contracts.ErrPVLimit):
		writeErrCode(w, http.StatusConflict, "keywrap_limit", "at most 2 recovery servers can hold a wrap")
		return
	case errors.Is(err, contracts.ErrConflict):
		writeErrCode(w, http.StatusConflict, "conflict", "a key wrap with that id already exists")
		return
	case err != nil:
		pvInternal(w, "store the key wrap", err)
		return
	}
	writeJSON(w, http.StatusCreated, pvKeywrapJSON(row))
}

func (rt *pvRuntime) handleDeleteKeywrap(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	id := r.PathValue("id")
	if !pvault.ValidID(id) {
		pvBad(w, "bad key wrap id")
		return
	}
	err := c.st.PVDeleteKeywrap(r.Context(), c.uid, id)
	switch {
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", "no such key wrap")
	case errors.Is(err, contracts.ErrConflict):
		writeErrCode(w, http.StatusConflict, "last_keywrap", "that is your last way to unlock the vault")
	case err != nil:
		pvInternal(w, "delete the key wrap", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- devices ----

func (rt *pvRuntime) handlePostDevice(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		PubSPKI string `json:"pub_spki"`
	}
	if !pvDecode(w, r, &in, 16<<10) {
		return
	}
	if !pvault.ValidID(in.ID) || !validName(in.Name) {
		pvBad(w, "device needs a 22-character id and a name")
		return
	}
	if err := validSPKI(in.PubSPKI); err != nil {
		pvBad(w, err.Error())
		return
	}
	d := contracts.PVDevice{ID: in.ID, Name: in.Name, PubSPKI: in.PubSPKI, CreatedAt: c.now}
	err := c.st.PVAddDevice(r.Context(), c.uid, d)
	switch {
	case errors.Is(err, contracts.ErrPVLimit):
		writeErrCode(w, http.StatusConflict, "device_limit", "at most 10 trusted browsers; remove one first")
		return
	case errors.Is(err, contracts.ErrConflict):
		writeErrCode(w, http.StatusConflict, "conflict", "a device with that id already exists")
		return
	case err != nil:
		pvInternal(w, "add the device", err)
		return
	}
	log.Printf("audit: pvault device_added user=%s device=%s", c.uid, d.ID)
	writeJSON(w, http.StatusCreated, pvDeviceJSON(d))
}

func (rt *pvRuntime) handleListDevices(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	devs, err := c.st.PVListDevices(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list devices", err)
		return
	}
	out := make([]map[string]any, 0, len(devs))
	for _, d := range devs {
		out = append(out, pvDeviceJSON(d))
	}
	resp := map[string]any{"devices": out}
	if c.open.DeviceID != "" && c.open.DeviceID != pvStepupMarker {
		resp["current_device_id"] = c.open.DeviceID
	}
	writeJSON(w, http.StatusOK, resp)
}

func (rt *pvRuntime) handleDeleteDevice(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	id := r.PathValue("id")
	if !pvault.ValidID(id) {
		pvBad(w, "bad device id")
		return
	}
	devs, err := c.st.PVListDevices(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list devices", err)
		return
	}
	active, found := 0, false
	for _, d := range devs {
		if d.RevokedAt == 0 {
			active++
			if d.ID == id {
				found = true
			}
		}
	}
	if !found {
		writeErrCode(w, http.StatusNotFound, "not_found", "no such active device")
		return
	}
	if active == 1 {
		// The last device may go only if a passphrase or passkey can still unlock the vault.
		kws, err := c.st.PVListKeywraps(r.Context(), c.uid)
		if err != nil {
			pvInternal(w, "list key wraps", err)
			return
		}
		ok := false
		for _, k := range kws {
			if k.Kind == "passphrase" || k.Kind == "passkey" || k.Kind == pvHubKind {
				ok = true
			}
		}
		if !ok {
			writeErrCode(w, http.StatusConflict, "last_device", "this is the only way in; add a passphrase first")
			return
		}
	}
	if err := c.st.PVRevokeDevice(r.Context(), c.uid, id, c.now); err != nil {
		pvInternal(w, "revoke the device", err)
		return
	}
	log.Printf("audit: pvault device_revoked user=%s device=%s", c.uid, id)
	w.WriteHeader(http.StatusNoContent)
}

// ---- handshake ----

// challengeOrigin is the origin the challenge binds to: SYNUS_PUBLIC_URL when
// set, else the request's Origin, else scheme://Host.
func (s *server) challengeOrigin(r *http.Request) string {
	if s.deps.PublicURL != "" {
		if u, err := url.Parse(s.deps.PublicURL); err == nil && u.Host != "" {
			if o := pvault.NormOrigin(u.Scheme + "://" + u.Host); o != "" {
				return o
			}
		}
	}
	if o := pvault.NormOrigin(r.Header.Get("Origin")); o != "" {
		return o
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return pvault.NormOrigin(scheme + "://" + r.Host)
}

func (rt *pvRuntime) handleHandshakeBegin(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if !rt.hsBegin.Allow("pvs:" + c.sid) {
		pvRateLimited(w, time.Minute)
		return
	}
	var in struct {
		DeviceID *string `json:"device_id"`
		Mode     string  `json:"mode"`
	}
	if !pvDecode(w, r, &in, 4<<10) {
		return
	}
	if in.DeviceID == nil && in.Mode == "enroll" {
		writeErrCode(w, http.StatusUnprocessableEntity, "use_enroll_flow", "a new browser enrolls through reverify (purpose enroll)")
		return
	}
	if in.DeviceID == nil || !pvault.ValidID(*in.DeviceID) {
		pvBad(w, "device_id required")
		return
	}
	origin := rt.s.challengeOrigin(r)
	if origin == "" {
		pvBad(w, "cannot determine the hub origin")
		return
	}
	res, err := rt.svc.Begin(r.Context(), c.uid, c.sid, *in.DeviceID, origin)
	if errors.Is(err, pvault.ErrDeviceUnknown) {
		writeErrCode(w, http.StatusNotFound, "device_unknown", "this browser is not registered (or was removed)")
		return
	}
	if err != nil {
		pvInternal(w, "start the handshake", err)
		return
	}
	var pk any
	if c.state.Strict {
		as := rt.s.accountSec()
		ch := sha256Bytes(res.Challenge)
		if as == nil {
			writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "passkeys are unavailable")
			return
		}
		opts, err := as.AssertionOptions(r.Context(), c.uid, origin, ch)
		if err != nil {
			pvInternal(w, "prepare the passkey request", err)
			return
		}
		pk = json.RawMessage(opts)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"handshake_id": res.HandshakeID, "challenge": res.Challenge, "expires_at": res.ExpiresAt,
		"strict": c.state.Strict, "passkey_request": pk,
	})
}

func (rt *pvRuntime) handleHandshakeComplete(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if !rt.hsComplete.Allow("pvs:" + c.sid) {
		pvRateLimited(w, time.Minute)
		return
	}
	var in struct {
		HandshakeID      string          `json:"handshake_id"`
		DeviceID         string          `json:"device_id"`
		Sig              string          `json:"sig"`
		PasskeyAssertion json.RawMessage `json:"passkey_assertion"`
	}
	if !pvDecode(w, r, &in, 64<<10) {
		return
	}
	if !pvault.ValidID(in.HandshakeID) {
		// Soft: a malformed id is just an unknown one.
		writeErrCode(w, http.StatusNotFound, "handshake_unknown", "unknown handshake")
		return
	}
	origin := rt.s.challengeOrigin(r)
	out, err := rt.svc.Complete(r.Context(), pvault.CompleteIn{
		UserID: c.uid, SessionID: c.sid, RequestOrigin: r.Header.Get("Origin"),
		HandshakeID: in.HandshakeID, DeviceID: in.DeviceID, Sig: in.Sig,
		VerifyPasskey: func(challengeHash []byte) error {
			as := rt.s.accountSec()
			if as == nil || len(in.PasskeyAssertion) == 0 {
				return accountsec.ErrPasskeyInvalid
			}
			return as.VerifyAssertion(r.Context(), c.uid, origin, challengeHash, in.PasskeyAssertion)
		},
	})
	var hard *pvault.HardFailure
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"open_until": out.OpenUntil, "lock_state": contracts.PVLockOK, "device_id": out.DeviceID})
	case errors.Is(err, pvault.ErrHandshakeUnknown):
		if !rt.hsUnknown.Allow("pvu:" + c.uid) {
			pvRateLimited(w, time.Minute)
			return
		}
		writeErrCode(w, http.StatusNotFound, "handshake_unknown", "unknown handshake")
	case errors.Is(err, pvault.ErrHandshakeExpired):
		writeErrCode(w, http.StatusGone, "handshake_expired", "the challenge expired; try again")
	case errors.As(err, &hard), errors.Is(err, pvault.ErrLocked):
		writeErrCode(w, http.StatusLocked, "vault_locked", "the vault is locked; sign in again and verify your identity")
	default:
		pvInternal(w, "complete the handshake", err)
	}
}

func (rt *pvRuntime) handleLock(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if err := c.st.PVDeleteOpen(r.Context(), c.sid); err != nil {
		pvInternal(w, "lock the vault", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
