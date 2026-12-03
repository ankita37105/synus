package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/httpapi/accountstore"
	"github.com/synus/hub/internal/wire"
)

// sessionTouchEvery throttles last_seen writes to one per session per minute.
const sessionTouchEvery = time.Minute

// touchSession refreshes last_seen when it is older than sessionTouchEvery.
// Failures only cost accuracy of the "last active" column, so they are logged.
func (s *server) touchSession(ctx context.Context, sess accountstore.Session) {
	now := time.Now()
	if now.Sub(sess.LastSeen) < sessionTouchEvery {
		return
	}
	if err := s.acct.TouchSession(ctx, sess.ID, now); err != nil {
		log.Printf("httpapi: touch session: %v", err)
	}
}

// needAcct answers 503 when no account store is wired.
func (s *server) needAcct(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.acct == nil {
			writeErr(w, http.StatusServiceUnavailable, "account management is not available on this hub")
			return
		}
		h(w, r)
	})
}

// bootstrapAdmin promotes the first registered user to admin once per
// deployment. Best-effort: failure only delays the promotion to the next
// register/login.
func (s *server) bootstrapAdmin(r *http.Request) {
	if s.acct == nil {
		return
	}
	if ok, err := s.acct.BootstrapAdmin(r.Context()); err != nil {
		log.Printf("httpapi: bootstrap admin: %v", err)
	} else if ok {
		log.Printf("httpapi: first account promoted to admin")
	}
}

// parseAdminEmails normalizes the explicit list, or SYNUS_ADMIN_EMAILS when nil.
func parseAdminEmails(list []string) map[string]bool {
	if list == nil {
		list = strings.FieldsFunc(envcfg.Get("SYNUS_ADMIN_EMAILS"), func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
		})
	}
	out := map[string]bool{}
	for _, e := range list {
		if e = normalizeEmail(e); e != "" {
			out[e] = true
		}
	}
	return out
}

// ---- GET /api/sessions ----

type sessionView struct {
	ID         string `json:"id"`
	CreatedAt  int64  `json:"created_at"`
	LastSeenAt int64  `json:"last_seen_at"`
	UserAgent  string `json:"user_agent"`
	Current    bool   `json:"current"`
}

func (s *server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	ss, err := s.acct.ListSessions(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list sessions")
		return
	}
	cur := sessionIDFrom(r.Context())
	out := make([]sessionView, 0, len(ss))
	for _, se := range ss {
		out = append(out, sessionView{
			ID: se.ID, CreatedAt: se.CreatedAt.Unix(), LastSeenAt: se.LastSeen.Unix(),
			UserAgent: se.UserAgent, Current: se.ID == cur,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

// ---- DELETE /api/sessions/{id} ----

func (s *server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.acct.DeleteSession(r.Context(), userIDFrom(r.Context()), id)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not revoke session")
		return
	}
	if id == sessionIDFrom(r.Context()) {
		http.SetCookie(w, sessionCookie(r, "", -1))
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- POST /api/account/password ----

// maxPasswordBytes is bcrypt's input limit.
const maxPasswordBytes = 72

// reauth verifies the caller's current password, rate limited like login.
// It writes the error response and returns false on failure.
func (s *server) reauth(w http.ResponseWriter, r *http.Request, password string) bool {
	userID := userIDFrom(r.Context())
	if !s.loginLimiter.Allow("ip:"+clientIP(r), "reauth:"+userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; try again later")
		return false
	}
	hash, err := s.acct.PasswordHash(r.Context(), userID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "account no longer exists")
		return false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load account")
		return false
	}
	if !checkPassword(hash, password) {
		writeErrCode(w, http.StatusForbidden, "invalid_password", "current password is incorrect")
		return false
	}
	return true
}

func (s *server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.NewPassword) < 8 || len(in.NewPassword) > maxPasswordBytes {
		writeErrCode(w, http.StatusBadRequest, "weak_password", "new password must be 8-72 characters")
		return
	}
	if !s.reauth(w, r, in.CurrentPassword) {
		return
	}
	hash, err := hashPassword(in.NewPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not hash password")
		return
	}
	userID := userIDFrom(r.Context())
	if err := s.acct.SetPasswordHash(r.Context(), userID, hash); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not change password")
		return
	}
	n, err := s.acct.DeleteUserSessions(r.Context(), userID, sessionIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "password changed but other sessions could not be revoked")
		return
	}
	log.Printf("httpapi: user %s changed password; revoked %d other session(s)", userID, n)
	writeJSON(w, http.StatusOK, map[string]any{"revoked_sessions": n})
}

// ---- DELETE /api/account ----

func (s *server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !s.reauth(w, r, in.Password) {
		return
	}
	userID := userIDFrom(r.Context())
	nodes, err := s.deps.Store.ListNodes(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load servers")
		return
	}
	// Revoke every session first so nothing new is started mid-purge.
	if _, err := s.acct.DeleteUserSessions(r.Context(), userID, ""); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not revoke sessions")
		return
	}
	// Stop in-flight hub runs first so they cannot write after the purge.
	s.StopUser(r.Context(), userID)
	if s.deps.Files != nil {
		if err := s.deps.Files.DeleteUser(r.Context(), userID); err != nil {
			log.Printf("httpapi: delete account %s: files: %v", userID, err)
			writeErr(w, http.StatusInternalServerError, "could not delete account files")
			return
		}
	}
	s.uninstallNodes(r.Context(), nodes)
	if err := s.acct.DeleteUserData(r.Context(), userID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
		log.Printf("httpapi: delete account %s: %v", userID, err)
		writeErr(w, http.StatusInternalServerError, "could not delete account data")
		return
	}
	s.dropNodes(nodes)
	log.Printf("httpapi: user %s deleted their account (%d server(s))", userID, len(nodes))
	http.SetCookie(w, sessionCookie(r, "", -1))
	w.WriteHeader(http.StatusNoContent)
}

// uninstallNodes asks every online node to wipe itself (in parallel, bounded
// to a few seconds overall). Failure is fine: node tokens die with the rows.
func (s *server) uninstallNodes(ctx context.Context, nodes []contracts.Node) {
	for _, n := range nodes {
		if s.deps.Prov != nil {
			s.deps.Prov.Discard(n.ID)
		}
	}
	if s.deps.Link == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, n := range nodes {
		if !s.deps.Link.IsOnline(n.ID) {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, _ = s.deps.Link.Request(ctx, id, wire.FrameUninstall, struct{}{}, 5*time.Second)
		}(n.ID)
	}
	wg.Wait()
}

// dropNodes closes any live link connections of the given nodes (an account being deleted) and
// forgets them in the staged rollout: a deleted canary would hold every release.
func (s *server) dropNodes(nodes []contracts.Node) {
	for _, n := range nodes {
		if s.deps.Link != nil {
			s.deps.Link.Drop(n.ID)
		}
		if s.updates != nil {
			s.updates.ForgetNode(n.ID)
		}
	}
}
