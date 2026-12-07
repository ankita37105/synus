package link

import (
	"context"
	"strings"
	"time"
)

// Questions the agent asks mid-run (clarify.request) must not leave the run idle when the user
// asked it to work on its own, or when the user already wrote something:
//
//   - Bypass, Keep working (mission cycle) or a routine run: the link answers the question itself
//     right away and the chat shows one step line instead of a card the run would wait on. A login
//     card (form vault_login) still goes to the user: only they can fill it.
//   - A message the user sends while the main agent has a plain question open (steer) is that
//     question's answer, so it reaches the agent at once instead of waiting behind the question.
//     Login cards and helpers' questions are never answered this way.

// autoClarifyAnswer is what the agent gets when it asked a question in a run that must not wait.
const autoClarifyAnswer = "The user turned on Bypass / Keep working: they want you to work on your own and not wait for them. " +
	"Do not ask again. Pick the best option you can carry out yourself right now (your recommended one if it needs nothing from the user), " +
	"say in one short line what you chose, and keep going. Anything that truly needs the user (a CAPTCHA, a phone or SMS check, a payment, " +
	"their own login) goes into your final report as a short to-do list for them; work around it meanwhile."

// autoLoginSkipAnswer is what a Bypass mission cycle gets when it asked for a login card.
const autoLoginSkipAnswer = "skipped: the owner is away; note it in your report and continue with other work"

// skipsLoginCard reports whether a login form card of this run is auto-skipped: only a Keep working
// cycle with Bypass on (nobody is there to fill it, and the run would wait forever).
func skipsLoginCard(t *taskState, form string) bool {
	return form != "" && t.bypass && t.reportKey != ""
}

// autonomous reports whether the run must not stop for questions.
func autonomous(t *taskState) bool { return t.bypass || t.reportKey != "" || t.routineKey != "" }

// claimClarify takes the pending clarify id out of t.approvals (so a card reply, a steer and the
// auto-answer cannot all answer it); release puts it back when the answer could not be sent.
func claimClarify(t *taskState, id string) (pendingControl, string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	pc, ok := t.approvals[id]
	if !ok || !pc.clarify {
		return pendingControl{}, "", false
	}
	delete(t.approvals, id)
	return pc, t.runID, true
}

func releaseClarify(t *taskState, id string, pc pendingControl) {
	t.mu.Lock()
	if _, taken := t.approvals[id]; !taken {
		t.approvals[id] = pc
	}
	t.mu.Unlock()
}

// othersOpen reports whether the run still waits on another approval or question.
func othersOpen(t *taskState) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.approvals) > 0
}

// autoAnswerClarify answers a clarify of an autonomous run. It reports false when it did not (the
// caller then shows the question to the user as before).
func (h *Handler) autoAnswerClarify(t *taskState, id, form string) bool {
	skip := skipsLoginCard(t, form)
	if !skip && (!autonomous(t) || form != "") {
		return false
	}
	answer, title, detail := autoClarifyAnswer, "Bypass is on: decided on its own instead of asking you",
		"The agent had a question; it was told to pick the best option it can do itself and keep going."
	if skip {
		answer, title = autoLoginSkipAnswer, "Bypass is on: skipped a login request and moved on"
		detail = "The agent asked for a login; it was told you are away and to continue with other work."
	}
	pc, runID, ok := claimClarify(t, id)
	if !ok {
		return true // answered meanwhile (a steer or a card reply): nothing to show
	}
	if runID == "" {
		releaseClarify(t, id, pc)
		return false
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	if err := h.Agent.Clarify(ctx, runID, pc.reqID, pc.generation, answer); err != nil {
		h.Log.Warn("auto-answer of a question failed; asking the user", "task_id", t.taskID, "error", err)
		releaseClarify(t, id, pc)
		return false
	}
	p := map[string]any{
		"step_id": "auto-" + id, "title": title, "state": "done", "tool": "",
		"detail": detail, "elapsed_ms": 0,
	}
	if pc.agentID != "" {
		p["agent_id"] = pc.agentID
	}
	h.sendStream(event(t, KindStep, p))
	return true
}

// answerOpenClarify passes the user's message as the answer to the main agent's open plain
// question (the oldest when several are open). It reports whether it answered one.
func (h *Handler) answerOpenClarify(t *taskState, runID, text string) bool {
	t.mu.Lock()
	var id string
	var oldest time.Time
	for k, v := range t.approvals {
		if !v.clarify || v.form != "" || v.agentID != "" {
			continue
		}
		if id == "" || v.at.Before(oldest) {
			id, oldest = k, v.at
		}
	}
	t.mu.Unlock()
	if id == "" || runID == "" {
		return false
	}
	pc, _, ok := claimClarify(t, id)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	if err := h.Agent.Clarify(ctx, runID, pc.reqID, pc.generation, truncate(strings.TrimSpace(text), 8<<10)); err != nil {
		h.Log.Warn("passing a message as the answer to an open question failed", "task_id", t.taskID, "error", err)
		releaseClarify(t, id, pc)
		return false
	}
	if !othersOpen(t) {
		h.send(TypeEvent, h.taskEvent(t, "running", ""))
	}
	return true
}
