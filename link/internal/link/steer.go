package link

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/synus/link/internal/hermes"
)

// Steering a running task: the hub sends a steer frame (SteerData) when the user
// posts a message to a thread whose task runs on this node; the link passes it
// to the agent run (POST /v1/runs/{id}/steer) and acks. A task that is not running
// here, or a run that no longer accepts steering, is acked with code not_running so
// the hub can treat the message as a new run.

// steerCaps lists the capabilities built in this file (CapSteer).
func steerCaps() []string { return []string{CapSteer} }

const maxSteerBytes = 16 << 10

// steerAdmitWait is how long a steer waits for a run that is still being admitted.
var steerAdmitWait = 5 * time.Second

func (h *Handler) handleSteer(f Frame) {
	var d SteerData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.TaskID == "" {
		h.ack(f, errors.New("invalid steer payload"), nil)
		return
	}
	text := strings.TrimSpace(d.Text)
	if text == "" {
		h.ack(f, errors.New("steer text is empty"), nil)
		return
	}
	text = truncate(text, maxSteerBytes)
	t := h.getTask(d.TaskID)
	if t == nil {
		h.ack(f, errors.New("task is not running on this node"), map[string]any{"code": CodeNotRunning})
		return
	}
	if t.resuming.Load() {
		h.ack(f, errors.New("the server is updating; the message can be sent again in a moment"), map[string]any{"code": CodeBusy})
		return
	}
	runID := h.waitRunID(t, steerAdmitWait)
	if runID == "" {
		h.ack(f, errors.New("the run is not ready to take a message yet"), map[string]any{"code": CodeBusy})
		return
	}
	// The run is stopped on a question it asked: the message is the answer, so it reaches the
	// agent now instead of queueing behind the question (clarifyauto.go).
	if h.answerOpenClarify(t, runID, text) {
		if d.MessageID != "" {
			h.sendStream(event(t, KindSteerRead, map[string]any{"message_ids": []string{d.MessageID}, "at": nowMS()}))
		}
		h.ack(f, nil, map[string]any{"message_id": d.MessageID, "answered": true})
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	err := h.Agent.Steer(ctx, runID, text, d.MessageID)
	if err != nil {
		var ae *hermes.APIError
		if errors.As(err, &ae) && (ae.Status == 409 || ae.Status == 404) {
			h.ack(f, errors.New("the run is no longer taking messages"), map[string]any{"code": CodeNotRunning})
			return
		}
		h.Log.Warn("steer failed", "task_id", d.TaskID, "error", err)
		h.ack(f, errors.New("could not pass the message to the agent"), nil)
		return
	}
	h.ack(f, nil, map[string]any{"message_id": d.MessageID})
}

// waitRunID returns the task's agent run id, waiting up to max while the run is admitted.
func (h *Handler) waitRunID(t *taskState, max time.Duration) string {
	deadline := time.Now().Add(max)
	for {
		t.mu.Lock()
		id := t.runID
		t.mu.Unlock()
		if id != "" || time.Now().After(deadline) {
			return id
		}
		select {
		case <-h.base().Done():
			return ""
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// emitSteerRead forwards the agent's steer.delivered event ({message_ids, at}) to the hub
// as a steer_read event, so the chat can show "read at ..." on those messages. The ids are
// the hub's message ids we sent with the steer; the hub checks they belong to this task.
func (h *Handler) emitSteerRead(t *taskState, ev hermes.Event) {
	raw, _ := ev.Fields["message_ids"].([]any)
	ids := make([]string, 0, len(raw))
	for _, v := range raw {
		if id, ok := v.(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	at := int64(ev.Num("at"))
	if at <= 0 {
		at = nowMS()
	}
	h.sendStream(event(t, KindSteerRead, map[string]any{"message_ids": ids, "at": at}))
}
