package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Schedule create/edit/delete/run-now and run history (docs/SYNUS-API.md
// "VPS runtime"). They go to the node's agent jobs API over the link (the
// allowlisted /api/jobs routes of agent_api); outputs arrive as messages in the
// server's "Scheduled" thread (linkhub/schedules.go).
func (s *server) registerSchedulesExt(mux *http.ServeMux) {
	// {node_id, name, cron, prompt, enabled?} -> 201 {schedule}
	mux.Handle("POST /api/schedules", s.auth(http.HandlerFunc(s.handleCreateSchedule)))
	// {name?, cron?, prompt?, enabled?} -> {schedule}
	mux.Handle("PUT /api/schedules/{id}", s.auth(http.HandlerFunc(s.handleEditSchedule)))
	mux.Handle("DELETE /api/schedules/{id}", s.auth(http.HandlerFunc(s.handleDeleteSchedule)))
	// Run now -> 202 {}
	mux.Handle("POST /api/schedules/{id}/run", s.auth(http.HandlerFunc(s.handleRunSchedule)))
	// -> {runs:[{task_id, thread_id, status, started_at, finished_at?}]}
	mux.Handle("GET /api/schedules/{id}/runs", s.auth(http.HandlerFunc(s.handleScheduleRuns)))
}

const (
	maxScheduleName   = 200
	maxScheduleCron   = 100
	maxSchedulePrompt = 5000 // the agent's own limit
	maxScheduleRuns   = 50
	scheduleMutateMax = 60 // create/edit/delete/run per user and node per minute
)

var schedLimits sync.Map // *server -> Limiter

func (s *server) schedLimiter() Limiter {
	if v, ok := schedLimits.Load(s); ok {
		return v.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("schedules", scheduleMutateMax, time.Minute)
	}
	if l == nil {
		l = newRateLimiter(scheduleMutateMax, time.Minute, loginMaxKeys)
	}
	v, _ := schedLimits.LoadOrStore(s, l)
	return v.(Limiter)
}

// scheduleCtx loads what every schedule route needs: the link hub, the rate limit
// and the caller's node.
func (s *server) scheduleNode(w http.ResponseWriter, r *http.Request, nodeID string) (string, contracts.Node, bool) {
	if s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "link_unavailable", "server links are not enabled on this hub")
		return "", contracts.Node{}, false
	}
	userID := userIDFrom(r.Context())
	n, err := s.deps.Store.GetNode(r.Context(), userID, nodeID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return "", n, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the server")
		return "", n, false
	}
	if !s.schedLimiter().Allow(userID + "|" + n.ID) {
		w.Header().Set("Retry-After", "30")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many schedule changes, try again in a moment")
		return "", n, false
	}
	return userID, n, true
}

// scheduleOwned loads the caller's schedule and its node.
func (s *server) scheduleOwned(w http.ResponseWriter, r *http.Request) (string, contracts.Schedule, contracts.Node, bool) {
	userID := userIDFrom(r.Context())
	sc, err := s.deps.Store.GetSchedule(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "schedule_not_found", "no such schedule")
		return "", sc, contracts.Node{}, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load schedule")
		return "", sc, contracts.Node{}, false
	}
	uid, n, ok := s.scheduleNode(w, r, sc.NodeID)
	return uid, sc, n, ok
}

type agentJob struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Prompt          string         `json:"prompt"`
	Schedule        map[string]any `json:"schedule"`
	ScheduleDisplay string         `json:"schedule_display"`
	Enabled         *bool          `json:"enabled"`
	State           string         `json:"state"`
	NextRunAt       any            `json:"next_run_at"`
	LastStatus      *string        `json:"last_status"`
}

func (j agentJob) schedule(userID, nodeID string) contracts.Schedule {
	sc := contracts.Schedule{
		ID: j.ID, UserID: userID, NodeID: nodeID, Name: clipRunes(j.Name, maxScheduleName),
		Enabled: (j.Enabled == nil || *j.Enabled) && j.State != "paused",
	}
	if e, _ := j.Schedule["expr"].(string); e != "" {
		sc.Cron = e
	} else if j.ScheduleDisplay != "" {
		sc.Cron = j.ScheduleDisplay
	} else if d, _ := j.Schedule["display"].(string); d != "" {
		sc.Cron = d
	}
	sc.Cron = clipRunes(sc.Cron, maxScheduleCron)
	if j.LastStatus != nil {
		sc.LastStatus = clipRunes(*j.LastStatus, 200)
	}
	switch v := j.NextRunAt.(type) {
	case float64:
		if v > 0 {
			sc.NextRun = time.Unix(int64(v), 0).UTC()
		}
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
			if t, err := time.Parse(layout, v); err == nil {
				sc.NextRun = t.UTC()
				break
			}
		}
	}
	return sc
}

func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// jobsCall relays one /api/jobs call. ok=false means the error response is written.
func (s *server) jobsCall(w http.ResponseWriter, r *http.Request, userID, nodeID, method, path string, body any) (json.RawMessage, bool) {
	req := wire.AgentAPIData{Method: method, Path: path}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not build the request")
			return nil, false
		}
		req.Body = b
	}
	rep, err := s.deps.Link.AgentAPI(r.Context(), userID, nodeID, req)
	if err != nil {
		writeRelayErr(w, err)
		return nil, false
	}
	if rep.Status >= 200 && rep.Status < 300 {
		return rep.Body, true
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rep.Body, &e)
	msg := clipRunes(e.Error, 300)
	switch {
	case rep.Status == http.StatusBadRequest:
		if msg == "" {
			msg = "the server's agent rejected the schedule"
		}
		writeErrCode(w, http.StatusBadRequest, "invalid_schedule", msg)
	case rep.Status == http.StatusNotFound:
		writeErrCode(w, http.StatusNotFound, "schedule_not_found", "that schedule no longer exists on the server")
	case rep.Status == http.StatusNotImplemented || rep.Status == http.StatusFailedDependency:
		writeErrCode(w, http.StatusBadGateway, "cron_unavailable", "the scheduler is not running on that server")
	default:
		writeErrCode(w, http.StatusBadGateway, "agent_error", "the server's agent could not do that")
	}
	return nil, false
}

func decodeJob(raw json.RawMessage) (agentJob, bool) {
	var out struct {
		Job agentJob `json:"job"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Job.ID == "" {
		return agentJob{}, false
	}
	return out.Job, true
}

// storeSchedule upserts (or, with remove, drops) one schedule in the hub's mirror of the
// node's list; the node's next `schedules` frame confirms it.
func (s *server) storeSchedule(ctx context.Context, userID, nodeID string, sc contracts.Schedule, remove bool) error {
	all, err := s.deps.Store.ListSchedules(ctx, userID)
	if err != nil {
		return err
	}
	out := make([]contracts.Schedule, 0, len(all)+1)
	found := false
	for _, x := range all {
		if x.NodeID != nodeID {
			continue
		}
		if x.ID == sc.ID {
			found = true
			if remove {
				continue
			}
			x = sc
		}
		out = append(out, x)
	}
	if !found && !remove {
		out = append(out, sc)
	}
	return s.deps.Store.ReplaceSchedules(ctx, userID, nodeID, out)
}

func validScheduleText(w http.ResponseWriter, name, cron, prompt *string, create bool) bool {
	bad := func(code, msg string) bool { writeErrCode(w, http.StatusBadRequest, code, msg); return false }
	if name != nil {
		*name = strings.TrimSpace(*name)
		if (*name == "" && create) || utf8.RuneCountInString(*name) > maxScheduleName {
			return bad("invalid_name", "name must be 1-200 characters")
		}
	}
	if cron != nil {
		*cron = strings.TrimSpace(*cron)
		if *cron == "" || utf8.RuneCountInString(*cron) > maxScheduleCron || strings.ContainsAny(*cron, "\r\n\x00") {
			return bad("invalid_cron", "cron must be 1-100 characters on one line, like 0 9 * * 1-5 or every 2h")
		}
	}
	if prompt != nil {
		if (strings.TrimSpace(*prompt) == "" && create) || utf8.RuneCountInString(*prompt) > maxSchedulePrompt {
			return bad("invalid_prompt", "prompt must be 1-5000 characters")
		}
	}
	return true
}

func (s *server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeID  string `json:"node_id"`
		Name    string `json:"name"`
		Cron    string `json:"cron"`
		Prompt  string `json:"prompt"`
		Enabled *bool  `json:"enabled"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !validScheduleText(w, &in.Name, &in.Cron, &in.Prompt, true) {
		return
	}
	userID, n, ok := s.scheduleNode(w, r, in.NodeID)
	if !ok {
		return
	}
	body := map[string]any{"name": in.Name, "schedule": in.Cron, "prompt": in.Prompt, "deliver": "local"}
	if in.Enabled != nil && !*in.Enabled {
		body["paused"] = true
		body["paused_reason"] = "Created paused from the Synus app."
	}
	raw, ok := s.jobsCall(w, r, userID, n.ID, http.MethodPost, "/api/jobs", body)
	if !ok {
		return
	}
	job, ok := decodeJob(raw)
	if !ok {
		writeErrCode(w, http.StatusBadGateway, "agent_error", "the server's agent sent an unreadable answer")
		return
	}
	sc := job.schedule(userID, n.ID)
	if err := s.storeSchedule(r.Context(), userID, n.ID, sc, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "the schedule was created but could not be stored")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"schedule": wire.ScheduleOf(sc)})
}

func (s *server) handleEditSchedule(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    *string `json:"name"`
		Cron    *string `json:"cron"`
		Prompt  *string `json:"prompt"`
		Enabled *bool   `json:"enabled"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Name == nil && in.Cron == nil && in.Prompt == nil && in.Enabled == nil {
		writeErrCode(w, http.StatusBadRequest, "nothing_to_change", "send at least one of name, cron, prompt, enabled")
		return
	}
	if !validScheduleText(w, in.Name, in.Cron, in.Prompt, false) {
		return
	}
	userID, cur, n, ok := s.scheduleOwned(w, r)
	if !ok {
		return
	}
	path := "/api/jobs/" + url.PathEscape(cur.ID)
	var job agentJob
	have := false
	patch := map[string]any{}
	if in.Name != nil && *in.Name != "" {
		patch["name"] = *in.Name
	}
	if in.Cron != nil {
		patch["schedule"] = *in.Cron
	}
	if in.Prompt != nil && strings.TrimSpace(*in.Prompt) != "" {
		patch["prompt"] = *in.Prompt
	}
	if len(patch) > 0 {
		raw, ok := s.jobsCall(w, r, userID, n.ID, http.MethodPatch, path, patch)
		if !ok {
			return
		}
		if job, have = decodeJob(raw); !have {
			writeErrCode(w, http.StatusBadGateway, "agent_error", "the server's agent sent an unreadable answer")
			return
		}
	}
	if in.Enabled != nil {
		verb := "/pause"
		if *in.Enabled {
			verb = "/resume"
		}
		raw, ok := s.jobsCall(w, r, userID, n.ID, http.MethodPost, path+verb, map[string]any{})
		if !ok {
			return
		}
		if j, okj := decodeJob(raw); okj {
			job, have = j, true
		}
	}
	sc := cur
	if have {
		sc = job.schedule(userID, n.ID)
	}
	if err := s.storeSchedule(r.Context(), userID, n.ID, sc, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "the schedule was changed but could not be stored")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedule": wire.ScheduleOf(sc)})
}

func (s *server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	userID, cur, n, ok := s.scheduleOwned(w, r)
	if !ok {
		return
	}
	if _, ok := s.jobsCall(w, r, userID, n.ID, http.MethodDelete, "/api/jobs/"+url.PathEscape(cur.ID), nil); !ok {
		return
	}
	if err := s.storeSchedule(r.Context(), userID, n.ID, cur, true); err != nil {
		writeErr(w, http.StatusInternalServerError, "the schedule was deleted but the list could not be updated")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRunSchedule marks the job due; the agent's scheduler (60 s tick) runs it and its
// output arrives in the Scheduled thread.
func (s *server) handleRunSchedule(w http.ResponseWriter, r *http.Request) {
	userID, cur, n, ok := s.scheduleOwned(w, r)
	if !ok {
		return
	}
	if _, ok := s.jobsCall(w, r, userID, n.ID, http.MethodPost, "/api/jobs/"+url.PathEscape(cur.ID)+"/run", map[string]any{}); !ok {
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{})
}

func (s *server) handleScheduleRuns(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	cur, err := s.deps.Store.GetSchedule(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "schedule_not_found", "no such schedule")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load schedule")
		return
	}
	tasks, err := s.deps.Store.ListTasks(r.Context(), userID, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load runs")
		return
	}
	type run struct {
		TaskID     string `json:"task_id"`
		ThreadID   string `json:"thread_id"`
		Status     string `json:"status"`
		StartedAt  int64  `json:"started_at"`
		FinishedAt *int64 `json:"finished_at,omitempty"`
	}
	want := linkhub.SchedulePromptPrefix + cur.ID
	runs := make([]run, 0, maxScheduleRuns)
	for _, t := range tasks { // newest first
		if t.NodeID != cur.NodeID || t.Prompt != want {
			continue
		}
		v := wire.TaskOf(t)
		runs = append(runs, run{TaskID: t.ID, ThreadID: t.ThreadID, Status: t.Status, StartedAt: v.StartedAt, FinishedAt: v.FinishedAt})
		if len(runs) == maxScheduleRuns {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}
