package httpapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// ---- auth: register / login ----

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type authResponse struct {
	Token string           `json:"token"`
	User  publicUserRecord `json:"user"`
}

type publicUserRecord struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

func normalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (s *server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Email = normalizeEmail(in.Email)
	if in.Email == "" || !strings.Contains(in.Email, "@") {
		writeErr(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	if len(in.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not hash password")
		return
	}
	user, err := s.deps.Store.CreateUser(r.Context(), in.Email, hash)
	if err != nil {
		// Most likely a unique-constraint collision on email.
		writeErr(w, http.StatusConflict, "account already exists or could not be created")
		return
	}
	s.issueSession(w, http.StatusCreated, user)
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Email = normalizeEmail(in.Email)
	if !s.loginLimiter.allow("ip:"+clientIP(r), "acct:"+in.Email) {
		writeErr(w, http.StatusTooManyRequests, "too many login attempts; try again later")
		return
	}
	user, hash, err := s.deps.Store.UserByEmail(r.Context(), in.Email)
	if err != nil || !checkPassword(hash, in.Password) {
		// Uniform error to avoid leaking which accounts exist.
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	s.issueSession(w, http.StatusOK, user)
}

// issueSession signs a token, sets an HttpOnly cookie, and returns the token.
func (s *server) issueSession(w http.ResponseWriter, status int, user contracts.User) {
	token := s.signer.issue(user.ID)
	http.SetCookie(w, &http.Cookie{
		Name:     "nx_session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL / time.Second),
	})
	writeJSON(w, status, authResponse{
		Token: token,
		User:  publicUserRecord{ID: user.ID, Email: user.Email},
	})
}

// ---- threads ----

type threadView struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updated_at"`
	CreatedAt int64  `json:"created_at"`
}

// handleThreads derives the user's thread list from the append-only sync log,
// which is the single source of truth per ARCHITECTURE.md. Titles come from the
// first user message in each thread.
func (s *server) handleThreads(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	events, err := s.deps.Store.EventsSince(r.Context(), userID, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load threads")
		return
	}
	byID := map[string]*threadView{}
	for _, e := range events {
		tv := byID[e.ThreadID]
		if tv == nil {
			tv = &threadView{ID: e.ThreadID, CreatedAt: e.CreatedAt.Unix()}
			byID[e.ThreadID] = tv
		}
		ts := e.CreatedAt.Unix()
		if ts > tv.UpdatedAt {
			tv.UpdatedAt = ts
		}
		if ts < tv.CreatedAt {
			tv.CreatedAt = ts
		}
		if tv.Title == "" && e.Kind == "message" {
			var mp messagePayload
			if json.Unmarshal(e.Payload, &mp) == nil && mp.Role == "user" {
				tv.Title = truncate(mp.Content, 60)
			}
		}
	}
	out := make([]threadView, 0, len(byID))
	for _, tv := range byID {
		if tv.Title == "" {
			tv.Title = "New chat"
		}
		out = append(out, *tv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	writeJSON(w, http.StatusOK, map[string]any{"threads": out})
}

// ---- events (sync replay) ----

type eventView struct {
	SeqID     int64           `json:"seq_id"`
	ThreadID  string          `json:"thread_id"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt int64           `json:"created_at"`
}

func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	since := int64(0)
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "since must be a non-negative integer")
			return
		}
		since = n
	}
	events, err := s.deps.Store.EventsSince(r.Context(), userID, since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load events")
		return
	}
	out := make([]eventView, 0, len(events))
	head := since
	for _, e := range events {
		out = append(out, eventView{
			SeqID:     e.SeqID,
			ThreadID:  e.ThreadID,
			Kind:      e.Kind,
			Payload:   json.RawMessage(e.Payload),
			CreatedAt: e.CreatedAt.Unix(),
		})
		if e.SeqID > head {
			head = e.SeqID
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "head_seq_id": head})
}

// ---- keys (BYOK / nexus) ----

type saveKeyRequest struct {
	Kind     string `json:"kind"`     // "byok" | "nexus"
	Provider string `json:"provider"` // "openai" | "anthropic" | "openrouter" | ...
	Secret   string `json:"secret"`
}

func (s *server) handleSaveKey(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in saveKeyRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	if in.Kind != "byok" && in.Kind != "nexus" {
		writeErr(w, http.StatusBadRequest, "kind must be 'byok' or 'nexus'")
		return
	}
	if in.Provider == "" {
		writeErr(w, http.StatusBadRequest, "provider is required")
		return
	}
	if strings.TrimSpace(in.Secret) == "" {
		writeErr(w, http.StatusBadRequest, "secret is required")
		return
	}
	key := contracts.APIKey{
		ID:        randomID("key"),
		UserID:    userID,
		Kind:      in.Kind,
		Provider:  in.Provider,
		EncSecret: []byte(in.Secret), // encryption-at-rest is the store's concern
	}
	if err := s.deps.Store.SaveKey(r.Context(), key); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save key")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":       key.ID,
		"kind":     key.Kind,
		"provider": key.Provider,
	})
}

// ---- billing ----

func (s *server) handleBalance(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	micro, err := s.deps.Store.CreditBalance(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read balance")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"balance_microusd": micro,
		"balance_usd":      float64(micro) / 1_000_000,
	})
}

// ---- websocket upgrade ----

func (s *server) handleWS(w http.ResponseWriter, r *http.Request) {
	if s.deps.WS == nil {
		writeErr(w, http.StatusServiceUnavailable, "sync hub not available")
		return
	}
	userID := userIDFrom(r.Context())
	// ServeWS performs the upgrade and owns the connection lifecycle. Once the
	// upgrade has hijacked the conn (or Accept has already written its own
	// handshake-rejection response) we must not write again, so track that and
	// only report an error when nothing has been sent yet.
	tw := &wsTrackingWriter{ResponseWriter: w}
	if err := s.deps.WS.ServeWS(tw, r, userID, s.deps.Store); err != nil {
		if tw.wrote || tw.hijacked {
			log.Printf("httpapi: websocket for user %s ended: %v", userID, err)
			return
		}
		writeErr(w, http.StatusBadRequest, "websocket error")
	}
}

// wsTrackingWriter records whether the response was written or hijacked so
// handleWS never emits an HTTP body onto an upgraded websocket connection.
type wsTrackingWriter struct {
	http.ResponseWriter
	wrote    bool
	hijacked bool
}

func (t *wsTrackingWriter) WriteHeader(code int) {
	t.wrote = true
	t.ResponseWriter.WriteHeader(code)
}

func (t *wsTrackingWriter) Write(b []byte) (int, error) {
	t.wrote = true
	return t.ResponseWriter.Write(b)
}

func (t *wsTrackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := t.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("httpapi: response writer does not support hijacking")
	}
	c, rw, err := hj.Hijack()
	if err == nil {
		t.hijacked = true
	}
	return c, rw, err
}

func (t *wsTrackingWriter) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (t *wsTrackingWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// ---- shared helpers ----

// messagePayload is the JSON shape stored in message sync events and read back
// when deriving thread titles and chat history.
type messagePayload struct {
	MessageID string `json:"message_id"`
	ThreadID  string `json:"thread_id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"created_at"`
}

// appendAndPublish persists an event to the per-user log and, when a live
// publisher is wired, fans it out to connected clients. The seq_id assigned by
// the store is reflected back onto the event before publishing.
func (s *server) appendAndPublish(r *http.Request, userID string, e contracts.SyncEvent) {
	seq, err := s.deps.Store.AppendEvent(r.Context(), userID, e)
	if err != nil {
		return
	}
	e.SeqID = seq
	if s.deps.Publish != nil {
		s.deps.Publish(userID, e)
	}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}
