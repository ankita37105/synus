// Package orch is the hub's run orchestrator for projects and multi-server
// work (docs/SYNUS-API.md "Projects & multi-server (v2.1)"): server selection,
// the per-project lock and its queue, run-frame construction (unified memory
// context), cross-server delegation and memory indexing.
//
// It sits between the HTTP handlers / link hub and the store. The link hub calls
// it back through linkhub.Handler; it reaches nodes through the small Link
// interface so it can be tested without websockets.
package orch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Limits from the contract.
const (
	MaxDelegationDepth   = 3    // child depth below a top-level task
	MaxActiveChildren    = 8    // concurrent (non-finished) children per parent
	MaxSummaryChars      = 2048 // task_summary cap (2 KB)
	MaxGoalChars         = 8000
	maxHistory           = 100
	maxTaskTitle         = 80
	runAckTimeout        = 2 * time.Minute
	defaultSummaryGrace  = 3 * time.Second
	asyncTimeout         = 30 * time.Second
	maxResultSentEntries = 10000
	maxPumpIterations    = 64
	pumpTimeout          = 30 * time.Second
	defaultAckRecheck    = 30 * time.Second
)

// Link is what the orchestrator needs from the node link hub (*linkhub.Hub).
type Link interface {
	IsOnline(nodeID string) bool
	Send(ctx context.Context, nodeID, typ string, data any) error
	RequestAsync(nodeID, typ string, data any, timeout time.Duration, done func(linkhub.Ack, error)) error
	Emit(ctx context.Context, userID, threadID, kind string, payload any)
}

var _ Link = (*linkhub.Hub)(nil)
var _ linkhub.Handler = (*Orch)(nil)

// Error is a request-level failure with the HTTP status and contract error
// code a handler should answer with.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// errNoServer is the 409 no_server_available failure.
func errNoServer() *Error {
	return errf(http.StatusConflict, "no_server_available", "Connect a server in Settings → Servers")
}

// Orch coordinates runs. Create it with New and release it with Close.
type Orch struct {
	st   contracts.Store
	link Link
	emb  contracts.Embedder

	// SummaryGrace is how long a finished child waits for its task_summary
	// before delegate_result goes out without it (default 3s).
	SummaryGrace time.Duration

	// ackRecheckDelay is how long after a run-ack timeout a silent task is
	// declared lost (default 30s).
	ackRecheckDelay time.Duration
	// resultRetry are the waits between delivery attempts of a delegate_result
	// that could not be sent (parent node briefly offline, transient errors).
	resultRetry []time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	delegateMu sync.Mutex // serialises child-limit check + create

	// accepted remembers delegations by the node's request_id so a retry gets the
	// original child back instead of creating a duplicate (guarded by delegateMu).
	accepted map[string]acceptedDelegation

	mu         sync.Mutex
	resultSent map[string]resultState // child task id -> delegate_result delivery state
	resultFIFO []string               // ids of resultSent entries, oldest first (eviction order)
}

type resultState uint8

const (
	resultInflight resultState = iota + 1 // a send is being attempted
	resultDone                            // delivered (or nobody is waiting): never again
)

// New builds the orchestrator. emb may be nil (memory then works on full-text only).
func New(st contracts.Store, link Link, emb contracts.Embedder) *Orch {
	ctx, cancel := context.WithCancel(context.Background())
	return &Orch{st: st, link: link, emb: emb, SummaryGrace: defaultSummaryGrace,
		ackRecheckDelay: defaultAckRecheck,
		resultRetry:     []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute},
		ctx:             ctx, cancel: cancel, resultSent: map[string]resultState{}, accepted: map[string]acceptedDelegation{}}
}

// Close cancels background work and waits for it.
func (o *Orch) Close() {
	o.cancel()
	o.wg.Wait()
}

// Wait blocks until the background work started so far (indexing, queue
// pumping, delegation) has finished. Intended for tests and graceful shutdown.
func (o *Orch) Wait() { o.wg.Wait() }

// async runs fn in a tracked goroutine with a bounded context.
func (o *Orch) async(fn func(ctx context.Context)) {
	if o.ctx.Err() != nil {
		return
	}
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		ctx, cancel := context.WithTimeout(o.ctx, asyncTimeout)
		defer cancel()
		fn(ctx)
	}()
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// TaskTitle is the display title derived from a prompt.
func TaskTitle(content string) string {
	t := strings.Join(strings.Fields(content), " ")
	if r := []rune(t); len(r) > maxTaskTitle {
		t = string(r[:maxTaskTitle-1]) + "…"
	}
	return t
}

// ---- starting runs ----

// Launch starts a freshly created queued task. Quick-chat tasks are dispatched
// at once; project tasks go through the project lock and wait (status stays
// queued) while another task of the project runs. It returns the task as it is
// afterwards. A non-nil error means THIS task could not be handed to its server
// (it has been marked failed); linkhub.ErrOffline means the server is offline.
func (o *Orch) Launch(ctx context.Context, t contracts.Task) (contracts.Task, error) {
	if t.ProjectID == "" {
		if err := o.dispatch(ctx, t); err != nil {
			o.Fail(t.UserID, t, failMessage(err))
			return t, err
		}
		return t, nil
	}
	// The claim -> dispatch sequence must not be torn by the caller going away
	// (client disconnect, request timeout): a claimed-but-never-sent task would
	// hold the project lock forever.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pumpTimeout)
	defer cancel()
	errs := o.pump(pctx, t.UserID, t.ProjectID)
	cur, err := o.st.GetTask(pctx, t.UserID, t.ID)
	if err != nil {
		cur = t
	}
	if e := errs[t.ID]; e != nil {
		return cur, e
	}
	return cur, nil
}

func failMessage(err error) string {
	if errors.Is(err, linkhub.ErrOffline) {
		return "the server went offline"
	}
	return "could not start the task: " + clip(err.Error(), 300)
}

// pump starts the next queued task of the project when its lock is free. A task
// that cannot be dispatched is failed and the next one is tried. It returns the
// dispatch errors by task id.
func (o *Orch) pump(ctx context.Context, userID, projectID string) map[string]error {
	errs := map[string]error{}
	for i := 0; i < maxPumpIterations; i++ {
		t, ok, err := o.st.ClaimNextProjectTask(ctx, userID, projectID)
		if err != nil {
			log.Printf("orch: claim next task of project %s: %v", projectID, err)
			return errs
		}
		if !ok {
			return errs
		}
		// Once claimed (queued -> running, committed) the task must reach either
		// a node or the failed state, even if ctx is cancelled meanwhile (the
		// request went away, the hub is shutting down): use a detached context.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pumpTimeout)
		o.link.Emit(dctx, userID, t.ThreadID, wire.KindTaskUpdate, wire.TaskOf(t))
		derr := o.dispatch(dctx, t)
		if derr != nil {
			errs[t.ID] = derr
			if nt, ok := o.markFailed(dctx, userID, t, failMessage(derr)); ok {
				o.afterTerminal(nt, false)
			}
		}
		cancel()
		if derr == nil {
			return errs
		}
		// the lock is free again: try the next queued task
	}
	// More queued tasks than one pass handles: carry on in the background
	// instead of leaving the rest stalled until the next post.
	o.async(func(ctx context.Context) { o.pump(ctx, userID, projectID) })
	return errs
}

// dispatch sends the run frame. The returned error is synchronous (offline,
// could not build the run); a later node refusal fails the task from the ack
// callback.
func (o *Orch) dispatch(ctx context.Context, t contracts.Task) error {
	run, err := o.buildRun(ctx, t)
	if err != nil {
		return err
	}
	taskCopy := t
	err = o.link.RequestAsync(t.NodeID, wire.FrameRun, run, runAckTimeout, func(ack linkhub.Ack, err error) {
		switch {
		case err != nil && errors.Is(err, linkhub.ErrTimeout):
			// No answer in time. Nothing else would ever release the task (and the
			// project lock) if the node never reports, so look again shortly.
			o.recheckUnacked(taskCopy)
		case err != nil:
			o.Fail(taskCopy.UserID, taskCopy, "the server disconnected before starting the task")
		case !ack.OK:
			o.Fail(taskCopy.UserID, taskCopy, "the server could not start the task: "+ack.Error)
		}
	})
	if err != nil {
		log.Printf("orch: send run to %s: %v", t.NodeID, err)
	}
	return err
}

// recheckUnacked runs after a run ack timed out. If after ackRecheckDelay the
// node still has not reported any progress for the task (no steps, still
// "running"), the run is treated as lost: a stop is sent best-effort (so a late
// start is cancelled) and the task is failed, releasing the project lock.
func (o *Orch) recheckUnacked(t contracts.Task) {
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		select {
		case <-time.After(o.ackRecheckDelay):
		case <-o.ctx.Done():
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), 10*time.Second)
		defer cancel()
		cur, err := o.st.GetTask(ctx, t.UserID, t.ID)
		if err != nil || contracts.TaskTerminal(cur.Status) || cur.Status != contracts.TaskRunning || cur.StepsDone > 0 {
			return
		}
		_ = o.link.Send(ctx, cur.NodeID, wire.FrameStop, wire.StopData{TaskID: cur.ID})
		o.Fail(cur.UserID, cur, "the server did not confirm starting the task")
	}()
}

// buildRun assembles the run frame: thread history (or the delegated goal),
// model selection and the unified-memory context.
func (o *Orch) buildRun(ctx context.Context, t contracts.Task) (wire.RunData, error) {
	secretID := t.ModelSecretID
	if secretID == "" {
		sec, err := o.st.FirstModelSecretOnNode(ctx, t.UserID, t.NodeID)
		if err != nil {
			return wire.RunData{}, errors.New("no model key on the server")
		}
		secretID = sec.ID
	}
	run := wire.RunData{TaskID: t.ID, ThreadID: t.ThreadID, Mode: t.Mode, Model: wire.ModelSel{SecretID: secretID, Model: t.Model}}

	var query string
	exclude := map[string]bool{}
	if t.ParentTaskID != "" {
		run.Messages = []wire.ChatMessage{{Role: "user", Content: t.Prompt}}
		query = t.Prompt
	} else {
		history, err := o.st.ListMessages(ctx, t.UserID, t.ThreadID)
		if err != nil {
			if errors.Is(err, contracts.ErrNotFound) {
				return wire.RunData{}, errors.New("the chat was deleted")
			}
			return wire.RunData{}, err
		}
		// The run answers the task's own user message, which goes LAST (as when the
		// message is posted); user messages of other tasks still waiting in the
		// project queue are not part of this conversation yet. Replies that other
		// tasks produced meanwhile are.
		waiting := map[string]bool{}
		if t.ProjectID != "" {
			queued, err := o.st.ListProjectTasks(ctx, t.UserID, t.ProjectID, contracts.TaskQueued)
			if err != nil {
				return wire.RunData{}, err
			}
			for _, q := range queued {
				waiting[q.ID] = true
			}
		}
		var own *contracts.Message
		kept := history[:0:0]
		for i, m := range history {
			switch {
			case m.TaskID == t.ID && m.Role == "user" && own == nil:
				own = &history[i]
			case m.Role == "user" && m.TaskID != "" && m.TaskID != t.ID && waiting[m.TaskID]:
				// queued behind this run
			default:
				kept = append(kept, m)
			}
		}
		if own != nil {
			query = own.Content
			kept = append(kept, *own)
		}
		history = kept
		if len(history) > maxHistory {
			history = history[len(history)-maxHistory:]
		}
		for _, m := range history {
			exclude["msg:"+m.ID] = true
			if m.Role == "user" || m.Role == "assistant" || m.Role == "system" {
				run.Messages = append(run.Messages, wire.ChatMessage{Role: m.Role, Content: m.Content})
			}
		}
		if query == "" && len(history) > 0 {
			query = history[len(history)-1].Content
		}
	}
	rc := o.BuildContext(ctx, t.UserID, query, t.ProjectID, exclude)
	run.Context = &rc
	return run, nil
}

// ---- finishing runs ----

// markFailed moves the task to failed. ok=false when it was already terminal.
func (o *Orch) markFailed(ctx context.Context, userID string, t contracts.Task, msg string) (contracts.Task, bool) {
	failed := contracts.TaskFailed
	now := time.Now().UTC()
	msg = clip(msg, 500)
	nt, err := o.st.UpdateTask(ctx, userID, t.ID, contracts.TaskPatch{Status: &failed, Error: &msg, FinishedAt: &now})
	if err != nil {
		return contracts.Task{}, false
	}
	o.link.Emit(ctx, userID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
	return nt, true
}

// Fail marks a task failed, tells the user's clients and releases the project
// lock (starting the next queued task). Safe from any goroutine; a task that is
// already terminal is left alone.
func (o *Orch) Fail(userID string, t contracts.Task, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cur, err := o.st.GetTask(ctx, userID, t.ID)
	if err != nil || contracts.TaskTerminal(cur.Status) {
		return // already terminal (e.g. the node reported its own failure)
	}
	if nt, ok := o.markFailed(ctx, userID, cur, msg); ok {
		o.afterTerminal(nt, true)
	}
}

// StopQueued stops a project task that never started (still waiting for the
// project lock) without involving any server.
func (o *Orch) StopQueued(ctx context.Context, userID string, t contracts.Task) (contracts.Task, error) {
	stopped := contracts.TaskStopped
	now := time.Now().UTC()
	queued := contracts.TaskQueued
	// Conditional on still being queued: pump may have claimed and sent the task
	// since the caller looked.
	nt, err := o.st.UpdateTask(ctx, userID, t.ID, contracts.TaskPatch{Status: &stopped, FinishedAt: &now, IfStatus: &queued})
	if errors.Is(err, contracts.ErrInvalidTransition) {
		cur, gerr := o.st.GetTask(ctx, userID, t.ID)
		if gerr != nil || contracts.TaskTerminal(cur.Status) {
			return contracts.Task{}, err
		}
		// It started meanwhile: stop it on its server like any running task.
		if serr := o.link.Send(ctx, cur.NodeID, wire.FrameStop, wire.StopData{TaskID: cur.ID}); serr != nil {
			return contracts.Task{}, serr
		}
		return cur, nil
	}
	if err != nil {
		return contracts.Task{}, err
	}
	o.link.Emit(ctx, userID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
	o.afterTerminal(nt, false)
	return nt, nil
}

// TaskFinished implements linkhub.Handler: a node moved a task to a final state.
func (o *Orch) TaskFinished(_ context.Context, _ string, t contracts.Task) {
	o.afterTerminal(t, true)
}

// afterTerminal runs the consequences of a task finishing: release the project
// lock, report to a delegating parent, stop orphaned children.
func (o *Orch) afterTerminal(t contracts.Task, pump bool) {
	o.async(func(ctx context.Context) {
		if pump && t.ProjectID != "" {
			o.pump(ctx, t.UserID, t.ProjectID)
		}
		if t.ParentTaskID != "" {
			o.childFinished(t)
		}
		o.stopChildren(ctx, t)
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("orch: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Finished runs the consequences of a task that the hub itself moved to a final
// state (releases the project lock, reports a finished child, ...).
func (o *Orch) Finished(t contracts.Task) { o.afterTerminal(t, true) }
