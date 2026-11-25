package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/memory"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/orch/botrun"
)

// Shared memory routes (docs/autonomy-contract.md 7.3).
//
// Node API (the agent calls it; it holds only its hub-LLM credential, never the
// node token):
//
//	POST /api/node/memory/search  {query, k?<=20, project_id?, kinds?}
//	POST /api/node/memory/add     {text, kind, tags?, importance?, agent?, scope? "shared"|"bot"}
//	GET  /api/node/notes/{board}  POST {text, author?}
//
// Auth = the same tokens the hub LLM proxy accepts (node_llm.go, llm_scope.go):
// a per-run scoped token "snl_s.<claims>.<sig>" (user, node and task from the
// claims; the task must be running or waiting on that node, or have finished
// "done" less than memPostFinishWindow ago — then only for
// memPostFinishCalls calls — so the agent can save its final summary), or the node's
// legacy LLM token "snl_<hash>.<sig>" (user and node from the node row; the
// task, when needed, from X-Synus-Task-Id, checked to be on that node). The
// Bearer header or x-api-key carries it. Provenance (node, task, thread,
// project) always comes from the token, never from the body.
//
// Board of the notes = the mission thread id when the run's root task's thread
// has a mission, else the root task id; {board} must be that id or "current".
// A node's note is author_kind "agent" with author "<node name> · <agent>"
// (body "agent", default "agent"/"helper"); a body "author" is ignored, so
// only the user's own notes (session auth) read as "you".
//
// Limits: memNodeRateLimit per node and memUserRateLimit per user (all of a
// user's nodes together) per minute; daily caps per user in the service
// (memory.ErrQuota -> 429).
//
// User API (session auth, owner-scoped): GET /api/memory?q=&kind=&project=&server=,
// DELETE /api/memory/{id}, GET /api/memory/entities?q=, GET /api/memory/graph?entity=,
// and GET/POST /api/notes/{board} (the panel's "Team notes"; board = one of the
// user's thread or task ids), DELETE /api/notes/{board}/{id}. GET /api/memory
// takes include_superseded=1 (browse only) and caps q at memMaxUserQueryRunes.

const (
	memNodeRateLimit     = 600  // memory calls per node per minute
	memUserRateLimit     = 1200 // memory calls per user (all nodes) per minute
	memPostFinishWindow  = 2 * time.Minute
	memPostFinishCalls   = 6 // memory calls a "done" task may still make in that window
	memMaxBody           = 64 << 10
	memMaxQueryRunes     = 2000
	memMaxUserQueryRunes = 500
	memUserBudget        = 3 * time.Second
	memHookParallel      = 16
	memHookTimeout       = 15 * time.Second
	memMaxBoardDepth     = 8
	memMaxAgentNameRunes = 40
)

// memoryStoreFor returns the store's shared-memory capability (nil: the store
// does not have it and the routes answer 503). Tests replace it.
var memoryStoreFor = func(st contracts.Store) contracts.MemoryStore {
	ms, _ := any(st).(contracts.MemoryStore)
	return ms
}

type memState struct {
	svc        *memory.Service
	lim        Limiter // per node
	userLim    Limiter // per user
	hookSem    chan struct{}
	postFinish postFinishCalls
}

var memStates sync.Map // *server -> *memState

func (s *server) memState() *memState {
	v, _ := memStates.Load(s)
	m, _ := v.(*memState)
	return m
}

func (s *server) memSvc() *memory.Service {
	if m := s.memState(); m != nil {
		return m.svc
	}
	return nil
}

func (s *server) registerMemory(mux *http.ServeMux) {
	st := &memState{hookSem: make(chan struct{}, memHookParallel), postFinish: postFinishCalls{limit: memPostFinishCalls}}
	if s.deps.NewLimiter != nil {
		st.lim = s.deps.NewLimiter("node_memory", memNodeRateLimit, time.Minute)
		st.userLim = s.deps.NewLimiter("user_memory", memUserRateLimit, time.Minute)
	}
	if st.lim == nil {
		st.lim = newRateLimiter(memNodeRateLimit, time.Minute, nodeLLMRateKeys)
	}
	if st.userLim == nil {
		st.userLim = newRateLimiter(memUserRateLimit, time.Minute, nodeLLMRateKeys)
	}
	if ms := memoryStoreFor(s.deps.Store); ms != nil {
		cfg := memory.Config{Store: ms, Embedder: s.deps.Embedder}
		if s.deps.Store != nil {
			cfg.Chunks = s.deps.Store // task_summary deletes drop the run-context chunk too
		}
		if s.deps.HubKeys != nil {
			cfg.Keys = s.deps.HubKeys
		}
		st.svc = memory.New(cfg)
		st.svc.Start()
		if s.deps.Link != nil {
			go func() { <-s.deps.Link.Done(); st.svc.Close() }()
			s.deps.Link.SetMemoryHook(s.memoryHook)
		}
		if s.orch != nil {
			s.orch.SetMemorySearcher(orchMemory{s})
		}
	} else {
		log.Printf("httpapi: store has no shared memory; /api/memory and /api/node/memory answer 503")
	}
	memStates.Store(s, st)

	mux.Handle("POST /api/node/memory/search", s.memNodeAuth(s.handleNodeMemorySearch))
	mux.Handle("POST /api/node/memory/add", s.memNodeAuth(s.handleNodeMemoryAdd))
	mux.Handle("GET /api/node/notes/{board}", s.memNodeAuth(s.handleNodeNotesList))
	mux.Handle("POST /api/node/notes/{board}", s.memNodeAuth(s.handleNodeNotesAdd))

	mux.Handle("GET /api/memory", s.auth(s.needMem(s.handleMemoryList)))
	mux.Handle("POST /api/memory", s.auth(s.needMem(s.handleMemoryAdd)))
	mux.Handle("DELETE /api/memory/{id}", s.auth(s.needMem(s.handleMemoryDelete)))
	mux.Handle("GET /api/memory/entities", s.auth(s.needMem(s.handleMemoryEntities)))
	mux.Handle("GET /api/memory/graph", s.auth(s.needMem(s.handleMemoryGraph)))
	mux.Handle("GET /api/notes/{board}", s.auth(s.needMem(s.handleUserNotesList)))
	mux.Handle("POST /api/notes/{board}", s.auth(s.needMem(s.handleUserNotesAdd)))
	mux.Handle("DELETE /api/notes/{board}/{id}", s.auth(s.needMem(s.handleUserNoteDelete)))
}

func memUnavailable(w http.ResponseWriter) {
	writeErrCode(w, http.StatusServiceUnavailable, "memory_unavailable", "shared memory is not available on this hub")
}

func (s *server) needMem(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.memSvc() == nil {
			memUnavailable(w)
			return
		}
		h(w, r)
	})
}

// ---- node auth ----

// memCaller is the authenticated agent: its node and (when known) its task.
type memCaller struct {
	node contracts.Node
	task *contracts.Task
	// gwBot is the bot a chat app session (Telegram, Discord, Slack: no task) speaks as, named in
	// X-Synus-Bot and checked against the user's gateway choices (gatewaybots.go). "" = none.
	gwBot string
}

// memTaskLive: a running or waiting task; a task that finished "done" (not
// stopped or failed) only within memPostFinishWindow and for at most
// memPostFinishCalls calls (the agent's final memory/notes saves). A queued
// task has no run yet, so nothing may use its id.
func (st *memState) memTaskLive(t contracts.Task, now time.Time) bool {
	switch t.Status {
	case contracts.TaskRunning, contracts.TaskWaiting:
		return true
	case contracts.TaskDone:
		if t.FinishedAt.IsZero() {
			return false
		}
		expiry := t.FinishedAt.Add(memPostFinishWindow)
		if !now.Before(expiry) {
			return false
		}
		return st.postFinish.take(t.ID, expiry, now)
	}
	return false
}

func (s *server) memNodeAuth(h func(http.ResponseWriter, *http.Request, memCaller)) http.Handler {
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
		st := s.memState()
		if st == nil || st.svc == nil {
			memUnavailable(w)
			return
		}
		var c memCaller
		if strings.HasPrefix(tok, scopedTokenPrefix) {
			cl, ok := s.parseScopedLLMToken(tok, now)
			if !ok {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
				return
			}
			t, err := s.deps.Store.GetTask(ctx, cl.User, cl.Task)
			if err != nil || t.NodeID != cl.Node || t.UserID != cl.User {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
				return
			}
			if !st.memTaskLive(t, now) {
				writeErrCode(w, http.StatusForbidden, "task_not_active", "that task is not running")
				return
			}
			n, err := s.deps.Store.GetNode(ctx, cl.User, cl.Node)
			if err != nil {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
				return
			}
			c = memCaller{node: n, task: &t}
		} else {
			if len(tok) > 256 {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
				return
			}
			th, ok := s.parseLLMToken(tok)
			if !ok {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
				return
			}
			n, err := s.deps.Store.NodeByTokenHash(ctx, th)
			if err != nil {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
				return
			}
			c.node = n
			if id := strings.TrimSpace(r.Header.Get("X-Synus-Task-Id")); id != "" {
				t, err := s.deps.Store.GetTask(ctx, n.UserID, id)
				if err != nil || t.NodeID != n.ID {
					writeErrCode(w, http.StatusForbidden, "task_not_on_node", "that task does not belong to this server")
					return
				}
				if !st.memTaskLive(t, now) {
					writeErrCode(w, http.StatusForbidden, "task_not_active", "that task is not running")
					return
				}
				c.task = &t
			} else if id := strings.TrimSpace(r.Header.Get("X-Synus-Bot")); id != "" && len(id) <= 128 {
				c.gwBot = s.gatewayBotScope(ctx, n, id)
			}
		}
		if s.acct != nil {
			flags, err := s.acct.UserFlags(ctx, c.node.UserID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "could not verify node owner")
				return
			}
			if flags.Suspended {
				writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
				return
			}
		}
		if !st.lim.Allow("node:" + c.node.ID) {
			w.Header().Set("Retry-After", "30")
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many memory requests from this server; slow down")
			return
		}
		if !st.userLim.Allow("user:" + c.node.UserID) {
			w.Header().Set("Retry-After", "30")
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many memory requests from this account's servers; slow down")
			return
		}
		h(w, r, c)
	})
}

// decodeMemBody reads a small JSON body, tolerating unknown fields (agents of
// newer versions may send more).
func decodeMemBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, memMaxBody))
	if err != nil {
		writeErrCode(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
		return false
	}
	if err := json.Unmarshal(b, dst); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "invalid JSON body")
		return false
	}
	return true
}

// writeMemQuota answers a daily-cap error.
func writeMemQuota(w http.ResponseWriter, err error) {
	w.Header().Set("Retry-After", "3600")
	writeErrCode(w, http.StatusTooManyRequests, "quota_exceeded", err.Error())
}

// ---- node handlers ----

type memHitJSON struct {
	ID        string  `json:"id"`
	Text      string  `json:"text"`
	Kind      string  `json:"kind"`
	Score     float64 `json:"score"`
	Node      string  `json:"node"`
	TaskID    string  `json:"task_id"`
	Agent     string  `json:"agent,omitempty"`
	CreatedAt int64   `json:"created_at"` // unix ms
	Scope     string  `json:"scope"`
	BotID     string  `json:"bot_id,omitempty"`
}

type memEntityHit struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Summary string `json:"summary"`
}

func cleanKinds(in []string) []string {
	var out []string
	for _, k := range in {
		k = strings.ToLower(strings.TrimSpace(k))
		if contracts.ValidMemoryKind(k) {
			out = append(out, k)
		}
	}
	return out
}

func (s *server) handleNodeMemorySearch(w http.ResponseWriter, r *http.Request, c memCaller) {
	var in struct {
		Query     string   `json:"query"`
		K         int      `json:"k"`
		ProjectID string   `json:"project_id"`
		Kinds     []string `json:"kinds"`
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	q := strings.TrimSpace(in.Query)
	if q == "" {
		writeErrCode(w, http.StatusBadRequest, "query_required", "query is required")
		return
	}
	if len([]rune(q)) > memMaxQueryRunes {
		q = string([]rune(q)[:memMaxQueryRunes])
	}
	opts := memory.Query{K: in.K, ProjectID: strings.TrimSpace(in.ProjectID), Kinds: cleanKinds(in.Kinds)}
	s.scopeNodeQuery(r.Context(), c, &opts)
	res, err := s.memSvc().Search(r.Context(), c.node.UserID, q, opts, memory.SearchBudget)
	if err != nil {
		log.Printf("memory: node search user=%s node=%s: %v", c.node.UserID, c.node.ID, err)
		writeErr(w, http.StatusInternalServerError, "memory search failed")
		return
	}
	names := s.nodeNamer(c.node.UserID)
	mems := make([]memHitJSON, 0, len(res.Memories))
	for _, m := range res.Memories {
		mems = append(mems, memHitJSON{ID: m.ID, Text: m.Text, Kind: m.Kind, Score: m.Score, Node: names(r.Context(), m.NodeID),
			TaskID: m.TaskID, Agent: m.AgentID, CreatedAt: m.CreatedAt, Scope: scopeOf(m), BotID: m.BotID})
	}
	ents := make([]memEntityHit, 0, len(res.Entities))
	for _, e := range res.Entities {
		ents = append(ents, memEntityHit{Name: e.Name, Type: e.Type, Summary: e.Summary})
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": mems, "entities": ents, "partial": res.Partial})
}

func (s *server) handleNodeMemoryAdd(w http.ResponseWriter, r *http.Request, c memCaller) {
	var in struct {
		Text       string   `json:"text"`
		Kind       string   `json:"kind"`
		Tags       []string `json:"tags"`
		Importance float64  `json:"importance"` // 1-5, or a 0-1 fraction (the agent tool sends 0-1)
		Agent      string   `json:"agent"`
		Scope      string   `json:"scope"` // "shared" (default) | "bot": private to the run's bot
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope != "" && scope != contracts.MemScopeShared && scope != contracts.MemScopeBot {
		writeErrCode(w, http.StatusBadRequest, "invalid_memory", "scope must be shared or bot")
		return
	}
	m := contracts.Memory{UserID: c.node.UserID, NodeID: c.node.ID, Text: in.Text, Kind: in.Kind, Tags: in.Tags,
		Importance: nodeImportance(in.Importance), AgentID: in.Agent, Source: memory.SourceAgent, Scope: contracts.MemScopeShared}
	if c.task != nil {
		m.TaskID, m.ThreadID, m.ProjectID = c.task.ID, c.task.ThreadID, c.task.ProjectID
	}
	// The run's bot is the writer (provenance); scope "bot" makes it private to it.
	bot, haveBot := s.memRunBot(r.Context(), c)
	if haveBot {
		m.BotID = bot.ID
	}
	if scope == contracts.MemScopeBot {
		if !haveBot {
			writeErrCode(w, http.StatusBadRequest, "no_bot", "no bot for this run")
			return
		}
		m.Scope = contracts.MemScopeBot
	}
	id, dup, err := s.memSvc().Add(r.Context(), m)
	if err != nil {
		if memory.IsInvalid(err) {
			writeErrCode(w, http.StatusBadRequest, "invalid_memory", err.Error())
			return
		}
		if memory.IsQuota(err) {
			writeMemQuota(w, err)
			return
		}
		log.Printf("memory: add user=%s node=%s: %v", c.node.UserID, c.node.ID, err)
		writeErr(w, http.StatusInternalServerError, "could not save the memory")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "duplicate": dup})
}

// boardOf is the notes board of a run: the mission thread when the root task's
// thread has a mission, else the root task id. chain holds the ids of the run's
// own task, its ancestors and their threads: an agent naming any of them as
// {board} gets the canonical board (a helper may only know its own task id).
func (s *server) boardOf(ctx context.Context, userID string, t contracts.Task) (string, map[string]bool) {
	chain := map[string]bool{t.ID: true}
	if t.ThreadID != "" {
		chain[t.ThreadID] = true
	}
	root := t
	for i := 0; i < memMaxBoardDepth && root.ParentTaskID != ""; i++ {
		p, err := s.deps.Store.GetTask(ctx, userID, root.ParentTaskID)
		if err != nil {
			break
		}
		root = p
		chain[p.ID] = true
		if p.ThreadID != "" {
			chain[p.ThreadID] = true
		}
	}
	if root.ThreadID != "" {
		if _, err := s.deps.Store.GetMission(ctx, userID, root.ThreadID); err == nil {
			return root.ThreadID, chain
		}
	}
	return root.ID, chain
}

// callerBoard resolves and checks {board}; ok is false when a reply was written.
func (s *server) callerBoard(w http.ResponseWriter, r *http.Request, c memCaller) (string, bool) {
	if c.task == nil {
		writeErrCode(w, http.StatusBadRequest, "task_required", "notes need a run: use the run's model token or send X-Synus-Task-Id")
		return "", false
	}
	board, chain := s.boardOf(r.Context(), c.node.UserID, *c.task)
	if want := r.PathValue("board"); want != "current" && want != board && !chain[want] {
		writeErrCode(w, http.StatusForbidden, "board_not_allowed", "this run may only use its own mission or task board")
		return "", false
	}
	return board, true
}

func notesJSON(ns []contracts.Note) []contracts.Note {
	if ns == nil {
		return []contracts.Note{}
	}
	return ns
}

func (s *server) handleNodeNotesList(w http.ResponseWriter, r *http.Request, c memCaller) {
	board, ok := s.callerBoard(w, r, c)
	if !ok {
		return
	}
	ns, err := s.memSvc().Notes(r.Context(), c.node.UserID, board, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the notes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"board": board, "notes": notesJSON(ns)})
}

func (s *server) handleNodeNotesAdd(w http.ResponseWriter, r *http.Request, c memCaller) {
	board, ok := s.callerBoard(w, r, c)
	if !ok {
		return
	}
	var in struct {
		Text  string `json:"text"`
		Agent string `json:"agent"`
		// "author" is accepted and ignored: a node never picks its byline.
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	n := contracts.Note{UserID: c.node.UserID, BoardID: board, Text: in.Text,
		Author: nodeNoteAuthor(c.node, c.task, in.Agent), AuthorKind: contracts.NoteAuthorAgent}
	id, err := s.memSvc().AddNote(r.Context(), n)
	if err != nil {
		if memory.IsInvalid(err) {
			writeErrCode(w, http.StatusBadRequest, "invalid_note", err.Error())
			return
		}
		if memory.IsQuota(err) {
			writeMemQuota(w, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not save the note")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// memRunBot is the bot of the caller's run: the task's bot, else the user's
// default bot. ok is false without a run (no task) or when the store has no
// bots.
func (s *server) memRunBot(ctx context.Context, c memCaller) (contracts.Bot, bool) {
	if c.task == nil {
		if c.gwBot != "" {
			if bs, ok := s.botStore(); ok {
				if b, err := bs.GetBot(ctx, c.node.UserID, c.gwBot); err == nil && b.ArchivedAt == nil {
					return b, true
				}
			}
		}
		return contracts.Bot{}, false
	}
	return botrun.Resolve(ctx, s.deps.Store, c.node.UserID, c.task.BotID, "")
}

// scopeNodeQuery limits a node search to what the run's bot may see: shared
// memories plus its own (its own only under MemoryPolicy "private"). A call
// without a resolvable bot sees the shared memories only, never a bot's
// private ones.
func (s *server) scopeNodeQuery(ctx context.Context, c memCaller, q *memory.Query) {
	bot, ok := s.memRunBot(ctx, c)
	if !ok {
		q.Scope = contracts.MemScopeShared
		return
	}
	q.BotID = bot.ID
	q.OwnOnly = bot.MemoryPolicy == contracts.MemoryPrivate
}

// scopeOf is the scope of m as the API reports it ("" = shared).
func scopeOf(m contracts.Memory) string {
	if m.Scope == "" {
		return contracts.MemScopeShared
	}
	return m.Scope
}

// nodeNoteAuthor is the byline of a node's note: "<node name> · <agent>",
// the agent from the body (sanitised, clipped) or "agent" / "helper" (a
// delegated task). The node name comes from the node row, never the body.
func nodeNoteAuthor(n contracts.Node, t *contracts.Task, agent string) string {
	agent = memory.SanitizeLine(agent)
	if r := []rune(agent); len(r) > memMaxAgentNameRunes {
		agent = string(r[:memMaxAgentNameRunes])
	}
	if agent == "" {
		agent = "agent"
		if t != nil && t.ParentTaskID != "" {
			agent = "helper"
		}
	}
	node := memory.SanitizeLine(n.Name)
	if node == "" {
		node = "server"
	}
	return node + " · " + agent
}

// ---- user handlers ----

// memoryJSON is a memory for the panel: the stored row plus node and project names.
type memoryJSON struct {
	contracts.Memory
	NodeName    string `json:"node_name,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	Embedded    bool   `json:"embedded"`
}

func (s *server) handleMemoryList(w http.ResponseWriter, r *http.Request) {
	user := userIDFrom(r.Context())
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	node := strings.TrimSpace(q.Get("server"))
	if node == "" {
		node = strings.TrimSpace(q.Get("node"))
	}
	mq := memory.Query{K: limit, ProjectID: strings.TrimSpace(q.Get("project")), NodeID: node,
		Kinds: cleanKinds(strings.Split(q.Get("kind"), ",")), AllValid: queryBool(q.Get("include_superseded"))}
	mq.BotID = strings.TrimSpace(q.Get("bot"))
	mq.Scope = strings.ToLower(strings.TrimSpace(q.Get("scope")))
	if mq.Scope != "" && mq.Scope != contracts.MemScopeShared && mq.Scope != contracts.MemScopeBot {
		writeErrCode(w, http.StatusBadRequest, "invalid_scope", "scope must be shared or bot")
		return
	}
	if b := strings.TrimSpace(q.Get("before")); b != "" {
		ms, err := strconv.ParseInt(b, 10, 64)
		if err != nil || ms < 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_before", "before must be a unix time in milliseconds")
			return
		}
		mq.Before = ms
	}
	var ms []contracts.Memory
	var err error
	partial := false
	if query := strings.TrimSpace(q.Get("q")); query != "" {
		if r := []rune(query); len(r) > memMaxUserQueryRunes {
			query = string(r[:memMaxUserQueryRunes])
		}
		var res memory.Result
		res, err = s.memSvc().Search(r.Context(), user, query, mq, memUserBudget)
		ms, partial = res.Memories, res.Partial
	} else {
		ms, err = s.memSvc().List(r.Context(), user, mq)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read memories")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": s.memoriesJSON(r.Context(), user, ms), "partial": partial})
}

// handleMemoryAdd saves a memory the user typed in the panel (source web, the
// most trusted). Body: {text, kind?, tags?, importance?, project_id?,
// scope? "shared"|"bot", bot_id? (required with scope bot; must be the user's bot)}.
func (s *server) handleMemoryAdd(w http.ResponseWriter, r *http.Request) {
	user := userIDFrom(r.Context())
	var in struct {
		Text       string   `json:"text"`
		Kind       string   `json:"kind"`
		Tags       []string `json:"tags"`
		Importance int      `json:"importance"`
		ProjectID  string   `json:"project_id"`
		Scope      string   `json:"scope"`
		BotID      string   `json:"bot_id"`
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope == "" {
		scope = contracts.MemScopeShared
	}
	if scope != contracts.MemScopeShared && scope != contracts.MemScopeBot {
		writeErrCode(w, http.StatusBadRequest, "invalid_scope", "scope must be shared or bot")
		return
	}
	botID := strings.TrimSpace(in.BotID)
	if scope == contracts.MemScopeBot && botID == "" {
		writeErrCode(w, http.StatusBadRequest, "bot_required", "bot_id is required for a bot memory")
		return
	}
	if botID != "" {
		bs, ok := any(s.deps.Store).(contracts.BotStore)
		if !ok {
			writeErrCode(w, http.StatusBadRequest, "unknown_bot", "bot not found")
			return
		}
		if _, err := bs.GetBot(r.Context(), user, botID); err != nil {
			writeErrCode(w, http.StatusBadRequest, "unknown_bot", "bot not found")
			return
		}
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		if _, err := s.deps.Store.GetProject(r.Context(), user, projectID); err != nil {
			writeErrCode(w, http.StatusBadRequest, "unknown_project", "project not found")
			return
		}
	}
	m := contracts.Memory{UserID: user, Text: in.Text, Kind: in.Kind, Tags: in.Tags, Importance: in.Importance,
		ProjectID: projectID, Source: memory.SourceWeb, Scope: scope, BotID: botID}
	id, dup, err := s.memSvc().Add(r.Context(), m)
	if err != nil {
		if memory.IsInvalid(err) {
			writeErrCode(w, http.StatusBadRequest, "invalid_memory", err.Error())
			return
		}
		if memory.IsQuota(err) {
			writeMemQuota(w, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not save the memory")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "duplicate": dup})
}

// queryBool reads a boolean query flag ("1", "true", "yes").
func queryBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// memoriesJSON renders memories for the panel with node and project names.
func (s *server) memoriesJSON(ctx context.Context, user string, ms []contracts.Memory) []memoryJSON {
	names := s.nodeNamer(user)
	projects := map[string]string{}
	projectName := func(id string) string {
		if id == "" {
			return ""
		}
		if n, ok := projects[id]; ok {
			return n
		}
		n := ""
		if p, err := s.deps.Store.GetProject(ctx, user, id); err == nil {
			n = p.Name
		}
		projects[id] = n
		return n
	}
	out := make([]memoryJSON, 0, len(ms))
	for _, m := range ms {
		if m.Tags == nil {
			m.Tags = []string{}
		}
		out = append(out, memoryJSON{Memory: m, NodeName: names(ctx, m.NodeID), ProjectName: projectName(m.ProjectID),
			Embedded: m.HasEmbedding})
	}
	return out
}

func (s *server) handleMemoryDelete(w http.ResponseWriter, r *http.Request) {
	err := s.memSvc().Delete(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	switch {
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", "memory not found")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "could not delete the memory")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func entitiesJSON(es []contracts.MemEntity) []contracts.MemEntity {
	out := make([]contracts.MemEntity, 0, len(es))
	for _, e := range es {
		if e.Aliases == nil {
			e.Aliases = []string{}
		}
		out = append(out, e)
	}
	return out
}

func (s *server) handleMemoryEntities(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	es, err := s.memSvc().Entities(r.Context(), userIDFrom(r.Context()), strings.TrimSpace(r.URL.Query().Get("q")), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read entities")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entities": entitiesJSON(es)})
}

// edgeJSON adds valid_until (the panel's name for valid_to).
type edgeJSON struct {
	contracts.MemEdge
	ValidUntil int64 `json:"valid_until,omitempty"`
}

func (s *server) handleMemoryGraph(w http.ResponseWriter, r *http.Request) {
	user := userIDFrom(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	center, ents, edges, err := s.memSvc().Graph(r.Context(), user, r.URL.Query().Get("entity"), limit)
	switch {
	case memory.IsInvalid(err):
		writeErrCode(w, http.StatusBadRequest, "entity_required", err.Error())
		return
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", "entity not found")
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "could not read the graph")
		return
	}
	es := make([]edgeJSON, 0, len(edges))
	for _, e := range edges {
		es = append(es, edgeJSON{MemEdge: e, ValidUntil: e.ValidTo})
	}
	mems := s.memSvc().EntityMemories(r.Context(), user, center, edges, 20)
	writeJSON(w, http.StatusOK, map[string]any{"entity": entitiesJSON([]contracts.MemEntity{center})[0], "entities": entitiesJSON(ents),
		"edges": es, "memories": s.memoriesJSON(r.Context(), user, mems)})
}

// userBoard checks that {board} is one of the user's threads or tasks.
func (s *server) userBoard(w http.ResponseWriter, r *http.Request) (string, bool) {
	ctx, user, board := r.Context(), userIDFrom(r.Context()), r.PathValue("board")
	if _, err := s.deps.Store.GetThread(ctx, user, board); err == nil {
		return board, true
	}
	if _, err := s.deps.Store.GetTask(ctx, user, board); err == nil {
		return board, true
	}
	writeErrCode(w, http.StatusNotFound, "not_found", "board not found")
	return "", false
}

func (s *server) handleUserNotesList(w http.ResponseWriter, r *http.Request) {
	board, ok := s.userBoard(w, r)
	if !ok {
		return
	}
	ns, err := s.memSvc().Notes(r.Context(), userIDFrom(r.Context()), board, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the notes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"board": board, "notes": notesJSON(ns)})
}

func (s *server) handleUserNotesAdd(w http.ResponseWriter, r *http.Request) {
	board, ok := s.userBoard(w, r)
	if !ok {
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !decodeMemBody(w, r, &in) {
		return
	}
	id, err := s.memSvc().AddNote(r.Context(), contracts.Note{UserID: userIDFrom(r.Context()), BoardID: board,
		Author: "you", AuthorKind: contracts.NoteAuthorUser, Text: in.Text})
	if err != nil {
		if memory.IsInvalid(err) {
			writeErrCode(w, http.StatusBadRequest, "invalid_note", err.Error())
			return
		}
		if memory.IsQuota(err) {
			writeMemQuota(w, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not save the note")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// handleUserNoteDelete removes one note of one of the user's boards.
func (s *server) handleUserNoteDelete(w http.ResponseWriter, r *http.Request) {
	board, ok := s.userBoard(w, r)
	if !ok {
		return
	}
	err := s.memSvc().DeleteNote(r.Context(), userIDFrom(r.Context()), board, r.PathValue("id"))
	switch {
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", "note not found")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "could not delete the note")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- wiring ----

// nodeNamer returns a per-request cached node id -> name lookup.
func (s *server) nodeNamer(userID string) func(context.Context, string) string {
	cache := map[string]string{}
	return func(ctx context.Context, id string) string {
		if id == "" {
			return ""
		}
		if n, ok := cache[id]; ok {
			return n
		}
		name := ""
		if n, err := s.deps.Store.GetNode(ctx, userID, id); err == nil {
			name = n.Name
		}
		cache[id] = name
		return name
	}
}

// memoryHook saves task summaries and mission reports (linkhub memory_hook.go)
// in the background; when too many saves are in flight the newest is dropped.
func (s *server) memoryHook(_ context.Context, userID string, t contracts.Task, source, kind, text string) {
	st := s.memState()
	if st == nil || st.svc == nil {
		return
	}
	select {
	case st.hookSem <- struct{}{}:
	default:
		log.Printf("memory: too many pending saves; dropped %s of task %s", source, t.ID)
		return
	}
	// text is final: linkhub (memory.TaskMemoryText) added the title prefix and dropped chatter.
	go func() {
		defer func() { <-st.hookSem }()
		ctx, cancel := context.WithTimeout(context.Background(), memHookTimeout)
		defer cancel()
		_, _, err := st.svc.Add(ctx, contracts.Memory{UserID: userID, ProjectID: t.ProjectID, ThreadID: t.ThreadID, NodeID: t.NodeID,
			TaskID: t.ID, Kind: kind, Text: text, Source: source})
		if err != nil {
			log.Printf("memory: save %s of task %s: %v", source, t.ID, err)
		}
	}()
}

// orchMemory adapts the service to orch.MemorySearcher (run.context.memory).
type orchMemory struct{ s *server }

func (o orchMemory) Search(ctx context.Context, userID, query string, k int, scope orch.MemoryScope) ([]orch.MemoryHit, error) {
	svc := o.s.memSvc()
	if svc == nil {
		return nil, nil
	}
	res, err := svc.Search(ctx, userID, query, memory.Query{K: k, BotID: scope.BotID, OwnOnly: scope.OwnOnly}, memory.SearchBudget)
	if err != nil {
		return nil, err
	}
	names := o.s.nodeNamer(userID)
	out := make([]orch.MemoryHit, 0, len(res.Memories))
	for _, m := range res.Memories {
		h := orch.MemoryHit{ID: m.ID, Kind: m.Kind, Text: m.Text, Node: names(ctx, m.NodeID)}
		if m.CreatedAt > 0 {
			h.CreatedAt = time.UnixMilli(m.CreatedAt)
		}
		out = append(out, h)
	}
	return out, nil
}

// nodeImportance maps an agent's importance to 1-5: values in (0, 1] are a
// fraction (synus_memory_save sends 0-1) scaled to 1-5; larger values are
// rounded and clamped; 0 / negative means "the hub decides" (0 = default 3).
func nodeImportance(v float64) int {
	switch {
	case v <= 0 || math.IsNaN(v):
		return 0
	case v <= 1:
		return 1 + int(math.Round(v*4))
	case v >= 5:
		return 5
	}
	return int(math.Round(v))
}
