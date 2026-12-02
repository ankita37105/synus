package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

// Bots (Phase 1): named, long-lived bots, each with a main chat (its DM
// thread) plus extra threads, grouped in sidebar folders. See docs/SYNUS-API.md
// "Bots". The routes need a store that implements contracts.BotStore; without
// one they answer 501 not_implemented.

const (
	maxBotNameLen         = 40
	maxBotLabelLen        = 24
	maxBotInstructionsLen = 8000
	maxBotFolderNameLen   = 40
	maxBotModelLen        = 200
	maxBotsPerUser        = 200
	maxBotFoldersPerUser  = 50

	// Sync event kinds (user scoped, thread_id empty).
	kindBotUpdate       = "bot_update"
	kindBotFolderUpdate = "bot_folder_update"
)

var botShapes = map[string]bool{
	"orb": true, "square": true, "blob": true, "spark": true,
	"diamond": true, "hex": true, "petal": true, "ring": true,
}

// botPaletteHex is the hex of each palette index (web tokens --av-1..--av-10),
// used by the GET /api/agent compatibility view and to map a legacy hex colour.
var botPaletteHex = [11]string{"", "#f97316", "#e8706a", "#eab308", "#22c55e", "#14b8a6", "#2f7bff", "#8b5cf6", "#ec4899", "#c9a27e", "#a1a1a1"}

func (s *server) botStore() (contracts.BotStore, bool) {
	bs, ok := s.deps.Store.(contracts.BotStore)
	return bs, ok
}

// needBots answers 501 when the store has no bot support.
func (s *server) needBots(w http.ResponseWriter) (contracts.BotStore, bool) {
	bs, ok := s.botStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "bots are not available on this hub")
	}
	return bs, ok
}

// ---- JSON views ----

type botAvatarJSON struct {
	Shape       string `json:"shape"`
	Color       int    `json:"color"`
	LegacyColor string `json:"legacy_color,omitempty"`
}

type botView struct {
	ID           string        `json:"id"`
	Handle       string        `json:"handle"`
	Name         string        `json:"name"`
	Label        string        `json:"label"`
	Instructions string        `json:"instructions"`
	Avatar       botAvatarJSON `json:"avatar"`
	FolderID     *string       `json:"folder_id"`
	ProjectID    *string       `json:"project_id"`
	Pinned       bool          `json:"pinned"`
	Hidden       bool          `json:"hidden"`
	Sort         int           `json:"sort"`
	Model        string        `json:"model"`
	NodeID       string        `json:"node_id"`
	Notify       bool          `json:"notify"`
	IsDefault    bool          `json:"is_default"`
	DMThreadID   *string       `json:"dm_thread_id"`
	MemoryPolicy string        `json:"memory_policy"`
	CreatedAt    int64         `json:"created_at"`
	UpdatedAt    int64         `json:"updated_at"`
	ArchivedAt   *int64        `json:"archived_at"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toBotView(b contracts.Bot) botView {
	v := botView{
		ID: b.ID, Handle: b.Handle, Name: b.Name, Label: b.Label, Instructions: b.Instructions,
		Avatar:   botAvatarJSON{Shape: b.Avatar.Shape, Color: b.Avatar.Color, LegacyColor: b.Avatar.LegacyColor},
		FolderID: strPtr(b.FolderID), ProjectID: strPtr(b.ProjectID), Pinned: b.Pinned, Hidden: b.Hidden, Sort: b.Sort,
		Model: b.Model, NodeID: b.NodeID, Notify: b.Notify, IsDefault: b.IsDefault,
		DMThreadID: strPtr(b.DMThreadID), MemoryPolicy: b.MemoryPolicy,
		CreatedAt: b.CreatedAt.Unix(), UpdatedAt: b.UpdatedAt.Unix(),
	}
	if !botShapes[v.Avatar.Shape] {
		v.Avatar.Shape = defaultShape
	}
	if v.Avatar.Color < 1 || v.Avatar.Color > 10 {
		v.Avatar.Color = 6
	}
	if v.MemoryPolicy == "" {
		v.MemoryPolicy = contracts.MemorySharedPrivate
	}
	if b.ArchivedAt != nil {
		a := b.ArchivedAt.Unix()
		v.ArchivedAt = &a
	}
	return v
}

type botFolderView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Sort      int    `json:"sort"`
	Collapsed bool   `json:"collapsed"`
}

func toBotFolderView(f contracts.BotFolder) botFolderView {
	return botFolderView{ID: f.ID, Name: f.Name, Sort: f.Sort, Collapsed: f.Collapsed}
}

// ---- events ----

// emitUser appends a user-scoped sync event (no thread) and fans it out live.
func (s *server) emitUser(ctx context.Context, userID, kind string, payload any) {
	if s.deps.Link != nil {
		s.deps.Link.Emit(ctx, userID, "", kind, payload)
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	e := contracts.SyncEvent{Kind: kind, Payload: raw, CreatedAt: time.Now().UTC()}
	seq, err := s.deps.Store.AppendEvent(ctx, userID, e)
	if err != nil {
		log.Printf("httpapi: append %s event: %v", kind, err)
		return
	}
	e.SeqID = seq
	if s.deps.Publish != nil {
		s.deps.Publish(userID, e)
	}
}

func (s *server) emitBot(ctx context.Context, userID string, b contracts.Bot) {
	s.emitUser(ctx, userID, kindBotUpdate, toBotView(b))
}

// ---- helpers used by threads/chat ----

// defaultBotID returns the user's default bot id, or "" when bots are not
// available (the store has no BotStore) or it cannot be loaded.
func (s *server) defaultBotID(ctx context.Context, userID string) string {
	bs, ok := s.botStore()
	if !ok {
		return ""
	}
	b, err := bs.DefaultBot(ctx, userID)
	if err != nil {
		log.Printf("httpapi: default bot of %s: %v", userID, err)
		return ""
	}
	return b.ID
}

// threadBotID is the bot a thread belongs to: its BotID, else the default bot.
func (s *server) threadBotID(ctx context.Context, userID string, t contracts.Thread) string {
	if t.BotID != "" {
		return t.BotID
	}
	return s.defaultBotID(ctx, userID)
}

// botOwnsThread: a thread with no BotID belongs to the default bot.
func botOwnsThread(b contracts.Bot, t contracts.Thread) bool {
	return t.BotID == b.ID || (t.BotID == "" && b.IsDefault)
}

func validBotNodeID(id string) bool {
	return len(id) <= maxNodeIDLen
}

// checkBotNode validates node_id: "" (Auto), "cloud", or one of the user's servers.
func (s *server) checkBotNode(w http.ResponseWriter, r *http.Request, userID, nodeID string) bool {
	if nodeID == "" || nodeID == "cloud" || nodeID == "auto" {
		return true
	}
	if !validBotNodeID(nodeID) {
		writeErrCode(w, http.StatusBadRequest, "invalid_node_id", "node_id is too long")
		return false
	}
	if _, err := s.deps.Store.GetNode(r.Context(), userID, nodeID); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusBadRequest, "invalid_node_id", "no such server")
		} else {
			writeErr(w, http.StatusInternalServerError, "could not load server")
		}
		return false
	}
	return true
}

func (s *server) checkBotFolder(w http.ResponseWriter, r *http.Request, bs contracts.BotStore, userID, folderID string) bool {
	if folderID == "" {
		return true
	}
	fs, err := bs.ListBotFolders(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return false
	}
	for _, f := range fs {
		if f.ID == folderID {
			return true
		}
	}
	writeErrCode(w, http.StatusBadRequest, "invalid_folder_id", "no such folder")
	return false
}

// checkBotProject accepts "" or the id of one of the user's projects.
func (s *server) checkBotProject(w http.ResponseWriter, r *http.Request, userID, projectID string) bool {
	if projectID == "" {
		return true
	}
	if _, err := s.deps.Store.GetProject(r.Context(), userID, projectID); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusBadRequest, "invalid_project_id", "no such project")
		} else {
			writeErr(w, http.StatusInternalServerError, "could not load project")
		}
		return false
	}
	return true
}

func validateBotText(w http.ResponseWriter, name, label, instructions *string) bool {
	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" || utf8.RuneCountInString(n) > maxBotNameLen {
			writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be 1-40 characters")
			return false
		}
		*name = n
	}
	if label != nil {
		l := strings.TrimSpace(*label)
		if utf8.RuneCountInString(l) > maxBotLabelLen {
			writeErrCode(w, http.StatusBadRequest, "invalid_label", "label must be at most 24 characters")
			return false
		}
		*label = l
	}
	if instructions != nil {
		if utf8.RuneCountInString(*instructions) > maxBotInstructionsLen {
			writeErrCode(w, http.StatusBadRequest, "invalid_instructions", "instructions must be at most 8000 characters")
			return false
		}
	}
	return true
}

func validateBotAvatar(w http.ResponseWriter, a *botAvatarIn) bool {
	if a == nil {
		return true
	}
	if !botShapes[a.Shape] {
		writeErrCode(w, http.StatusBadRequest, "invalid_avatar", "avatar.shape must be one of orb, square, blob, spark, diamond, hex, petal, ring")
		return false
	}
	if a.Color < 1 || a.Color > 10 {
		writeErrCode(w, http.StatusBadRequest, "invalid_avatar", "avatar.color must be 1-10")
		return false
	}
	return true
}

func validMemoryPolicy(p string) bool {
	return p == "" || p == contracts.MemorySharedPrivate || p == contracts.MemoryPrivate
}

// botLocks serialises DM creation per user+bot so two tabs opening a bot's
// main chat at once get the same thread.
var botLocks sync.Map // key -> *sync.Mutex

func lockBot(userID, botID string) func() {
	v, _ := botLocks.LoadOrStore(userID+"|"+botID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *server) botErr(w http.ResponseWriter, err error) {
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "bot not found")
		return
	}
	writeErr(w, http.StatusInternalServerError, "could not load bot")
}

// ---- routes ----

func (s *server) registerBots(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/bots", h(s.handleListBots))
	mux.Handle("POST /api/bots", h(s.handleCreateBot))
	s.registerBotDraft(mux) // botdraft.go: POST /api/bots/draft
	mux.Handle("GET /api/bots/{id}", h(s.handleGetBot))
	mux.Handle("PATCH /api/bots/{id}", h(s.handlePatchBot))
	mux.Handle("DELETE /api/bots/{id}", h(s.handleArchiveBot))
	mux.Handle("PUT /api/bots/{id}/default", h(s.handleSetDefaultBot))
	mux.Handle("POST /api/bots/{id}/dm", h(s.handleBotDM))
	mux.Handle("GET /api/bots/{id}/threads", h(s.handleBotThreads))

	mux.Handle("GET /api/bot-folders", h(s.handleListBotFolders))
	mux.Handle("POST /api/bot-folders", h(s.handleCreateBotFolder))
	mux.Handle("PATCH /api/bot-folders/{id}", h(s.handlePatchBotFolder))
	mux.Handle("DELETE /api/bot-folders/{id}", h(s.handleDeleteBotFolder))
}

// GET /api/bots[?archived=1]
func (s *server) handleListBots(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	// Make sure the default bot exists (migrated from the agent profile).
	if _, err := bs.DefaultBot(r.Context(), userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	arch := r.URL.Query().Get("archived")
	list, err := bs.ListBots(r.Context(), userID, arch == "1" || arch == "true")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	fs, err := bs.ListBotFolders(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return
	}
	out := make([]botView, 0, len(list))
	for _, b := range list {
		out = append(out, toBotView(b))
	}
	folders := make([]botFolderView, 0, len(fs))
	for _, f := range fs {
		folders = append(folders, toBotFolderView(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": out, "folders": folders})
}

type botAvatarIn struct {
	Shape string `json:"shape"`
	Color int    `json:"color"`
}

type createBotRequest struct {
	Name         string       `json:"name"`
	Label        string       `json:"label"`
	Instructions string       `json:"instructions"`
	Avatar       *botAvatarIn `json:"avatar"`
	Model        string       `json:"model"`
	NodeID       string       `json:"node_id"`
	Notify       *bool        `json:"notify"`
	MemoryPolicy string       `json:"memory_policy"`
	FolderID     string       `json:"folder_id"`
	ProjectID    string       `json:"project_id"`
	Pinned       bool         `json:"pinned"`
}

// POST /api/bots
func (s *server) handleCreateBot(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in createBotRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validateBotText(w, &in.Name, &in.Label, &in.Instructions) || !validateBotAvatar(w, in.Avatar) {
		return
	}
	in.Model = strings.TrimSpace(in.Model)
	if len(in.Model) > maxBotModelLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_model", "model is too long")
		return
	}
	in.NodeID = strings.TrimSpace(in.NodeID)
	if !validMemoryPolicy(in.MemoryPolicy) {
		writeErrCode(w, http.StatusBadRequest, "invalid_memory_policy", "memory_policy must be shared+private or private")
		return
	}
	if !s.checkBotNode(w, r, userID, in.NodeID) || !s.checkBotFolder(w, r, bs, userID, in.FolderID) || !s.checkBotProject(w, r, userID, in.ProjectID) {
		return
	}
	// The default bot first, so a user's first created bot never becomes the
	// default by accident (CreateBot makes a user's first bot default).
	if _, err := bs.DefaultBot(r.Context(), userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	all, err := bs.ListBots(r.Context(), userID, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	if len(all) >= maxBotsPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_bots", "you have reached the bot limit (200)")
		return
	}
	av := contracts.BotAvatar{Shape: defaultShape, Color: len(all)%10 + 1}
	if in.Avatar != nil {
		av = contracts.BotAvatar{Shape: in.Avatar.Shape, Color: in.Avatar.Color}
	}
	notify := true
	if in.Notify != nil {
		notify = *in.Notify
	}
	mp := in.MemoryPolicy
	if mp == "" {
		mp = contracts.MemorySharedPrivate
	}
	b, err := bs.CreateBot(r.Context(), contracts.Bot{
		UserID: userID, Name: in.Name, Label: in.Label, Instructions: in.Instructions, Avatar: av,
		FolderID: in.FolderID, ProjectID: in.ProjectID, Pinned: in.Pinned, Model: in.Model, NodeID: in.NodeID,
		Notify: notify, MemoryPolicy: mp,
	})
	if err != nil {
		log.Printf("httpapi: create bot: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not create bot")
		return
	}
	log.Printf("audit: bot created user=%s bot=%s", userID, b.ID)
	s.emitBot(r.Context(), userID, b)
	writeJSON(w, http.StatusCreated, map[string]any{"bot": toBotView(b)})
}

// GET /api/bots/{id}
func (s *server) handleGetBot(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	b, err := bs.GetBot(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		s.botErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot": toBotView(b)})
}

type patchBotRequest struct {
	Name         *string      `json:"name"`
	Label        *string      `json:"label"`
	Instructions *string      `json:"instructions"`
	Avatar       *botAvatarIn `json:"avatar"`
	FolderID     *string      `json:"folder_id"`
	ProjectID    *string      `json:"project_id"`
	Pinned       *bool        `json:"pinned"`
	Hidden       *bool        `json:"hidden"`
	Sort         *int         `json:"sort"`
	Model        *string      `json:"model"`
	NodeID       *string      `json:"node_id"`
	Notify       *bool        `json:"notify"`
	MemoryPolicy *string      `json:"memory_policy"`
	Archived     *bool        `json:"archived"`
}

// archiveRefusal returns a 409 code when b may not be archived.
func archiveRefusal(ctx context.Context, bs contracts.BotStore, userID string, b contracts.Bot) (code, msg string, err error) {
	if b.IsDefault {
		return "default_bot", "the default bot cannot be archived", nil
	}
	live, err := bs.ListBots(ctx, userID, false)
	if err != nil {
		return "", "", err
	}
	others := 0
	for _, x := range live {
		if x.ID != b.ID {
			others++
		}
	}
	if others == 0 {
		return "last_bot", "you need at least one bot", nil
	}
	return "", "", nil
}

// PATCH /api/bots/{id}
func (s *server) handlePatchBot(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in patchBotRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	cur, err := bs.GetBot(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.botErr(w, err)
		return
	}
	if !validateBotText(w, in.Name, in.Label, in.Instructions) || !validateBotAvatar(w, in.Avatar) {
		return
	}
	p := contracts.BotPatch{
		Name: in.Name, Label: in.Label, Instructions: in.Instructions, FolderID: in.FolderID, ProjectID: in.ProjectID,
		Pinned: in.Pinned, Hidden: in.Hidden, Sort: in.Sort, Notify: in.Notify, Archived: in.Archived,
	}
	if in.Avatar != nil {
		// A palette colour picked in the new UI replaces any legacy hex.
		p.Avatar = &contracts.BotAvatar{Shape: in.Avatar.Shape, Color: in.Avatar.Color}
	}
	if in.Model != nil {
		m := strings.TrimSpace(*in.Model)
		if len(m) > maxBotModelLen {
			writeErrCode(w, http.StatusBadRequest, "invalid_model", "model is too long")
			return
		}
		p.Model = &m
	}
	if in.NodeID != nil {
		n := strings.TrimSpace(*in.NodeID)
		if !s.checkBotNode(w, r, userID, n) {
			return
		}
		p.NodeID = &n
	}
	if in.MemoryPolicy != nil {
		if !validMemoryPolicy(*in.MemoryPolicy) {
			writeErrCode(w, http.StatusBadRequest, "invalid_memory_policy", "memory_policy must be shared+private or private")
			return
		}
		mp := *in.MemoryPolicy
		if mp == "" {
			mp = contracts.MemorySharedPrivate
		}
		p.MemoryPolicy = &mp
	}
	if in.FolderID != nil && !s.checkBotFolder(w, r, bs, userID, *in.FolderID) {
		return
	}
	if in.ProjectID != nil && *in.ProjectID != "" {
		if cur.IsDefault {
			writeErrCode(w, http.StatusConflict, "default_bot", "the main bot cannot belong to a project")
			return
		}
		if !s.checkBotProject(w, r, userID, *in.ProjectID) {
			return
		}
	}
	if in.Archived != nil && *in.Archived && cur.ArchivedAt == nil {
		code, msg, err := archiveRefusal(r.Context(), bs, userID, cur)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load bots")
			return
		}
		if code != "" {
			writeErrCode(w, http.StatusConflict, code, msg)
			return
		}
	}
	b, err := bs.UpdateBot(r.Context(), userID, cur.ID, p)
	if err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			s.botErr(w, err)
			return
		}
		log.Printf("httpapi: update bot: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not update bot")
		return
	}
	log.Printf("audit: bot updated user=%s bot=%s", userID, b.ID)
	s.emitBot(r.Context(), userID, b)
	if (in.Name != nil || in.Avatar != nil) && b.IsDefault && s.deps.Link != nil {
		// The default bot's name is what nodes are configured with (agent profile).
		s.deps.Link.PushConfig(r.Context(), userID)
	}
	if in.Name != nil || in.Label != nil || in.Instructions != nil {
		// A bot that answers on Telegram, Discord or Slack carries its new name and job there.
		s.pushGatewayBots(r.Context(), userID)
	}
	if in.NodeID != nil && b.NodeID != cur.NodeID {
		// The bot's block list follows it to its new server (approvals.deny).
		s.pushBotDenyList(r.Context(), userID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot": toBotView(b)})
}

// DELETE /api/bots/{id} archives the bot (its chats stay).
func (s *server) handleArchiveBot(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	cur, err := bs.GetBot(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.botErr(w, err)
		return
	}
	if cur.ArchivedAt != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	code, msg, err := archiveRefusal(r.Context(), bs, userID, cur)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	if code != "" {
		writeErrCode(w, http.StatusConflict, code, msg)
		return
	}
	yes := true
	b, err := bs.UpdateBot(r.Context(), userID, cur.ID, contracts.BotPatch{Archived: &yes})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not archive bot")
		return
	}
	log.Printf("audit: bot archived user=%s bot=%s", userID, b.ID)
	s.emitBot(r.Context(), userID, b)
	s.pushGatewayBots(r.Context(), userID) // a chat app that used this bot answers as the default bot again
	w.WriteHeader(http.StatusNoContent)
}

// PUT /api/bots/{id}/default makes the bot the user's main bot. Bots are scoped
// to their user, so only the owner can reach one. Chats without a bot_id stay
// with the old main bot (the store stamps them before switching).
func (s *server) handleSetDefaultBot(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	sw, ok := s.deps.Store.(contracts.DefaultBotSwitcher)
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "switching the main bot is not available on this hub")
		return
	}
	userID := userIDFrom(r.Context())
	cur, err := bs.GetBot(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.botErr(w, err)
		return
	}
	if cur.ArchivedAt != nil {
		writeErrCode(w, http.StatusConflict, "bot_archived", "an archived bot cannot be the main bot")
		return
	}
	if cur.IsDefault {
		writeJSON(w, http.StatusOK, map[string]any{"bot": toBotView(cur)})
		return
	}
	b, old, err := sw.SetDefaultBot(r.Context(), userID, cur.ID)
	if err != nil {
		switch {
		case errors.Is(err, contracts.ErrNotFound):
			s.botErr(w, err)
		case errors.Is(err, contracts.ErrConflict):
			// Only a real archived conflict is bot_archived (archived after our check).
			if nb, gerr := bs.GetBot(r.Context(), userID, cur.ID); gerr == nil && nb.ArchivedAt != nil {
				writeErrCode(w, http.StatusConflict, "bot_archived", "an archived bot cannot be the main bot")
			} else {
				writeErrCode(w, http.StatusConflict, "conflict", "the main bot changed at the same time; try again")
			}
		default:
			log.Printf("httpapi: set default bot: %v", err)
			writeErr(w, http.StatusInternalServerError, "could not change the main bot")
		}
		return
	}
	log.Printf("audit: main bot changed user=%s bot=%s", userID, b.ID)
	if old.ID != "" && old.ID != b.ID {
		s.emitBot(r.Context(), userID, old)
	}
	s.emitBot(r.Context(), userID, b)
	if s.deps.Link != nil {
		// Nodes are configured with the default bot's name/avatar (agent profile).
		s.deps.Link.PushConfig(r.Context(), userID)
	}
	s.pushGatewayBots(r.Context(), userID)
	writeJSON(w, http.StatusOK, map[string]any{"bot": toBotView(b)})
}

// POST /api/bots/{id}/dm returns the bot's main chat, creating it on first use.
func (s *server) handleBotDM(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.needBots(w); !ok {
		return
	}
	userID := userIDFrom(r.Context())
	t, created, err := s.ensureBotDM(r.Context(), userID, r.PathValue("id"))
	switch {
	case errors.Is(err, errBotArchived):
		writeErrCode(w, http.StatusConflict, "bot_archived", "the bot is archived")
		return
	case errors.Is(err, contracts.ErrNotFound):
		s.botErr(w, err)
		return
	case err != nil:
		log.Printf("httpapi: bot dm %s: %v", r.PathValue("id"), err)
		writeErr(w, http.StatusInternalServerError, "could not open the chat")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"thread": s.threadViewFor(r.Context(), userID, t), "created": created})
}

var errBotArchived = errors.New("bot is archived")

// ensureBotDM returns the bot's main chat, creating the thread (and linking it
// to the bot) when it is missing. created is true when a thread was made. It
// returns contracts.ErrNotFound for an unknown bot and errBotArchived when a
// new thread would be needed for an archived bot.
func (s *server) ensureBotDM(ctx context.Context, userID, botID string) (contracts.Thread, bool, error) {
	bs, ok := s.botStore()
	if !ok {
		return contracts.Thread{}, false, errors.New("bots are not available")
	}
	unlock := lockBot(userID, botID)
	defer unlock()
	b, err := bs.GetBot(ctx, userID, botID)
	if err != nil {
		return contracts.Thread{}, false, err
	}
	if b.DMThreadID != "" {
		t, err := s.deps.Store.GetThread(ctx, userID, b.DMThreadID)
		if err == nil {
			return t, false, nil
		}
		if !errors.Is(err, contracts.ErrNotFound) {
			return contracts.Thread{}, false, err
		}
		// The DM thread was deleted: make a new one below.
	}
	if b.ArchivedAt != nil {
		return contracts.Thread{}, false, errBotArchived
	}
	nodeID := b.NodeID
	if nodeID == "auto" {
		nodeID = ""
	}
	t, err := s.deps.Store.CreateThread(ctx, userID, contracts.Thread{
		Title: b.Name, NodeID: nodeID, BotID: b.ID, Kind: contracts.ThreadKindDM,
	})
	if err != nil {
		return contracts.Thread{}, false, err
	}
	id := t.ID
	nb, err := bs.UpdateBot(ctx, userID, b.ID, contracts.BotPatch{DMThreadID: &id})
	if err != nil {
		return contracts.Thread{}, false, err
	}
	s.emitBot(ctx, userID, nb)
	return t, true, nil
}

// GET /api/bots/{id}/threads: the DM first, then topics newest first.
func (s *server) handleBotThreads(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	b, err := bs.GetBot(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.botErr(w, err)
		return
	}
	ts, err := s.deps.Store.ListThreads(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load threads")
		return
	}
	var dm []contracts.Thread
	var topics []contracts.Thread
	for _, t := range ts {
		if !botOwnsThread(b, t) || t.Kind == contracts.ThreadKindRoutine || t.Kind == contracts.ThreadKindChannel {
			continue
		}
		if t.BotID == "" {
			t.BotID = b.ID
		}
		if t.ID == b.DMThreadID || t.Kind == contracts.ThreadKindDM {
			dm = append(dm, t)
		} else {
			topics = append(topics, t)
		}
	}
	sort.SliceStable(topics, func(i, j int) bool { return topics[i].UpdatedAt.After(topics[j].UpdatedAt) })
	out := make([]threadView, 0, len(dm)+len(topics))
	for _, t := range append(dm, topics...) {
		out = append(out, toThreadView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": out})
}

// ---- folders ----

// GET /api/bot-folders
func (s *server) handleListBotFolders(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	fs, err := bs.ListBotFolders(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return
	}
	out := make([]botFolderView, 0, len(fs))
	for _, f := range fs {
		out = append(out, toBotFolderView(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": out})
}

type botFolderRequest struct {
	Name      *string `json:"name"`
	Sort      *int    `json:"sort"`
	Collapsed *bool   `json:"collapsed"`
}

func validFolderName(w http.ResponseWriter, name *string) bool {
	n := strings.TrimSpace(*name)
	if n == "" || utf8.RuneCountInString(n) > maxBotFolderNameLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "folder name must be 1-40 characters")
		return false
	}
	*name = n
	return true
}

// POST /api/bot-folders
func (s *server) handleCreateBotFolder(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in botFolderRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Name == nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "folder name must be 1-40 characters")
		return
	}
	if !validFolderName(w, in.Name) {
		return
	}
	fs, err := bs.ListBotFolders(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return
	}
	if len(fs) >= maxBotFoldersPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_folders", "you have reached the folder limit (50)")
		return
	}
	f := contracts.BotFolder{UserID: userID, Name: *in.Name, Sort: len(fs)}
	if in.Sort != nil {
		f.Sort = *in.Sort
	}
	if in.Collapsed != nil {
		f.Collapsed = *in.Collapsed
	}
	f, err = bs.SaveBotFolder(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save folder")
		return
	}
	s.emitUser(r.Context(), userID, kindBotFolderUpdate, toBotFolderView(f))
	writeJSON(w, http.StatusCreated, map[string]any{"folder": toBotFolderView(f)})
}

func findFolder(fs []contracts.BotFolder, id string) (contracts.BotFolder, bool) {
	for _, f := range fs {
		if f.ID == id {
			return f, true
		}
	}
	return contracts.BotFolder{}, false
}

// PATCH /api/bot-folders/{id}
func (s *server) handlePatchBotFolder(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in botFolderRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	fs, err := bs.ListBotFolders(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return
	}
	f, found := findFolder(fs, r.PathValue("id"))
	if !found {
		writeErrCode(w, http.StatusNotFound, "not_found", "folder not found")
		return
	}
	if in.Name != nil {
		if !validFolderName(w, in.Name) {
			return
		}
		f.Name = *in.Name
	}
	if in.Sort != nil {
		f.Sort = *in.Sort
	}
	if in.Collapsed != nil {
		f.Collapsed = *in.Collapsed
	}
	f.UserID = userID
	f, err = bs.SaveBotFolder(r.Context(), f)
	if err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "folder not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not save folder")
		return
	}
	s.emitUser(r.Context(), userID, kindBotFolderUpdate, toBotFolderView(f))
	writeJSON(w, http.StatusOK, map[string]any{"folder": toBotFolderView(f)})
}

// DELETE /api/bot-folders/{id}: its bots move to Unassigned.
func (s *server) handleDeleteBotFolder(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	id := r.PathValue("id")
	fs, err := bs.ListBotFolders(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load folders")
		return
	}
	if _, found := findFolder(fs, id); !found {
		writeErrCode(w, http.StatusNotFound, "not_found", "folder not found")
		return
	}
	before, err := bs.ListBots(r.Context(), userID, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load bots")
		return
	}
	if err := bs.DeleteBotFolder(r.Context(), userID, id); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "folder not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not delete folder")
		return
	}
	s.emitUser(r.Context(), userID, kindBotFolderUpdate, map[string]any{"id": id, "deleted": true})
	for _, b := range before {
		if b.FolderID != id {
			continue
		}
		if nb, err := bs.GetBot(r.Context(), userID, b.ID); err == nil {
			s.emitBot(r.Context(), userID, nb)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- GET/PUT /api/agent compatibility over the default bot ----

// legacyAvatar maps a bot avatar to the old {shape, color:"#rrggbb"} view.
func legacyAvatar(a contracts.BotAvatar) avatarView {
	v := avatarView{Shape: a.Shape, Color: a.LegacyColor}
	if !validShapes[v.Shape] {
		v.Shape = defaultShape
	}
	if !colorPattern.MatchString(v.Color) {
		if a.Color >= 1 && a.Color <= 10 {
			v.Color = botPaletteHex[a.Color]
		} else {
			v.Color = defaultColor
		}
	}
	return v
}

// paletteIndex returns the palette entry nearest to a #rrggbb colour.
func paletteIndex(hex string) int {
	hex = strings.ToLower(hex)
	rgb := func(h string) (int, int, int) {
		var v [3]int
		for i := 0; i < 3; i++ {
			for _, c := range h[1+2*i : 3+2*i] {
				d := 0
				switch {
				case c >= '0' && c <= '9':
					d = int(c - '0')
				case c >= 'a' && c <= 'f':
					d = int(c-'a') + 10
				}
				v[i] = v[i]*16 + d
			}
		}
		return v[0], v[1], v[2]
	}
	if !colorPattern.MatchString(hex) {
		return 6
	}
	r, g, b := rgb(hex)
	best, bestD := 6, -1
	for i := 1; i <= 10; i++ {
		pr, pg, pb := rgb(botPaletteHex[i])
		d := (r-pr)*(r-pr) + (g-pg)*(g-pg) + (b-pb)*(b-pb)
		if bestD < 0 || d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

// threadViewFor renders a thread, resolving an empty BotID to the default bot.
func (s *server) threadViewFor(ctx context.Context, userID string, t contracts.Thread) threadView {
	if t.BotID == "" {
		t.BotID = s.defaultBotID(ctx, userID)
	}
	return toThreadView(t)
}

// botsEnabled reports whether the store serves bots (GET /api/me bots_enabled).
func (s *server) botsEnabled() bool {
	_, ok := s.botStore()
	return ok
}
