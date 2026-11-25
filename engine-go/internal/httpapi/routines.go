package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/orch/routinesched"
	"github.com/synus/hub/internal/wire"
)

// Routines (Phase 2): hub-scheduled jobs of a bot, their runs, webhook triggers
// (hooks.go) and the per-bot usage meter. See docs/SYNUS-API.md "Routines".

const (
	maxRoutinesPerBot     = 50
	maxTriggersPerRoutine = 10
	maxBotRoutinesPerTask = 5 // routines one agent run may create
	routineTestPerMinute  = 10
	routineNodeWritesMin  = 30
	maxRoutineRunsList    = 200
)

// routineOrch is the part of the orch runtime the routine routes use. Tests
// replace it with routineOrchOverride.
type routineOrch interface {
	RunRoutineNow(ctx context.Context, userID, routineID string, in orch.RoutineRunInput) (contracts.RoutineRun, error)
	RoutineChanged(ctx context.Context, r contracts.Routine)
	PostSystemLine(ctx context.Context, userID, botID, content string, meta map[string]any) (contracts.Message, error)
}

var routineOrchOverride routineOrch

func (s *server) routineOrch() routineOrch {
	if routineOrchOverride != nil {
		return routineOrchOverride
	}
	if s.orch != nil {
		return s.orch
	}
	return nil
}

type routineRT struct {
	test, nodeW, nodeUserW, hookIP Limiter
}

var routineRTs sync.Map // *server -> *routineRT

func (s *server) routineRT() *routineRT {
	if v, ok := routineRTs.Load(s); ok {
		return v.(*routineRT)
	}
	mk := func(name string, n int, win time.Duration) Limiter {
		if s.deps.NewLimiter != nil {
			if l := s.deps.NewLimiter(name, n, win); l != nil {
				return l
			}
		}
		return newRateLimiter(n, win, nodeLLMRateKeys)
	}
	rt := &routineRT{
		test:      mk("routine_test", routineTestPerMinute, time.Minute),
		nodeW:     mk("routine_node", routineNodeWritesMin, time.Minute),
		nodeUserW: mk("routine_node_user", routineNodeWritesMin*3, time.Minute),
		hookIP:    mk("hooks_ip", hookIPPerMinute, time.Minute),
	}
	v, _ := routineRTs.LoadOrStore(s, rt)
	return v.(*routineRT)
}

func (s *server) routineStore() (contracts.RoutineStore, bool) {
	rs, ok := s.deps.Store.(contracts.RoutineStore)
	return rs, ok
}

func (s *server) needRoutines(w http.ResponseWriter) (contracts.RoutineStore, bool) {
	rs, ok := s.routineStore()
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "routines are not available on this hub")
	}
	return rs, ok
}

func (s *server) registerRoutines(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/bots/{id}/routines", h(s.handleBotRoutines))
	mux.Handle("GET /api/routines", h(s.handleListRoutines))
	mux.Handle("POST /api/bots/{id}/routines", h(s.handleCreateRoutine))
	mux.Handle("GET /api/routines/{id}", h(s.handleGetRoutine))
	mux.Handle("PATCH /api/routines/{id}", h(s.handlePatchRoutine))
	mux.Handle("DELETE /api/routines/{id}", h(s.handleDeleteRoutine))
	mux.Handle("POST /api/routines/{id}/test", h(s.handleTestRoutine))
	mux.Handle("GET /api/routines/{id}/runs", h(s.handleRoutineRuns))
	mux.Handle("GET /api/routines/{id}/triggers", h(s.handleListTriggers))
	mux.Handle("POST /api/routines/{id}/triggers", h(s.handleCreateTrigger))
	mux.Handle("PATCH /api/triggers/{id}", h(s.handlePatchTrigger))
	mux.Handle("DELETE /api/triggers/{id}", h(s.handleDeleteTrigger))
	mux.Handle("GET /api/triggers/{id}/events", h(s.handleTriggerEvents))
	mux.Handle("POST /api/nodes/{id}/schedules/{job}/move-to-routine", h(s.handleMoveToRoutine))
	mux.Handle("GET /api/bots/{id}/usage", h(s.handleBotUsage))

	mux.Handle("GET /api/node/routines", s.routineNodeAuth(s.handleNodeListRoutines))
	mux.Handle("POST /api/node/routines", s.routineNodeAuth(s.handleNodeCreateRoutine))
	mux.Handle("PATCH /api/node/routines/{id}", s.routineNodeAuth(s.handleNodePatchRoutine))

	mux.HandleFunc("POST /hooks/{token}", s.handleHook) // public: the token is the credential (hooks.go)
}

// ---- helpers ----

func routineNotFound(w http.ResponseWriter) {
	writeErrCode(w, http.StatusNotFound, "routine_not_found", "no such routine")
}

func (s *server) routineErr(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, contracts.ErrNotFound) {
		routineNotFound(w)
		return
	}
	log.Printf("httpapi: routines: %s: %v", what, err)
	writeErr(w, http.StatusInternalServerError, "could not "+what)
}

func (s *server) emitRoutine(ctx context.Context, userID string, r contracts.Routine) {
	if o := s.routineOrch(); o != nil {
		o.RoutineChanged(ctx, r)
		return
	}
	s.emitUser(ctx, userID, wire.KindRoutineUpdated, map[string]any{"routine": wire.RoutineOf(r)})
}

// liveBot loads the caller's bot; ok=false means the response is written.
func (s *server) liveBot(w http.ResponseWriter, r *http.Request, userID, botID string, needLive bool) (contracts.Bot, bool) {
	bs, ok := s.needBots(w)
	if !ok {
		return contracts.Bot{}, false
	}
	b, err := bs.GetBot(r.Context(), userID, botID)
	if err != nil {
		s.botErr(w, err)
		return b, false
	}
	if needLive && b.ArchivedAt != nil {
		writeErrCode(w, http.StatusConflict, "bot_archived", "that bot is archived")
		return b, false
	}
	return b, true
}

type routineBody struct {
	Name        *string                      `json:"name"`
	Instruction *string                      `json:"instruction"`
	Schedules   *[]contracts.RoutineSchedule `json:"schedules"`
	Enabled     *bool                        `json:"enabled"`
	Quiet       *bool                        `json:"quiet"` // false = always post a result
}

// validateRoutineBody trims and checks the fields that are set. create demands
// name and instruction.
func validateRoutineBody(w http.ResponseWriter, in *routineBody, create bool) bool {
	bad := func(code, msg string) bool { writeErrCode(w, http.StatusBadRequest, code, msg); return false }
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > contracts.MaxRoutineName {
			return bad("invalid_name", "name must be 1-80 characters")
		}
		*in.Name = n
	} else if create {
		return bad("invalid_name", "name must be 1-80 characters")
	}
	if in.Instruction != nil {
		n := strings.TrimSpace(*in.Instruction)
		if n == "" || utf8.RuneCountInString(n) > contracts.MaxRoutineInstruction {
			return bad("invalid_instruction", "instruction must be 1-8000 characters")
		}
		*in.Instruction = n
	} else if create {
		return bad("invalid_instruction", "instruction must be 1-8000 characters")
	}
	if in.Schedules != nil {
		norm, err := routinesched.Validate(*in.Schedules)
		if err != nil {
			return bad("invalid_schedule", strings.TrimPrefix(err.Error(), routinesched.ErrInvalid.Error()+": "))
		}
		in.Schedules = &norm
	}
	return true
}

func nextFor(sch []contracts.RoutineSchedule, enabled bool) int64 {
	if !enabled {
		return 0
	}
	return routinesched.Next(sch, time.Now())
}

func (s *server) routineRuns(ctx context.Context, rs contracts.RoutineStore, userID string, r contracts.Routine, limit int) []wire.RoutineRun {
	runs, err := rs.ListRoutineRuns(ctx, userID, r.ID, limit)
	if err != nil {
		log.Printf("httpapi: routines: list runs: %v", err)
	}
	out := make([]wire.RoutineRun, 0, len(runs))
	for _, x := range runs {
		out = append(out, wire.RoutineRunOf(x, r.ThreadID))
	}
	return out
}

func routineViews(list []contracts.Routine) []wire.Routine {
	out := make([]wire.Routine, 0, len(list))
	for _, r := range list {
		out = append(out, wire.RoutineOf(r))
	}
	return out
}

// ---- user routes ----

// GET /api/bots/{id}/routines
func (s *server) handleBotRoutines(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	if _, ok := s.liveBot(w, r, userID, r.PathValue("id"), false); !ok {
		return
	}
	list, err := rs.ListRoutines(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routines")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routines": routineViews(list)})
}

// GET /api/routines?bot=
func (s *server) handleListRoutines(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	list, err := rs.ListRoutines(r.Context(), userIDFrom(r.Context()), strings.TrimSpace(r.URL.Query().Get("bot")))
	if err != nil {
		s.routineErr(w, err, "load routines")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routines": routineViews(list)})
}

// POST /api/bots/{id}/routines
func (s *server) handleCreateRoutine(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in routineBody
	if !decodeJSON(w, r, &in) || !validateRoutineBody(w, &in, true) {
		return
	}
	b, ok := s.liveBot(w, r, userID, r.PathValue("id"), true)
	if !ok {
		return
	}
	rt, ok := s.createRoutine(w, r.Context(), rs, contracts.Routine{
		UserID: userID, BotID: b.ID, Name: *in.Name, Instruction: *in.Instruction,
		Enabled: in.Enabled == nil || *in.Enabled, CreatedBy: contracts.RoutineByUser,
		AlwaysReport: in.Quiet != nil && !*in.Quiet,
	}, in.Schedules)
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, wire.RoutineOf(rt))
}

// createRoutine stores a validated routine (schedules already normalised),
// enforcing the per-bot cap, and emits routine_updated. ok=false: response written.
func (s *server) createRoutine(w http.ResponseWriter, ctx context.Context, rs contracts.RoutineStore, rt contracts.Routine, sch *[]contracts.RoutineSchedule) (contracts.Routine, bool) {
	existing, err := rs.ListRoutines(ctx, rt.UserID, rt.BotID)
	if err != nil {
		s.routineErr(w, err, "load routines")
		return rt, false
	}
	if len(existing) >= maxRoutinesPerBot {
		writeErrCode(w, http.StatusConflict, "too_many_routines", "this bot has reached the routine limit (50)")
		return rt, false
	}
	rt.Schedules = []contracts.RoutineSchedule{}
	if sch != nil {
		rt.Schedules = *sch
	}
	rt.NextRunAt = nextFor(rt.Schedules, rt.Enabled)
	out, err := rs.CreateRoutine(ctx, rt)
	if err != nil {
		s.routineErr(w, err, "create routine")
		return rt, false
	}
	log.Printf("audit: routine created user=%s bot=%s routine=%s by=%s", rt.UserID, rt.BotID, out.ID, out.CreatedBy)
	s.emitRoutine(ctx, rt.UserID, out)
	return out, true
}

type routineDetail struct {
	wire.Routine
	Triggers []wire.Trigger `json:"triggers"`
}

// GET /api/routines/{id}: the routine, its last 20 runs and triggers.
func (s *server) handleGetRoutine(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	rt, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	v := wire.RoutineOf(rt)
	v.Runs = s.routineRuns(r.Context(), rs, userID, rt, 20)
	d := routineDetail{Routine: v, Triggers: []wire.Trigger{}}
	if ts, err := rs.ListTriggers(r.Context(), userID, rt.ID); err == nil {
		for _, t := range ts {
			d.Triggers = append(d.Triggers, wire.TriggerOf(t))
		}
	}
	writeJSON(w, http.StatusOK, d)
}

// PATCH /api/routines/{id}
func (s *server) handlePatchRoutine(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in routineBody
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Name == nil && in.Instruction == nil && in.Schedules == nil && in.Enabled == nil && in.Quiet == nil {
		writeErrCode(w, http.StatusBadRequest, "nothing_to_change", "send at least one of name, instruction, schedules, enabled")
		return
	}
	if !validateRoutineBody(w, &in, false) {
		return
	}
	cur, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	out, ok := s.patchRoutine(w, r.Context(), rs, cur, in)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, wire.RoutineOf(out))
}

func (s *server) patchRoutine(w http.ResponseWriter, ctx context.Context, rs contracts.RoutineStore, cur contracts.Routine, in routineBody) (contracts.Routine, bool) {
	p := contracts.RoutinePatch{Name: in.Name, Instruction: in.Instruction, Schedules: in.Schedules, Enabled: in.Enabled}
	if in.Quiet != nil {
		always := !*in.Quiet
		p.AlwaysReport = &always
	}
	if in.Schedules != nil || in.Enabled != nil {
		sch, en := cur.Schedules, cur.Enabled
		if in.Schedules != nil {
			sch = *in.Schedules
		}
		if in.Enabled != nil {
			en = *in.Enabled
		}
		next := nextFor(sch, en)
		p.NextRunAt = &next
	}
	out, err := rs.UpdateRoutine(ctx, cur.UserID, cur.ID, p)
	if err != nil {
		s.routineErr(w, err, "update routine")
		return cur, false
	}
	s.emitRoutine(ctx, cur.UserID, out)
	return out, true
}

// DELETE /api/routines/{id}
func (s *server) handleDeleteRoutine(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	cur, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	if err := rs.DeleteRoutine(r.Context(), userID, cur.ID); err != nil {
		s.routineErr(w, err, "delete routine")
		return
	}
	if cur.ThreadID != "" { // best effort: the hidden transcript thread
		if err := s.deps.Store.DeleteThread(r.Context(), userID, cur.ThreadID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
			log.Printf("httpapi: routines: delete thread %s: %v", cur.ThreadID, err)
		}
	}
	log.Printf("audit: routine deleted user=%s routine=%s", userID, cur.ID)
	s.emitUser(r.Context(), userID, wire.KindRoutineDeleted, map[string]any{"id": cur.ID})
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/routines/{id}/test
func (s *server) handleTestRoutine(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	cur, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	o := s.routineOrch()
	if o == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "routines_unavailable", "routine runs are not available on this hub")
		return
	}
	if !s.routineRT().test.Allow(userID) {
		w.Header().Set("Retry-After", "30")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many test runs, try again in a moment")
		return
	}
	run, err := o.RunRoutineNow(context.WithoutCancel(r.Context()), userID, cur.ID, orch.RoutineRunInput{Kind: contracts.RunKindTest})
	if err != nil {
		if errors.Is(err, orch.ErrRoutinesUnavailable) {
			writeErrCode(w, http.StatusNotImplemented, "not_implemented", err.Error())
			return
		}
		s.routineErr(w, err, "start the run")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run": wire.RoutineRunOf(run, cur.ThreadID)})
}

// GET /api/routines/{id}/runs?limit=
func (s *server) handleRoutineRuns(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	cur, err := rs.GetRoutine(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		s.routineErr(w, err, "load routine")
		return
	}
	limit := 50
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, maxRoutineRunsList)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": s.routineRuns(r.Context(), rs, userID, cur, limit)})
}

// ---- move a node cron job into a routine ----

// POST /api/nodes/{id}/schedules/{job}/move-to-routine {bot_id?}
func (s *server) handleMoveToRoutine(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.needRoutines(w)
	if !ok {
		return
	}
	var in struct {
		BotID string `json:"bot_id"`
	}
	if r.ContentLength != 0 && !decodeJSON(w, r, &in) {
		return
	}
	userID, n, ok := s.scheduleNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	jobID := r.PathValue("job")
	if sc, err := s.deps.Store.GetSchedule(r.Context(), userID, jobID); err != nil || sc.NodeID != n.ID {
		writeErrCode(w, http.StatusNotFound, "schedule_not_found", "no such schedule")
		return
	}
	botID := strings.TrimSpace(in.BotID)
	if botID == "" {
		if botID = s.defaultBotID(r.Context(), userID); botID == "" {
			writeErrCode(w, http.StatusNotImplemented, "not_implemented", "bots are not available on this hub")
			return
		}
	}
	b, ok := s.liveBot(w, r, userID, botID, true)
	if !ok {
		return
	}
	if !s.deps.Link.IsOnline(n.ID) {
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline; it must be online to move its job")
		return
	}
	// Read the job (name, prompt, schedule) from the node.
	path := "/api/jobs/" + url.PathEscape(jobID)
	raw, ok := s.jobsCall(w, r, userID, n.ID, http.MethodGet, path, nil)
	if !ok {
		return
	}
	job, ok := decodeJob(raw)
	if !ok {
		writeErrCode(w, http.StatusBadGateway, "agent_error", "the server's agent sent an unreadable answer")
		return
	}
	cron := job.schedule(userID, n.ID).Cron
	tz, _ := job.Schedule["tz"].(string)
	norm, err := routinesched.Validate([]contracts.RoutineSchedule{{Cron: cron, TZ: tz}})
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_schedule", "this job's schedule cannot be converted: "+strings.TrimPrefix(err.Error(), routinesched.ErrInvalid.Error()+": "))
		return
	}
	prompt := strings.TrimSpace(job.Prompt)
	if prompt == "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_instruction", "this job has no prompt to move")
		return
	}
	name := clipRunes(job.Name, contracts.MaxRoutineName)
	if name == "" {
		name = "Routine"
	}
	rt, ok := s.createRoutine(w, r.Context(), rs, contracts.Routine{
		UserID: userID, BotID: b.ID, Name: name, Instruction: clipRunes(prompt, contracts.MaxRoutineInstruction),
		Enabled: true, CreatedBy: contracts.RoutineByUser, LegacyNodeID: n.ID, LegacyJobID: jobID,
	}, &norm)
	if !ok {
		return
	}
	// Disable the node job (the existing pause frame), so it does not run twice.
	if _, ok := s.jobsCall(w, r, userID, n.ID, http.MethodPost, path+"/pause", map[string]any{}); !ok {
		// Response written; take the routine back so a retry starts clean.
		_ = rs.DeleteRoutine(context.WithoutCancel(r.Context()), userID, rt.ID)
		s.emitUser(r.Context(), userID, wire.KindRoutineDeleted, map[string]any{"id": rt.ID})
		return
	}
	if sc, err := s.deps.Store.GetSchedule(r.Context(), userID, jobID); err == nil {
		sc.Enabled = false
		_ = s.storeSchedule(r.Context(), userID, n.ID, sc, false)
	}
	writeJSON(w, http.StatusCreated, wire.RoutineOf(rt))
}

// ---- usage ----

// GET /api/bots/{id}/usage?days=7
func (s *server) handleBotUsage(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	b, ok := s.liveBot(w, r, userID, r.PathValue("id"), false)
	if !ok {
		return
	}
	us, ok := s.deps.Store.(contracts.BotUsageStore)
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "usage metering is not available on this hub")
		return
	}
	days := 7
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			writeErrCode(w, http.StatusBadRequest, "invalid_days", "days must be 1-90")
			return
		}
		days = n
	}
	now := time.Now().UTC()
	from := now.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	rows, err := us.BotUsage(r.Context(), userID, b.ID, from, now.Format("2006-01-02"))
	if err != nil {
		log.Printf("httpapi: bot usage: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not load usage")
		return
	}
	if rows == nil {
		rows = []contracts.BotUsageDay{}
	}
	var tot contracts.BotUsageDay
	for _, d := range rows {
		tot.Requests += d.Requests
		tot.TokensIn += d.TokensIn
		tot.TokensOut += d.TokensOut
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": rows, "total": map[string]int64{
		"requests": tot.Requests, "tokens_in": tot.TokensIn, "tokens_out": tot.TokensOut}})
}

// ---- node routes (the agent of a running task acts as its bot) ----

type rtCaller struct {
	node contracts.Node
	task contracts.Task
	bot  contracts.Bot
}

func (s *server) routineNodeAuth(h func(http.ResponseWriter, *http.Request, rtCaller, contracts.RoutineStore)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs, ok := s.needRoutines(w)
		if !ok {
			return
		}
		tok, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			tok = strings.TrimSpace(r.Header.Get("x-api-key"))
		}
		deny := func(msg string) { writeErrCode(w, http.StatusUnauthorized, "unauthorized", msg) }
		if tok == "" || len(tok) > maxScopedTokenLen || !strings.HasPrefix(tok, scopedTokenPrefix) {
			deny("missing model token")
			return
		}
		ctx := r.Context()
		cl, ok := s.parseScopedLLMToken(tok, time.Now())
		if !ok {
			deny("invalid model token")
			return
		}
		t, err := s.deps.Store.GetTask(ctx, cl.User, cl.Task)
		if err != nil || t.NodeID != cl.Node || t.UserID != cl.User {
			deny("invalid model token")
			return
		}
		if t.Status != contracts.TaskRunning && t.Status != contracts.TaskWaiting {
			writeErrCode(w, http.StatusForbidden, "task_not_active", "that task is not running")
			return
		}
		n, err := s.deps.Store.GetNode(ctx, cl.User, cl.Node)
		if err != nil {
			deny("invalid model token")
			return
		}
		if s.acct != nil {
			if flags, err := s.acct.UserFlags(ctx, n.UserID); err != nil {
				writeErr(w, http.StatusInternalServerError, "could not verify node owner")
				return
			} else if flags.Suspended {
				writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
				return
			}
		}
		rt := s.routineRT()
		if !rt.nodeW.Allow("node:"+n.ID) || !rt.nodeUserW.Allow("user:"+n.UserID) {
			w.Header().Set("Retry-After", "30")
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many routine requests; slow down")
			return
		}
		botID := t.BotID
		if botID == "" && t.ThreadID != "" {
			if th, err := s.deps.Store.GetThread(ctx, n.UserID, t.ThreadID); err == nil {
				botID = th.BotID
			}
		}
		if botID == "" {
			botID = s.defaultBotID(ctx, n.UserID)
		}
		bs, ok := s.needBots(w)
		if !ok {
			return
		}
		b, err := bs.GetBot(ctx, n.UserID, botID)
		if err != nil {
			writeErrCode(w, http.StatusConflict, "no_bot", "this task has no bot")
			return
		}
		h(w, r, rtCaller{node: n, task: t, bot: b}, rs)
	})
}

// GET /api/node/routines
func (s *server) handleNodeListRoutines(w http.ResponseWriter, r *http.Request, c rtCaller, rs contracts.RoutineStore) {
	list, err := rs.ListRoutines(r.Context(), c.node.UserID, c.bot.ID)
	if err != nil {
		s.routineErr(w, err, "load routines")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routines": routineViews(list)})
}

// POST /api/node/routines: always created disabled; the user enables it.
func (s *server) handleNodeCreateRoutine(w http.ResponseWriter, r *http.Request, c rtCaller, rs contracts.RoutineStore) {
	var in routineBody
	if !decodeMemBody(w, r, &in) || !validateRoutineBody(w, &in, true) {
		return
	}
	if c.bot.ArchivedAt != nil {
		writeErrCode(w, http.StatusConflict, "bot_archived", "that bot is archived")
		return
	}
	userID := c.node.UserID
	if list, err := rs.ListRoutines(r.Context(), userID, c.bot.ID); err == nil {
		made := 0
		for _, x := range list {
			if x.CreatedTaskID == c.task.ID {
				made++
			}
		}
		if made >= maxBotRoutinesPerTask {
			writeErrCode(w, http.StatusTooManyRequests, "quota_exceeded", "this run already created several routines")
			return
		}
	}
	rt, ok := s.createRoutine(w, r.Context(), rs, contracts.Routine{
		UserID: userID, BotID: c.bot.ID, Name: *in.Name, Instruction: *in.Instruction, Enabled: false,
		CreatedBy: contracts.RoutineByBot, CreatedTaskID: c.task.ID,
	}, in.Schedules)
	if !ok {
		return
	}
	if o := s.routineOrch(); o != nil {
		ctx := context.WithoutCancel(r.Context())
		_, err := o.PostSystemLine(ctx, userID, c.bot.ID, fmt.Sprintf("%s created a routine “%s”", c.bot.Name, rt.Name), contracts.RoutineLineMeta(contracts.LineRoutineCreated, map[string]any{
			"routine_id": rt.ID, "routine_name": rt.Name,
			"bot_id": c.bot.ID, "created_by": contracts.RoutineByBot, "enabled": false,
		}))
		if err != nil {
			log.Printf("httpapi: routines: system line: %v", err)
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"routine": wire.RoutineOf(rt)})
}

// PATCH /api/node/routines/{id}: only routines this bot created; it may switch
// one off but never on.
func (s *server) handleNodePatchRoutine(w http.ResponseWriter, r *http.Request, c rtCaller, rs contracts.RoutineStore) {
	var in routineBody
	if !decodeMemBody(w, r, &in) {
		return
	}
	if in.Enabled != nil && *in.Enabled {
		writeErrCode(w, http.StatusForbidden, "enable_not_allowed", "a bot cannot enable a routine; the user does that")
		return
	}
	if in.Name == nil && in.Instruction == nil && in.Schedules == nil && in.Enabled == nil {
		writeErrCode(w, http.StatusBadRequest, "nothing_to_change", "send at least one of name, instruction, schedules, enabled")
		return
	}
	if !validateRoutineBody(w, &in, false) {
		return
	}
	cur, err := rs.GetRoutine(r.Context(), c.node.UserID, r.PathValue("id"))
	if err != nil || cur.BotID != c.bot.ID || cur.CreatedBy != contracts.RoutineByBot {
		routineNotFound(w)
		return
	}
	out, ok := s.patchRoutine(w, r.Context(), rs, cur, in)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routine": wire.RoutineOf(out)})
}
