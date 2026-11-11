package link

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Cross-server delegation (contract "Projects & multi-server (v2.1)"):
//
//	node -> hub  delegate        {task_id, goal, target, project_slug?}
//	hub  -> node delegate_ack    {task_id, child_task_id, node_id, ref_id?, error?}
//	hub  -> node delegate_result {task_id, child_task_id, status, summary}
//
// The local side is the unix socket served by package delegate; Handler implements its Broker.

const (
	maxStoredResults = 256
	delegateAckWait  = 45 * time.Second
)

// Public errors of the delegation path (they travel over the local socket to the agent).
var (
	errDelegateNoTask  = errors.New("no running task to delegate from: pass --task <your task id>")
	errDelegateAmbig   = errors.New("several tasks are running on this server: pass --task <your task id>")
	errDelegateUnknown = errors.New("that task is not running on this server")
	errDelegateOffline = errors.New("this server is not connected to the Synus hub right now; try again shortly")
	errDelegateLost    = errors.New("the connection to the hub was lost before it answered; try again")
	errDelegateTimeout = errors.New("the hub did not answer in time")
)

type delegateAck struct {
	ChildID string
	NodeID  string
	Err     error
}

type pendingDelegate struct {
	frameID string
	taskID  string
	ch      chan delegateAck // buffered 1
}

type delegateResult struct {
	Status, Summary string
}

type delegations struct {
	mu      sync.Mutex
	pending map[string]*pendingDelegate // by frame id
	fifo    []*pendingDelegate          // oldest first; used when the hub's ack carries no ref_id
	results map[string]delegateResult
	order   []string
	waiters map[string][]chan delegateResult
}

// resolveTask picks the task a delegation belongs to: the given one, or the only running one.
func (h *Handler) resolveTask(taskID string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if taskID != "" {
		if _, ok := h.tasks[taskID]; !ok {
			return "", errDelegateUnknown
		}
		return taskID, nil
	}
	switch len(h.tasks) {
	case 0:
		return "", errDelegateNoTask
	case 1:
		for id := range h.tasks {
			return id, nil
		}
	}
	return "", errDelegateAmbig
}

// Delegate implements delegate.Broker: send the delegate frame and wait for delegate_ack.
func (h *Handler) Delegate(ctx context.Context, taskID, goal, target, slug string) (string, string, error) {
	taskID, err := h.resolveTask(taskID)
	if err != nil {
		return "", "", err
	}
	s := h.session()
	if s == nil {
		return "", "", errDelegateOffline
	}
	p := &pendingDelegate{frameID: NewID(), taskID: taskID, ch: make(chan delegateAck, 1)}
	h.dmu.Lock()
	if h.deleg.pending == nil {
		h.deleg.pending = map[string]*pendingDelegate{}
	}
	h.deleg.pending[p.frameID] = p
	h.deleg.fifo = append(h.deleg.fifo, p)
	h.dmu.Unlock()
	defer h.forgetPending(p)

	data := map[string]any{"task_id": taskID, "goal": goal, "target": target}
	if slug != "" {
		data["project_slug"] = slug
	}
	if err := s.SendFrame(Frame{ID: p.frameID, Type: TypeDelegate}, data); err != nil {
		h.Log.Warn("delegate frame not sent", "task_id", taskID, "error", err)
		return "", "", errDelegateOffline
	}
	h.Log.Info("delegation requested", "task_id", taskID, "target", target)
	timer := time.NewTimer(delegateAckWait)
	defer timer.Stop()
	select {
	case a := <-p.ch:
		if a.Err != nil {
			return "", "", a.Err
		}
		h.Log.Info("delegation accepted", "task_id", taskID, "child_task_id", a.ChildID, "node_id", a.NodeID)
		return a.ChildID, a.NodeID, nil
	case <-timer.C:
		return "", "", errDelegateTimeout
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

func (h *Handler) forgetPending(p *pendingDelegate) {
	h.dmu.Lock()
	defer h.dmu.Unlock()
	delete(h.deleg.pending, p.frameID)
	for i, q := range h.deleg.fifo {
		if q == p {
			h.deleg.fifo = append(h.deleg.fifo[:i], h.deleg.fifo[i+1:]...)
			break
		}
	}
}

// failPendingDelegations answers every waiting delegate call with err (connection lost).
func (h *Handler) failPendingDelegations(err error) {
	h.dmu.Lock()
	ps := make([]*pendingDelegate, 0, len(h.deleg.pending))
	for _, p := range h.deleg.pending {
		ps = append(ps, p)
	}
	h.dmu.Unlock()
	for _, p := range ps {
		select {
		case p.ch <- delegateAck{Err: err}:
		default:
		}
	}
}

// Wait implements delegate.Broker: block until delegate_result for childID arrived.
func (h *Handler) Wait(ctx context.Context, childID string) (string, string, error) {
	h.dmu.Lock()
	if r, ok := h.deleg.results[childID]; ok {
		h.dmu.Unlock()
		return r.Status, r.Summary, nil
	}
	ch := make(chan delegateResult, 1)
	if h.deleg.waiters == nil {
		h.deleg.waiters = map[string][]chan delegateResult{}
	}
	h.deleg.waiters[childID] = append(h.deleg.waiters[childID], ch)
	h.dmu.Unlock()
	defer func() {
		h.dmu.Lock()
		ws := h.deleg.waiters[childID]
		for i, w := range ws {
			if w == ch {
				h.deleg.waiters[childID] = append(ws[:i], ws[i+1:]...)
				break
			}
		}
		if len(h.deleg.waiters[childID]) == 0 {
			delete(h.deleg.waiters, childID)
		}
		h.dmu.Unlock()
	}()
	select {
	case r := <-ch:
		return r.Status, r.Summary, nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", "", errors.New("still running; the wait timed out (run `synus-delegate wait` again to keep waiting)")
		}
		return "", "", ctx.Err()
	}
}

type delegateAckData struct {
	RefID   string `json:"ref_id"`
	OK      *bool  `json:"ok"`
	Error   string `json:"error"`
	TaskID  string `json:"task_id"`
	ChildID string `json:"child_task_id"`
	NodeID  string `json:"node_id"`
}

// handleDelegateAck matches the hub's answer to the waiting call: by ref_id when the hub
// echoes the frame id, else the oldest pending delegation of that task.
func (h *Handler) handleDelegateAck(f Frame) {
	var d delegateAckData
	if json.Unmarshal(f.Data, &d) != nil {
		return
	}
	ack := delegateAck{ChildID: d.ChildID, NodeID: d.NodeID}
	if d.Error != "" || (d.OK != nil && !*d.OK) {
		ack.Err = errors.New(publicDelegateError(d.Error))
	} else if d.ChildID == "" {
		ack.Err = errors.New("the hub accepted the delegation without a task id")
	}
	h.dmu.Lock()
	var p *pendingDelegate
	switch {
	case d.RefID != "":
		p = h.deleg.pending[d.RefID]
	case f.ID != "" && h.deleg.pending[f.ID] != nil:
		p = h.deleg.pending[f.ID]
	default:
		for _, q := range h.deleg.fifo {
			if q.taskID == d.TaskID {
				p = q
				break
			}
		}
	}
	h.dmu.Unlock()
	if p == nil {
		h.Log.Debug("delegate_ack without a waiting request", "task_id", d.TaskID)
		return
	}
	select {
	case p.ch <- ack:
	default:
	}
}

// handleRefAck handles a plain ack for a delegate frame (the hub refusing it).
func (h *Handler) handleRefAck(f Frame) {
	var d struct {
		RefID string `json:"ref_id"`
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(f.Data, &d) != nil || d.RefID == "" || d.OK {
		return
	}
	h.dmu.Lock()
	p := h.deleg.pending[d.RefID]
	h.dmu.Unlock()
	if p == nil {
		return
	}
	select {
	case p.ch <- delegateAck{Err: errors.New(publicDelegateError(d.Error))}:
	default:
	}
}

// publicDelegateError keeps hub error text short and printable; it goes to the agent only.
func publicDelegateError(s string) string {
	s = cleanLine(s, 200)
	if s == "" {
		return "the hub refused the delegation"
	}
	return s
}

// handleDelegateResult records the child's outcome and wakes anyone waiting for it.
func (h *Handler) handleDelegateResult(f Frame) {
	var d struct {
		TaskID  string `json:"task_id"`
		ChildID string `json:"child_task_id"`
		Status  string `json:"status"`
		Summary string `json:"summary"`
	}
	if json.Unmarshal(f.Data, &d) != nil || d.ChildID == "" {
		return
	}
	r := delegateResult{
		Status:  cleanLine(d.Status, 20),
		Summary: makeSummary(d.Summary),
	}
	if r.Status == "" {
		r.Status = "done"
	}
	h.dmu.Lock()
	if h.deleg.results == nil {
		h.deleg.results = map[string]delegateResult{}
	}
	if _, seen := h.deleg.results[d.ChildID]; !seen {
		h.deleg.order = append(h.deleg.order, d.ChildID)
		if len(h.deleg.order) > maxStoredResults {
			delete(h.deleg.results, h.deleg.order[0])
			h.deleg.order = h.deleg.order[1:]
		}
	}
	h.deleg.results[d.ChildID] = r
	ws := h.deleg.waiters[d.ChildID]
	delete(h.deleg.waiters, d.ChildID)
	h.dmu.Unlock()
	for _, w := range ws {
		select {
		case w <- r:
		default:
		}
	}
	h.Log.Info("delegation finished", "task_id", d.TaskID, "child_task_id", d.ChildID, "status", r.Status)
}
