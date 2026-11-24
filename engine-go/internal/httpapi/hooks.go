package httpapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/wire"
)

// Webhook triggers: user routes to manage them and the public POST /hooks/{token}.

const (
	hookMaxBody     = 64 << 10
	hookIPPerMinute = 120
	hookTokenPrefix = "whk_"
	maxTriggerName  = 80
	maxSecretLen    = 200
	sealedPrefix    = "v1:"
)

// ---- secret sealing (AES-256-GCM, key derived from the hub key) ----

func (s *server) triggerKey() []byte {
	key := s.deps.HubKey
	if len(key) == 0 {
		key = s.signer.secret
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("synus-hub/trigger-secret/v1"))
	return m.Sum(nil)
}

func (s *server) sealTriggerSecret(userID, secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	blk, err := aes.NewCipher(s.triggerKey())
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealedPrefix + base64.RawStdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(secret), []byte(userID))), nil
}

// openTriggerSecret returns the plaintext; a value without the prefix is taken as stored.
func (s *server) openTriggerSecret(userID, stored string) (string, error) {
	if !strings.HasPrefix(stored, sealedPrefix) {
		return stored, nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, sealedPrefix))
	if err != nil {
		return "", err
	}
	blk, err := aes.NewCipher(s.triggerKey())
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	if len(raw) < g.NonceSize() {
		return "", errors.New("short ciphertext")
	}
	pt, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], []byte(userID))
	return string(pt), err
}

func newHookToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hookTokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *server) hookBase(r *http.Request) string {
	if s.deps.PublicURL != "" {
		return strings.TrimRight(s.deps.PublicURL, "/")
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// ---- user routes ----

func triggerNotFound(w http.ResponseWriter) {
	writeErrCode(w, http.StatusNotFound, "trigger_not_found", "no such trigger")
}

func (s *server) triggerErr(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, contracts.ErrNotFound) {
		triggerNotFound(w)
		return
	}
	log.Printf("httpapi: triggers: %s: %v", what, err)
	writeErr(w, http.StatusInternalServerError, "could not "+what)
}

// GET /api/routines/{id}/triggers
func (s *server) handleListTriggers(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	if _, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id")); err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	ts, err := rs.ListTriggers(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.triggerErr(w, err, "load triggers")
		return
	}
	out := make([]wire.Trigger, 0, len(ts))
	for _, t := range ts {
		out = append(out, wire.TriggerOf(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggers": out})
}

func validTriggerFields(w http.ResponseWriter, name *string, secret *string, perHour *int) bool {
	bad := func(code, msg string) bool { writeErrCode(w, http.StatusBadRequest, code, msg); return false }
	if name != nil {
		*name = strings.TrimSpace(*name)
		if utf8.RuneCountInString(*name) > maxTriggerName {
			return bad("invalid_name", "name must be at most 80 characters")
		}
	}
	if secret != nil && (len(*secret) > maxSecretLen || strings.ContainsAny(*secret, "\r\n\x00")) {
		return bad("invalid_secret", "secret must be at most 200 characters on one line")
	}
	if perHour != nil && (*perHour < 1 || *perHour > contracts.MaxTriggerPerHour) {
		return bad("invalid_per_hour", "per_hour must be 1-600")
	}
	return true
}

// POST /api/routines/{id}/triggers -> 201 {trigger, token, url}; the token is shown once.
func (s *server) handleCreateTrigger(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in struct {
		Name    string `json:"name"`
		Secret  string `json:"secret"`
		PerHour *int   `json:"per_hour"`
	}
	if !decodeJSON(w, r, &in) || !validTriggerFields(w, &in.Name, &in.Secret, in.PerHour) {
		return
	}
	rt, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	if existing, err := rs.ListTriggers(r.Context(), userID, rt.ID); err == nil && len(existing) >= maxTriggersPerRoutine {
		writeErrCode(w, http.StatusConflict, "too_many_triggers", "this routine has reached the trigger limit (10)")
		return
	}
	if in.Name == "" {
		in.Name = "Webhook"
	}
	tok, err := newHookToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create trigger")
		return
	}
	sealed, err := s.sealTriggerSecret(userID, in.Secret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create trigger")
		return
	}
	per := contracts.DefaultTriggerPerHour
	if in.PerHour != nil {
		per = *in.PerHour
	}
	t, err := rs.CreateTrigger(r.Context(), contracts.Trigger{
		UserID: userID, RoutineID: rt.ID, Kind: contracts.TriggerWebhook, Name: in.Name,
		TokenHash: hashToken(tok), TokenHint: tok[len(tok)-4:], Secret: sealed, Enabled: true, PerHour: per,
	})
	if err != nil {
		s.triggerErr(w, err, "create trigger")
		return
	}
	log.Printf("audit: trigger created user=%s routine=%s trigger=%s", userID, rt.ID, t.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"trigger": wire.TriggerOf(t), "token": tok, "url": s.hookBase(r) + "/hooks/" + tok})
}

// PATCH /api/triggers/{id} {name?, enabled?, per_hour?, secret?} (secret "" clears it)
func (s *server) handlePatchTrigger(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in struct {
		Name    *string `json:"name"`
		Secret  *string `json:"secret"`
		Enabled *bool   `json:"enabled"`
		PerHour *int    `json:"per_hour"`
	}
	if !decodeJSON(w, r, &in) || !validTriggerFields(w, in.Name, in.Secret, in.PerHour) {
		return
	}
	if in.Name == nil && in.Secret == nil && in.Enabled == nil && in.PerHour == nil {
		writeErrCode(w, http.StatusBadRequest, "nothing_to_change", "send at least one of name, secret, enabled, per_hour")
		return
	}
	p := contracts.TriggerPatch{Name: in.Name, Enabled: in.Enabled, PerHour: in.PerHour}
	if in.Secret != nil {
		sealed, err := s.sealTriggerSecret(userID, *in.Secret)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not update trigger")
			return
		}
		p.Secret = &sealed
	}
	t, err := rs.UpdateTrigger(r.Context(), userID, r.PathValue("id"), p)
	if err != nil {
		s.triggerErr(w, err, "update trigger")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trigger": wire.TriggerOf(t)})
}

// DELETE /api/triggers/{id}
func (s *server) handleDeleteTrigger(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	if err := rs.DeleteTrigger(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err != nil {
		s.triggerErr(w, err, "delete trigger")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/triggers/{id}/events
func (s *server) handleTriggerEvents(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	t, err := rs.GetTrigger(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.triggerErr(w, err, "load trigger")
		return
	}
	evs, err := rs.ListTriggerEvents(r.Context(), userID, t.ID, 50)
	if err != nil {
		s.triggerErr(w, err, "load events")
		return
	}
	type ev struct {
		ID             string `json:"id"`
		Status         string `json:"status"`
		RunID          string `json:"run_id,omitempty"`
		PayloadPreview string `json:"payload_preview,omitempty"`
		ReceivedAt     string `json:"received_at"`
	}
	out := make([]ev, 0, len(evs))
	for _, e := range evs {
		out = append(out, ev{ID: e.ID, Status: e.Status, RunID: e.RunID, PayloadPreview: clipRunes(e.Payload, 200),
			ReceivedAt: time.UnixMilli(e.ReceivedAt).UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}

// ---- public hook ----

func hookSignatureOK(secret string, body []byte, r *http.Request) bool {
	got := strings.TrimSpace(r.Header.Get("X-Synus-Signature"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	}
	hexSig, ok := strings.CutPrefix(got, "sha256=")
	if !ok {
		return false
	}
	want, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(m.Sum(nil), want)
}

func hookDedupeKey(r *http.Request, body []byte) string {
	for _, h := range []string{"X-Synus-Delivery", "X-GitHub-Delivery", "Idempotency-Key"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			if len(v) > 200 {
				v = v[:200]
			}
			return v
		}
	}
	// No delivery id: the same body counts as a replay within a 10-minute
	// window only, so a repeating ping (an identical "{}" every hour) still fires.
	sum := sha256.Sum256(body)
	return "body:" + hex.EncodeToString(sum[:]) + ":" + strconv.FormatInt(time.Now().Unix()/hookBodyDedupeWindow, 10)
}

// hookBodyDedupeWindow is the replay window (seconds) for bodies without a delivery id.
const hookBodyDedupeWindow = 600

func hookNotFound(w http.ResponseWriter) {
	writeErrCode(w, http.StatusNotFound, "not_found", "no such endpoint")
}

// POST /hooks/{token}: no session; the token is the credential.
func (s *server) handleHook(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.routineStore()
	if !ok {
		hookNotFound(w)
		return
	}
	if !s.routineRT().hookIP.Allow("ip:" + clientIP(r)) {
		w.Header().Set("Retry-After", "30")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
		return
	}
	token := r.PathValue("token")
	if len(token) < 8 || len(token) > 128 {
		hookNotFound(w)
		return
	}
	ctx := r.Context()
	t, err := rs.TriggerByTokenHash(ctx, hashToken(token))
	if err != nil {
		if !errors.Is(err, contracts.ErrNotFound) {
			log.Printf("httpapi: hooks: lookup: %v", err)
		}
		hookNotFound(w)
		return
	}
	if s.acct != nil {
		if fl, err := s.acct.UserFlags(ctx, t.UserID); err != nil || fl.Suspended {
			hookNotFound(w)
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, hookMaxBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrCode(w, http.StatusRequestEntityTooLarge, "body_too_large", "the body is larger than 64 KB")
		return
	}
	// Event bookkeeping must survive a client that hangs up.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	record := func(status, key, payload string) (contracts.TriggerEvent, bool, error) {
		ev, inserted, err := rs.RecordTriggerEvent(bg, contracts.TriggerEvent{
			TriggerID: t.ID, UserID: t.UserID, DedupeKey: key, Status: status, Payload: payload,
			ReceivedAt: time.Now().UnixMilli(),
		})
		if err != nil {
			log.Printf("httpapi: hooks: record %s: %v", status, err)
		}
		return ev, inserted, err
	}

	if t.Secret != "" {
		secret, err := s.openTriggerSecret(t.UserID, t.Secret)
		if err != nil {
			log.Printf("httpapi: hooks: trigger %s secret unreadable: %v", t.ID, err)
			writeErr(w, http.StatusInternalServerError, "trigger misconfigured")
			return
		}
		if !hookSignatureOK(secret, body, r) {
			record(contracts.TriggerBadSignature, "", "")
			writeErrCode(w, http.StatusUnauthorized, "bad_signature", "signature missing or wrong")
			return
		}
	}
	key := hookDedupeKey(r, body)
	rt, rerr := rs.GetRoutine(bg, t.UserID, t.RoutineID)
	if rerr != nil || !t.Enabled || !rt.Enabled {
		record(contracts.TriggerDisabled, key, "")
		writeErrCode(w, http.StatusConflict, "trigger_disabled", "this trigger or its routine is turned off")
		return
	}
	per := t.PerHour
	if per <= 0 {
		per = contracts.DefaultTriggerPerHour
	}
	if n, err := rs.CountTriggerEvents(bg, t.ID, time.Now().Add(-time.Hour).UnixMilli()); err == nil && n >= per {
		record(contracts.TriggerRateLimited, key, "")
		w.Header().Set("Retry-After", "60")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "this trigger's hourly limit is reached")
		return
	}
	payload := strings.ToValidUTF8(string(body), "�")
	if len(payload) > contracts.MaxTriggerPayload {
		payload = strings.ToValidUTF8(payload[:contracts.MaxTriggerPayload], "")
	}
	ev, inserted, rerr2 := record(contracts.TriggerAccepted, key, payload)
	if !inserted {
		if rerr2 != nil {
			writeErr(w, http.StatusInternalServerError, "could not record the event")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "duplicate"})
		return
	}
	o := s.routineOrch()
	if o == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "routines_unavailable", "routine runs are not available on this hub")
		return
	}
	run, err := o.RunRoutineNow(bg, t.UserID, t.RoutineID, orch.RoutineRunInput{
		Kind: contracts.RunKindTrigger, TriggerID: t.ID, EventID: ev.ID, Payload: payload,
	})
	if err != nil {
		log.Printf("httpapi: hooks: run routine %s: %v", t.RoutineID, err)
		writeErr(w, http.StatusBadGateway, "could not start the run")
		return
	}
	if err := rs.SetTriggerEventRun(bg, t.UserID, ev.ID, run.ID); err != nil {
		log.Printf("httpapi: hooks: link event to run: %v", err)
	}
	now := time.Now().UnixMilli()
	if _, err := rs.UpdateTrigger(bg, t.UserID, t.ID, contracts.TriggerPatch{LastFiredAt: &now}); err != nil {
		log.Printf("httpapi: hooks: last fired: %v", err)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "run_id": run.ID})
}
