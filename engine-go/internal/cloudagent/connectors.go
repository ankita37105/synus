package cloudagent

import (
	"bytes"
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/tools"
	"github.com/synus/hub/internal/wire"
)

// connectorTools returns the user's connector tools minus any whose name
// collides with a built-in tool.
func (a *Agent) connectorTools(ctx context.Context, userID string) []connectortools.Tool {
	if a.cfg.ConnectorTools == nil {
		return nil
	}
	list, err := a.cfg.ConnectorTools(ctx, userID)
	if err != nil {
		log.Printf("cloudagent: connector tools: %v", err)
		return nil
	}
	out := make([]connectortools.Tool, 0, len(list))
	for _, t := range list {
		if !tools.Known(t.Name) {
			out = append(out, t)
		}
	}
	return out
}

// callConnector runs a connector tool; side-effect tools pass the user's
// permission rules and, unless an "auto" rule covers them, an approval.
func (a *Agent) callConnector(ctx context.Context, r *run, ct connectortools.Tool, tc llm.ToolCall) (string, *files.File, error) {
	args := []byte(tc.Arguments)
	if len(bytes.TrimSpace(args)) == 0 {
		args = []byte(`{}`)
	}
	if a.cfg.ConnectorGate != nil {
		canon, err := connectortools.CanonicalArgs(args)
		if err != nil {
			return "", nil, errors.New(redact(err.Error()))
		}
		args = canon
		ask, summary, err := a.cfg.ConnectorGate(ctx, r.in.Task, ct, args)
		if err != nil {
			return "", nil, err
		}
		if ask {
			shown, err := a.approve(ctx, r, ct, args, summary)
			if err != nil {
				return "", nil, err
			}
			args = shown
		}
	} else if ct.SideEffect {
		var rules []contracts.Rule
		if rs, err := a.cfg.Store.GetRules(ctx, r.in.Task.UserID); err == nil {
			rules = rs
		} else {
			log.Printf("cloudagent: load rules: %v", err) // fall back to asking
		}
		switch connectortools.Decide(rules, ct.Name) {
		case connectortools.HandOff:
			return "", nil, errors.New("the user's permission rules say they do this themselves: do not do it, tell the user what needs doing and let them do it")
		case connectortools.Ask:
			shown, err := a.approve(ctx, r, ct, args, "")
			if err != nil {
				return "", nil, err
			}
			args = shown // run exactly what the user saw
		}
	}
	cctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	out, err := ct.Run(cctx, r.in.Task.UserID, r.in.Task.ID, args)
	if err != nil {
		return "", nil, errors.New(redact(err.Error()))
	}
	return out, nil, nil
}

type pending struct {
	userID, taskID string
	ch             chan string // "approve" | "deny", buffered
}

// Respond delivers the user's decision for an approval raised by a cloud run.
// It reports whether approvalID was a pending approval of that user's task.
func (a *Agent) Respond(userID, taskID, approvalID, decision string) bool {
	a.mu.Lock()
	p, ok := a.pend[approvalID]
	if ok && p.userID == userID && p.taskID == taskID {
		delete(a.pend, approvalID)
	} else {
		ok = false
	}
	a.mu.Unlock()
	if ok {
		p.ch <- decision
	}
	return ok
}

// approve asks the user and blocks until they decide, the wait expires (deny)
// or the run ends. The task is "waiting" meanwhile and the run clock is paused.
// It returns the canonical arguments that were shown, which are the ones the
// tool must run with.
func (a *Agent) approve(ctx context.Context, r *run, ct connectortools.Tool, args []byte, summaryOverride string) ([]byte, error) {
	t := r.in.Task
	summary, command, canon, err := connectortools.ApprovalPrompt(ctx, ct, t.UserID, args)
	if err != nil {
		return nil, errors.New("not done, nothing was approved: " + redact(err.Error()))
	}
	if summaryOverride != "" {
		summary = summaryOverride
	}
	apID := "cloud-" + randomHex(8)
	p := &pending{userID: t.UserID, taskID: t.ID, ch: make(chan string, 1)}
	a.mu.Lock()
	a.pend[apID] = p
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pend, apID)
		a.mu.Unlock()
	}()

	waiting := contracts.TaskWaiting
	a.patch(r, contracts.TaskPatch{Status: &waiting})
	r.clock.pause()
	a.emit(r, wire.KindApproval, map[string]any{
		"task_id":     t.ID,
		"approval_id": apID,
		"summary":     redact(summary),
		"command":     redact(command),
	})
	wait := a.cfg.ApprovalWait
	if wait <= 0 {
		wait = ApprovalWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var res error
	select {
	case d := <-p.ch:
		if d != "approve" {
			res = errors.New("approval denied by the user: do not retry this action")
		}
	case <-timer.C:
		res = errors.New("the user did not respond in time, so the action was not done")
	case <-ctx.Done():
		res = ctx.Err()
	}
	if ctx.Err() == nil {
		r.clock.resume()
		running := contracts.TaskRunning
		a.patch(r, contracts.TaskPatch{Status: &running})
	}
	if res != nil {
		return nil, res
	}
	return canon, nil
}

// clock is the run's pausable wall-clock limit.
type clock struct {
	mu     sync.Mutex
	timer  *time.Timer
	left   time.Duration
	since  time.Time
	paused bool
}

func newClock(d time.Duration, onExpire func()) *clock {
	c := &clock{left: d, since: time.Now()}
	c.timer = time.AfterFunc(d, onExpire)
	return c
}

func (c *clock) pause() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused {
		return
	}
	c.paused = true
	if c.timer.Stop() {
		c.left -= time.Since(c.since)
	}
	if c.left < 0 {
		c.left = 0
	}
}

func (c *clock) resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.paused {
		return
	}
	c.paused = false
	c.since = time.Now()
	c.timer.Reset(c.left)
}

func (c *clock) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer.Stop()
}
