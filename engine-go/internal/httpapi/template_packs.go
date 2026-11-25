package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/templates"
)

// Setup packs (Phase 7): synus.pack/v1 = folders + bot templates installed
// together. Gallery of packs, review (nothing created), install (every
// routine DISABLED) and export of a folder as a pack. Spec:
// docs/specs/BOT-TEMPLATES.md ("Setup packs").

func (s *server) registerTemplatePacks(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/templates/packs", h(s.handlePackGallery))
	mux.Handle("POST /api/templates/packs/preview", h(s.handlePackPreview))
	mux.Handle("POST /api/templates/packs/install", h(s.handlePackInstall))
	mux.Handle("POST /api/bot-folders/{id}/pack", h(s.handleExportFolderPack))
}

// GET /api/templates/packs — the built-in packs, starters resolved.
func (s *server) handlePackGallery(w http.ResponseWriter, r *http.Request) {
	list, err := templates.PackGallery()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the pack gallery is broken: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"packs": list})
}

type packSourceRequest struct {
	Slug     string          `json:"slug"`
	Manifest json.RawMessage `json:"manifest"`
}

// resolvePackSource loads the pack a preview / install refers to.
func (s *server) resolvePackSource(w http.ResponseWriter, in packSourceRequest) (templates.Pack, string, bool) {
	hasManifest := len(in.Manifest) > 0 && string(in.Manifest) != "null"
	if (in.Slug != "") == hasManifest {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "send exactly one of slug or manifest")
		return templates.Pack{}, "", false
	}
	if in.Slug != "" {
		p, ok := templates.GalleryPackSource(in.Slug)
		if !ok {
			writeErrCode(w, http.StatusNotFound, "not_found", "no such setup pack")
			return templates.Pack{}, "", false
		}
		return p, contracts.TemplateSourceGallery, true
	}
	p, err := templates.ParsePack(in.Manifest)
	if err != nil {
		s.templateErr(w, err, "setup pack")
		return templates.Pack{}, "", false
	}
	return p, contracts.TemplateSourceFile, true
}

func decodePackBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, templates.MaxPackFileBytes+4<<10)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErrCode(w, http.StatusRequestEntityTooLarge, "too_large", "the setup pack file is larger than 1 MB")
			return false
		}
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// POST /api/templates/packs/preview — the pack install review; nothing is created.
func (s *server) handlePackPreview(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	var in packSourceRequest
	if !decodePackBody(w, r, &in) {
		return
	}
	p, src, ok := s.resolvePackSource(w, in)
	if !ok {
		return
	}
	rv, err := svc.ReviewPack(r.Context(), userIDFrom(r.Context()), p, src)
	if err != nil {
		s.templateErr(w, err, "setup pack")
		return
	}
	writeJSON(w, http.StatusOK, rv)
}

type packBotResponse struct {
	Folder            string                    `json:"folder"`
	FolderID          string                    `json:"folder_id"`
	Bot               botView                   `json:"bot"`
	InstallID         string                    `json:"install_id"`
	MemoriesAdded     int                       `json:"memories_added"`
	Routines          []templates.RoutineResult `json:"routines"`
	MissingConnectors []templates.ConnectorInfo `json:"missing_connectors"`
}

type packInstallResponse struct {
	Pack              templates.Pack               `json:"pack"`
	Folders           []templates.PackFolderResult `json:"folders"`
	Bots              []packBotResponse            `json:"bots"`
	MissingConnectors []templates.ConnectorInfo    `json:"missing_connectors"`
	Warnings          []string                     `json:"warnings"`
}

func toPackResponse(res templates.PackInstallResult) packInstallResponse {
	out := packInstallResponse{Pack: res.Pack, Folders: res.Folders, Bots: []packBotResponse{}, MissingConnectors: res.MissingConnectors, Warnings: res.Warnings}
	if out.Folders == nil {
		out.Folders = []templates.PackFolderResult{}
	}
	if out.MissingConnectors == nil {
		out.MissingConnectors = []templates.ConnectorInfo{}
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	for _, b := range res.Bots {
		pb := packBotResponse{
			Folder: b.Folder, FolderID: b.FolderID, Bot: toBotView(b.Bot), InstallID: b.InstallID,
			MemoriesAdded: b.MemoriesAdded, Routines: b.Routines, MissingConnectors: b.MissingConnectors,
		}
		if pb.Routines == nil {
			pb.Routines = []templates.RoutineResult{}
		}
		if pb.MissingConnectors == nil {
			pb.MissingConnectors = []templates.ConnectorInfo{}
		}
		out.Bots = append(out.Bots, pb)
	}
	return out
}

// emitPack tells the panel about every folder and bot an install created.
func (s *server) emitPack(r *http.Request, userID string, res templates.PackInstallResult) {
	for _, f := range res.Folders {
		if f.Created {
			s.emitUser(r.Context(), userID, kindBotFolderUpdate, botFolderView{ID: f.ID, Name: f.Name})
		}
	}
	for _, b := range res.Bots {
		s.emitBot(r.Context(), userID, b.Bot)
	}
}

// POST /api/templates/packs/install — create the folders and bots of a pack.
func (s *server) handlePackInstall(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	var in packSourceRequest
	if !decodePackBody(w, r, &in) {
		return
	}
	p, src, ok := s.resolvePackSource(w, in)
	if !ok {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	// Review first: an invalid pack fails here and nothing is created.
	rv, err := svc.ReviewPack(ctx, userID, p, src)
	if err != nil {
		s.templateErr(w, err, "setup pack")
		return
	}
	if _, err := svc.Bots.DefaultBot(ctx, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	all, err := svc.Bots.ListBots(ctx, userID, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	if len(all)+len(rv.Bots) > maxBotsPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_bots", "this pack would go over the bot limit (200)")
		return
	}
	fs, err := svc.Bots.ListBotFolders(ctx, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return
	}
	newFolders := 0
	for _, f := range rv.Folders {
		if !f.Exists {
			newFolders++
		}
	}
	if len(fs)+newFolders > maxBotFoldersPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_folders", "this pack would go over the folder limit (50)")
		return
	}

	res, err := svc.InstallPack(ctx, userID, p, src)
	s.emitPack(r, userID, res) // whatever was created shows up, even on failure
	if err != nil {
		var pe *templates.PackInstallError
		if errors.As(err, &pe) {
			log.Printf("templates: pack install stopped at bot %d: %v", pe.Index+1, pe.Err)
			writeErrDetail(w, http.StatusInternalServerError, "pack_install_failed",
				"The pack was only partly added. "+pe.Name+" and the bots after it were not created. Nothing was switched on.",
				map[string]any{"failed_bot": pe.Name, "failed_index": pe.Index, "created": toPackResponse(res)})
			return
		}
		s.templateErr(w, err, "setup pack")
		return
	}
	writeJSON(w, http.StatusCreated, toPackResponse(res))
}

// POST /api/bot-folders/{id}/pack — export a folder as a synus.pack/v1 file.
// Every bot is scanned like a single export; a hard secret refuses it all.
func (s *server) handleExportFolderPack(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.needTemplates(w)
	if !ok {
		return
	}
	p, stripped, err := svc.ExportFolder(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		s.templateErr(w, err, "folder")
		return
	}
	if stripped == nil {
		stripped = []templates.Finding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pack": p, "stripped": stripped})
}
