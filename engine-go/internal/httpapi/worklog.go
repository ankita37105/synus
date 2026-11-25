package httpapi

// worklog.go: GET /api/bots/{id}/worklog, one feed of what a bot did, merged
// from several sources (docs/design/BOARD-API.md "Work log"). Every source is
// optional: tasks and board items come from the core stores; routine runs and
// bot-to-bot links come from capabilities later phases add (below) and are
// skipped while the store does not implement them.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const (
	worklogDefaultLimit = 50
	worklogMaxLimit     = 100
	worklogSourceCap    = 500
)

// WorklogRow is one entry a capability store contributes to the work log.
type WorklogRow struct {
	ID       string // unique within the source; the hub prefixes it ("routine_run:" / "link:")
	Title    string
	Status   string
	Summary  string
	At       time.Time
	ThreadID string
	TaskID   string
}

// worklogRoutineRuns is implemented by the store once routines exist (Phase 2):
// the finished or running runs of the bot's routines, newest first, strictly
// before `before` (zero = no bound), at most limit rows.
type worklogRoutineRuns interface {
	WorklogRoutineRuns(ctx context.Context, userID, botID string, before time.Time, limit int) ([]WorklogRow, error)
}

// worklogBotLinks is implemented by the store once bot-to-bot links exist
// (Phase 3): messages or requests the bot sent or received, newest first,
// strictly before `before` (zero = no bound), at most limit rows.
type worklogBotLinks interface {
	WorklogBotLinks(ctx context.Context, userID, botID string, before time.Time, limit int) ([]WorklogRow, error)
}

type worklogEntry struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // task | routine_run | bot_link | board
	Origin   string `json:"origin,omitempty"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Summary  string `json:"summary"`
	At       int64  `json:"at"`
	ThreadID string `json:"thread_id"`
	TaskID   string `json:"task_id"`
}

func (s *server) registerWorklog(mux *http.ServeMux) {
	mux.Handle("GET /api/bots/{id}/worklog", s.auth(http.HandlerFunc(s.handleWorklog)))
}

func (s *server) handleWorklog(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBots(w)
	if !ok {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	bot, err := bs.GetBot(ctx, userID, r.PathValue("id"))
	if err != nil {
		s.botErr(w, err)
		return
	}
	limit := worklogDefaultLimit
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 {
			writeErrCode(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive number")
			return
		}
		limit = min(n, worklogMaxLimit)
	}
	var before time.Time
	if q := r.URL.Query().Get("before"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_before", "before must be unix seconds")
			return
		}
		if n > 0 {
			before = time.Unix(n, 0)
		}
	}

	var all []worklogEntry
	// Tasks of the bot: top-level runs and delegated ones, labelled by origin.
	if tasks, err := s.deps.Store.ListTasks(ctx, userID, ""); err != nil {
		log.Printf("httpapi: worklog tasks: %v", err)
	} else {
		for _, t := range tasks {
			if !(t.BotID == bot.ID || (t.BotID == "" && bot.IsDefault)) {
				continue
			}
			if t.ParentTaskID != "" && t.Origin != contracts.OriginDelegate {
				continue
			}
			origin := t.Origin
			if origin == "" {
				origin = contracts.OriginUser
			}
			at := t.FinishedAt
			if at.IsZero() {
				at = t.StartedAt
			}
			all = append(all, worklogEntry{
				ID: "task:" + t.ID, Kind: "task", Origin: origin, Title: t.Title, Status: t.Status,
				Summary: t.Summary, At: at.Unix(), ThreadID: t.ThreadID, TaskID: t.ID,
			})
		}
	}
	addRows := func(kind, prefix string, rows []WorklogRow, err error) {
		if err != nil {
			log.Printf("httpapi: worklog %s: %v", kind, err)
			return
		}
		for _, row := range rows {
			all = append(all, worklogEntry{
				ID: prefix + row.ID, Kind: kind, Title: row.Title, Status: row.Status, Summary: row.Summary,
				At: row.At.Unix(), ThreadID: row.ThreadID, TaskID: row.TaskID,
			})
		}
	}
	if src, ok := s.deps.Store.(worklogRoutineRuns); ok {
		rows, err := src.WorklogRoutineRuns(ctx, userID, bot.ID, before, worklogSourceCap)
		addRows("routine_run", "routine_run:", rows, err)
	}
	if src, ok := s.deps.Store.(worklogBotLinks); ok {
		rows, err := src.WorklogBotLinks(ctx, userID, bot.ID, before, worklogSourceCap)
		addRows("bot_link", "link:", rows, err)
	}
	// Board items assigned to the bot, by when they last changed.
	if bd, ok := s.boardStore(); ok {
		items, err := bd.ListBoardItems(ctx, userID, contracts.BoardQuery{AssigneeBotID: bot.ID, Limit: worklogSourceCap})
		if err != nil && !errors.Is(err, contracts.ErrNotFound) {
			log.Printf("httpapi: worklog board: %v", err)
		}
		for _, it := range items {
			all = append(all, worklogEntry{
				ID: "board:" + it.ID, Kind: "board", Title: it.Title, Status: it.Status,
				Summary: it.BlockedReason, At: it.UpdatedAt.Unix(),
			})
		}
	}

	if !before.IsZero() {
		kept := all[:0]
		for _, e := range all {
			if e.At < before.Unix() {
				kept = append(kept, e)
			}
		}
		all = kept
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].At != all[j].At {
			return all[i].At > all[j].At
		}
		return all[i].ID < all[j].ID
	})
	var next any // null when this is the last page
	if len(all) > limit {
		all = all[:limit]
		next = all[limit-1].At
	}
	if all == nil {
		all = []worklogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": all, "next_before": next})
}
