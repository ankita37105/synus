package httpapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
)

// ---- auth: register / login / logout ----

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type authResponse struct {
	Token string   `json:"token"`
	User  userView `json:"user"`
}

// userView is the contract `user` object (timestamps are unix seconds).
type userView struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
}

func toUserView(u contracts.User) userView {
	return userView{ID: u.ID, Email: u.Email, Name: u.Name, CreatedAt: u.CreatedAt.Unix()}
}

const maxNameLen = 80

func normalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (s *server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		writeErrCode(w, http.StatusForbidden, "csrf_rejected", "cross-site request rejected")
		return
	}
	var in registerRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Email = normalizeEmail(in.Email)
	if in.Email == "" || !strings.Contains(in.Email, "@") {
		writeErrCode(w, http.StatusBadRequest, "invalid_email", "a valid email is required")
		return
	}
	if len(in.Password) < 8 {
		writeErrCode(w, http.StatusBadRequest, "weak_password", "password must be at least 8 characters")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name, _, _ = strings.Cut(in.Email, "@")
	}
	if len([]rune(name)) > maxNameLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name is too long")
		return
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "internal", "could not hash password")
		return
	}
	user, err := s.deps.Store.CreateUser(r.Context(), in.Email, name, hash)
	if err != nil {
		// Most likely a unique-constraint collision on email.
		writeErrCode(w, http.StatusConflict, "email_taken", "account already exists or could not be created")
		return
	}
	s.bootstrapAdmin(r)
	s.issueSession(w, r, http.StatusCreated, user)
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		writeErrCode(w, http.StatusForbidden, "csrf_rejected", "cross-site request rejected")
		return
	}
	var in loginRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Email = normalizeEmail(in.Email)
	if !s.loginLimiter.Allow("ip:"+clientIP(r), "acct:"+in.Email) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts; try again later")
		return
	}
	user, hash, err := s.deps.Store.UserByEmail(r.Context(), in.Email)
	if err != nil || !checkPassword(hash, in.Password) {
		// Uniform error to avoid leaking which accounts exist.
		writeErrCode(w, http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
		return
	}
	if s.acct != nil {
		// Only revealed after a correct password, so it leaks nothing new.
		flags, err := s.acct.UserFlags(r.Context(), user.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load account")
			return
		}
		if flags.Suspended {
			writeErrCode(w, http.StatusForbidden, "account_suspended", "this account is suspended")
			return
		}
		s.bootstrapAdmin(r)
	}
	s.issueSession(w, r, http.StatusOK, user)
}

// sessionCookie builds the synus_session cookie. SameSite=Strict keeps it off
// every cross-site request (including top-level navigations); HttpOnly keeps
// it away from scripts. Secure is set whenever the request arrived over HTTPS
// (directly or via the trusted proxy), so the cookie never leaks to plain HTTP
// on an HTTPS deploy; a deploy that is only reachable over plain HTTP (e.g. a
// fresh Coolify sslip.io domain without a certificate) still gets a working
// cookie. Use HTTPS in production.
func sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookie,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   r == nil || isHTTPS(r) || isLocalhost(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	}
}

// handleLogout revokes the caller's server-side session (when the token is
// valid and bound to one) and clears the cookie. It always answers 204 so a
// stale/expired token can still "log out"; a cookie-authenticated logout must
// pass the CSRF checks so other sites cannot sign users out.
func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token, fromCookie := requestToken(r)
	if fromCookie && !csrfSafe(r) {
		writeErrCode(w, http.StatusForbidden, "csrf_rejected", "cross-site request rejected")
		return
	}
	if token != "" && s.acct != nil {
		if uid, _, sid, err := s.signer.verifySession(token); err == nil && sid != "" {
			if err := s.acct.DeleteSession(r.Context(), uid, sid); err != nil && !errors.Is(err, contracts.ErrNotFound) {
				writeErr(w, http.StatusInternalServerError, "could not end session")
				return
			}
		}
	}
	http.SetCookie(w, sessionCookie(r, "", -1))
	w.WriteHeader(http.StatusNoContent)
}

// maxSessionsPerUser bounds live sessions per account; the least recently
// used are pruned when a new one is created.
const maxSessionsPerUser = 50

const maxUserAgentLen = 256

// issueSession creates a server-side session (when an account store is
// wired), signs a token bound to it, sets the HttpOnly cookie and returns the
// token in the body for script (Bearer) clients. Browsers should ignore the
// body token and rely on the cookie.
func (s *server) issueSession(w http.ResponseWriter, r *http.Request, status int, user contracts.User) {
	var token string
	if s.acct != nil {
		now := time.Now().UTC()
		ua := r.UserAgent()
		if len(ua) > maxUserAgentLen {
			ua = ua[:maxUserAgentLen]
		}
		sess := accountstore.Session{ID: newSessionID(), UserID: user.ID, UserAgent: ua, CreatedAt: now, LastSeen: now}
		if err := s.acct.CreateSession(r.Context(), sess, maxSessionsPerUser, now.Add(-sessionTTL)); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not create session")
			return
		}
		token = s.signer.issueSession(user.ID, sess.ID)
	} else {
		token = s.signer.issue(user.ID)
	}
	http.SetCookie(w, sessionCookie(r, token, int(sessionTTL/time.Second)))
	writeJSON(w, status, authResponse{Token: token, User: toUserView(user)})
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

// appendAndPublish persists an event to the per-user log and, when a live
// publisher is wired, fans it out to connected clients. The seq_id assigned by
// the store is reflected back onto the event before publishing. Reserved for
// the node/chat routes that will emit events.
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

// isLocalhost reports a request addressed to localhost, where browsers accept
// Secure cookies over plain HTTP during development.
func isLocalhost(r *http.Request) bool {
	h := r.Host
	if i := strings.LastIndex(h, ":"); i > 0 && !strings.HasSuffix(h, "]") {
		h = h[:i]
	}
	return h == "localhost" || h == "127.0.0.1" || h == "[::1]"
}
