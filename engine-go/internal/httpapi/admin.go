package httpapi

// Admin console. Admins see account metadata, counts and announcements only:
// there is deliberately no route that returns secrets, sealed blobs, chat
// content or node tokens (the hub holds no plaintext secrets anyway).

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
)

// isAdmin reports whether the authenticated caller is an admin: the persisted
// flag (bootstrap admin) or an email listed in SYNUS_ADMIN_EMAILS.
func (s *server) isAdmin(ctx context.Context, userID string) (bool, error) {
	if flagsFrom(ctx).IsAdmin {
		return true, nil
	}
	if len(s.adminEmails) == 0 {
		return false, nil
	}
	u, err := s.deps.Store.UserByID(ctx, userID)
	if err != nil {
		return false, err
	}
	return s.adminEmails[normalizeEmail(u.Email)], nil
}

// admin wraps h with session auth plus an admin check (403 otherwise).
func (s *server) admin(h http.HandlerFunc) http.Handler {
	return s.auth(s.needAcct(func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.isAdmin(r.Context(), userIDFrom(r.Context()))
		if err != nil && !errors.Is(err, contracts.ErrNotFound) {
			writeErr(w, http.StatusInternalServerError, "could not check permissions")
			return
		}
		if !ok {
			writeErrCode(w, http.StatusForbidden, "forbidden", "admin only")
			return
		}
		h(w, r)
	}))
}

// ---- GET /api/admin/stats ----

func (s *server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	st, err := s.acct.AdminStats(r.Context(), midnight)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load stats")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":           st.Users,
		"suspended_users": st.SuspendedUsers,
		"nodes":           map[string]int{"online": st.NodesOnline, "total": st.NodesTotal},
		"tasks_today":     st.TasksToday,
		// email_codes is false when the hub has no mailer (SYNUS_SMTP_URL unset).
		"email_codes": s.accountSec() != nil && s.accountSec().MailerEnabled(),
	})
}

// ---- GET /api/admin/users?q=&limit=&offset= ----

type adminUserView struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
	IsAdmin   bool   `json:"is_admin"`
	Suspended bool   `json:"suspended"`
	Nodes     int    `json:"nodes"`
}

func (s *server) toAdminUserView(u accountstore.AdminUser) adminUserView {
	return adminUserView{
		ID: u.ID, Email: u.Email, Name: u.Name, CreatedAt: u.CreatedAt.Unix(),
		IsAdmin: u.IsAdmin || s.adminEmails[normalizeEmail(u.Email)], Suspended: u.Suspended, Nodes: u.Nodes,
	}
}

func queryInt(r *http.Request, key string, def, min, max int) (int, bool) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		return 0, false
	}
	return n, true
}

func (s *server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is too long")
		return
	}
	limit, ok := queryInt(r, "limit", 50, 1, 200)
	if !ok {
		writeErr(w, http.StatusBadRequest, "limit must be 1-200")
		return
	}
	offset, ok := queryInt(r, "offset", 0, 0, 1<<30)
	if !ok {
		writeErr(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return
	}
	us, total, err := s.acct.AdminListUsers(r.Context(), q, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list users")
		return
	}
	out := make([]adminUserView, 0, len(us))
	for _, u := range us {
		out = append(out, s.toAdminUserView(u))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out, "total": total})
}

// ---- POST /api/admin/users/{id}/suspend | /unsuspend ----

func (s *server) handleAdminSuspend(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := userIDFrom(r.Context())
		target := r.PathValue("id")
		u, err := s.acct.AdminGetUser(r.Context(), target)
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load user")
			return
		}
		if suspend && (target == actor || u.IsAdmin || s.adminEmails[normalizeEmail(u.Email)]) {
			writeErrCode(w, http.StatusConflict, "cannot_suspend_admin", "admins cannot be suspended")
			return
		}
		if err := s.acct.SetSuspended(r.Context(), target, suspend); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not update user")
			return
		}
		if suspend {
			// Kill every session and live node link: the user is signed out
			// everywhere and their servers receive no new runs.
			if _, err := s.acct.DeleteUserSessions(r.Context(), target, ""); err != nil {
				writeErr(w, http.StatusInternalServerError, "suspended, but sessions could not be revoked")
				return
			}
			if nodes, err := s.deps.Store.ListNodes(r.Context(), target); err == nil {
				s.dropNodes(nodes)
			} else {
				log.Printf("httpapi: suspend %s: list nodes: %v", target, err)
			}
		}
		log.Printf("httpapi: admin %s set suspended=%v on user %s", actor, suspend, target)
		u.Suspended = suspend
		writeJSON(w, http.StatusOK, s.toAdminUserView(u))
	}
}

// ---- announcements ----

const (
	maxAnnTitle = 120
	maxAnnBody  = 4000
)

type announcementView struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Level     string `json:"level"`
	Active    bool   `json:"active"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func toAnnView(a accountstore.Announcement) announcementView {
	return announcementView{
		ID: a.ID, Title: a.Title, Body: a.Body, Level: a.Level, Active: a.Active,
		CreatedAt: a.CreatedAt.Unix(), UpdatedAt: a.UpdatedAt.Unix(),
	}
}

func annList(as []accountstore.Announcement) []announcementView {
	out := make([]announcementView, 0, len(as))
	for _, a := range as {
		out = append(out, toAnnView(a))
	}
	return out
}

// validateAnn checks the provided fields; it writes the error and returns false.
func validateAnn(w http.ResponseWriter, title, body, level *string) bool {
	if title != nil {
		*title = strings.TrimSpace(*title)
		if *title == "" || utf8.RuneCountInString(*title) > maxAnnTitle {
			writeErrCode(w, http.StatusBadRequest, "invalid_title", "title must be 1-120 characters")
			return false
		}
	}
	if body != nil && utf8.RuneCountInString(*body) > maxAnnBody {
		writeErrCode(w, http.StatusBadRequest, "invalid_body", "body must be at most 4000 characters")
		return false
	}
	if level != nil && *level != accountstore.LevelInfo && *level != accountstore.LevelWarn {
		writeErrCode(w, http.StatusBadRequest, "invalid_level", "level must be info or warn")
		return false
	}
	return true
}

// GET /api/announcements (any logged-in user): active ones only.
func (s *server) handlePublicAnnouncements(w http.ResponseWriter, r *http.Request) {
	as, err := s.acct.ListAnnouncements(r.Context(), true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load announcements")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": annList(as)})
}

func (s *server) handleAdminListAnnouncements(w http.ResponseWriter, r *http.Request) {
	as, err := s.acct.ListAnnouncements(r.Context(), false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load announcements")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": annList(as)})
}

func (s *server) handleAdminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Level  string `json:"level"`
		Active *bool  `json:"active"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Level == "" {
		in.Level = accountstore.LevelInfo
	}
	if !validateAnn(w, &in.Title, &in.Body, &in.Level) {
		return
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	now := time.Now().UTC()
	a, err := s.acct.CreateAnnouncement(r.Context(), accountstore.Announcement{
		ID: randomID("ann"), Title: in.Title, Body: in.Body, Level: in.Level, Active: active,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create announcement")
		return
	}
	log.Printf("httpapi: admin %s created announcement %s", userIDFrom(r.Context()), a.ID)
	writeJSON(w, http.StatusCreated, toAnnView(a))
}

func (s *server) handleAdminUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title  *string `json:"title"`
		Body   *string `json:"body"`
		Level  *string `json:"level"`
		Active *bool   `json:"active"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validateAnn(w, in.Title, in.Body, in.Level) {
		return
	}
	a, err := s.acct.UpdateAnnouncement(r.Context(), r.PathValue("id"), accountstore.AnnouncementPatch{
		Title: in.Title, Body: in.Body, Level: in.Level, Active: in.Active,
	}, time.Now().UTC())
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "announcement not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not update announcement")
		return
	}
	writeJSON(w, http.StatusOK, toAnnView(a))
}

func (s *server) handleAdminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	err := s.acct.DeleteAnnouncement(r.Context(), r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "announcement not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not delete announcement")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
