package httpapi

// board.go: the task board (Phase 6, docs/design/BOARD-API.md). A board belongs
// to a project or a bot; items move todo -> in_progress -> blocked -> done.
// Moving an item to Blocked saves a system line in the owner's chat and emits
// board_blocked (the "needs you" signal that the Inbox also lists). Routes need
// a store that implements contracts.BoardStore, else 501 not_implemented.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const (
	kindBoardItem        = "board_item"
	kindBoardItemDeleted = "board_item_deleted"
	kindBoardBlocked     = "board_blocked"

	boardNodeRatePerMin     = 120
	boardNodeUserRatePerMin = 300
	// boardPostFinish is how long after a run finished "done" its token may still
	// touch the board (the agent's final moves).
	boardPostFinish = 2 * time.Minute
)

func (s *server) boardStore() (contracts.BoardStore, bool) {
	bs, ok := s.deps.Store.(contracts.BoardStore)
	return bs, ok
}

func (s *server) needBoards(w http.ResponseWriter) (contracts.BoardStore, bool) {
	bs, ok := s.boardStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "boards are not available on this hub")
	}
	return bs, ok
}

// ---- JSON views ----

type boardItemView struct {
	ID            string `json:"id"`
	BoardID       string `json:"board_id"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	AssigneeBotID string `json:"assignee_bot_id"`
	BlockedReason string `json:"blocked_reason"`
	Ref           string `json:"ref"`
	Sort          int    `json:"sort"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

func toBoardItemView(it contracts.BoardItem) boardItemView {
	return boardItemView{
		ID: it.ID, BoardID: it.BoardID, Title: it.Title, Status: it.Status,
		AssigneeBotID: it.AssigneeBotID, BlockedReason: it.BlockedReason, Ref: it.Ref, Sort: it.Sort,
		CreatedAt: it.CreatedAt.Unix(), UpdatedAt: it.UpdatedAt.Unix(),
	}
}

// boardErr is a validation or lookup failure with its HTTP shape.
type boardErr struct {
	status    int
	code, msg string
}

func (e *boardErr) write(w http.ResponseWriter) { writeErrCode(w, e.status, e.code, e.msg) }

func boardInternal(what string, err error) *boardErr {
	log.Printf("httpapi: board: %s: %v", what, err)
	return &boardErr{http.StatusInternalServerError, "internal", what}
}

// boardInfo describes the board an id resolves to.
type boardInfo struct {
	ID, Kind, Name string // Kind: "project" | "bot"
}

// resolveBoard finds the project or bot the user owns with that id.
func (s *server) resolveBoard(ctx context.Context, userID, boardID string) (boardInfo, *boardErr) {
	notFound := &boardErr{http.StatusNotFound, "not_found", "board not found"}
	if boardID == "" {
		return boardInfo{}, notFound
	}
	if p, err := s.deps.Store.GetProject(ctx, userID, boardID); err == nil {
		return boardInfo{ID: p.ID, Kind: "project", Name: p.Name}, nil
	} else if !errors.Is(err, contracts.ErrNotFound) {
		return boardInfo{}, boardInternal("could not load the board", err)
	}
	if bs, ok := s.botStore(); ok {
		if b, err := bs.GetBot(ctx, userID, boardID); err == nil {
			return boardInfo{ID: b.ID, Kind: "bot", Name: b.Name}, nil
		} else if !errors.Is(err, contracts.ErrNotFound) {
			return boardInfo{}, boardInternal("could not load the board", err)
		}
	}
	return boardInfo{}, notFound
}

// checkAssignee: "" (unassigned) or one of the user's bots.
func (s *server) checkAssignee(ctx context.Context, userID, botID string) *boardErr {
	if botID == "" {
		return nil
	}
	bad := &boardErr{http.StatusBadRequest, "invalid_assignee", "assignee_bot_id must be one of your bots"}
	bs, ok := s.botStore()
	if !ok {
		return bad
	}
	if _, err := bs.GetBot(ctx, userID, botID); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			return bad
		}
		return boardInternal("could not check the assignee", err)
	}
	return nil
}

func checkBoardTitle(title string) (string, *boardErr) {
	t := strings.TrimSpace(title)
	if t == "" || utf8.RuneCountInString(t) > contracts.MaxBoardTitleRunes {
		return "", &boardErr{http.StatusBadRequest, "invalid_title", "title must be 1-200 characters"}
	}
	return t, nil
}

func checkBoardStatus(status string) *boardErr {
	if !contracts.ValidBoardStatus(status) {
		return &boardErr{http.StatusBadRequest, "invalid_status", "status must be todo, in_progress, blocked or done"}
	}
	return nil
}

func reasonRequired() *boardErr {
	return &boardErr{http.StatusBadRequest, "reason_required", "a blocked item needs a reason"}
}

// ---- shared operations (user and node routes) ----

type boardNew struct {
	BoardID, Title, Status, Assignee, Reason, Ref string
}

func (s *server) boardCreate(ctx context.Context, bs contracts.BoardStore, userID string, in boardNew) (contracts.BoardItem, *boardErr) {
	title, be := checkBoardTitle(in.Title)
	if be != nil {
		return contracts.BoardItem{}, be
	}
	if in.Status == "" {
		in.Status = contracts.BoardTodo
	}
	if be := checkBoardStatus(in.Status); be != nil {
		return contracts.BoardItem{}, be
	}
	reason := strings.TrimSpace(in.Reason)
	if in.Status == contracts.BoardBlocked && reason == "" {
		return contracts.BoardItem{}, reasonRequired()
	}
	if in.Status != contracts.BoardBlocked {
		reason = ""
	}
	if be := s.checkAssignee(ctx, userID, in.Assignee); be != nil {
		return contracts.BoardItem{}, be
	}
	it, err := bs.CreateBoardItem(ctx, contracts.BoardItem{
		UserID: userID, BoardID: in.BoardID, Title: title, Status: in.Status,
		AssigneeBotID: in.Assignee, BlockedReason: reason, Ref: strings.TrimSpace(in.Ref),
	})
	if errors.Is(err, contracts.ErrConflict) {
		return contracts.BoardItem{}, &boardErr{http.StatusConflict, "board_full", "too many board items; delete some first"}
	}
	if err != nil {
		return contracts.BoardItem{}, boardInternal("could not save the item", err)
	}
	s.afterBoardChange(ctx, userID, "", it)
	return it, nil
}

// boardChange applies a patch (also used for moves) after validating it.
func (s *server) boardChange(ctx context.Context, bs contracts.BoardStore, userID string, old contracts.BoardItem, p contracts.BoardItemPatch) (contracts.BoardItem, *boardErr) {
	if p.Title != nil {
		t, be := checkBoardTitle(*p.Title)
		if be != nil {
			return contracts.BoardItem{}, be
		}
		p.Title = &t
	}
	if p.Status != nil {
		if be := checkBoardStatus(*p.Status); be != nil {
			return contracts.BoardItem{}, be
		}
	}
	if p.AssigneeBotID != nil {
		if be := s.checkAssignee(ctx, userID, *p.AssigneeBotID); be != nil {
			return contracts.BoardItem{}, be
		}
	}
	if p.BlockedReason != nil {
		r := strings.TrimSpace(*p.BlockedReason)
		p.BlockedReason = &r
	}
	if p.Ref != nil {
		r := strings.TrimSpace(*p.Ref)
		p.Ref = &r
	}
	// The status the item ends in, and the reason it will carry.
	status := old.Status
	if p.Status != nil {
		status = *p.Status
	}
	reason := old.BlockedReason
	if p.BlockedReason != nil {
		reason = *p.BlockedReason
	}
	if status == contracts.BoardBlocked && strings.TrimSpace(reason) == "" {
		return contracts.BoardItem{}, reasonRequired()
	}
	it, err := bs.UpdateBoardItem(ctx, userID, old.ID, p)
	if errors.Is(err, contracts.ErrNotFound) {
		return contracts.BoardItem{}, &boardErr{http.StatusNotFound, "not_found", "board item not found"}
	}
	if errors.Is(err, contracts.ErrInvalidTransition) {
		return contracts.BoardItem{}, checkBoardStatus("?")
	}
	if err != nil {
		return contracts.BoardItem{}, boardInternal("could not save the item", err)
	}
	s.afterBoardChange(ctx, userID, old.Status, it)
	return it, nil
}

// afterBoardChange emits board_item and, when the item just entered Blocked,
// tells the owner's chat and emits board_blocked. prevStatus "" = new item.
func (s *server) afterBoardChange(ctx context.Context, userID, prevStatus string, it contracts.BoardItem) {
	s.emitUser(ctx, userID, kindBoardItem, map[string]any{"item": toBoardItemView(it)})
	if it.Status == contracts.BoardBlocked && prevStatus != contracts.BoardBlocked {
		s.notifyBlocked(ctx, userID, it)
	}
}

// blockedOwnerBot is the bot whose chat hears about a blocked item: the bot of
// a bot board, else the project item's assignee, else the default bot.
func (s *server) blockedOwnerBot(ctx context.Context, userID string, it contracts.BoardItem) string {
	if bs, ok := s.botStore(); ok {
		if _, err := bs.GetBot(ctx, userID, it.BoardID); err == nil {
			return it.BoardID
		}
	}
	if it.AssigneeBotID != "" {
		return it.AssigneeBotID
	}
	return s.defaultBotID(ctx, userID)
}

func (s *server) notifyBlocked(ctx context.Context, userID string, it contracts.BoardItem) {
	threadID := ""
	if botID := s.blockedOwnerBot(ctx, userID, it); botID != "" {
		t, _, err := s.ensureBotDM(ctx, userID, botID)
		if err != nil {
			log.Printf("httpapi: board blocked: chat of bot %s: %v", botID, err)
		} else {
			threadID = t.ID
			msg := contracts.Message{
				ID: randomHex(16), ThreadID: t.ID, Role: "system", AuthorKind: contracts.AuthorSystem,
				Content:   fmt.Sprintf("Blocked: %s — %s", it.Title, it.BlockedReason),
				CreatedAt: time.Now().UTC(),
			}
			if err := s.deps.Store.SaveMessage(ctx, userID, msg); err != nil {
				log.Printf("httpapi: board blocked: save message: %v", err)
				threadID = ""
			} else {
				s.emitThread(ctx, userID, t.ID, wire.KindMessage, wire.MessageOf(msg))
			}
		}
	}
	s.emitUser(ctx, userID, kindBoardBlocked, map[string]any{"item": toBoardItemView(it), "thread_id": threadID})
}

// emitThread appends a thread-scoped sync event and fans it out live.
func (s *server) emitThread(ctx context.Context, userID, threadID, kind string, payload any) {
	if s.deps.Link != nil {
		s.deps.Link.Emit(ctx, userID, threadID, kind, payload)
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	e := contracts.SyncEvent{ThreadID: threadID, Kind: kind, Payload: raw, CreatedAt: time.Now().UTC()}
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

// ---- user routes ----

func (s *server) registerBoard(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/boards/{board_id}/items", h(s.handleBoardList))
	mux.Handle("POST /api/boards/{board_id}/items", h(s.handleBoardCreate))
	mux.Handle("PATCH /api/board-items/{id}", h(s.handleBoardPatch))
	mux.Handle("POST /api/board-items/{id}/move", h(s.handleBoardMove))
	mux.Handle("DELETE /api/board-items/{id}", h(s.handleBoardDelete))

	mux.Handle("GET /api/node/board", s.boardNodeAuth(s.handleNodeBoardList))
	mux.Handle("POST /api/node/board", s.boardNodeAuth(s.handleNodeBoardAdd))
	mux.Handle("POST /api/node/board/{id}/move", s.boardNodeAuth(s.handleNodeBoardMove))
}

func (s *server) handleBoardList(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	info, be := s.resolveBoard(r.Context(), userID, r.PathValue("board_id"))
	if be != nil {
		be.write(w)
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	if status != "" {
		if be := checkBoardStatus(status); be != nil {
			be.write(w)
			return
		}
	}
	items, err := bs.ListBoardItems(r.Context(), userID, contracts.BoardQuery{
		BoardID: info.ID, Status: status, AssigneeBotID: q.Get("assignee"),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the board")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"board": map[string]string{"id": info.ID, "kind": info.Kind, "name": info.Name},
		"items": boardItemViews(items),
	})
}

func boardItemViews(items []contracts.BoardItem) []boardItemView {
	out := make([]boardItemView, 0, len(items))
	for _, it := range items {
		out = append(out, toBoardItemView(it))
	}
	return out
}

func (s *server) handleBoardCreate(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	info, be := s.resolveBoard(r.Context(), userID, r.PathValue("board_id"))
	if be != nil {
		be.write(w)
		return
	}
	var in struct {
		Title         string `json:"title"`
		Status        string `json:"status"`
		AssigneeBotID string `json:"assignee_bot_id"`
		BlockedReason string `json:"blocked_reason"`
		Ref           string `json:"ref"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	it, be := s.boardCreate(r.Context(), bs, userID, boardNew{
		BoardID: info.ID, Title: in.Title, Status: in.Status, Assignee: in.AssigneeBotID,
		Reason: in.BlockedReason, Ref: in.Ref,
	})
	if be != nil {
		be.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": toBoardItemView(it)})
}

// ownedBoardItem loads the caller's item or answers 404.
func (s *server) ownedBoardItem(w http.ResponseWriter, r *http.Request, bs contracts.BoardStore) (contracts.BoardItem, bool) {
	it, err := bs.GetBoardItem(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "board item not found")
		return it, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the item")
		return it, false
	}
	return it, true
}

func (s *server) handleBoardPatch(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	var in struct {
		Title         *string `json:"title"`
		Status        *string `json:"status"`
		AssigneeBotID *string `json:"assignee_bot_id"`
		BlockedReason *string `json:"blocked_reason"`
		Ref           *string `json:"ref"`
		Sort          *int    `json:"sort"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	old, ok := s.ownedBoardItem(w, r, bs)
	if !ok {
		return
	}
	it, be := s.boardChange(r.Context(), bs, userIDFrom(r.Context()), old, contracts.BoardItemPatch{
		Title: in.Title, Status: in.Status, AssigneeBotID: in.AssigneeBotID,
		BlockedReason: in.BlockedReason, Ref: in.Ref, Sort: in.Sort,
	})
	if be != nil {
		be.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": toBoardItemView(it)})
}

func (s *server) handleBoardMove(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	var in struct {
		Status        string  `json:"status"`
		Sort          *int    `json:"sort"`
		BlockedReason *string `json:"blocked_reason"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	old, ok := s.ownedBoardItem(w, r, bs)
	if !ok {
		return
	}
	it, be := s.boardChange(r.Context(), bs, userIDFrom(r.Context()), old, contracts.BoardItemPatch{
		Status: &in.Status, Sort: in.Sort, BlockedReason: in.BlockedReason,
	})
	if be != nil {
		be.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": toBoardItemView(it)})
}

func (s *server) handleBoardDelete(w http.ResponseWriter, r *http.Request) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	it, ok := s.ownedBoardItem(w, r, bs)
	if !ok {
		return
	}
	if err := bs.DeleteBoardItem(r.Context(), userID, it.ID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, "could not delete the item")
		return
	}
	s.emitUser(r.Context(), userID, kindBoardItemDeleted, map[string]any{"id": it.ID, "board_id": it.BoardID})
	w.WriteHeader(http.StatusNoContent)
}

// ---- node routes (agents on servers) ----

// boardCaller is the authenticated run: the user, its node and the live task.
type boardCaller struct {
	userID string
	node   contracts.Node
	task   contracts.Task
}

type boardLimiters struct{ node, user Limiter }

var boardLims sync.Map // *server -> *boardLimiters

func (s *server) boardLimits() *boardLimiters {
	if v, ok := boardLims.Load(s); ok {
		return v.(*boardLimiters)
	}
	mk := func(name string, limit int) Limiter {
		if s.deps.NewLimiter != nil {
			if l := s.deps.NewLimiter(name, limit, time.Minute); l != nil {
				return l
			}
		}
		return newRateLimiter(limit, time.Minute, nodeLLMRateKeys)
	}
	v, _ := boardLims.LoadOrStore(s, &boardLimiters{node: mk("node_board", boardNodeRatePerMin), user: mk("user_board", boardNodeUserRatePerMin)})
	return v.(*boardLimiters)
}

// boardTaskLive: running or waiting, or done only moments ago.
func boardTaskLive(t contracts.Task, now time.Time) bool {
	switch t.Status {
	case contracts.TaskRunning, contracts.TaskWaiting:
		return true
	case contracts.TaskDone:
		return !t.FinishedAt.IsZero() && now.Before(t.FinishedAt.Add(boardPostFinish))
	}
	return false
}

// boardNodeAuth authenticates the run's model token like the memory routes (a
// scoped token, or the node's token plus X-Synus-Task-Id) and requires a live
// task: the task's bot is the actor. It does not depend on memory being set up.
func (s *server) boardNodeAuth(h func(http.ResponseWriter, *http.Request, boardCaller)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			tok = strings.TrimSpace(r.Header.Get("x-api-key"))
		}
		if tok == "" || len(tok) > maxScopedTokenLen {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing model token")
			return
		}
		ctx := r.Context()
		now := time.Now()
		bad := func() { writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token") }
		var c boardCaller
		if strings.HasPrefix(tok, scopedTokenPrefix) {
			cl, ok := s.parseScopedLLMToken(tok, now)
			if !ok {
				bad()
				return
			}
			t, err := s.deps.Store.GetTask(ctx, cl.User, cl.Task)
			if err != nil || t.NodeID != cl.Node || t.UserID != cl.User {
				bad()
				return
			}
			n, err := s.deps.Store.GetNode(ctx, cl.User, cl.Node)
			if err != nil {
				bad()
				return
			}
			c = boardCaller{userID: cl.User, node: n, task: t}
		} else {
			if len(tok) > 256 {
				bad()
				return
			}
			th, ok := s.parseLLMToken(tok)
			if !ok {
				bad()
				return
			}
			n, err := s.deps.Store.NodeByTokenHash(ctx, th)
			if err != nil {
				bad()
				return
			}
			id := strings.TrimSpace(r.Header.Get("X-Synus-Task-Id"))
			if id == "" {
				writeErrCode(w, http.StatusBadRequest, "task_required", "send the running task id in X-Synus-Task-Id")
				return
			}
			t, err := s.deps.Store.GetTask(ctx, n.UserID, id)
			if err != nil || t.NodeID != n.ID {
				writeErrCode(w, http.StatusForbidden, "task_not_on_node", "that task does not belong to this server")
				return
			}
			c = boardCaller{userID: n.UserID, node: n, task: t}
		}
		if !boardTaskLive(c.task, now) {
			writeErrCode(w, http.StatusForbidden, "task_not_active", "that task is not running")
			return
		}
		if s.acct != nil {
			flags, err := s.acct.UserFlags(ctx, c.userID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "could not verify node owner")
				return
			}
			if flags.Suspended {
				writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
				return
			}
		}
		lims := s.boardLimits()
		if !lims.node.Allow("node:"+c.node.ID) || !lims.user.Allow("user:"+c.userID) {
			w.Header().Set("Retry-After", "30")
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many board requests; slow down")
			return
		}
		h(w, r, c)
	})
}

// actorBot is the bot running the task: its BotID, else the default bot.
func (s *server) actorBot(ctx context.Context, c boardCaller) string {
	if c.task.BotID != "" {
		return c.task.BotID
	}
	return s.defaultBotID(ctx, c.userID)
}

// nodeBoard resolves the board a node request means: omitted = the actor bot's
// board; else the task's own project or one of the user's bots.
func (s *server) nodeBoard(ctx context.Context, c boardCaller, boardID string) (boardInfo, *boardErr) {
	boardID = strings.TrimSpace(boardID)
	if boardID == "" {
		boardID = s.actorBot(ctx, c)
	}
	info, be := s.resolveBoard(ctx, c.userID, boardID)
	if be != nil {
		return info, be
	}
	if info.Kind == "project" && info.ID != c.task.ProjectID {
		return boardInfo{}, &boardErr{http.StatusForbidden, "forbidden", "this run may only use its own project's board"}
	}
	return info, nil
}

func (s *server) handleNodeBoardList(w http.ResponseWriter, r *http.Request, c boardCaller) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	info, be := s.nodeBoard(r.Context(), c, r.URL.Query().Get("board"))
	if be != nil {
		be.write(w)
		return
	}
	status := r.URL.Query().Get("status")
	if status != "" {
		if be := checkBoardStatus(status); be != nil {
			be.write(w)
			return
		}
	}
	items, err := bs.ListBoardItems(r.Context(), c.userID, contracts.BoardQuery{BoardID: info.ID, Status: status})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the board")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"board_id": info.ID, "items": boardItemViews(items)})
}

func (s *server) handleNodeBoardAdd(w http.ResponseWriter, r *http.Request, c boardCaller) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	var in struct {
		Board    string `json:"board"`
		Title    string `json:"title"`
		Status   string `json:"status"`
		Assignee string `json:"assignee"`
		Reason   string `json:"reason"`
		Ref      string `json:"ref"`
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	info, be := s.nodeBoard(r.Context(), c, in.Board)
	if be != nil {
		be.write(w)
		return
	}
	if in.Assignee == "" {
		in.Assignee = s.actorBot(r.Context(), c) // the bot that adds it owns it unless it says otherwise
	}
	it, be := s.boardCreate(r.Context(), bs, c.userID, boardNew{
		BoardID: info.ID, Title: in.Title, Status: in.Status, Assignee: in.Assignee, Reason: in.Reason, Ref: in.Ref,
	})
	if be != nil {
		be.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": toBoardItemView(it)})
}

func (s *server) handleNodeBoardMove(w http.ResponseWriter, r *http.Request, c boardCaller) {
	bs, ok := s.needBoards(w)
	if !ok {
		return
	}
	var in struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	old, err := bs.GetBoardItem(r.Context(), c.userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "board item not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the item")
		return
	}
	// The item must sit on a board this run may use.
	if _, be := s.nodeBoard(r.Context(), c, old.BoardID); be != nil {
		if be.status == http.StatusNotFound {
			be = &boardErr{http.StatusNotFound, "not_found", "board item not found"}
		}
		be.write(w)
		return
	}
	patch := contracts.BoardItemPatch{Status: &in.Status}
	if reason := strings.TrimSpace(in.Reason); reason != "" {
		patch.BlockedReason = &reason
	}
	it, be := s.boardChange(r.Context(), bs, c.userID, old, patch)
	if be != nil {
		be.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": toBoardItemView(it)})
}
