package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/templates"
)

// Team sharing for saved templates. Synus has no teams/orgs, so "Team" is an
// allow-list of account emails the owner shares a template with.
//
// No account-existence oracle: a share is stored under the normalized
// (trimmed, lower-cased) email the owner typed, whether or not an account has
// it. Adding an unknown, own or already-shared email all answer the same 200
// and the owner's list shows exactly what they typed. A recipient is whoever
// holds an account with that email, VERIFIED as their security email, when they
// read (the store matches account_email, never users.email), and can only read
// the manifest through the install review flow (source "team"); the shared list
// carries a summary only. The owner can revoke at any time. Trade-off: an
// account created later with a shared email gains access, which is what the
// owner asked for by typing that email; it relies on login emails being the
// account's identity.
//
// Visibility is three-way: private, team or link. PUT /visibility is
// exclusive (team replaces the allow-list and revokes the link; link and
// private clear the allow-list). Creating a public link through POST /link is
// not: it keeps existing shares, and the link wins for display.

const maxSharesPerTemplate = 25

type shareView struct {
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

// sharedTemplateView is the recipient's list row: a summary only. The full
// manifest (instructions, memories, routine prompts) is never sent here; the
// install review loads it with shared_id. Summary keeps the `manifest` key the
// web list already reads (description), with no instruction/memory/routine text.
type sharedTemplateView struct {
	ID        string                `json:"id"`
	Name      string                `json:"name"`
	OwnerName string                `json:"owner_name"`
	Summary   sharedManifestSummary `json:"manifest"`
	UpdatedAt time.Time             `json:"updated_at"`
}

type sharedManifestSummary struct {
	Name        string `json:"name,omitempty"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	Category    string `json:"category,omitempty"`
	Look        any    `json:"look,omitempty"`
	Includes    struct {
		Memories   int `json:"memories"`
		Skills     int `json:"skills"`
		Connectors int `json:"connectors"`
		Routines   int `json:"routines"`
	} `json:"includes"`
}

func summarizeManifest(raw []byte) sharedManifestSummary {
	var sum sharedManifestSummary
	var m templates.Manifest
	if json.Unmarshal(raw, &m) != nil {
		return sum
	}
	sum.Name, sum.Label, sum.Description, sum.Category = m.Name, m.Label, m.Description, m.Category
	sum.Look = m.Look
	sum.Includes.Memories, sum.Includes.Skills = len(m.Memories), len(m.Skills)
	sum.Includes.Connectors, sum.Includes.Routines = len(m.Connectors), len(m.Routines)
	return sum
}

func (s *server) registerTemplateTeam(mux *http.ServeMux, h func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/templates/shared", h(s.handleSharedTemplates))
	mux.Handle("PUT /api/templates/{id}/visibility", h(s.handleTemplateVisibility))
	mux.Handle("POST /api/templates/{id}/shares", h(s.handleAddTemplateShare))
	mux.Handle("DELETE /api/templates/{id}/shares/{uid}", h(s.handleRemoveTemplateShare))
}

func (s *server) shareStore() (contracts.TemplateShareStore, bool) {
	st, ok := s.deps.Store.(contracts.TemplateShareStore)
	return st, ok
}

// fullTemplateView is toTemplateView plus visibility and the allow-list. A
// public link wins for display when both a link and shares exist.
func (s *server) fullTemplateView(ctx context.Context, userID string, t contracts.SavedTemplate) savedTemplateView {
	v := s.toTemplateView(t)
	if st, ok := s.shareStore(); ok {
		if list, err := st.ListTemplateShares(ctx, userID, t.ID); err == nil {
			for _, sh := range list {
				v.SharedWith = append(v.SharedWith, shareView{Email: sh.Email, CreatedAt: sh.CreatedAt})
			}
			if v.Visibility == "private" && len(list) > 0 {
				v.Visibility = "team"
			}
		}
	}
	return v
}

// Share rate limits (per user, counted per newly shared email). Sharing no
// longer looks accounts up, but the cap bounds writes and bulk probing.
const (
	shareEmailsPerMinute = 25
	shareEmailsPerDay    = 100
)

var shareLimiters sync.Map // *server -> [2]Limiter (minute, day)

func (s *server) shareLimiter() [2]Limiter {
	if l, ok := shareLimiters.Load(s); ok {
		return l.([2]Limiter)
	}
	mk := func(name string, max int, window time.Duration) Limiter {
		var l Limiter
		if s.deps.NewLimiter != nil {
			l = s.deps.NewLimiter(name, max, window)
		}
		if l == nil {
			l = newRateLimiter(max, window, loginMaxKeys)
		}
		return l
	}
	got, _ := shareLimiters.LoadOrStore(s, [2]Limiter{
		mk("template_share_min", shareEmailsPerMinute, time.Minute),
		mk("template_share_day", shareEmailsPerDay, 24*time.Hour),
	})
	return got.([2]Limiter)
}

// allowShareEmails charges n emails against the caller's limits.
func (s *server) allowShareEmails(userID string, n int) bool {
	ls := s.shareLimiter()
	for i := 0; i < n; i++ {
		if !ls[0].Allow("user:"+userID) || !ls[1].Allow("user:"+userID) {
			return false
		}
	}
	return true
}

// normalizeShareEmails validates the shape only (never existence), dedupes and
// keeps order. Errors are written.
func normalizeShareEmails(w http.ResponseWriter, in []string) ([]string, bool) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, e := range in {
		e = normalizeEmail(e)
		if e == "" || len(e) > 254 || !strings.Contains(e, "@") {
			writeErrCode(w, http.StatusBadRequest, "invalid_email", "enter a full account email address")
			return nil, false
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out, true
}

// newShareEmails is how many of emails are not in cur.
func newShareEmails(cur []contracts.TemplateShare, emails []string) int {
	have := map[string]bool{}
	for _, c := range cur {
		have[c.Email] = true
	}
	n := 0
	for _, e := range emails {
		if !have[e] {
			n++
		}
	}
	return n
}

// POST /api/templates/{id}/shares {email}
// Always {"ok":true,"template":...} for a well-formed email: unknown, own and
// already-shared emails are indistinguishable.
func (s *server) handleAddTemplateShare(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	st, ok := s.shareStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "team sharing is not available on this hub")
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	emails, ok := normalizeShareEmails(w, []string{in.Email})
	if !ok {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	t, err := svc.Templates.GetTemplate(ctx, userID, r.PathValue("id"))
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	cur, err := st.ListTemplateShares(ctx, userID, t.ID)
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	if n := newShareEmails(cur, emails); n > 0 {
		if len(cur)+n > maxSharesPerTemplate {
			writeErrCode(w, http.StatusConflict, "too_many_shares", "a template can be shared with at most 25 people")
			return
		}
		if !s.allowShareEmails(userID, n) {
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many shares; try again later")
			return
		}
		if err := st.AddTemplateShare(ctx, userID, t.ID, emails[0]); err != nil {
			s.templateErr(w, err, "template")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": s.fullTemplateView(ctx, userID, t)})
}

// DELETE /api/templates/{id}/shares/{email}
func (s *server) handleRemoveTemplateShare(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	st, ok := s.shareStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "team sharing is not available on this hub")
		return
	}
	userID := userIDFrom(r.Context())
	if err := st.RemoveTemplateShare(r.Context(), userID, r.PathValue("id"), normalizeEmail(r.PathValue("uid"))); err != nil {
		s.templateErr(w, err, "share")
		return
	}
	t, err := svc.Templates.GetTemplate(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": s.fullTemplateView(r.Context(), userID, t)})
}

// PUT /api/templates/{id}/visibility {visibility: private|team|link, emails?}
// Exclusive: "team" SETS the allow-list to exactly emails (in one store
// transaction: unlisted shares are removed, new ones added) and revokes the
// link; "link" clears the allow-list; "private" clears both.
func (s *server) handleTemplateVisibility(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	st, ok := s.shareStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "team sharing is not available on this hub")
		return
	}
	var in struct {
		Visibility string   `json:"visibility"`
		Emails     []string `json:"emails"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Visibility != "private" && in.Visibility != "team" && in.Visibility != "link" {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "visibility must be private, team or link")
		return
	}
	if len(in.Emails) > maxSharesPerTemplate {
		writeErrCode(w, http.StatusConflict, "too_many_shares", "a template can be shared with at most 25 people")
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	t, err := svc.Templates.GetTemplate(ctx, userID, r.PathValue("id"))
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	var emails []string // the new allow-list (empty unless team)
	if in.Visibility == "team" {
		// Validate and rate-limit everything first so a bad request changes nothing.
		if emails, ok = normalizeShareEmails(w, in.Emails); !ok {
			return
		}
		if len(emails) == 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "add at least one account email to share with")
			return
		}
		cur, err := st.ListTemplateShares(ctx, userID, t.ID)
		if err != nil {
			s.templateErr(w, err, "template")
			return
		}
		if n := newShareEmails(cur, emails); n > 0 && !s.allowShareEmails(userID, n) {
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many shares; try again later")
			return
		}
	}
	// Two stores, no shared transaction: change the link first (it can fail on a
	// link-id collision), then rewrite the allow-list, and put the link back if
	// that second step fails, so an error leaves the template as it was.
	prev := t
	if in.Visibility == "link" {
		if t.LinkID == "" {
			for i := 0; i < 3; i++ {
				t, err = svc.Templates.SetTemplateLink(ctx, userID, t.ID, newLinkID())
				if !errors.Is(err, contracts.ErrConflict) {
					break
				}
			}
			if err != nil {
				s.templateErr(w, err, "template")
				return
			}
		}
	} else if t.LinkID != "" {
		if t, err = svc.Templates.SetTemplateLink(ctx, userID, t.ID, ""); err != nil {
			s.templateErr(w, err, "template")
			return
		}
	}
	if err := st.SetTemplateShares(ctx, userID, t.ID, emails); err != nil {
		if t.LinkID != prev.LinkID {
			if _, rerr := svc.Templates.SetTemplateLink(ctx, userID, t.ID, prev.LinkID); rerr != nil {
				log.Printf("httpapi: template %s visibility: could not restore link after share error: %v", t.ID, rerr)
			}
		}
		s.templateErr(w, err, "template")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": s.fullTemplateView(ctx, userID, t)})
}

// GET /api/templates/shared — templates teammates shared with the caller.
func (s *server) handleSharedTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.needTemplates(w); !ok {
		return
	}
	out := []sharedTemplateView{}
	if st, ok := s.shareStore(); ok {
		list, err := st.ListTemplatesSharedWith(r.Context(), userIDFrom(r.Context()))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load shared templates")
			return
		}
		names := map[string]string{}
		for _, sh := range list {
			name, seen := names[sh.OwnerID]
			if !seen {
				if u, err := s.deps.Store.UserByID(r.Context(), sh.OwnerID); err == nil {
					name = u.Name
				}
				names[sh.OwnerID] = name
			}
			out = append(out, sharedTemplateView{ID: sh.Template.ID, Name: sh.Template.Name, OwnerName: name, Summary: summarizeManifest(sh.Template.Manifest), UpdatedAt: sh.Template.UpdatedAt})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}
