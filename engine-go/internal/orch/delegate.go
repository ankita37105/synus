package orch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	if len(target) > maxNodeIDChars || len(d.ProjectSlug) > 128 || len(d.RequestID) > 128 {
		deny(errf(http.StatusBadRequest, "invalid_request", "target, project_slug or request_id is too long"))
		return
	}

	// The parent must be this user's task AND run on the calling node.
	parent, err := o.st.GetTask(ctx, userID, taskID)
	if err != nil || parent.NodeID != nodeID {
		deny(errf(http.StatusNotFound, "task_not_found", "no such task on this server"))
		return
	}
	// A retry of a delegation that was already accepted gets the original child
	// back, whatever has happened to the parent since.
	akey := acceptKey(userID, nodeID, taskID, d.RequestID)
	o.delegateMu.Lock()
	prev, dup := o.acceptedChild(ctx, userID, akey)
	o.delegateMu.Unlock()
	if dup {
		o.ackAccepted(ctx, nodeID, frameID, parent.ID, prev)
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
		deny(errf(http.StatusConflict, "delegation_depth", fmt.Sprintf("delegation depth limit (%d) reached", MaxDelegationDepth)))
		return
	}

	// Child limit check, creation and the idempotency record are one critical section.
	o.delegateMu.Lock()
	if prev, ok := o.acceptedChild(ctx, userID, akey); ok {
		o.delegateMu.Unlock()
		o.ackAccepted(ctx, nodeID, frameID, parent.ID, prev)
		return
	}
	child, perr := o.createChild(ctx, userID, parent, goal, target, d.ProjectSlug)
	if perr == nil {
		o.rememberAccepted(akey, child.ID)
	}
	o.delegateMu.Unlock()
	if perr != nil {
		deny(perr)
		return
	}

	// Ack first so the node knows the child id before any result can follow.
	o.sendAck(ctx, nodeID, wire.DelegateAckData{RefID: frameID, TaskID: parent.ID, ChildTaskID: child.ID, NodeID: child.NodeID, OK: true})
	o.link.Emit(ctx, userID, child.ThreadID, wire.KindTaskUpdate, wire.TaskOf(child))
	if _, err := o.launchHelper(ctx, child); err != nil {
		log.Printf("orch: launch child %s on %s: %v", child.ID, child.NodeID, err)
	}
}

// createChild validates the request and inserts the child task (queued).
func (o *Orch) createChild(ctx context.Context, userID string, parent contracts.Task, goal, target, slug string) (contracts.Task, *Error) {
	// Dedicated query: ListChildTasks is capped, which would undercount a parent
	// with hundreds of children.
	kids, err := o.st.ListActiveChildTasks(ctx, userID, parent.ID)
	if err != nil {
		return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not load child tasks")
	}
	if len(kids) >= MaxActiveChildren {
		return contracts.Task{}, errf(http.StatusConflict, "too_many_children", fmt.Sprintf("at most %d delegated tasks may run at once", MaxActiveChildren))
	}

	// "tag:web" picks the best ready server with that tag (resolved below).
	tagTarget := ""
	if strings.HasPrefix(target, "tag:") {
		tagTarget, target = strings.TrimPrefix(target, "tag:"), autoNodeID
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

	// G43: a server may refuse tasks handed over by the user's other servers. Handing work to the
	// parent's own server is not lateral movement and always works.
	refuses := func(n contracts.Node) bool { return n.ID != parent.NodeID && n.InstallOpts.NoDelegations }
	if tagTarget != "" {
		if proj != nil {
			if f := o.Fleet(); f == nil || !f.nodeHasTag(ctx, userID, target, tagTarget) {
				return contracts.Task{}, errf(http.StatusConflict, "project_conflict", "the project lives on a server without the tag "+tagTarget)
			}
		} else {
			id, perr := o.PickByTag(ctx, userID, tagTarget, refuses)
			if perr != nil {
				return contracts.Task{}, perr
			}
			target = id
		}
	}
	in := ResolveIn{UserID: userID, PreferSecretID: parent.ModelSecretID, Skip: refuses}
	var res Resolved
	if target == autoNodeID {
		res, err = o.autoPick(ctx, in)
	} else {
		res, err = o.useNode(ctx, in, target)
	}
	if err == nil && refuses(res.Node) {
		return contracts.Task{}, errf(http.StatusForbidden, "delegation_refused", "that server does not accept tasks handed over by your other servers (turn on \"accept delegations\" for it)")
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
		// The child takes one of the project's max_parallel slots and must start
		// now: never queue behind the parent (it may be waiting for this very
		// child), behind work in the same thread (one at a time per thread), or
		// behind a full project.
		if perr := o.projectHasRoom(ctx, userID, *proj, parent.ThreadID); perr != nil {
			return contracts.Task{}, perr
		}
		projectID = proj.ID
	}

	child, err := o.st.CreateTask(ctx, contracts.Task{
		UserID: userID, ID: newTaskID(), ThreadID: parent.ThreadID, NodeID: res.Node.ID,
		Title: TaskTitle(goal), Status: contracts.TaskQueued, Mode: parent.Mode, Model: model,
		ProjectID: projectID, ParentTaskID: parent.ID, ModelSecretID: res.Secret.ID, Prompt: goal,
		// The child works for the same bot; Hop is the bot-to-bot count (Phase 3),
		// unchanged by a same-bot delegation.
		BotID: parent.BotID, Origin: contracts.OriginDelegate, Hop: parent.Hop,
	})
	if err != nil {
		return contracts.Task{}, errf(http.StatusInternalServerError, "internal", "could not create the child task")
	}
	return child, nil
}

// projectParallel is the number of tasks that may run at once in p
// (autonomy-contract 6.2: default 4, 1..32).
func projectParallel(p contracts.Project) int {
	return contracts.ClampProjectMaxParallel(p.MaxParallel)
}

// projectHasRoom says whether a delegated child (in threadID) could start in p
// right now: a free max_parallel slot and nothing active or queued in the same
// thread. It answers project_busy otherwise.
func (o *Orch) projectHasRoom(ctx context.Context, userID string, p contracts.Project, threadID string) *Error {
	taken := 0
	for _, st := range []string{contracts.TaskRunning, contracts.TaskWaiting, contracts.TaskQueued} {
		ts, err := o.st.ListProjectTasks(ctx, userID, p.ID, st)
		if err != nil {
			return errf(http.StatusInternalServerError, "internal", "could not check the project lock")
		}
		for _, t := range ts {
			if t.ThreadID == threadID {
				if st == contracts.TaskQueued {
					return errf(http.StatusConflict, "project_busy", "other tasks are queued in that project")
				}
				return errf(http.StatusConflict, "project_busy", "another task of this chat is running in that project")
			}
		}
		taken += len(ts)
	}
	if limit := projectParallel(p); taken >= limit {
		return errf(http.StatusConflict, "project_busy", fmt.Sprintf("that project already runs %d tasks at once (its limit)", limit))
	}
	return nil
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
	if o.retryHelper(t) {
		return // a provider failure: the helper runs again after a backoff
	}
	o.deliverChildResult(t.UserID, t.ID)
}

// deliverChildResult sends the child's delegate_result, retrying with the
// configured waits while the parent's node cannot be reached.
func (o *Orch) deliverChildResult(userID, childID string) {
	for i := 0; ; i++ {
		ctx, cancel := context.WithTimeout(o.ctx, 5*time.Second)
		retry := o.sendChildResult(ctx, userID, childID, false)
		cancel()
		if !retry || i >= len(o.resultRetry) {
			return
		}
		select {
		case <-time.After(o.resultRetry[i]):
		case <-o.ctx.Done():
			return
		}
	}
}

// claimResult marks the child's result as being sent. It is false when the
// result was delivered already or another goroutine is delivering it right now.
func (o *Orch) claimResult(childID string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.resultSent[childID]; ok {
		return false
	}
	// Make room by forgetting the OLDEST delivered entries only; in-flight ones
	// and recent ones keep deduplicating.
	for len(o.resultSent) >= maxResultSentEntries && len(o.resultFIFO) > 0 {
		old := o.resultFIFO[0]
		o.resultFIFO = o.resultFIFO[1:]
		if o.resultSent[old] == resultDone {
			delete(o.resultSent, old)
		}
	}
	o.resultSent[childID] = resultInflight
	o.resultFIFO = append(o.resultFIFO, childID)
	return true
}

// finishResult records the outcome of an attempt: delivered (or not needed any
// more) is final; a failure forgets the claim so a retry can send again.
func (o *Orch) finishResult(childID string, delivered bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if delivered {
		o.resultSent[childID] = resultDone
	} else {
		delete(o.resultSent, childID)
	}
}

// sendChildResult tries to send delegate_result once per child. It returns true
// when the attempt failed (or is in flight elsewhere) and should be retried.
func (o *Orch) sendChildResult(ctx context.Context, userID, childID string, _ bool) (retry bool) {
	child, err := o.st.GetTask(ctx, userID, childID)
	if errors.Is(err, contracts.ErrNotFound) {
		return false
	}
	if err != nil {
		return true
	}
	if child.ParentTaskID == "" || !contracts.TaskTerminal(child.Status) {
		return false
	}
	if !o.claimResult(child.ID) {
		o.mu.Lock()
		inflight := o.resultSent[child.ID] == resultInflight
		o.mu.Unlock()
		return inflight // delivered already, or the other sender decides
	}
	delivered := false
	defer func() { o.finishResult(child.ID, delivered) }()

	parent, err := o.st.GetTask(ctx, userID, child.ParentTaskID)
	if err != nil {
		delivered = errors.Is(err, contracts.ErrNotFound) // parent gone: nobody waits
		return !delivered
	}
	if parent.NodeID == cloudNodeID {
		delivered = true // a cloud chat reads its lanes through the fleet tools, not a node frame
		return false
	}
	if contracts.TaskTerminal(parent.Status) {
		delivered = true // nobody is waiting any more
		return false
	}
	summary := child.Summary
	if summary == "" {
		summary = child.Error
	}
	if summary == "" {
		summary = "The delegated task " + child.Status + " without a summary."
	}
	err = o.link.Send(ctx, parent.NodeID, wire.FrameDelegateResult, wire.DelegateResultData{
		TaskID: parent.ID, ChildTaskID: o.retryInfo(child.ID).orig, Status: child.Status, Summary: clip(summary, MaxSummaryChars),
	})
	if err != nil {
		log.Printf("orch: delegate_result to %s: %v", parent.NodeID, err)
		return true
	}
	delivered = true
	return false
}

// stopChildren cancels the unfinished children of a parent that was stopped or
// failed (a parent that finished normally leaves background work running).
func (o *Orch) stopChildren(ctx context.Context, parent contracts.Task) {
	if parent.Status != contracts.TaskStopped && parent.Status != contracts.TaskFailed {
		return
	}
	kids, err := o.st.ListActiveChildTasks(ctx, parent.UserID, parent.ID)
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

// ---- idempotent delegation (request_id) ----

const (
	acceptedTTL = 15 * time.Minute
	maxAccepted = 10000
)

type acceptedDelegation struct {
	childID string
	at      time.Time
}

// acceptKey scopes a request_id to the user, calling node and parent task, so
// one node can never collide with (or probe) another's keys. "" = no key.
func acceptKey(userID, nodeID, taskID, requestID string) string {
	if requestID == "" {
		return ""
	}
	return userID + "\x00" + nodeID + "\x00" + taskID + "\x00" + requestID
}

// acceptedChild returns the child created for key within acceptedTTL (caller
// holds delegateMu). A child that no longer exists is forgotten.
func (o *Orch) acceptedChild(ctx context.Context, userID, key string) (contracts.Task, bool) {
	if key == "" {
		return contracts.Task{}, false
	}
	a, ok := o.accepted[key]
	if !ok {
		return contracts.Task{}, false
	}
	if time.Since(a.at) > acceptedTTL {
		delete(o.accepted, key)
		return contracts.Task{}, false
	}
	child, err := o.st.GetTask(ctx, userID, a.childID)
	if err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			delete(o.accepted, key)
		}
		return contracts.Task{}, false
	}
	return child, true
}

// rememberAccepted records an accepted delegation (caller holds delegateMu).
func (o *Orch) rememberAccepted(key, childID string) {
	if key == "" {
		return
	}
	if len(o.accepted) >= maxAccepted {
		for k, a := range o.accepted {
			if time.Since(a.at) > acceptedTTL {
				delete(o.accepted, k)
			}
		}
		if len(o.accepted) >= maxAccepted {
			return // full of live keys: skip dedupe for this one rather than grow
		}
	}
	o.accepted[key] = acceptedDelegation{childID: childID, at: time.Now()}
}

// ackAccepted answers a repeated delegate frame with the original child.
func (o *Orch) ackAccepted(ctx context.Context, nodeID, frameID, parentID string, child contracts.Task) {
	o.sendAck(ctx, nodeID, wire.DelegateAckData{RefID: frameID, TaskID: parentID, ChildTaskID: child.ID, NodeID: child.NodeID, OK: true})
}

// SetAcceptDelegations turns the per-node "accept delegations" setting (G43) on or off. Off makes
// the server refuse tasks handed over by the user's other servers; default is on. It is kept in
// the node's option set, so it survives restarts like the other install options.
func (o *Orch) SetAcceptDelegations(ctx context.Context, userID, nodeID string, accept bool) (contracts.Node, error) {
	return o.UpdateInstallOpts(ctx, userID, nodeID, func(opts *contracts.InstallOpts) { opts.NoDelegations = !accept }, contracts.NodePatch{})
}

// AcceptsDelegations reports the node's setting (true = accepts, the default).
func AcceptsDelegations(n contracts.Node) bool { return !n.InstallOpts.NoDelegations }
