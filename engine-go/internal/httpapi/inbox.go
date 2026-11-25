package httpapi

// inbox.go: GET /api/inbox, everything that waits for the user across all bots
// (docs/design/BOARD-API.md "Inbox"): approvals, blocked board items, failed
// runs and routine results worth reading.

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const (
	// inboxWindow is how far back failed runs and routine results are listed.
	inboxWindow  = 7 * 24 * time.Hour
	inboxMaxEach = 100
	// inboxMaxDismiss caps one dismiss request.
	inboxMaxDismiss = 500
)

type inboxItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // approval | blocked | failed_run | routine_result
	Title    string `json:"title"`
	Text     string `json:"text"`
	BotID    string `json:"bot_id"`
	ThreadID string `json:"thread_id"`
	TaskID   string `json:"task_id"`
	ItemID   string `json:"item_id"`
	At       int64  `json:"at"`
	// Count is how many runs the row stands for (repeated failures of one
	// thread collapse into one row); IDs are all of their dismissable ids.
	Count int      `json:"count"`
	IDs   []string `json:"ids,omitempty"`
	// Dismissable is false for approvals and blocked items.
	Dismissable bool `json:"dismissable"`
}

func (s *server) registerInbox(mux *http.ServeMux) {
	mux.Handle("GET /api/inbox", s.auth(http.HandlerFunc(s.handleInbox)))
	mux.Handle("POST /api/inbox/dismiss", s.auth(http.HandlerFunc(s.handleInboxDismiss)))
}

// inboxData builds the Inbox rows: waiting approvals, blocked items, and the
// recent, not dismissed failed runs (repeats of one thread collapsed) and
// routine results. ListTasks is newest first.
func (s *server) inboxData(ctx context.Context, userID string) ([]inboxItem, map[string]int, error) {
	def := s.defaultBotID(ctx, userID)
	cutoff := time.Now().Add(-inboxWindow)
	items := []inboxItem{}
	counts := map[string]int{"approvals": 0, "blocked": 0, "failed": 0, "results": 0}

	tasks, err := s.deps.Store.ListTasks(ctx, userID, "")
	if err != nil {
		return nil, nil, err
	}
	bd, hasBoard := s.boardStore()
	dismissed := map[string]bool{}
	if hasBoard {
		if dismissed, err = bd.ListInboxDismissed(ctx, userID); err != nil {
			return nil, nil, err
		}
	}
	failedRow := map[string]int{} // group key -> index in items
	for _, t := range tasks {
		bot := briefBotID(t, def)
		switch {
		case t.Status == contracts.TaskWaiting:
			counts["approvals"]++
			items = append(items, inboxItem{ID: "approval:" + t.ID, Kind: "approval", Title: t.Title, Text: "Waiting for your OK",
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.StartedAt.Unix(), Count: 1})
		case t.ParentTaskID == "" && t.Status == contracts.TaskFailed && t.FinishedAt.After(cutoff):
			id := "failed:" + t.ID
			if dismissed[id] {
				continue
			}
			key := bot + "|" + t.ThreadID
			if t.ThreadID == "" {
				key = bot + "|t:" + t.Title
			}
			if i, ok := failedRow[key]; ok {
				if items[i].At < t.FinishedAt.Unix() { // keep the newest as the face of the row
					items[i].ID, items[i].TaskID, items[i].At = id, t.ID, t.FinishedAt.Unix()
					items[i].Text = clipText(t.Error, briefTextClip)
				}
				items[i].Count++
				items[i].IDs = append(items[i].IDs, id)
				continue
			}
			counts["failed"]++
			failedRow[key] = len(items)
			items = append(items, inboxItem{ID: id, Kind: "failed_run", Title: t.Title, Text: clipText(t.Error, briefTextClip),
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix(), Count: 1, IDs: []string{id}, Dismissable: true})
		case t.ParentTaskID == "" && t.Status == contracts.TaskDone && t.Origin == contracts.OriginRoutine &&
			t.Summary != "" && t.FinishedAt.After(cutoff):
			id := "result:" + t.ID
			if dismissed[id] {
				continue
			}
			counts["results"]++
			items = append(items, inboxItem{ID: id, Kind: "routine_result", Title: t.Title, Text: clipText(t.Summary, briefTextClip),
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix(), Count: 1, IDs: []string{id}, Dismissable: true})
		}
	}
	if hasBoard {
		blocked, err := bd.ListBoardItems(ctx, userID, contracts.BoardQuery{Status: contracts.BoardBlocked})
		if err != nil {
			return nil, nil, err
		}
		for _, it := range blocked {
			counts["blocked"]++
			items = append(items, inboxItem{ID: "blocked:" + it.ID, Kind: "blocked", Title: it.Title, Text: it.BlockedReason,
				BotID: s.blockedOwnerBot(ctx, userID, it), ItemID: it.ID, At: it.UpdatedAt.Unix(), Count: 1})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At > items[j].At })
	if len(items) > inboxMaxEach*4 {
		items = items[:inboxMaxEach*4]
	}
	return items, counts, nil
}

func (s *server) handleInbox(w http.ResponseWriter, r *http.Request) {
	items, counts, err := s.inboxData(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the inbox")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "counts": counts})
}

// handleInboxDismiss: POST /api/inbox/dismiss {ids:[...]} or {kind:"failed_run"|"routine_result"}
// (all of that kind). Only failed runs and routine results can be dismissed.
func (s *server) handleInboxDismiss(w http.ResponseWriter, r *http.Request) {
	bd, ok := s.needBoards(w)
	if !ok {
		return
	}
	var in struct {
		IDs  []string `json:"ids"`
		Kind string   `json:"kind"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	ids := in.IDs
	switch in.Kind {
	case "":
	case "failed_run", "routine_result":
		items, _, err := s.inboxData(ctx, userID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load the inbox")
			return
		}
		for _, it := range items {
			if it.Kind == in.Kind {
				ids = append(ids, it.IDs...)
			}
		}
	default:
		writeErr(w, http.StatusBadRequest, "only failed runs and routine results can be dismissed")
		return
	}
	if len(ids) > inboxMaxDismiss {
		writeErr(w, http.StatusBadRequest, "too many items")
		return
	}
	for _, id := range ids {
		if !(strings.HasPrefix(id, "failed:") || strings.HasPrefix(id, "result:")) || len(id) > 100 {
			writeErr(w, http.StatusBadRequest, "only failed runs and routine results can be dismissed")
			return
		}
	}
	if err := bd.DismissInbox(ctx, userID, ids); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not dismiss")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dismissed": len(ids)})
}
