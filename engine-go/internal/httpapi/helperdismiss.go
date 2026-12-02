package httpapi

// helperdismiss.go: clear finished helper tasks from the sidebar agents tree.
//   POST /api/tasks/{id}/dismiss                       one finished task
//   POST /api/threads/{id}/helpers/dismiss?status=...  failed | done | all helpers of a chat
// A dismissed task keeps its history; GET /api/tasks leaves it out, and a
// task_dismissed event tells the user's other tabs.

import (
	"errors"
	"net/http"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func (s *server) registerHelperDismiss(mux *http.ServeMux) {
	mux.Handle("POST /api/tasks/{id}/dismiss", s.auth(http.HandlerFunc(s.handleDismissTask)))
	mux.Handle("POST /api/threads/{id}/helpers/dismiss", s.auth(http.HandlerFunc(s.handleDismissHelpers)))
}

func (s *server) taskDismisser(w http.ResponseWriter) (contracts.TaskDismissStore, bool) {
	ds, ok := s.deps.Store.(contracts.TaskDismissStore)
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "dismissing helpers is not supported by this store")
	}
	return ds, ok
}

// dismissedTaskSet is the user's dismissed ids (empty when the store cannot dismiss).
func (s *server) dismissedTaskSet(r *http.Request, userID string) (map[string]bool, error) {
	if ds, ok := s.deps.Store.(contracts.TaskDismissStore); ok {
		return ds.ListDismissedTasks(r.Context(), userID)
	}
	return nil, nil
}

func (s *server) handleDismissTask(w http.ResponseWriter, r *http.Request) {
	ds, ok := s.taskDismisser(w)
	if !ok {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	t, err := s.deps.Store.GetTask(ctx, userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "task_not_found", "no such task")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load task")
		return
	}
	// A helper that still works stays in the tree; stop it first.
	if !contracts.TaskTerminal(t.Status) {
		writeErrCode(w, http.StatusConflict, "task_active", "the task is still working")
		return
	}
	if _, err := ds.DismissTasks(ctx, userID, []string{t.ID}); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not dismiss")
		return
	}
	s.emitThread(ctx, userID, t.ThreadID, wire.KindTaskDismissed, map[string]any{"thread_id": t.ThreadID, "task_ids": []string{t.ID}})
	writeJSON(w, http.StatusOK, map[string]any{"dismissed": 1, "task_ids": []string{t.ID}})
}

func (s *server) handleDismissHelpers(w http.ResponseWriter, r *http.Request) {
	ds, ok := s.taskDismisser(w)
	if !ok {
		return
	}
	var match func(st string) bool
	switch r.URL.Query().Get("status") {
	case "failed": // did not finish: failed and stopped
		match = func(st string) bool { return st == contracts.TaskFailed || st == contracts.TaskStopped }
	case "done":
		match = func(st string) bool { return st == contracts.TaskDone }
	case "all":
		match = contracts.TaskTerminal
	default:
		writeErrCode(w, http.StatusBadRequest, "invalid_status", "status must be failed, done or all")
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	threadID := r.PathValue("id")
	if _, err := s.deps.Store.GetThread(ctx, userID, threadID); errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "thread_not_found", "no such chat")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load chat")
		return
	}
	tasks, err := s.deps.Store.ListTasks(ctx, userID, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load tasks")
		return
	}
	gone, err := ds.ListDismissedTasks(ctx, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load tasks")
		return
	}
	ids := []string{}
	for _, t := range tasks {
		if t.ThreadID == threadID && t.ParentTaskID != "" && !gone[t.ID] && match(t.Status) {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) > 0 {
		if _, err := ds.DismissTasks(ctx, userID, ids); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not dismiss")
			return
		}
		s.emitThread(ctx, userID, threadID, wire.KindTaskDismissed, map[string]any{"thread_id": threadID, "task_ids": ids})
	}
	writeJSON(w, http.StatusOK, map[string]any{"dismissed": len(ids), "task_ids": ids})
}
