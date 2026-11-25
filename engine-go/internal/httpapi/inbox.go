package httpapi

// inbox.go: GET /api/inbox, everything that waits for the user across all bots
// (docs/design/BOARD-API.md "Inbox"): approvals, blocked board items, failed
// runs and routine results worth reading.

import (
	"net/http"
	"sort"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const (
	inboxWindow  = 7 * 24 * time.Hour
	inboxMaxEach = 100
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
}

func (s *server) registerInbox(mux *http.ServeMux) {
	mux.Handle("GET /api/inbox", s.auth(http.HandlerFunc(s.handleInbox)))
}

func (s *server) handleInbox(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := userIDFrom(ctx)
	def := s.defaultBotID(ctx, userID)
	cutoff := time.Now().Add(-inboxWindow)
	items := []inboxItem{}
	counts := map[string]int{"approvals": 0, "blocked": 0, "failed": 0, "results": 0}

	tasks, err := s.deps.Store.ListTasks(ctx, userID, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the inbox")
		return
	}
	for _, t := range tasks {
		bot := briefBotID(t, def)
		switch {
		case t.Status == contracts.TaskWaiting:
			counts["approvals"]++
			items = append(items, inboxItem{ID: "approval:" + t.ID, Kind: "approval", Title: t.Title, Text: "Waiting for your OK",
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.StartedAt.Unix()})
		case t.ParentTaskID == "" && t.Status == contracts.TaskFailed && t.FinishedAt.After(cutoff):
			counts["failed"]++
			items = append(items, inboxItem{ID: "failed:" + t.ID, Kind: "failed_run", Title: t.Title, Text: clipText(t.Error, briefTextClip),
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix()})
		case t.ParentTaskID == "" && t.Status == contracts.TaskDone && t.Origin == contracts.OriginRoutine &&
			t.Summary != "" && t.FinishedAt.After(cutoff):
			counts["results"]++
			items = append(items, inboxItem{ID: "result:" + t.ID, Kind: "routine_result", Title: t.Title, Text: clipText(t.Summary, briefTextClip),
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix()})
		}
	}
	if bd, ok := s.boardStore(); ok {
		blocked, err := bd.ListBoardItems(ctx, userID, contracts.BoardQuery{Status: contracts.BoardBlocked})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load the inbox")
			return
		}
		for _, it := range blocked {
			counts["blocked"]++
			items = append(items, inboxItem{ID: "blocked:" + it.ID, Kind: "blocked", Title: it.Title, Text: it.BlockedReason,
				BotID: s.blockedOwnerBot(ctx, userID, it), ItemID: it.ID, At: it.UpdatedAt.Unix()})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At > items[j].At })
	if len(items) > inboxMaxEach*4 {
		items = items[:inboxMaxEach*4]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "counts": counts})
}
