package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/skills"
	"github.com/synus/hub/internal/templates"
)

// Bot templates (Phase 5): export a bot as an open synus.bot/v1 manifest,
// share it on an unlisted revocable link, install templates from the
// built-in gallery, a link or a file, and the "New bot" interview proposal.
// Spec: docs/specs/BOT-TEMPLATES.md. Needs a store with contracts.BotStore
// and contracts.TemplateStore (501 otherwise).

const (
	maxTemplatesPerUser = 200
	publicTemplateMax   = 60 // public /t reads per IP per minute
)

var (
	tplSkillsOnce sync.Once
	tplSkills     *skills.Index
)

func (s *server) registerTemplates(mux *http.ServeMux) {
	s.tplLimiter = newRateLimiter(publicTemplateMax, time.Minute, loginMaxKeys)
	if s.deps.NewLimiter != nil {
		if l := s.deps.NewLimiter("template_public", publicTemplateMax, time.Minute); l != nil {
			s.tplLimiter = l
		}
	}
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/templates/gallery", h(s.handleTemplateGallery))
	mux.Handle("POST /api/bots/{id}/template", h(s.handleExportBot))
	mux.Handle("GET /api/templates", h(s.handleListTemplates))
	mux.Handle("GET /api/templates/{id}", h(s.handleGetTemplate))
	mux.Handle("DELETE /api/templates/{id}", h(s.handleDeleteTemplate))
	mux.Handle("POST /api/templates/{id}/link", h(s.handleTemplateLink))
	mux.Handle("DELETE /api/templates/{id}/link", h(s.handleRevokeTemplateLink))
	s.registerTemplateTeam(mux, h)
	mux.Handle("POST /api/templates/preview", h(s.handleTemplatePreview))
	mux.Handle("POST /api/templates/install", h(s.handleTemplateInstall))
	mux.Handle("POST /api/templates/propose", h(s.handleTemplatePropose))
	// Public, read-only.
	mux.HandleFunc("GET /api/t/{link}", s.handlePublicTemplate)
	mux.HandleFunc("GET /t/{link}", s.handlePublicTemplatePage)
}

// templateSvc builds the service over the configured stores.
func (s *server) templateSvc() (*templates.Service, bool) {
	bs, ok := s.botStore()
	if !ok {
		return nil, false
	}
	ts, ok := s.deps.Store.(contracts.TemplateStore)
	if !ok {
		return nil, false
	}
	svc := &templates.Service{Bots: bs, Templates: ts, Routines: s.templateRoutinesFor()}
	if ms, ok := s.deps.Store.(contracts.MemoryStore); ok {
		svc.Memory = ms
	}
	ix := s.skills
	if ix == nil {
		tplSkillsOnce.Do(func() {
			if dir := skills.ResolveDir(envcfg.Get("SYNUS_SKILLS_DIR")); dir != "" {
				tplSkills, _ = skills.Load(dir)
			}
		})
		ix = tplSkills
	}
	if ix != nil && ix.Len() > 0 {
		svc.SkillKnown = func(slug string) bool { _, ok := ix.Get(slug); return ok }
	}
	svc.CatalogName = func(id string) (string, bool) {
		for _, e := range s.templateCatalog() {
			if e.ID == id {
				return e.Name, true
			}
		}
		return "", false
	}
	svc.Connected = func(ctx context.Context, userID string) (map[string]bool, error) {
		out := map[string]bool{}
		m := s.mgr()
		if m == nil {
			return out, nil
		}
		list, err := m.List(ctx, userID)
		if err != nil {
			return out, nil // the review still works; everything shows as "to connect"
		}
		for _, c := range list {
			if c.CatalogID != "" && c.Status != connectors.StatusExpired {
				out[c.CatalogID] = true
			}
		}
		return out, nil
	}
	svc.Servers = func(ctx context.Context, userID string) ([]string, []string) {
		nodes, err := s.deps.Store.ListNodes(ctx, userID)
		if err != nil {
			return nil, nil
		}
		var ids, names []string
		for _, n := range nodes {
			ids = append(ids, n.ID)
			names = append(names, n.Name, n.Host)
		}
		return ids, names
	}
	return svc, true
}

func (s *server) templateCatalog() []connectors.CatalogEntry {
	if m := s.mgr(); m != nil {
		return m.Catalog()
	}
	return connectors.EmbeddedCatalog()
}

// findConnector resolves an app name or id to a catalog id.
func (s *server) findConnector(q string) (string, bool) {
	q = strings.TrimSpace(strings.ToLower(q))
	if q == "" {
		return "", false
	}
	cat := s.templateCatalog()
	for _, e := range cat {
		if strings.ToLower(e.ID) == q || strings.ToLower(e.Name) == q {
			return e.ID, true
		}
		for _, a := range e.Aliases {
			if strings.ToLower(a) == q {
				return e.ID, true
			}
		}
	}
	// "gmail" -> "Gmail MCP": the first entry whose name starts with the word.
	for _, e := range cat {
		n := strings.ToLower(e.Name)
		if strings.HasPrefix(n, q+" ") || strings.HasPrefix(strings.ToLower(e.ID), q+"-") {
			return e.ID, true
		}
	}
	return "", false
}

func (s *server) needTemplates(w http.ResponseWriter) (*templates.Service, bool) {
	svc, ok := s.templateSvc()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "templates are not available on this hub")
	}
	return svc, ok
}

func (s *server) templateErr(w http.ResponseWriter, err error, what string) {
	var se *templates.SecretError
	switch {
	case errors.As(err, &se):
		writeErrDetail(w, http.StatusUnprocessableEntity, "secret_found",
			"This bot has something that looks like a secret. Remove it from the bot, then share again.",
			map[string]any{"findings": se.Findings})
	case errors.Is(err, templates.ErrInvalid):
		writeErrCode(w, http.StatusBadRequest, "invalid_template", strings.TrimPrefix(err.Error(), templates.ErrInvalid.Error()+": "))
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", what+" not found")
	default:
		log.Printf("templates: %s: %v", what, err)
		writeErr(w, http.StatusInternalServerError, "something went wrong with the "+what)
	}
}

// ---- views ----

type savedTemplateView struct {
	ID        string          `json:"id"`
	BotID     string          `json:"bot_id"`
	Name      string          `json:"name"`
	LinkID    *string         `json:"link_id"`
	URL       *string         `json:"url"`
	Manifest  json.RawMessage `json:"manifest"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	// Visibility is "private", "team" (shared with the accounts in SharedWith)
	// or "link" (unlisted public link). Filled by the list/get/visibility handlers.
	Visibility string      `json:"visibility"`
	SharedWith []shareView `json:"shared_with"`
}

func (s *server) templateURL(link string) string {
	return strings.TrimRight(s.deps.PublicURL, "/") + "/t/" + link
}

func (s *server) toTemplateView(t contracts.SavedTemplate) savedTemplateView {
	v := savedTemplateView{Visibility: "private", SharedWith: []shareView{}, ID: t.ID, BotID: t.BotID, Name: t.Name, Manifest: json.RawMessage(t.Manifest), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
	if len(v.Manifest) == 0 || !json.Valid(v.Manifest) {
		v.Manifest = json.RawMessage("null")
	}
	if t.LinkID != "" {
		l, u := t.LinkID, s.templateURL(t.LinkID)
		v.LinkID, v.URL = &l, &u
		v.Visibility = "link"
	}
	return v
}

// ---- handlers ----

// GET /api/templates/gallery
func (s *server) handleTemplateGallery(w http.ResponseWriter, r *http.Request) {
	list, err := templates.Gallery()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the template gallery is broken: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": list})
}

type exportRequest struct {
	MemoryIDs   []string `json:"memory_ids"`
	Skills      []string `json:"skills"`
	Connectors  []string `json:"connectors"`
	Routines    *bool    `json:"routines"`
	Description *string  `json:"description"`
	Category    *string  `json:"category"`
}

// POST /api/bots/{id}/template
func (s *server) handleExportBot(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	var in exportRequest
	if !decodeJSONOptional(w, r, &in) {
		return
	}
	userID := userIDFrom(r.Context())
	if list, err := svc.Templates.ListTemplates(r.Context(), userID); err == nil && len(list) >= maxTemplatesPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_templates", "you have reached the template limit (200); delete some first")
		return
	}
	t, _, stripped, err := svc.Export(r.Context(), userID, r.PathValue("id"), templates.ExportOptions{
		MemoryIDs: in.MemoryIDs, Skills: in.Skills, Connectors: in.Connectors,
		Routines: in.Routines, Description: in.Description, Category: in.Category,
	})
	if err != nil {
		s.templateErr(w, err, "bot")
		return
	}
	if stripped == nil {
		stripped = []templates.Finding{}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"template": s.toTemplateView(t), "stripped": stripped})
}

// GET /api/templates
func (s *server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	list, err := svc.Templates.ListTemplates(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load templates")
		return
	}
	out := make([]savedTemplateView, 0, len(list))
	for _, t := range list {
		out = append(out, s.fullTemplateView(r.Context(), userIDFrom(r.Context()), t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}

// GET /api/templates/{id}
func (s *server) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	t, err := svc.Templates.GetTemplate(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	writeJSON(w, http.StatusOK, s.fullTemplateView(r.Context(), userIDFrom(r.Context()), t))
}

// DELETE /api/templates/{id}
func (s *server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	if err := svc.Templates.DeleteTemplate(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err != nil {
		s.templateErr(w, err, "template")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func newLinkID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// POST /api/templates/{id}/link — create (or return) the unlisted link.
func (s *server) handleTemplateLink(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	t, err := svc.Templates.GetTemplate(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	if t.LinkID == "" {
		for i := 0; i < 3; i++ {
			t, err = svc.Templates.SetTemplateLink(r.Context(), userID, t.ID, newLinkID())
			if !errors.Is(err, contracts.ErrConflict) {
				break
			}
		}
		if err != nil {
			s.templateErr(w, err, "template")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"link_id": t.LinkID, "url": s.templateURL(t.LinkID), "template": s.fullTemplateView(r.Context(), userID, t)})
}

// DELETE /api/templates/{id}/link — stop sharing.
func (s *server) handleRevokeTemplateLink(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	t, err := svc.Templates.SetTemplateLink(r.Context(), userIDFrom(r.Context()), r.PathValue("id"), "")
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"template": s.fullTemplateView(r.Context(), userIDFrom(r.Context()), t)})
}

type templateSourceRequest struct {
	Slug     string          `json:"slug"`
	LinkID   string          `json:"link_id"`
	SharedID string          `json:"shared_id"` // a template a teammate shared with the caller
	Manifest json.RawMessage `json:"manifest"`
	Source   string          `json:"source"`
	Name     string          `json:"name"`
}

// linkFrom accepts a bare link id or a pasted URL ending in /t/{id}.
func linkFrom(s string) string {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Path != "" && strings.Contains(u.Path, "/t/") {
		s = u.Path[strings.LastIndex(u.Path, "/t/")+3:]
	}
	s = strings.Trim(s, "/")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return s
}

// resolveSource loads the manifest a preview / install refers to.
func (s *server) resolveSource(w http.ResponseWriter, r *http.Request, svc *templates.Service, in templateSourceRequest) (templates.Manifest, string, string, bool) {
	n := 0
	for _, set := range []bool{in.Slug != "", in.LinkID != "", in.SharedID != "", len(in.Manifest) > 0 && string(in.Manifest) != "null"} {
		if set {
			n++
		}
	}
	if n != 1 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "send exactly one of slug, link_id or manifest")
		return templates.Manifest{}, "", "", false
	}
	switch {
	case in.Slug != "":
		m, ok := templates.GalleryTemplate(in.Slug)
		if !ok {
			writeErrCode(w, http.StatusNotFound, "not_found", "no such starter template")
			return templates.Manifest{}, "", "", false
		}
		return m, contracts.TemplateSourceGallery, m.Slug, true
	case in.SharedID != "":
		st, ok := s.deps.Store.(contracts.TemplateShareStore)
		if !ok {
			writeErrCode(w, http.StatusNotImplemented, "not_implemented", "team sharing is not available on this hub")
			return templates.Manifest{}, "", "", false
		}
		sh, err := st.SharedTemplateFor(r.Context(), userIDFrom(r.Context()), in.SharedID)
		if err != nil {
			s.templateErr(w, err, "shared template")
			return templates.Manifest{}, "", "", false
		}
		m, err := templates.Parse(sh.Template.Manifest)
		if err != nil {
			s.templateErr(w, err, "shared template")
			return templates.Manifest{}, "", "", false
		}
		return m, contracts.TemplateSourceTeam, sh.Template.ID, true
	case in.LinkID != "":
		link := linkFrom(in.LinkID)
		t, err := svc.Templates.TemplateByLink(r.Context(), link)
		if err != nil {
			s.templateErr(w, err, "shared template")
			return templates.Manifest{}, "", "", false
		}
		m, err := templates.Parse(t.Manifest)
		if err != nil {
			s.templateErr(w, err, "shared template")
			return templates.Manifest{}, "", "", false
		}
		return m, contracts.TemplateSourceLink, link, true
	}
	m, err := templates.Parse(in.Manifest)
	if err != nil {
		s.templateErr(w, err, "template")
		return templates.Manifest{}, "", "", false
	}
	src := contracts.TemplateSourceFile
	if in.Source == contracts.TemplateSourceChat {
		src = contracts.TemplateSourceChat
	}
	return m, src, "", true
}

func decodeTemplateBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, templates.MaxFileBytes+4<<10)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErrCode(w, http.StatusRequestEntityTooLarge, "too_large", "the template file is larger than 256 KB")
			return false
		}
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// POST /api/templates/preview — the install review; nothing is created.
func (s *server) handleTemplatePreview(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	var in templateSourceRequest
	if !decodeTemplateBody(w, r, &in) {
		return
	}
	m, src, _, ok := s.resolveSource(w, r, svc, in)
	if !ok {
		return
	}
	rv, err := svc.Review(r.Context(), userIDFrom(r.Context()), m, src)
	if err != nil {
		s.templateErr(w, err, "template")
		return
	}
	writeJSON(w, http.StatusOK, rv)
}

type installResponse struct {
	templates.InstallResult
	Bot botView `json:"bot"`
}

// POST /api/templates/install — create a bot from a template.
func (s *server) handleTemplateInstall(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	var in templateSourceRequest
	if !decodeTemplateBody(w, r, &in) {
		return
	}
	m, src, ref, ok := s.resolveSource(w, r, svc, in)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	if _, err := svc.Bots.DefaultBot(r.Context(), userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	all, err := svc.Bots.ListBots(r.Context(), userID, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	if len(all) >= maxBotsPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_bots", "you have reached the bot limit (200)")
		return
	}
	res, err := svc.Install(r.Context(), userID, m, src, ref, in.Name)
	if err != nil {
		if res.Bot.ID != "" {
			// The bot exists; tell the panel so it shows up, then report.
			s.emitBot(r.Context(), userID, res.Bot)
		}
		s.templateErr(w, err, "template")
		return
	}
	s.emitBot(r.Context(), userID, res.Bot)
	writeJSON(w, http.StatusCreated, installResponse{InstallResult: res, Bot: toBotView(res.Bot)})
}

// POST /api/templates/propose — the New-bot interview proposal.
func (s *server) handleTemplatePropose(w http.ResponseWriter, r *http.Request) {
	var in templates.Answers
	if !decodeJSON(w, r, &in) {
		return
	}
	m, basedOn, err := templates.Propose(in, s.findConnector)
	if err != nil {
		s.templateErr(w, err, "proposal")
		return
	}
	out := map[string]any{"manifest": m}
	if basedOn != "" {
		out["based_on"] = basedOn
	}
	writeJSON(w, http.StatusOK, out)
}

// publicTemplate looks a shared template up for the public routes.
func (s *server) publicTemplate(w http.ResponseWriter, r *http.Request) (contracts.SavedTemplate, templates.Manifest, bool) {
	if s.tplLimiter != nil && !s.tplLimiter.Allow("ip:"+clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many requests; try again in a minute")
		return contracts.SavedTemplate{}, templates.Manifest{}, false
	}
	ts, ok := s.deps.Store.(contracts.TemplateStore)
	if !ok {
		writeErrCode(w, http.StatusNotFound, "not_found", "template not found")
		return contracts.SavedTemplate{}, templates.Manifest{}, false
	}
	t, err := ts.TemplateByLink(r.Context(), r.PathValue("link"))
	if err != nil {
		writeErrCode(w, http.StatusNotFound, "not_found", "this template is not shared (any more)")
		return contracts.SavedTemplate{}, templates.Manifest{}, false
	}
	m, err := templates.Parse(t.Manifest)
	if err != nil {
		writeErrCode(w, http.StatusNotFound, "not_found", "template not found")
		return contracts.SavedTemplate{}, templates.Manifest{}, false
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store") // a revoked link must stop at once
	h.Set("X-Robots-Tag", "noindex, nofollow")
	return t, m, true
}

// GET /api/t/{link} — public read-only manifest.
func (s *server) handlePublicTemplate(w http.ResponseWriter, r *http.Request) {
	t, m, ok := s.publicTemplate(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"manifest": m, "updated_at": t.UpdatedAt})
}

// GET /t/{link} — the manifest as a download when JSON is asked for,
// otherwise the web app's read-only page.
func (s *server) handlePublicTemplatePage(w http.ResponseWriter, r *http.Request) {
	wantJSON := r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json")
	if !wantJSON {
		if spa, ok := webHandler(); ok {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			spa.ServeHTTP(w, r)
			return
		}
	}
	_, m, ok := s.publicTemplate(w, r)
	if !ok {
		return
	}
	name := m.Slug
	if name == "" {
		name = "template"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.synus.json"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(m.JSON())
}
