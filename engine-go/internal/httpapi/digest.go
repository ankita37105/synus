package httpapi

// Chat digest and unread counts (docs/autonomy-contract.md 4.2): what finished
// in a chat since the user last looked, what needs them, and per-chat counts of
// finished tasks they have not seen yet. Everything is read from the sync log
// (task_update / file / approval_request events) plus the seen marks.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const (
	maxDigestItems = 50
	maxDigestFiles = 20 // per item
	maxNeedsText   = 500
	// Event rows read per call (newest kept).
	maxDigestEvents = 3000
	maxUnreadEvents = 5000
)

func (s *server) registerDigest(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("PUT /api/threads/{id}/seen", h(s.handleSetSeen))
	mux.Handle("GET /api/threads/{id}/digest", h(s.handleDigest))
	mux.Handle("GET /api/unread", h(s.handleUnread))
}

// ownedThread loads the caller's thread (404 not_found otherwise).
func (s *server) ownedThread(w http.ResponseWriter, r *http.Request) (contracts.Thread, bool) {
	th, err := s.deps.Store.GetThread(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "thread not found")
		return th, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load thread")
		return th, false
	}
	return th, true
}

func (s *server) handleSetSeen(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Seq *int64 `json:"seq"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Seq == nil || *in.Seq < 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_seq", "seq must be a number of 0 or more")
		return
	}
	th, ok := s.ownedThread(w, r)
	if !ok {
		return
	}
	if err := s.deps.Store.SetThreadSeen(r.Context(), userIDFrom(r.Context()), th.ID, *in.Seq); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- digest ----

type digestFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type digestItem struct {
	TaskID     string       `json:"task_id"`
	Title      string       `json:"title"`
	Status     string       `json:"status"`
	Summary    string       `json:"summary"`
	FinishedAt int64        `json:"finished_at"` // unix seconds, like wire.Task
	Files      []digestFile `json:"files"`
}

type digestNeed struct {
	TaskID string `json:"task_id"`
	Kind   string `json:"kind"` // "approval" | "mission_blocked"
	Text   string `json:"text"`
}

// taskEvent is the part of a task_update payload (wire.Task) the digest reads.
type taskEvent struct {
	ID           string `json:"id"`
	TaskID       string `json:"task_id"`
	Status       string `json:"status"`
	ParentTaskID string `json:"parent_task_id"`
}

func (e taskEvent) id() string {
	if e.ID != "" {
		return e.ID
	}
	return e.TaskID
}

// finishedTaskOf reports the top-level task a task_update event finished.
func finishedTaskOf(ev contracts.SyncEvent) (string, bool) {
	if ev.Kind != wire.KindTaskUpdate {
		return "", false
	}
	var te taskEvent
	if json.Unmarshal(ev.Payload, &te) != nil || te.id() == "" || te.ParentTaskID != "" || !contracts.TaskTerminal(te.Status) {
		return "", false
	}
	return te.id(), true
}

func (s *server) handleDigest(w http.ResponseWriter, r *http.Request) {
	th, ok := s.ownedThread(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	var since int64
	if q := strings.TrimSpace(r.URL.Query().Get("since")); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_since", "since must be a number of 0 or more")
			return
		}
		since = n
	}
	// Missing or 0 means "since the user last looked" (a reloaded page only
	// knows seq 0). Without a stored mark it stays 0.
	if since == 0 {
		if seen, err := s.deps.Store.ThreadSeen(ctx, userID); err == nil {
			since = seen[th.ID]
		}
	}
	// Only this chat's few relevant kinds, newest first and capped: a chat
	// with no seen mark (or an old one) would else load the user's whole log.
	evs, err := s.deps.Store.ThreadEvents(ctx, userID, contracts.EventQuery{
		ThreadID: th.ID, SinceSeq: since, Limit: maxDigestEvents,
		Kinds: []string{wire.KindTaskUpdate, wire.KindFile, wire.KindApproval},
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load events")
		return
	}

	var order []string      // finished tasks, in finish order (latest finish wins)
	pos := map[string]int{} // task id -> index in order
	files := map[string][]digestFile{}
	fileSeen := map[string]bool{}
	type approval struct{ taskID, text string }
	var approvals []approval
	approvalSeen := map[string]bool{}
	for _, ev := range evs {
		if ev.ThreadID != th.ID {
			continue
		}
		switch ev.Kind {
		case wire.KindTaskUpdate:
			if id, ok := finishedTaskOf(ev); ok {
				if i, dup := pos[id]; dup {
					order[i] = ""
				}
				pos[id] = len(order)
				order = append(order, id)
			}
		case wire.KindFile:
			var p struct {
				TaskID string    `json:"task_id"`
				File   wire.File `json:"file"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil || p.File.ID == "" || fileSeen[p.File.ID] {
				continue
			}
			tid := p.TaskID
			if tid == "" {
				tid = p.File.TaskID
			}
			if tid == "" || len(files[tid]) >= maxDigestFiles {
				continue
			}
			fileSeen[p.File.ID] = true
			files[tid] = append(files[tid], digestFile{ID: p.File.ID, Name: p.File.Name})
		case wire.KindApproval:
			var p struct {
				TaskID     string `json:"task_id"`
				ApprovalID string `json:"approval_id"`
				Summary    string `json:"summary"`
				Command    string `json:"command"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil || p.TaskID == "" {
				continue
			}
			key := p.TaskID + "/" + p.ApprovalID
			if approvalSeen[key] {
				continue
			}
			approvalSeen[key] = true
			text := strings.TrimSpace(p.Summary)
			if text == "" {
				text = strings.TrimSpace(p.Command)
			}
			if text == "" {
				text = "Waiting for your OK"
			}
			approvals = append(approvals, approval{p.TaskID, clipText(text, maxNeedsText)})
		}
	}

	items := []digestItem{}
	for i := len(order) - 1; i >= 0 && len(items) < maxDigestItems; i-- { // newest first
		id := order[i]
		if id == "" {
			continue
		}
		t, err := s.deps.Store.GetTask(ctx, userID, id)
		if err != nil || t.ThreadID != th.ID || !contracts.TaskTerminal(t.Status) {
			continue // deleted, or started again since
		}
		it := digestItem{TaskID: t.ID, Title: t.Title, Status: t.Status, Summary: t.Summary, Files: files[t.ID]}
		if !t.FinishedAt.IsZero() {
			it.FinishedAt = t.FinishedAt.Unix()
		}
		if it.Files == nil {
			it.Files = []digestFile{}
		}
		items = append(items, it)
	}

	needs := []digestNeed{}
	waiting := map[string]bool{}
	for _, a := range approvals {
		ok, known := waiting[a.taskID]
		if !known {
			t, err := s.deps.Store.GetTask(ctx, userID, a.taskID)
			ok = err == nil && t.Status == contracts.TaskWaiting
			waiting[a.taskID] = ok
		}
		if ok {
			needs = append(needs, digestNeed{TaskID: a.taskID, Kind: "approval", Text: a.text})
		}
	}

	var mission any // null when the chat has none
	if m, err := s.deps.Store.GetMission(ctx, userID, th.ID); err == nil {
		mission = m
		if m.State == contracts.MissionBlocked {
			text := strings.TrimSpace(strings.Join(m.Needs, ", "))
			if text == "" {
				text = strings.TrimSpace(m.LastReport)
			}
			if text == "" {
				text = "The mission is waiting for you"
			}
			needs = append(needs, digestNeed{Kind: "mission_blocked", Text: clipText(text, maxNeedsText)})
		}
	} else if !errors.Is(err, contracts.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, "could not load the mission")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"since": since, "items": items, "needs_you": needs, "mission": mission})
}

// ---- unread ----

// handleUnread counts, per chat with a seen mark, the top-level tasks that
// finished after it. Chats the user never opened have no mark and no count.
func (s *server) handleUnread(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := userIDFrom(ctx)
	seen, err := s.deps.Store.ThreadSeen(ctx, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load")
		return
	}
	out := map[string]int{}
	if len(seen) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"threads": out})
		return
	}
	from := int64(-1)
	for _, v := range seen {
		if from < 0 || v < from {
			from = v
		}
	}
	// Only task updates, the newest maxUnreadEvents: counts of very old unread
	// work may come out low, which is fine for a badge.
	evs, err := s.deps.Store.ThreadEvents(ctx, userID, contracts.EventQuery{
		SinceSeq: from, Kinds: []string{wire.KindTaskUpdate}, Limit: maxUnreadEvents,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load events")
		return
	}
	counted := map[string]bool{}
	for _, ev := range evs {
		mark, ok := seen[ev.ThreadID]
		if !ok || ev.SeqID <= mark {
			continue
		}
		id, ok := finishedTaskOf(ev)
		if !ok || counted[id] {
			continue
		}
		counted[id] = true
		out[ev.ThreadID]++
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": out})
}
