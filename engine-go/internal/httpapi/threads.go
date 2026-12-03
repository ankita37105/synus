package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

const (
	maxTitleLen  = 120
	maxNodeIDLen = 128
)

// threadView is the contract `thread` object (timestamps are unix seconds).
type threadView struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	NodeID    string  `json:"node_id"`
	ProjectID *string `json:"project_id"`
	CreatedAt int64   `json:"created_at"`
	UpdatedAt int64   `json:"updated_at"`
	// Bots (Phase 1). bot_id "" only on hubs without bot support.
	BotID       string `json:"bot_id"`
	Kind        string `json:"kind"` // dm | topic | routine | channel
	LastPreview string `json:"last_preview"`
}

func toThreadView(t contracts.Thread) threadView {
	title := t.Title
	if title == "" {
		title = "New chat"
	}
	v := threadView{
		ID: t.ID, Title: title, NodeID: t.NodeID,
		CreatedAt: t.CreatedAt.Unix(), UpdatedAt: t.UpdatedAt.Unix(),
		BotID: t.BotID, Kind: t.Kind, LastPreview: t.LastPreview,
	}
	if v.Kind == "" {
		v.Kind = contracts.ThreadKindTopic
	}
	if t.ProjectID != "" {
		p := t.ProjectID
		v.ProjectID = &p
	}
	return v
}

// messageView is the contract `message` object.
type messageView struct {
	ID        string `json:"id"`
	ThreadID  string `json:"thread_id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	TaskID    string `json:"task_id,omitempty"`
	CreatedAt int64  `json:"created_at"`
	// Bots (Phase 1): who wrote it. author_kind is derived from role on old rows.
	AuthorKind  string `json:"author_kind"`
	AuthorBotID string `json:"author_bot_id,omitempty"`
	// Meta (Phase 3): timeline-line JSON of system lines and bot-to-bot messages.
	Meta json.RawMessage `json:"meta,omitempty"`
	// Reactions are the user's emoji reactions (reactions.go); absent when none.
	Reactions []contracts.Reaction `json:"reactions,omitempty"`
	// ReadAt (unix seconds): when the agent read a message sent while it was working.
	ReadAt int64 `json:"read_at,omitempty"`
}

// messageAuthorKind is m.AuthorKind, derived from Role when unset.
func messageAuthorKind(m contracts.Message) string {
	if m.AuthorKind != "" {
		return m.AuthorKind
	}
	switch m.Role {
	case "user":
		return contracts.AuthorUser
	case "assistant":
		return contracts.AuthorBot
	default:
		return contracts.AuthorSystem
	}
}

// handleListThreads lists the user's threads; ?bot=<id> keeps one bot's.
// Routine transcripts (kind routine) are hidden.
func (s *server) handleListThreads(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var bot *contracts.Bot
	if id := r.URL.Query().Get("bot"); id != "" {
		bs, ok := s.needBots(w)
		if !ok {
			return
		}
		b, err := bs.GetBot(r.Context(), userID, id)
		if err != nil {
			s.botErr(w, err)
			return
		}
		bot = &b
	}
	ts, err := s.deps.Store.ListThreads(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load threads")
		return
	}
	defBot := ""
	if bot != nil && bot.IsDefault {
		defBot = bot.ID
	} else {
		for _, t := range ts {
			if t.BotID == "" {
				defBot = s.defaultBotID(r.Context(), userID)
				break
			}
		}
	}
	out := make([]threadView, 0, len(ts))
	for _, t := range ts {
		if t.Kind == contracts.ThreadKindRoutine {
			continue
		}
		if bot != nil && (!botOwnsThread(*bot, t) || t.Kind == contracts.ThreadKindChannel) {
			continue
		}
		if t.BotID == "" {
			t.BotID = defBot
		}
		out = append(out, toThreadView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": out})
}

type createThreadRequest struct {
	Title     string `json:"title"`
	NodeID    string `json:"node_id"`
	ProjectID string `json:"project_id"`
	// BotID is the bot the thread belongs to; "" = the default bot.
	BotID string `json:"bot_id"`
}

// handleCreateThread creates a thread bound to a node. node_id is stored as
// given: node ownership is validated once node routes exist.
func (s *server) handleCreateThread(w http.ResponseWriter, r *http.Request) {
	var in createThreadRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	title := strings.TrimSpace(in.Title)
	if utf8.RuneCountInString(title) > maxTitleLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_title", "title is too long")
		return
	}
	nodeID := strings.TrimSpace(in.NodeID)
	if len(nodeID) > maxNodeIDLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_node_id", "node_id is too long")
		return
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		if len(projectID) > maxNodeIDLen {
			writeErrCode(w, http.StatusBadRequest, "invalid_project_id", "project_id is too long")
			return
		}
		if _, err := s.deps.Store.GetProject(r.Context(), userIDFrom(r.Context()), projectID); err != nil {
			s.projectErr(w, err)
			return
		}
	}
	userID := userIDFrom(r.Context())
	botID := strings.TrimSpace(in.BotID)
	if bs, ok := s.botStore(); ok {
		var b contracts.Bot
		var err error
		if botID == "" {
			b, err = bs.DefaultBot(r.Context(), userID)
		} else if len(botID) > maxNodeIDLen {
			err = contracts.ErrNotFound
		} else {
			b, err = bs.GetBot(r.Context(), userID, botID)
		}
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusBadRequest, "invalid_bot_id", "no such bot")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load bot")
			return
		}
		if b.ArchivedAt != nil {
			writeErrCode(w, http.StatusConflict, "bot_archived", "the bot is archived")
			return
		}
		botID = b.ID
		if nodeID == "" && b.NodeID != "auto" {
			nodeID = b.NodeID // the bot's server, unless the thread names one
		}
	} else if botID != "" {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "bots are not available on this hub")
		return
	}
	t, err := s.deps.Store.CreateThread(r.Context(), userID,
		contracts.Thread{Title: title, NodeID: nodeID, ProjectID: projectID, BotID: botID, Kind: contracts.ThreadKindTopic})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create thread")
		return
	}
	if t.BotID == "" {
		t.BotID = botID
	}
	writeJSON(w, http.StatusCreated, map[string]any{"thread": toThreadView(t)})
}

func (s *server) handleDeleteThread(w http.ResponseWriter, r *http.Request) {
	err := s.deps.Store.DeleteThread(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "thread not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not delete thread")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	ms, err := s.deps.Store.ListMessages(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "thread not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load messages")
		return
	}
	var reacts map[string][]contracts.Reaction
	if rs, ok := s.deps.Store.(contracts.ReactionStore); ok {
		reacts, _ = rs.ListReactions(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	}
	out := make([]messageView, 0, len(ms))
	for _, m := range ms {
		out = append(out, messageView{Reactions: reacts[m.ID],
			ID: m.ID, ThreadID: m.ThreadID, Role: m.Role, Content: m.Content,
			TaskID: m.TaskID, CreatedAt: m.CreatedAt.Unix(),
			AuthorKind: messageAuthorKind(m), AuthorBotID: m.AuthorBotID, Meta: wire.MessageOf(m).Meta,
		})
		if m.ReadAt != nil {
			out[len(out)-1].ReadAt = m.ReadAt.Unix()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}
