package orch

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Delegate implements linkhub.Handler for a node `delegate` frame. userID and
// nodeID come from the authenticated link connection, never from the frame, so a
// node can only delegate on behalf of tasks of its own user that it runs itself.
// The work (and the delegate_ack reply) happens in the background.
func (o *Orch) Delegate(_ context.Context, userID, nodeID, frameID string, raw json.RawMessage) {
	o.async(func(ctx context.Context) {
		var d wire.DelegateData
		if err := json.Unmarshal(raw, &d); err != nil {
			o.sendAck(ctx, nodeID, wire.DelegateAckData{RefID: frameID, Code: "invalid_request", Error: "malformed delegate frame"})
			return
		}
		o.delegate(ctx, userID, nodeID, frameID, d)
	})
}

// sendAck answers a delegate frame. Success is a delegate_ack; a refusal is the
// plain `ack {ref_id, ok:false, error}` the link daemon waits for (code is extra).
func (o *Orch) sendAck(ctx context.Context, nodeID string, a wire.DelegateAckData) {
	typ, payload := wire.FrameDelegateAck, any(a)
	if !a.OK {
		typ = wire.FrameAck
		payload = wire.DelegateRefusal{RefID: a.RefID, OK: false, Error: a.Error, Code: a.Code}
	}
	if err := o.link.Send(ctx, nodeID, typ, payload); err != nil {
		log.Printf("orch: %s to %s: %v", typ, nodeID, err)
	}
}

func refuse(frameID, taskID string, e *Error) wire.DelegateAckData {
	return wire.DelegateAckData{RefID: frameID, TaskID: taskID, Code: e.Code, Error: e.Message}
}

// depthOf counts the ancestors of t (0 for a top-level task).
func (o *Orch) depthOf(ctx context.Context, t contracts.Task) (int, error) {
	depth := 0
	for cur := t; cur.ParentTaskID != ""; depth++ {
		if depth > MaxDelegationDepth+2 {
			return depth, nil // corrupt chain; far beyond the limit anyway
		}
		p, err := o.st.GetTask(ctx, t.UserID, cur.ParentTaskID)
		if err != nil {
			return depth, err
		}
		cur = p
	}
	return depth, nil
}

func (o *Orch) delegate(ctx context.Context, userID, nodeID, frameID string, d wire.DelegateData) {
	taskID := d.TaskID
	deny := func(e *Error) { o.sendAck(ctx, nodeID, refuse(frameID, taskID, e)) }

	goal := strings.TrimSpace(d.Goal)
	if goal == "" || len([]rune(goal)) > MaxGoalChars {
		deny(errf(http.StatusBadRequest, "invalid_goal", "goal must be 1-8000 characters"))
		return
	}
	target := strings.TrimSpace(d.Target)
	if target == "" {
		target = autoNodeID
	}
	if len(target) > maxNodeIDChars || len(d.ProjectSlug) > 128 {
		deny(errf(http.StatusBadRequest, "invalid_request", "target or project_slug is too long"))
		return
	}

	// The parent must be this user's task AND run on the calling node.
	parent, err := o.st.GetTask(ctx, userID, taskID)
	if err != nil || parent.NodeID != nodeID {
		deny(errf(http.StatusNotFound, "task_not_found", "no such task on this server"))
		return
	}
	if contracts.TaskTerminal(parent.Status) {
		deny(errf(http.StatusConflict, "task_finished", "the parent task already finished"))
		return
	}
	depth, err := o.depthOf(ctx, parent)
	if err != nil {
		deny(errf(http.StatusInternalServerError, "internal", "could not check delegation depth"))
		return
	}
	if depth+1 > MaxDelegationDepth {
		deny(errf(http.StatusConflict, "delegation_depth", "delegation depth limit (3) reached"))
		return
	}

	// Child limit check and creation are one critical section.
	o.delegateMu.Lock()
	child, perr := o.createChild(ctx, userID, parent, goal, target, d.ProjectSlug)
	o.delegateMu.Unlock()
	if perr != nil {
		deny(perr)
		return
	}

	// Ack first so the node knows the child id before any result can follow.
	o.sendAck(ctx, nodeID, wire.DelegateAckData{RefID: frameID, TaskID: parent.ID, ChildTaskID: child.ID, NodeID: child.NodeID, OK: true})
	o.link.Emit(ctx, userID, child.ThreadID, wire.KindTaskUpdate, wire.TaskOf(child))
	if _, err := o.Launch(ctx, child); err != nil {
		log.Printf("orch: launch child %s on %s: %v", child.ID, child.NodeID, err)
	}
}

// createChild validates the request and inserts the child task (queued).
func (o *Orch) createChild(ctx context.Context, userID string, parent contracts.Task, goal, target, slug string) (contracts.Task, *Error) {
	kids, err := o.st.ListChildTasks(ctx, userID, parent.ID)
	if err != nil {
		return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not load child tasks")
	}
	active := 0
	for _, k := range kids {
		if !contracts.TaskTerminal(k.Status) {
			active++
		}
	}
	if active >= MaxActiveChildren {
		return contracts.Task{}, errf(http.StatusConflict, "too_many_children", "at most 8 delegated tasks may run at once")
	}

	var proj *contracts.Project
	if slug != "" {
		p, err := o.st.GetProjectBySlug(ctx, userID, slug)
		if errors.Is(err, contracts.ErrNotFound) {
			return contracts.Task{}, errf(http.StatusNotFound, "project_not_found", "no such project")
		}
		if err != nil {
			return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not load project")
		}
		proj = &p
		// Delegation never moves a project.
		if p.NodeID == "" {
			return contracts.Task{}, errf(http.StatusConflict, "project_unpinned", "the project is not on any server yet")
		}
		if target != autoNodeID && target != p.NodeID {
			return contracts.Task{}, errf(http.StatusConflict, "project_conflict", "the project lives on another server")
		}
		target = p.NodeID
	}

	in := ResolveIn{UserID: userID, PreferSecretID: parent.ModelSecretID}
	var res Resolved
	if target == autoNodeID {
		res, err = o.autoPick(ctx, in)
	} else {
		res, err = o.useNode(ctx, in, target)
	}
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return contracts.Task{}, e
		}
		return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not choose a server")
	}

	model := parent.Model
	if res.Secret.ID != parent.ModelSecretID {
		if model = DefaultModel(res.Secret); model == "" {
			return contracts.Task{}, errf(http.StatusBadRequest, "model_required", "the chosen server's model key has no default model")
		}
	}

	projectID := ""
	if proj != nil {
		// The child would hold the project lock; never queue behind the parent
		// (it may be waiting for this very child) or behind other work.
		if _, busy, err := o.st.ActiveProjectTask(ctx, userID, proj.ID); err != nil {
			return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not check the project lock")
		} else if busy {
			return contracts.Task{}, errf(http.StatusConflict, "project_busy", "another task is running in that project")
		}
		if q, err := o.st.ListProjectTasks(ctx, userID, proj.ID, contracts.TaskQueued); err != nil {
			return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not check the project queue")
		} else if len(q) > 0 {
			return contracts.Task{}, errf(http.StatusConflict, "project_busy", "other tasks are queued in that project")
		}
		projectID = proj.ID
	}

	child, err := o.st.CreateTask(ctx, contracts.Task{
		UserID: userID, ID: newTaskID(), ThreadID: parent.ThreadID, NodeID: res.Node.ID,
		Title: TaskTitle(goal), Status: contracts.TaskQueued, Mode: parent.Mode, Model: model,
		ProjectID: projectID, ParentTaskID: parent.ID, ModelSecretID: res.Secret.ID, Prompt: goal,
	})
	if err != nil {
		return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not create the child task")
	}
	return child, nil
}

// ---- results ----

// childFinished reports a finished child to its parent's node, giving the
// node's task_summary a moment to arrive first.
func (o *Orch) childFinished(t contracts.Task) {
	if t.Summary == "" && o.SummaryGrace > 0 {
		select {
		case <-time.After(o.SummaryGrace):
		case <-o.ctx.Done():
			return
		}
	}
	ctx, cancel := context.WithTimeout(o.ctx, 5*time.Second)
	defer cancel()
	o.sendChildResult(ctx, t.UserID, t.ID, false)
}

// sendChildResult sends delegate_result once per child.
func (o *Orch) sendChildResult(ctx context.Context, userID, childID string, _ bool) {
	child, err := o.st.GetTask(ctx, userID, childID)
	if err != nil || child.ParentTaskID == "" || !contracts.TaskTerminal(child.Status) {
		return
	}
	o.mu.Lock()
	if o.resultSent[child.ID] {
		o.mu.Unlock()
		return
	}
	if len(o.resultSent) >= maxResultSentEntries {
		o.resultSent = map[string]bool{}
	}
	o.resultSent[child.ID] = true
	o.mu.Unlock()

	parent, err := o.st.GetTask(ctx, userID, child.ParentTaskID)
	if err != nil || contracts.TaskTerminal(parent.Status) {
		return // nobody is waiting any more
	}
	summary := child.Summary
	if summary == "" {
		summary = child.Error
	}
	if summary == "" {
		summary = "The delegated task " + child.Status + " without a summary."
	}
	err = o.link.Send(ctx, parent.NodeID, wire.FrameDelegateResult, wire.DelegateResultData{
		TaskID: parent.ID, ChildTaskID: child.ID, Status: child.Status, Summary: clip(summary, MaxSummaryChars),
	})
	if err != nil {
		log.Printf("orch: delegate_result to %s: %v", parent.NodeID, err)
	}
}

// stopChildren cancels the unfinished children of a parent that was stopped or
// failed (a parent that finished normally leaves background work running).
func (o *Orch) stopChildren(ctx context.Context, parent contracts.Task) {
	if parent.Status != contracts.TaskStopped && parent.Status != contracts.TaskFailed {
		return
	}
	kids, err := o.st.ListChildTasks(ctx, parent.UserID, parent.ID)
	if err != nil {
		return
	}
	for _, k := range kids {
		if contracts.TaskTerminal(k.Status) {
			continue
		}
		if k.Status == contracts.TaskQueued && k.ProjectID != "" {
			_, _ = o.StopQueued(ctx, k.UserID, k)
			continue
		}
		_ = o.link.Send(ctx, k.NodeID, wire.FrameStop, wire.StopData{TaskID: k.ID})
	}
}

func newTaskID() string { return randomHex(16) }
