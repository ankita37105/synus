package link

// drain.go: update (or agent restart) even while work is running, then carry on.
//
// An update that finds the node busy waits (the hub retries). When it has waited updateDrainAfter, the
// running tasks are drained: each gets a graceful stop at its next step boundary (a tool just finished),
// is parked as "resuming after update" (the hub task stays running, hello.active_tasks still lists it,
// the intent is written to runs.json so a link swap or crash cannot lose it), the update runs, and then
// every parked task starts a new agent run on the SAME agent session (X-Hermes-Session-Key = thread
// id) with the same hub task id and the instruction in resumeInput.
//
// The agent has no soft-interrupt route on /v1/runs: POST /v1/runs/{id}/stop is a hard interrupt that
// cancels the tool in flight. So the link picks the moment itself: right after tool.completed /
// tool.failed (nothing in flight), or after drainStepWait when no step ends (a long tool).

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/synus/link/internal/hermes"
)

// Tunables (variables so tests can shorten them).
var (
	// updateDrainAfter: how long an update (or a model-key restart) waits for a busy node before
	// the running tasks are drained and resumed afterwards.
	updateDrainAfter = 30 * time.Minute
	// updateWaitStale: a busy refusal older than this is forgotten (the hub stopped retrying).
	updateWaitStale = 5 * time.Minute
	// drainStepWait: how long a drain waits for a step boundary before it stops the run anyway.
	drainStepWait = 2 * time.Minute
	// drainParkWait: how long a drain waits for all runs to park.
	drainParkWait = 3 * time.Minute
	// resumeHealthMax / resumeStartMax bound the wait for the agent and for a free run slot.
	resumeHealthMax = 10 * time.Minute
	resumeStartMax  = 30 * time.Minute
	resumePoll      = 2 * time.Second
)

// resumeInput is the instruction of a resumed run.
const resumeInput = "The server was updated mid-task. Continue exactly where you left off; do not redo finished steps."

const (
	drainReasonUpdate  = "update"
	drainReasonRestart = "restart"
)

// resumeIntent is what runs.json keeps of a parked task (savedTask.Resume).
type resumeIntent struct {
	Reason string            `json:"reason"`
	Since  int64             `json:"since"` // unix seconds
	Req    hermes.RunRequest `json:"req"`   // instructions, provider, model, model options of the first run
	Tries  int               `json:"tries,omitempty"`
	Bypass bool              `json:"bypass,omitempty"` // the run asked for Bypass permissions
	// SessionKey is Req's agent session key (hermes.RunRequest does not serialize it) when it is
	// not the thread id: a channel run continues in its own bot's session after a link restart.
	SessionKey string `json:"session_key,omitempty"`
}

// busyLocked counts the tasks that are really running (parked ones wait for an update); h.mu held.
func (h *Handler) busyLocked() int {
	n := 0
	for _, t := range h.tasks {
		if !t.resuming.Load() {
			n++
		}
	}
	return n
}

// noteUpdateWait records that an update was refused because the node is busy and returns when the
// wait began (a refusal long after the last one starts a new wait).
func (h *Handler) noteUpdateWait() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if h.updateWaitSince.IsZero() || now.Sub(h.updateWaitLast) > updateWaitStale {
		h.updateWaitSince = now
	}
	h.updateWaitLast = now
	return h.updateWaitSince
}

func (h *Handler) clearUpdateWait() {
	h.mu.Lock()
	h.updateWaitSince = time.Time{}
	h.mu.Unlock()
}

// drainRuns parks every running task (see the file comment) and reports whether the node is idle
// afterwards. Tasks that cannot be parked (no run id yet) keep it busy and the caller refuses.
func (h *Handler) drainRuns(reason string) bool {
	h.mu.Lock()
	var ts []*taskState
	for _, t := range h.tasks {
		if !t.resuming.Load() {
			ts = append(ts, t)
		}
	}
	h.mu.Unlock()
	for _, t := range ts {
		h.requestDrain(t, reason)
	}
	if len(ts) > 0 {
		h.Log.Info("draining running tasks to update the server", "tasks", len(ts), "reason", reason)
	}
	return h.waitIdle(drainParkWait)
}

// requestDrain marks t to be parked at its next step boundary.
func (h *Handler) requestDrain(t *taskState, reason string) {
	t.mu.Lock()
	if t.runID == "" || t.stopping || t.drain {
		t.mu.Unlock()
		return
	}
	t.drain, t.drainReason = true, reason
	t.mu.Unlock()
	time.AfterFunc(drainStepWait, func() { h.stopForDrain(t) })
}

// onStepBoundary is called after a tool ended: a drained task stops here.
func (h *Handler) onStepBoundary(t *taskState) {
	t.mu.Lock()
	d := t.drain
	t.mu.Unlock()
	if d {
		go h.stopForDrain(t)
	}
}

// stopForDrain stops the agent run once (the run ends with run.cancelled, which parkForResume catches).
func (h *Handler) stopForDrain(t *taskState) {
	t.mu.Lock()
	if !t.drain || t.drainStopped {
		t.mu.Unlock()
		return
	}
	t.drainStopped = true
	runID := t.runID
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	if err := h.Agent.Stop(ctx, runID); err != nil {
		h.Log.Warn("could not stop the run for the update", "task_id", t.taskID, "error", err)
		t.mu.Lock()
		t.drain, t.drainStopped = false, false // the task keeps running; the update waits again
		t.mu.Unlock()
	}
}

// parkForResume is called by finish: a drained run that ended because of the stop (or because the
// agent went away) is not finished but parked until the update is done. True when parked.
func (h *Handler) parkForResume(t *taskState, agentStatus, errMsg string) bool {
	t.mu.Lock()
	if !t.drain || t.stopping {
		t.mu.Unlock()
		return false
	}
	gone := strings.Contains(errMsg, "no longer has this run") || strings.Contains(errMsg, "lost connection to the agent")
	if agentStatus != "cancelled" && agentStatus != "interrupted" && !gone {
		t.mu.Unlock()
		return false
	}
	reason := t.drainReason
	t.drain, t.drainStopped = false, false
	t.resuming.Store(true)
	t.resumeStarted = false
	req, bypass := t.baseReq, t.bypass
	t.mu.Unlock()

	h.closeAgents(t) // the helpers died with the run
	forgetAgents(t)  // the resumed run gets a fresh agent book
	h.runs().markResume(t.taskID, &resumeIntent{Reason: reason, Since: time.Now().Unix(), Req: req, Bypass: bypass, Tries: t.attemptCount(),
		SessionKey: ownSessionKey(firstNonEmpty(req.SessionKey, t.taskSessionKey()), t.threadID)})
	h.sendStream(event(t, KindStep, map[string]any{
		"step_id": "update-" + t.taskID, "title": "Updating the server, will continue", "state": "running", "tool": "",
		"detail": "The task is paused while this server updates and picks up where it left off afterwards.", "elapsed_ms": 0,
	}))
	h.Log.Info("task parked until the server is updated", "task_id", t.taskID, "reason", reason)
	return true
}

// resumeAllParked starts the resume of every parked task (after the update or restart is over).
func (h *Handler) resumeAllParked() {
	h.mu.Lock()
	var ts []*taskState
	for _, t := range h.tasks {
		if t.resuming.Load() {
			ts = append(ts, t)
		}
	}
	h.mu.Unlock()
	for _, t := range ts {
		go h.resumeParked(t)
	}
}

// resumeParked waits for the agent, then starts a new run of t on the same session and task id.
func (h *Handler) resumeParked(t *taskState) {
	t.mu.Lock()
	if !t.resuming.Load() || t.resumeStarted {
		t.mu.Unlock()
		return
	}
	t.resumeStarted = true
	req := t.baseReq
	t.attempt++
	attempt := t.attempt
	t.mu.Unlock()

	fail := func(msg string) {
		t.resuming.Store(false)
		h.finish(t, "failed", "", msg)
	}
	gone := func() bool { return h.getTask(t.taskID) != t || t.isStopping() }

	if !h.waitAgentHealthy(resumeHealthMax, gone) {
		if !gone() {
			fail("the server was updated but the agent did not come back; the task could not be continued")
		}
		return
	}
	rr := req
	rr.Input, rr.ConversationHistory = resumeInput, nil
	// The run's own session: the thread id, or thread~bot for a channel run (cyclesession.go).
	rr.SessionKey = firstNonEmpty(req.SessionKey, t.taskSessionKey())
	rr.IdempotencyKey = t.taskID + ":resume:" + strconv.Itoa(attempt)
	if !hermes.ValidHeaderValue(rr.IdempotencyKey) {
		rr.IdempotencyKey = ""
	}
	deadline := time.Now().Add(resumeStartMax)
	var runID string
	var err error
	for {
		if gone() {
			return
		}
		ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
		runID, err = h.startAgentRun(ctx, t, rr, time.Time{})
		cancel()
		if err == nil {
			break
		}
		var ae *hermes.APIError
		if errors.As(err, &ae) && !hermes.IsBusy(err) && ae.Status >= 400 && ae.Status < 500 {
			break // the agent refused this run for good
		}
		if time.Now().After(deadline) || h.base().Err() != nil {
			break
		}
		select {
		case <-h.base().Done():
			return
		case <-time.After(resumePoll * 5):
		}
	}
	if gone() {
		return
	}
	if err != nil {
		h.Log.Warn("could not continue the task after the update", "task_id", t.taskID, "error", err)
		fail("the server was updated but the task could not be continued: " + truncate(err.Error(), 200))
		return
	}
	t.mu.Lock()
	t.runID = runID
	t.lastSeq = -1
	t.drain, t.drainStopped = false, false
	t.mu.Unlock()
	t.resuming.Store(false)
	h.runs().putTask(&savedTask{TaskID: t.taskID, ThreadID: t.threadID, SessionKey: t.sessionKey, RunID: runID, LastSeq: -1, Mode: t.mode, Model: t.model,
		MessageID: t.messageID, StartedAt: time.Now().Unix(), WorkDir: t.workDir, ReportKey: t.reportKey, RoutineKey: t.routineKey, Bypass: t.bypass})
	h.Log.Info("task continued after the update", "task_id", t.taskID, "run_id", runID)
	h.sendStream(event(t, KindStep, map[string]any{
		"step_id": "update-" + t.taskID, "title": "Server updated, continuing", "state": "done", "tool": "",
		"detail": "", "elapsed_ms": 0,
	}))
	h.send(TypeEvent, h.taskEvent(t, "running", ""))
	h.streamRun(t)
}

// waitAgentHealthy polls the agent's /health until it answers or max passes (or stop() says so).
func (h *Handler) waitAgentHealthy(max time.Duration, stop func() bool) bool {
	deadline := time.Now().Add(max)
	for {
		ctx, cancel := context.WithTimeout(h.base(), 5*time.Second)
		err := h.Agent.Health(ctx)
		cancel()
		if err == nil {
			return true
		}
		if stop() || time.Now().After(deadline) {
			return false
		}
		select {
		case <-h.base().Done():
			return false
		case <-time.After(resumePoll):
		}
	}
}

// resumeSaved turns a saved task that carries a resume intent into a parked task and resumes it
// (link start after a swap or crash during an update).
func (h *Handler) resumeSaved(st *savedTask) {
	t := &taskState{
		taskID: st.TaskID, threadID: st.ThreadID, sessionKey: firstNonEmpty(st.SessionKey, st.Resume.SessionKey),
		mode: st.Mode, model: st.Model, runID: st.RunID,
		messageID: firstNonEmpty(st.MessageID, "m_"+st.TaskID), lastSeq: st.LastSeq,
		approvals: map[string]pendingControl{}, stepTitle: map[string]string{},
		workDir: st.WorkDir, reportKey: st.ReportKey, routineKey: st.RoutineKey, baseReq: st.Resume.Req, attempt: st.Resume.Tries, bypass: st.Resume.Bypass,
	}
	t.baseReq.SessionKey = t.taskSessionKey() // not in the saved request (json:"-")
	t.resuming.Store(true)
	h.mu.Lock()
	if h.tasks == nil {
		h.tasks = map[string]*taskState{}
	}
	if _, dup := h.tasks[st.TaskID]; dup {
		h.mu.Unlock()
		return
	}
	h.tasks[st.TaskID] = t
	h.mu.Unlock()
	h.Log.Info("continuing a task that was paused for an update", "task_id", st.TaskID)
	h.startTaskAux(t)
	go h.resumeParked(t)
}

// ---- agent restart for new model keys ----

// armRestartDrain starts the clock of a pending restart: if the node stays busy for updateDrainAfter,
// the running tasks are drained, the agent restarts and they continue.
func (h *Handler) armRestartDrain() {
	h.mu.Lock()
	if !h.restartSince.IsZero() {
		h.mu.Unlock()
		return
	}
	h.restartSince = time.Now()
	h.mu.Unlock()
	time.AfterFunc(updateDrainAfter, func() {
		h.mu.Lock()
		pending := h.restartPending && !h.restarting
		h.mu.Unlock()
		if !pending {
			return
		}
		h.Log.Info("agent restart for new model keys waited long enough; draining the running tasks")
		if h.drainRuns(drainReasonRestart) {
			h.maybeRestartAgent()
		}
	})
}

func (t *taskState) attemptCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.attempt
}
