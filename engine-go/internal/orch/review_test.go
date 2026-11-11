package orch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

func projectEnv(e *env) (contracts.Node, contracts.Project, contracts.Thread) {
	n := e.node("a", nodeOpt{})
	p := e.project("P", "p", n.ID)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t", ProjectID: p.ID})
	return n, p, th
}

// A cancelled caller context (client disconnect) must neither strand the claim
// nor leave the task queued: the dispatch is detached from it.
func TestReview_LaunchSurvivesCancelledContext(t *testing.T) {
	e := newEnv(t)
	n, p, th := projectEnv(e)
	tk := e.chatIn(th, n, p.ID, "go")
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	got, err := e.o.Launch(ctx, tk)
	if err != nil || got.Status != contracts.TaskRunning {
		t.Fatalf("launch with a dead ctx = %+v %v, want running", got, err)
	}
	if len(e.link.of(n.ID, wire.FrameRun)) != 1 {
		t.Fatal("run frame not sent")
	}

	// When the dispatch itself fails, the claimed task ends failed, not running.
	n2 := e.node("b", nodeOpt{offline: true})
	p2 := e.project("R", "r", n2.ID)
	th2, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{ProjectID: p2.ID})
	t2 := e.chatIn(th2, n2, p2.ID, "go")
	if _, err := e.o.Launch(ctx, t2); !errors.Is(err, linkhub.ErrOffline) {
		t.Fatalf("err = %v", err)
	}
	if cur := e.task(t2.ID); cur.Status != contracts.TaskFailed {
		t.Fatalf("task = %s, want failed (lock must be released)", cur.Status)
	}
}

// A run whose ack times out and that never reports is failed, releasing the lock.
func TestReview_AckTimeoutWithoutReportFailsTask(t *testing.T) {
	e := newEnv(t)
	e.o.ackRecheckDelay = 20 * time.Millisecond
	n, p, th := projectEnv(e)
	t1 := e.chatIn(th, n, p.ID, "one")
	t2 := e.chatIn(th, n, p.ID, "two")
	e.o.Launch(e.ctx, t1)
	e.o.Launch(e.ctx, t2)
	e.link.mu.Lock()
	done := e.link.dones[0]
	e.link.mu.Unlock()
	done(linkhub.Ack{}, linkhub.ErrTimeout)

	eventually(t, "silent task failed and the queue advanced", func() bool {
		return e.task(t1.ID).Status == contracts.TaskFailed && e.task(t2.ID).Status == contracts.TaskRunning
	})
	if len(e.link.of(n.ID, wire.FrameStop)) != 1 {
		t.Fatal("a stop frame should cancel a late start")
	}
}

// A run that did report progress after the ack timeout is left alone.
func TestReview_AckTimeoutKeepsReportingTask(t *testing.T) {
	e := newEnv(t)
	e.o.ackRecheckDelay = 20 * time.Millisecond
	n, p, th := projectEnv(e)
	t1 := e.chatIn(th, n, p.ID, "one")
	e.o.Launch(e.ctx, t1)
	steps := 3
	if _, err := e.st.UpdateTask(e.ctx, e.user, t1.ID, contracts.TaskPatch{StepsDone: &steps}); err != nil {
		t.Fatal(err)
	}
	e.link.mu.Lock()
	done := e.link.dones[0]
	e.link.mu.Unlock()
	done(linkhub.Ack{}, linkhub.ErrTimeout)
	time.Sleep(150 * time.Millisecond)
	e.o.Wait()
	if cur := e.task(t1.ID); cur.Status != contracts.TaskRunning {
		t.Fatalf("progressing task = %s", cur.Status)
	}
}

// StopQueued on a stale view (pump claimed the task meanwhile) must stop it on
// its server instead of marking it stopped while it still runs.
func TestReview_StopQueuedRacingPump(t *testing.T) {
	e := newEnv(t)
	n, p, th := projectEnv(e)
	t1 := e.chatIn(th, n, p.ID, "one")
	stale := e.task(t1.ID) // looks queued
	if _, ok, err := e.st.ClaimNextProjectTask(e.ctx, e.user, p.ID); !ok || err != nil {
		t.Fatal("claim", ok, err)
	}
	got, err := e.o.StopQueued(e.ctx, e.user, stale)
	if err != nil || got.Status != contracts.TaskRunning {
		t.Fatalf("StopQueued = %+v %v, want the still-running task", got, err)
	}
	if cur := e.task(t1.ID); cur.Status != contracts.TaskRunning {
		t.Fatalf("task = %s, must not be marked stopped while running", cur.Status)
	}
	if len(e.link.of(n.ID, wire.FrameStop)) != 1 {
		t.Fatal("no stop frame sent to the node")
	}
	// A task that already finished is still an error for the caller.
	e.finish(t1.ID, contracts.TaskDone)
	if _, err := e.o.StopQueued(e.ctx, e.user, stale); err == nil {
		t.Fatal("stopping a finished task must fail")
	}
}

// More queued tasks than one pump pass handles are all processed.
func TestReview_PumpContinuesPast64(t *testing.T) {
	e := newEnv(t)
	n, p, th := projectEnv(e)
	e.link.setOnline(n.ID, false)
	var ids []string
	for i := 0; i < maxPumpIterations+6; i++ {
		ids = append(ids, e.chatIn(th, n, p.ID, fmt.Sprintf("task %d", i)).ID)
	}
	e.o.Launch(e.ctx, e.task(ids[0]))
	eventually(t, "every queued task processed", func() bool {
		e.o.Wait()
		q, _ := e.st.ListProjectTasks(e.ctx, e.user, p.ID, contracts.TaskQueued)
		return len(q) == 0
	})
	for _, id := range ids {
		if s := e.task(id).Status; s != contracts.TaskFailed {
			t.Fatalf("task %s = %s", id, s)
		}
	}
}

// A delegate_result whose send fails (parent node offline) is retried, not lost.
func TestReview_DelegateResultRetriedAfterFailedSend(t *testing.T) {
	e := newEnv(t)
	e.o.resultRetry = make([]time.Duration, 20)
	for i := range e.o.resultRetry {
		e.o.resultRetry[i] = 20 * time.Millisecond
	}
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	parent := e.running(a, "")
	child := newChild(t, e, a, parent, b)
	e.link.setOnline(a.ID, false)
	e.finish(child.ID, contracts.TaskDone)
	time.Sleep(120 * time.Millisecond)
	if len(resultsFor(e, a)) != 0 {
		t.Fatal("offline parent node cannot have received it")
	}
	e.link.setOnline(a.ID, true)
	eventually(t, "result delivered after reconnect", func() bool { return len(resultsFor(e, a)) == 1 })
	e.o.TaskFinished(e.ctx, e.user, e.task(child.ID))
	e.o.Wait()
	if len(resultsFor(e, a)) != 1 {
		t.Fatalf("%d results, want exactly one", len(resultsFor(e, a)))
	}
}

// Eviction at the size limit drops only the oldest delivered entries, so a recent
// child can never be reported twice.
func TestReview_ResultSentEvictsOldestOnly(t *testing.T) {
	e := newEnv(t)
	o := e.o
	for i := 0; i < maxResultSentEntries; i++ {
		id := fmt.Sprintf("c%d", i)
		if !o.claimResult(id) {
			t.Fatalf("claim %s", id)
		}
		o.finishResult(id, true)
	}
	if !o.claimResult("fresh") {
		t.Fatal("claim fresh")
	}
	if o.claimResult(fmt.Sprintf("c%d", maxResultSentEntries-1)) {
		t.Fatal("a recent child was forgotten: duplicate delegate_result possible")
	}
	if o.claimResult("fresh") {
		t.Fatal("in-flight entry must keep deduplicating")
	}
	if !o.claimResult("c0") {
		t.Fatal("the oldest entry should have been evicted")
	}
	// A failed attempt can be retried.
	o.finishResult("fresh", false)
	if !o.claimResult("fresh") {
		t.Fatal("failed attempt must be retryable")
	}
}

// The 8-children limit counts every active child, even past 500 total.
func TestReview_ChildLimitPast500Children(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	for i := 0; i < 505; i++ {
		_, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: a.ID,
			Status: contracts.TaskDone, ParentTaskID: parent.ID, Prompt: "old"})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < MaxActiveChildren; i++ {
		if _, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: a.ID,
			Status: contracts.TaskRunning, ParentTaskID: parent.ID, Prompt: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "one too many", Target: a.ID}), "too_many_children")
}

// Stopping a parent reaches children beyond the first 500 too.
func TestReview_StopParentReachesNewestChildren(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	for i := 0; i < 501; i++ {
		_, _ = e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: a.ID,
			Status: contracts.TaskDone, ParentTaskID: parent.ID})
	}
	live, _ := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: a.ID,
		Status: contracts.TaskRunning, ParentTaskID: parent.ID})
	e.finish(parent.ID, contracts.TaskStopped)
	e.o.Wait()
	found := false
	for _, raw := range e.link.of(a.ID, wire.FrameStop) {
		var s wire.StopData
		_ = json.Unmarshal(raw, &s)
		found = found || s.TaskID == live.ID
	}
	if !found {
		t.Fatal("the 502nd child was not stopped")
	}
}

// Indexing that finishes after its thread was deleted must not resurrect memory.
func TestReview_IndexAfterThreadDeletedLeavesNothing(t *testing.T) {
	e := newEnv(t)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "gone"})
	if err := e.st.DeleteThread(e.ctx, e.user, th.ID); err != nil {
		t.Fatal(err)
	}
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "late", ThreadID: th.ID, Role: "user", Content: "resurrected quokka secret"})
	e.o.IndexSummary(e.ctx, e.user, contracts.Task{ID: "tl", ThreadID: th.ID}, "resurrected quokka summary")
	if hits, _ := e.st.HybridSearch(e.ctx, e.user, "quokka", nil, 5); len(hits) != 0 {
		t.Fatalf("memory of a deleted thread came back: %+v", hits)
	}
	// A live thread still indexes.
	live, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "live"})
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "ok", ThreadID: live.ID, Role: "user", Content: "kept quokka note"})
	if hits, _ := e.st.HybridSearch(e.ctx, e.user, "quokka", nil, 5); len(hits) != 1 {
		t.Fatalf("hits = %+v", hits)
	}
}

func TestPG_ReviewFixes(t *testing.T) {
	// Spot-check the orchestrator fixes that hit store code on Postgres too.
	t.Run("StopQueuedRacingPump", func(t *testing.T) {
		e := newPGEnv(t)
		n, p, th := projectEnv(e)
		t1 := e.chatIn(th, n, p.ID, "one")
		stale := e.task(t1.ID)
		if _, ok, err := e.st.ClaimNextProjectTask(e.ctx, e.user, p.ID); !ok || err != nil {
			t.Fatal("claim", ok, err)
		}
		if got, err := e.o.StopQueued(e.ctx, e.user, stale); err != nil || got.Status != contracts.TaskRunning {
			t.Fatalf("StopQueued = %+v %v", got, err)
		}
	})
	t.Run("ChildLimitPast500", func(t *testing.T) {
		e := newPGEnv(t)
		a := e.node("a", nodeOpt{})
		parent := e.running(a, "")
		for i := 0; i < 501; i++ {
			_, _ = e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: a.ID,
				Status: contracts.TaskDone, ParentTaskID: parent.ID})
		}
		for i := 0; i < MaxActiveChildren; i++ {
			_, _ = e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: a.ID,
				Status: contracts.TaskRunning, ParentTaskID: parent.ID})
		}
		wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "extra", Target: a.ID}), "too_many_children")
	})
	t.Run("IndexAfterThreadDeleted", func(t *testing.T) {
		e := newPGEnv(t)
		th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "gone"})
		if err := e.st.DeleteThread(e.ctx, e.user, th.ID); err != nil {
			t.Fatal(err)
		}
		e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "late", ThreadID: th.ID, Role: "user", Content: "resurrected quokka secret"})
		if hits, _ := e.st.HybridSearch(e.ctx, e.user, "quokka", nil, 5); len(hits) != 0 {
			t.Fatalf("memory of a deleted thread came back: %+v", hits)
		}
	})
}

// A retried delegate frame (same request_id) gets the original child back.
func TestReview_DelegateRequestIDIsIdempotent(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	send := func(frame, reqID, goal string) reply {
		beforeAck := len(e.link.of(a.ID, wire.FrameDelegateAck))
		raw, _ := json.Marshal(wire.DelegateData{TaskID: parent.ID, Goal: goal, Target: a.ID, RequestID: reqID})
		e.o.Delegate(e.ctx, e.user, a.ID, frame, raw)
		e.o.Wait()
		acks := e.link.of(a.ID, wire.FrameDelegateAck)
		if len(acks) != beforeAck+1 {
			t.Fatalf("frame %s: %d new acks", frame, len(acks)-beforeAck)
		}
		var r reply
		_ = json.Unmarshal(acks[len(acks)-1], &r.ack)
		r.ok = r.ack.OK
		return r
	}
	first := send("f1", "req-1", "do the thing")
	retry := send("f2", "req-1", "do the thing")
	if !first.ok || !retry.ok || retry.ack.ChildTaskID != first.ack.ChildTaskID || retry.ack.RefID != "f2" {
		t.Fatalf("first=%+v retry=%+v, want the same child", first.ack, retry.ack)
	}
	if kids, _ := e.st.ListChildTasks(e.ctx, e.user, parent.ID); len(kids) != 1 {
		t.Fatalf("%d children after a retry, want 1", len(kids))
	}
	if n := len(e.link.of(a.ID, wire.FrameRun)); n != 1 {
		t.Fatalf("%d run frames, want 1 (the retry must not start another child)", n)
	}
	// A different key (or none) is a new delegation.
	if other := send("f3", "req-2", "do the thing"); other.ack.ChildTaskID == first.ack.ChildTaskID {
		t.Fatal("different request_id reused the child")
	}
	if none := send("f4", "", "do the thing"); none.ack.ChildTaskID == first.ack.ChildTaskID {
		t.Fatal("no request_id must never dedupe")
	}
	// Keys expire.
	e.o.delegateMu.Lock()
	k := acceptKey(e.user, a.ID, parent.ID, "req-1")
	e.o.accepted[k] = acceptedDelegation{childID: first.ack.ChildTaskID, at: time.Now().Add(-2 * acceptedTTL)}
	e.o.delegateMu.Unlock()
	if again := send("f5", "req-1", "do the thing"); again.ack.ChildTaskID == first.ack.ChildTaskID {
		t.Fatal("an expired key was honoured")
	}
	// Over-long keys are refused.
	raw, _ := json.Marshal(wire.DelegateData{TaskID: parent.ID, Goal: "x", Target: a.ID, RequestID: string(make([]byte, 200))})
	before := len(e.link.of(a.ID, wire.FrameAck))
	e.o.Delegate(e.ctx, e.user, a.ID, "f6", raw)
	e.o.Wait()
	if len(e.link.of(a.ID, wire.FrameAck)) != before+1 {
		t.Fatal("over-long request_id was not refused")
	}
}
