package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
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
}

func toThreadView(t contracts.Thread) threadView {
	title := t.Title
	if title == "" {
		title = "New chat"
	}
	v := threadView{
		ID: t.ID, Title: title, NodeID: t.NodeID,
		CreatedAt: t.CreatedAt.Unix(), UpdatedAt: t.UpdatedAt.Unix(),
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
}

func (s *server) handleListThreads(w http.ResponseWriter, r *http.Request) {
	ts, err := s.deps.Store.ListThreads(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load threads")
		return
	}
	out := make([]threadView, 0, len(ts))
	for _, t := range ts {
		out = append(out, toThreadView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": out})
}

type createThreadRequest struct {
	Title     string `json:"title"`
	NodeID    string `json:"node_id"`
	ProjectID string `json:"project_id"`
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
	t, err := s.deps.Store.CreateThread(r.Context(), userIDFrom(r.Context()),
		contracts.Thread{Title: title, NodeID: nodeID, ProjectID: projectID})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create thread")
		return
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
	out := make([]messageView, 0, len(ms))
	for _, m := range ms {
		out = append(out, messageView{
			ID: m.ID, ThreadID: m.ThreadID, Role: m.Role, Content: m.Content,
			TaskID: m.TaskID, CreatedAt: m.CreatedAt.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}
