package linkhub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// ScheduledThreadTitle is the title of the per-server thread that collects cron output.
const ScheduledThreadTitle = "Scheduled"

// SchedulePromptPrefix marks a task as the run of one agent cron job: Task.Prompt is
// "schedule:<job id>". The panel's run history (GET /api/schedules/{id}/runs) reads it.
const SchedulePromptPrefix = "schedule:"

// scheduledMu serialises "find or create the Scheduled thread" so two runs that arrive
// together do not create two threads.
var scheduledMu sync.Mutex

// ScheduleTaskID is the task id of one cron run: it follows from the node's request_id,
// so a run announced twice (a link restart, a lost ack) gets the same task.
func ScheduleTaskID(userID, nodeID, requestID string) string {
	sum := sha256.Sum256([]byte(userID + "\x00" + nodeID + "\x00" + requestID))
	return hex.EncodeToString(sum[:16])
}

// handleScheduleRun answers a node's schedule_run frame (wire.ScheduleRunData):
// create a task in the node's "Scheduled" thread and reply schedule_run_ack with
// its id, so the cron run reports through the usual task events.
func (h *Hub) handleScheduleRun(ctx context.Context, c *conn, f wire.Frame) {
	var d wire.ScheduleRunData
	ack := wire.ScheduleRunAckData{RefID: f.ID}
	fail := func(code, msg string) {
		ack.Code, ack.Error = code, msg
		_, _ = c.send(h.bgCtx, wire.FrameScheduleRunAck, ack)
	}
	if err := json.Unmarshal(f.Data, &d); err != nil || d.RequestID == "" || len(d.RequestID) > 128 ||
		d.ScheduleID == "" || len(d.ScheduleID) > 128 {
		fail("bad_request", "invalid schedule_run payload")
		return
	}
	task, err := h.scheduleRunTask(ctx, c, d)
	if errors.Is(err, errScheduleRateLimited) {
		fail("rate_limited", "too many scheduled runs; try again later")
		return
	}
	if err != nil {
		log.Printf("linkhub: schedule_run from %s: %v", c.nodeID, err)
		fail("hub_error", "could not record the scheduled run")
		return
	}
	ack.OK, ack.TaskID, ack.ThreadID = true, task.ID, task.ThreadID
	_, _ = c.send(h.bgCtx, wire.FrameScheduleRunAck, ack)
}

// scheduleRunTask returns the task of this run, creating it (and the thread) on first sight.
func (h *Hub) scheduleRunTask(ctx context.Context, c *conn, d wire.ScheduleRunData) (contracts.Task, error) {
	id := ScheduleTaskID(c.userID, c.nodeID, d.RequestID)
	scheduledMu.Lock()
	defer scheduledMu.Unlock()
	if t, err := h.st.GetTask(ctx, c.userID, id); err == nil {
		if t.NodeID != c.nodeID {
			return contracts.Task{}, errors.New("task id belongs to another node")
		}
		return t, nil
	} else if !errors.Is(err, contracts.ErrNotFound) {
		return contracts.Task{}, err
	}
	if !h.schedLimiter().allow(c.nodeID) {
		log.Printf("linkhub: schedule_run from %s dropped: over %d new runs/hour", c.nodeID, scheduleRunsPerHour)
		return contracts.Task{}, errScheduleRateLimited
	}
	th, ok := h.originThread(ctx, c, d.OriginThread)
	if !ok {
		var err error
		if th, err = h.scheduledThread(ctx, c); err != nil {
			return contracts.Task{}, err
		}
	}
	title := clip(d.Name, 120)
	if title == "" {
		title = "Scheduled run"
	}
	started := time.Now().UTC()
	if d.StartedAt > 0 && time.Unix(d.StartedAt, 0).Before(started) {
		started = time.Unix(d.StartedAt, 0).UTC()
	}
	t, err := h.st.CreateTask(ctx, contracts.Task{
		ID: id, UserID: c.userID, ThreadID: th.ID, NodeID: c.nodeID, Title: title,
		Status: contracts.TaskQueued, Mode: "fast", StartedAt: started,
		Prompt: SchedulePromptPrefix + clip(d.ScheduleID, 128),
		BotID:  th.BotID, Origin: contracts.OriginRoutine,
	})
	if err != nil {
		return contracts.Task{}, err
	}
	h.Emit(ctx, c.userID, th.ID, wire.KindTaskUpdate, wire.TaskOf(t))
	return t, nil
}

// originThread returns the chat that created the cron job when it still exists,
// belongs to the node's owner and is on this node (or not tied to a server).
// Anything else falls back to the "Scheduled" thread.
func (h *Hub) originThread(ctx context.Context, c *conn, id string) (contracts.Thread, bool) {
	if id == "" || len(id) > 128 {
		return contracts.Thread{}, false
	}
	th, err := h.st.GetThread(ctx, c.userID, id)
	if err != nil || th.UserID != "" && th.UserID != c.userID {
		return contracts.Thread{}, false
	}
	if th.NodeID != "" && th.NodeID != c.nodeID {
		return contracts.Thread{}, false
	}
	return th, true
}

// scheduledThread finds or creates the node's "Scheduled" thread (scheduledMu held).
func (h *Hub) scheduledThread(ctx context.Context, c *conn) (contracts.Thread, error) {
	list, err := h.st.ListThreads(ctx, c.userID)
	if err != nil {
		return contracts.Thread{}, err
	}
	for _, t := range list {
		if t.NodeID == c.nodeID && t.Title == ScheduledThreadTitle && t.ProjectID == "" {
			return t, nil
		}
	}
	now := time.Now().UTC()
	return h.st.CreateThread(ctx, c.userID, contracts.Thread{
		ID: randomUUID(), UserID: c.userID, Title: ScheduledThreadTitle, NodeID: c.nodeID,
		CreatedAt: now, UpdatedAt: now,
	})
}
