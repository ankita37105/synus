package orch

// helpers.go: helpers (delegated child tasks) wait for a free slot instead of
// all starting at once, and a helper whose model call was refused by the
// provider (concurrency limit, 429, overload) is run again after a backoff
// instead of failing.
//
// Slots: at most HelperParallel helpers run at once per user; the rest
// stay queued (FIFO) and start as slots free. Retry: a helper that ends with a
// model/provider failure (ModelFailure) is started again as a new task, up to
// len(helperRetryDelays) times, honouring a Retry-After hint in the error.

import (
	"context"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// HelperParallel is how many helpers of one user run at once
// (SYNUS_HELPER_PARALLEL, default 6).
var HelperParallel = envLimit("SYNUS_HELPER_PARALLEL", 6, 1, 64)

// WaitingNote is shown on a helper that waits for a slot.
const WaitingNote = "Waiting for a free slot"

// helperRetryDelays are the waits before the 1st, 2nd... re-run of a helper
// that failed because of the model provider (a var so tests can shorten them).
var helperRetryDelays = []time.Duration{20 * time.Second, 45 * time.Second, 90 * time.Second, 3 * time.Minute}

const helperRetryMaxWait = 10 * time.Minute

type helperWaiter struct {
	taskID string
	ch     chan struct{}
}

type helperSlot struct {
	active map[string]bool
	wait   []*helperWaiter
}

// helperGate is a FIFO counting gate per key (user).
type helperGate struct {
	mu    sync.Mutex
	slots map[string]*helperSlot
	byID  map[string]string // task id -> key (active or waiting)
}

// acquire books a slot for taskID. ready is closed once the slot is held;
// queued says it had to wait.
func (g *helperGate) acquire(key, taskID string, limit int) (ready <-chan struct{}, queued bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.slots == nil {
		g.slots, g.byID = map[string]*helperSlot{}, map[string]string{}
	}
	s := g.slots[key]
	if s == nil {
		s = &helperSlot{active: map[string]bool{}}
		g.slots[key] = s
	}
	w := &helperWaiter{taskID: taskID, ch: make(chan struct{})}
	g.byID[taskID] = key
	if len(s.active) < limit && len(s.wait) == 0 {
		s.active[taskID] = true
		close(w.ch)
		return w.ch, false
	}
	s.wait = append(s.wait, w)
	return w.ch, true
}

// release frees taskID's slot (or its place in the queue) and grants the
// freed capacity to the oldest waiters.
func (g *helperGate) release(taskID string, limit int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key, ok := g.byID[taskID]
	if !ok {
		return
	}
	delete(g.byID, taskID)
	s := g.slots[key]
	if s == nil {
		return
	}
	delete(s.active, taskID)
	for i, w := range s.wait {
		if w.taskID == taskID {
			s.wait = append(s.wait[:i], s.wait[i+1:]...)
			break
		}
	}
	for len(s.wait) > 0 && len(s.active) < limit {
		w := s.wait[0]
		s.wait = s.wait[1:]
		s.active[w.taskID] = true
		close(w.ch)
	}
	if len(s.active) == 0 && len(s.wait) == 0 {
		delete(g.slots, key)
	}
}

// helperKey: the cap is per user (the store settles bot ids lazily, so the
// first helper of a user could land in a different bucket).
func helperKey(t contracts.Task) string { return t.UserID }

func (o *Orch) helperLimit() int {
	if HelperParallel < 1 {
		return 1
	}
	return HelperParallel
}

// launchHelper starts a freshly created helper task when a slot is free and
// otherwise leaves it queued (FIFO) until one is; it then returns at once.
func (o *Orch) launchHelper(ctx context.Context, child contracts.Task) (waiting bool, err error) {

	ready, queued := o.helpers.acquire(helperKey(child), child.ID, o.helperLimit())
	if !queued {
		_, err = o.Launch(ctx, child)
		return false, err
	}
	n := wire.TaskOf(child)
	n.Note = WaitingNote
	o.link.Emit(ctx, child.UserID, child.ThreadID, wire.KindTaskUpdate, n)
	// Not tracked by o.wg: it may wait for hours and Wait() must return; it ends with o.ctx.
	go func() {
		select {
		case <-ready:
		case <-o.ctx.Done():
			return
		}
		lctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), pumpTimeout)
		defer cancel()
		cur, gerr := o.st.GetTask(lctx, child.UserID, child.ID)
		if gerr != nil || contracts.TaskTerminal(cur.Status) {
			o.helpers.release(child.ID, o.helperLimit()) // stopped while it waited
			return
		}
		// A failed Launch fails the task, which releases the slot.
		if _, lerr := o.Launch(lctx, child); lerr != nil {
			log.Printf("orch: launch queued helper %s: %v", child.ID, lerr)
		}
	}()
	return true, nil
}

var retryAfterRE = regexp.MustCompile(`(?i)(?:retry[- ]after|try again in|retry in)[:=\s]*(\d+(?:\.\d+)?)\s*(ms|seconds|secs|sec|s|minutes|mins|min|m)?\b`)

// helperRetryWait is the wait before re-running a helper for the n-th time
// (0-based): the provider's Retry-After hint when the error carries a longer
// one, else the table.
func helperRetryWait(errMsg string, n int) time.Duration {
	if n >= len(helperRetryDelays) {
		n = len(helperRetryDelays) - 1
	}
	d := helperRetryDelays[n]
	if m := retryAfterRE.FindStringSubmatch(errMsg); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 {
			unit := time.Second
			switch strings.ToLower(m[2]) {
			case "ms":
				unit = time.Millisecond
			case "m", "min", "mins", "minutes":
				unit = time.Minute
			}
			if h := time.Duration(v * float64(unit)); h > d {
				d = h
			}
		}
	}
	if d > helperRetryMaxWait {
		d = helperRetryMaxWait
	}
	return d
}

// retryableHelper: the helper failed only because of the model provider.
func retryableHelper(t contracts.Task) bool {
	return t.Status == contracts.TaskFailed && ModelFailure(t.Error)
}

type helperRetry struct {
	orig string // the first helper's id (what the parent waits for)
	n    int    // re-runs done so far
}

func (o *Orch) retryInfo(taskID string) helperRetry {
	o.mu.Lock()
	defer o.mu.Unlock()
	if r, ok := o.retries[taskID]; ok {
		return r
	}
	return helperRetry{orig: taskID}
}

// retryHelper re-runs a failed helper of a node-side parent as a new task after
// a backoff. It returns false when the failure must be reported to the parent
// now (not retryable, retries used up, project helper).
func (o *Orch) retryHelper(failed contracts.Task) bool {
	if !retryableHelper(failed) || failed.ProjectID != "" || len(helperRetryDelays) == 0 {
		return false
	}
	info := o.retryInfo(failed.ID)
	if info.n >= len(helperRetryDelays) {
		return false
	}
	parent, err := o.st.GetTask(o.ctx, failed.UserID, failed.ParentTaskID)
	if err != nil || contracts.TaskTerminal(parent.Status) || parent.NodeID == cloudNodeID {
		return false
	}
	wait := helperRetryWait(failed.Error, info.n)
	// Not tracked by o.wg either (backoff of minutes).
	go func() {
		select {
		case <-time.After(wait):
		case <-o.ctx.Done():
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), 30*time.Second)
		defer cancel()
		if cur, err := o.st.GetTask(ctx, failed.UserID, failed.ParentTaskID); err != nil || contracts.TaskTerminal(cur.Status) {
			return // nobody waits any more
		}
		o.delegateMu.Lock()
		child, perr := o.createChild(ctx, failed.UserID, parent, failed.Prompt, failed.NodeID, "")
		if perr == nil {
			o.mu.Lock()
			if o.retries == nil {
				o.retries = map[string]helperRetry{}
			}
			o.retries[child.ID] = helperRetry{orig: info.orig, n: info.n + 1}
			o.mu.Unlock()
		}
		o.delegateMu.Unlock()
		if perr != nil {
			o.deliverChildResult(failed.UserID, failed.ID) // report the real failure
			return
		}
		o.link.Emit(ctx, child.UserID, child.ThreadID, wire.KindTaskUpdate, wire.TaskOf(child))
		if _, err := o.launchHelper(ctx, child); err != nil {
			log.Printf("orch: relaunch helper %s: %v", child.ID, err)
		}
	}()
	return true
}
