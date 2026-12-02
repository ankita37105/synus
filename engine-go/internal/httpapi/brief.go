package httpapi

// brief.go: the per-user daily brief (Phase 6, docs/design/BOARD-API.md). One
// bot message from the default bot at the user's local brief time, written only
// when something is new since the last brief; plus GET /api/brief (the same
// content on demand) and the brief settings. The per-chat digest (digest.go) is
// unchanged.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/wire"
)

const (
	briefCheckEvery = 5 * time.Minute
	briefSectionCap = 20
	briefTextClip   = 280
	briefFirstSpan  = 24 * time.Hour // first brief of a user covers this much
)

type briefItem struct {
	Kind     string `json:"kind"` // task_done | board_done | approval | task_failed | blocked
	Title    string `json:"title"`
	Text     string `json:"text"`
	BotID    string `json:"bot_id"`
	ThreadID string `json:"thread_id,omitempty"`
	TaskID   string `json:"task_id,omitempty"`
	ItemID   string `json:"item_id,omitempty"`
	At       int64  `json:"at"`
}

type briefSections struct {
	Happened []briefItem `json:"happened"`
	NeedsYou []briefItem `json:"needs_you"`
	Blocked  []briefItem `json:"blocked"`
}

type briefResult struct {
	Since       int64         `json:"since"`
	GeneratedAt int64         `json:"generated_at"`
	Quiet       bool          `json:"quiet"`
	Sections    briefSections `json:"sections"`
}

func (s *server) briefStore() (contracts.BriefStore, bool) {
	b, ok := s.deps.Store.(contracts.BriefStore)
	return b, ok
}

func (s *server) registerBrief(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/brief", h(s.handleBrief))
	mux.Handle("GET /api/me/brief-settings", h(s.handleGetBriefSettings))
	mux.Handle("PUT /api/me/brief-settings", h(s.handlePutBriefSettings))
	if _, ok := s.briefStore(); ok && s.deps.Link != nil {
		// Without a link hub (tests) nothing stops the loop; tests call runBriefOnce.
		go func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() { <-s.deps.Link.Done(); cancel() }()
			s.runBriefLoop(ctx, briefCheckEvery, time.Now)
		}()
	}
}

// ---- content ----

// briefBotID is the bot a task belongs to ("" owner = the default bot).
func briefBotID(t contracts.Task, def string) string {
	if t.BotID != "" {
		return t.BotID
	}
	return def
}

func capBrief(items []briefItem) []briefItem {
	sort.SliceStable(items, func(i, j int) bool { return items[i].At > items[j].At })
	if len(items) > briefSectionCap {
		items = items[:briefSectionCap]
	}
	if items == nil {
		items = []briefItem{}
	}
	return items
}

const (
	briefRetryTitleClip = 60
	briefRetryText      = "didn't finish — the model service was busy. Say “retry” and I'll pick it up."
)

// briefRetryWords: titles that only ask to redo the previous request.
var briefRetryWords = map[string]bool{"retry": true, "try again": true, "again": true, "continue": true, "go on": true, "resume": true}

func briefNormTitle(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// briefTaskItems turns the top-level tasks into brief items. Failures that
// came from the model or its provider (orch.ModelFailure) never show their raw
// text: a request that never completed is listed once, calmly, as "task_retry".
// A model failure is dropped when a later turn of the same chat finished, when it
// is a hub-started recovery turn, or when it repeats another failure of the same
// request; a bare "retry" folds into the failed request of its chat.
func briefTaskItems(tasks []contracts.Task, def string, since time.Time) (happened, needs []briefItem) {
	lastDone := map[string]time.Time{} // thread -> latest finish of a done turn
	for _, t := range tasks {
		if t.ParentTaskID == "" && t.Status == contracts.TaskDone && t.ThreadID != "" && t.FinishedAt.After(lastDone[t.ThreadID]) {
			lastDone[t.ThreadID] = t.FinishedAt
		}
	}
	type key struct{ thread, title string }
	retry := map[key]contracts.Task{} // newest model failure per request
	realFail := map[key]bool{}
	for _, t := range tasks {
		if t.ParentTaskID != "" {
			continue
		}
		bot := briefBotID(t, def)
		switch {
		case t.Status == contracts.TaskDone && !t.FinishedAt.Before(since):
			happened = append(happened, briefItem{Kind: "task_done", Title: t.Title, Text: clipText(t.Summary, briefTextClip),
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix()})
		case t.Status == contracts.TaskFailed && !t.FinishedAt.Before(since):
			if orch.ModelFailure(t.Error) {
				if orch.IsRecoveryTask(t) || t.FinishedAt.Before(lastDone[t.ThreadID]) {
					continue
				}
				k := key{t.ThreadID, briefNormTitle(t.Title)}
				if old, ok := retry[k]; !ok || t.FinishedAt.After(old.FinishedAt) {
					retry[k] = t
				}
				continue
			}
			k := key{t.ThreadID, briefNormTitle(t.Title)}
			if realFail[k] {
				continue
			}
			realFail[k] = true
			needs = append(needs, briefItem{Kind: "task_failed", Title: t.Title, Text: clipText(t.Error, briefTextClip),
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix()})
		case t.Status == contracts.TaskWaiting && !t.StartedAt.Before(since):
			needs = append(needs, briefItem{Kind: "approval", Title: t.Title, Text: "Waiting for your OK",
				BotID: bot, ThreadID: t.ThreadID, TaskID: t.ID, At: t.StartedAt.Unix()})
		}
	}
	real := map[string]bool{} // threads with a model failure that is not a bare retry
	for k := range retry {
		if !briefRetryWords[k.title] {
			real[k.thread] = true
		}
	}
	for k, t := range retry {
		if briefRetryWords[k.title] && real[k.thread] {
			continue
		}
		title := strings.TrimSpace(strings.Join(strings.Fields(t.Title), " "))
		if r := []rune(title); len(r) > briefRetryTitleClip {
			title = strings.TrimSpace(string(r[:briefRetryTitleClip])) + "…"
		}
		needs = append(needs, briefItem{Kind: "task_retry", Title: "“" + title + "”", Text: briefRetryText,
			BotID: briefBotID(t, def), ThreadID: t.ThreadID, TaskID: t.ID, At: t.FinishedAt.Unix()})
	}
	return happened, needs
}

// buildBrief collects what is new for the user since `since`: finished work
// (happened), things waiting for an OK or failed runs (needs_you) and board
// items that became blocked (blocked). Things that were already open before
// `since` are not repeated: they stay in the Inbox.
func (s *server) buildBrief(ctx context.Context, userID string, since, now time.Time) (briefResult, error) {
	def := s.defaultBotID(ctx, userID)
	var sec briefSections
	tasks, err := s.deps.Store.ListTasks(ctx, userID, "")
	if err != nil {
		return briefResult{}, err
	}
	sec.Happened, sec.NeedsYou = briefTaskItems(tasks, def, since)
	if bd, ok := s.boardStore(); ok {
		items, err := bd.ListBoardItems(ctx, userID, contracts.BoardQuery{UpdatedSince: since})
		if err != nil {
			return briefResult{}, err
		}
		for _, it := range items {
			bot := it.AssigneeBotID
			switch it.Status {
			case contracts.BoardDone:
				sec.Happened = append(sec.Happened, briefItem{Kind: "board_done", Title: it.Title, BotID: bot, ItemID: it.ID, At: it.UpdatedAt.Unix()})
			case contracts.BoardBlocked:
				sec.Blocked = append(sec.Blocked, briefItem{Kind: "blocked", Title: it.Title, Text: clipText(it.BlockedReason, briefTextClip),
					BotID: bot, ItemID: it.ID, At: it.UpdatedAt.Unix()})
			}
		}
	}
	sec.Happened, sec.NeedsYou, sec.Blocked = capBrief(sec.Happened), capBrief(sec.NeedsYou), capBrief(sec.Blocked)
	return briefResult{
		Since: since.Unix(), GeneratedAt: now.Unix(), Sections: sec,
		Quiet: len(sec.Happened)+len(sec.NeedsYou)+len(sec.Blocked) == 0,
	}, nil
}

// briefSince is where a brief starts: ?since=, else the last sent time, else
// a day back.
func briefSince(last time.Time, now time.Time) time.Time {
	if last.IsZero() {
		return now.Add(-briefFirstSpan)
	}
	return last
}

func (b briefResult) markdown() string {
	var sb strings.Builder
	sb.WriteString("**Your daily brief**\n")
	part := func(title string, items []briefItem) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&sb, "\n**%s**\n", title)
		for _, it := range items {
			sb.WriteString("- " + it.Title)
			if it.Text != "" {
				sep := " — "
				if it.Kind == "task_retry" {
					sep = " " // the text starts with its own dash
				}
				sb.WriteString(sep + strings.ReplaceAll(it.Text, "\n", " "))
			}
			sb.WriteString("\n")
		}
	}
	part("Happened", b.Sections.Happened)
	part("Needs you", b.Sections.NeedsYou)
	part("Blocked", b.Sections.Blocked)
	return sb.String()
}

// ---- routes ----

func (s *server) handleBrief(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := userIDFrom(ctx)
	now := time.Now()
	var last time.Time
	if bs, ok := s.briefStore(); ok {
		cfg, err := bs.GetBriefSettings(ctx, userID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load the brief settings")
			return
		}
		last = cfg.LastSentAt
	}
	since := briefSince(last, now)
	if q := strings.TrimSpace(r.URL.Query().Get("since")); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_since", "since must be unix seconds")
			return
		}
		since = time.Unix(n, 0)
	}
	res, err := s.buildBrief(ctx, userID, since, now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not build the brief")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type briefSettingsView struct {
	Enabled    bool   `json:"enabled"`
	Time       string `json:"time"`
	TZ         string `json:"tz"`
	LastSentAt int64  `json:"last_sent_at"`
}

func toBriefSettingsView(b contracts.BriefSettings) briefSettingsView {
	v := briefSettingsView{Enabled: b.Enabled, Time: b.Time, TZ: b.TZ}
	if !b.LastSentAt.IsZero() {
		v.LastSentAt = b.LastSentAt.Unix()
	}
	return v
}

func (s *server) needBrief(w http.ResponseWriter) (contracts.BriefStore, bool) {
	bs, ok := s.briefStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "the daily brief is not available on this hub")
	}
	return bs, ok
}

func (s *server) handleGetBriefSettings(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBrief(w)
	if !ok {
		return
	}
	cfg, err := bs.GetBriefSettings(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the brief settings")
		return
	}
	writeJSON(w, http.StatusOK, toBriefSettingsView(cfg))
}

func parseBriefTime(s string) (h, m int, ok bool) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}

func (s *server) handlePutBriefSettings(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBrief(w)
	if !ok {
		return
	}
	var in struct {
		Enabled bool   `json:"enabled"`
		Time    string `json:"time"`
		TZ      string `json:"tz"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if _, _, ok := parseBriefTime(in.Time); !ok {
		writeErrCode(w, http.StatusBadRequest, "invalid_time", "time must be HH:MM (24 hour)")
		return
	}
	in.TZ = strings.TrimSpace(in.TZ)
	if in.TZ != "" {
		if len(in.TZ) > 64 {
			writeErrCode(w, http.StatusBadRequest, "invalid_tz", "unknown time zone")
			return
		}
		if _, err := time.LoadLocation(in.TZ); err != nil {
			writeErrCode(w, http.StatusBadRequest, "invalid_tz", "unknown time zone")
			return
		}
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	if err := bs.SaveBriefSettings(ctx, userID, contracts.BriefSettings{Enabled: in.Enabled, Time: in.Time, TZ: in.TZ}); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save the brief settings")
		return
	}
	cfg, err := bs.GetBriefSettings(ctx, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the brief settings")
		return
	}
	writeJSON(w, http.StatusOK, toBriefSettingsView(cfg))
}

// ---- scheduler ----

var briefRunMu sync.Mutex // one scheduler pass at a time per process

// runBriefLoop checks every interval whether a brief is due.
func (s *server) runBriefLoop(ctx context.Context, every time.Duration, clock func() time.Time) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.runBriefOnce(ctx, clock())
		}
	}
}

// briefDue reports whether the user's brief slot of today (in their zone) has
// passed and no brief went out since that slot.
func briefDue(cfg contracts.BriefSettings, now time.Time) bool {
	if !cfg.Enabled {
		return false
	}
	loc := time.UTC
	if cfg.TZ != "" {
		if l, err := time.LoadLocation(cfg.TZ); err == nil {
			loc = l
		}
	}
	h, m, ok := parseBriefTime(cfg.Time)
	if !ok {
		h, m = 8, 0
	}
	local := now.In(loc)
	slot := time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, loc)
	return !local.Before(slot) && cfg.LastSentAt.Before(slot)
}

// runBriefOnce sends the briefs that are due at `now`. A quiet brief sends
// nothing but still moves last_sent_at, so the next one covers only newer work.
func (s *server) runBriefOnce(ctx context.Context, now time.Time) {
	bs, ok := s.briefStore()
	if !ok {
		return
	}
	briefRunMu.Lock()
	defer briefRunMu.Unlock()
	users, err := bs.BriefUsers(ctx)
	if err != nil {
		log.Printf("httpapi: brief users: %v", err)
		return
	}
	for _, userID := range users {
		if ctx.Err() != nil {
			return
		}
		cfg, err := bs.GetBriefSettings(ctx, userID)
		if err != nil || !briefDue(cfg, now) {
			continue
		}
		if err := s.sendBrief(ctx, bs, userID, cfg, now); err != nil {
			log.Printf("httpapi: brief for %s: %v", userID, err)
		}
	}
}

func (s *server) sendBrief(ctx context.Context, bs contracts.BriefStore, userID string, cfg contracts.BriefSettings, now time.Time) error {
	res, err := s.buildBrief(ctx, userID, briefSince(cfg.LastSentAt, now), now)
	if err != nil {
		return err
	}
	if !res.Quiet {
		botID := s.defaultBotID(ctx, userID)
		if botID == "" {
			return fmt.Errorf("no default bot")
		}
		t, _, err := s.ensureBotDM(ctx, userID, botID)
		if err != nil {
			return err
		}
		msg := contracts.Message{
			ID: randomHex(16), ThreadID: t.ID, Role: "assistant", AuthorKind: contracts.AuthorBot, AuthorBotID: botID,
			Content: res.markdown(), CreatedAt: now.UTC(),
		}
		if err := s.deps.Store.SaveMessage(ctx, userID, msg); err != nil {
			return err // not marked sent: tried again next pass
		}
		s.emitThread(ctx, userID, t.ID, wire.KindMessage, wire.MessageOf(msg))
	}
	return bs.MarkBriefSent(ctx, userID, now)
}

// userFailText is the failure text a person sees for a failed turn: model and
// provider errors never show raw (owner rule: under Auto they fail over silently);
// anything else is the clipped error, which the user can act on.
func userFailText(errText string) string {
	if orch.ModelFailure(errText) {
		return "The model service was busy. Say “retry” and it will be picked up."
	}
	return clipText(errText, briefTextClip)
}
