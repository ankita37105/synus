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
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/wire"
)

// Limits from the contract (autonomy-contract 6.2). The delegation limits can be
// overridden at start-up with SYNUS_MAX_DELEGATION_DEPTH / SYNUS_MAX_ACTIVE_CHILDREN.
var (
	MaxDelegationDepth = envLimit("SYNUS_MAX_DELEGATION_DEPTH", 4, 1, 16)   // child depth below a top-level task
	MaxActiveChildren  = envLimit("SYNUS_MAX_ACTIVE_CHILDREN", 64, 1, 1024) // concurrent (non-finished) children per parent
)

// envLimit reads a positive integer limit from the environment, clamped to
// [lo, hi]; unset or invalid values give def.
func envLimit(name string, def, lo, hi int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || v <= 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

const (
	MaxSummaryChars      = 2048 // task_summary cap (2 KB)
	MaxGoalChars         = 8000
	maxHistory           = 100
	maxTaskTitle         = 80
	runAckTimeout        = 2 * time.Minute
	defaultSummaryGrace  = 3 * time.Second
	asyncTimeout         = 30 * time.Second
	maxResultSentEntries = 10000
	maxPumpIterations    = 256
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
	// NoServer is set when the chosen (or only) server cannot take the run now:
	// the HTTP layer answers 409 no_server_ready with these details (and fills
	// CloudAvailable) instead of Code. Callers that do not know the detail (the
	// delegation path) keep using Code.
	NoServer *wire.NoServerReady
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
	// RecoverDelay overrides the wait before the n-th (0-based) automatic
	// recovery of a failed Auto turn (autorecover.go); nil = the defaults.
	RecoverDelay func(n int) time.Duration
	// RecoverAllowed, when set, is asked before an automatic recovery starts
	// whether the user may still run (not suspended, within budget); false
	// skips the recovery.
	RecoverAllowed func(ctx context.Context, userID string) bool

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

	helpers helperGate             // helper slots (helpers.go)
	retries map[string]helperRetry // re-run helper id -> original (guarded by mu)

	// files, when set, resolves message attachments into run.attachments.
	files files.Store

	// scope, when set, mints a per-task hub-LLM token for each run (pools.go).
	scope ScopeMinter

	// accepted remembers delegations by the node's request_id so a retry gets the
	// original child back instead of creating a duplicate (guarded by delegateMu).
	accepted map[string]acceptedDelegation

	// autoSource, when set, lists the user's hub-stored models for the Auto
	// model on server runs (httpapi: the GET /api/models listing).
	autoSource  AutoSource
	autoCooling AutoCooling

	// updateHold, when set, holds mission cycles while the server has an update pending.
	updateHold UpdateHold

	// memSearch, when set, is the shared memory used for run.context.memory (memory.go).
	memSearch MemorySearcher

	// rollover is when a chat thread starts a fresh agent session (botrun.DefaultPolicy).
	rollover botrun.Policy

	// Phase 3 bot messaging (botmsg.go).
	botMsgMu     sync.Mutex // serialises loop-guard check + link creation
	dmMu         sync.Mutex // serialises creating a bot's DM thread
	botLimits    GuardLimits
	botReplyBusy map[string]struct{} // link ids whose answer is being delivered (guarded by mu)
	cloudStart   CloudBotStarter
	cloudInject  CloudInjector
	botCreateMu  sync.Mutex // create_bot: per-run cap and idempotency (botcreate.go)
	botCreates   map[string]*botCreateState

	mu         sync.Mutex
	runOpts    map[string]RunOptions  // task id -> extras for its run frame (guarded by mu)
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
		ctx:             ctx, cancel: cancel, resultSent: map[string]resultState{}, accepted: map[string]acceptedDelegation{},
		runOpts: map[string]RunOptions{}, rollover: botrun.DefaultPolicy(),
		botLimits: DefaultGuardLimits(), botReplyBusy: map[string]struct{}{}}
}

// RunOptions are run-frame extras a launch carries that the task row does not
// store (docs/autonomy-contract.md 1). Approvals and Mission are derived from
// the thread settings and the mission in buildRun; these come from the caller.
type RunOptions struct {
	// Models is the Auto roster for helpers (Resolved.Roster).
	Models []wire.RunModel
	// FollowUp is set when the user messaged a finished helper.
	FollowUp *wire.RunFollowUp
}

func (r RunOptions) empty() bool { return len(r.Models) == 0 && r.FollowUp == nil }

// maxRunOpts bounds remembered run options (tasks that never dispatch are
// cleaned when they finish; this is the backstop).
const maxRunOpts = 10000

// LaunchWith is Launch with run-frame extras. The options are kept until the
// task's run frame is built (a project task may wait in the queue first).
func (o *Orch) LaunchWith(ctx context.Context, t contracts.Task, opts RunOptions) (contracts.Task, error) {
	o.setRunOptions(t.ID, opts)
	return o.Launch(ctx, t)
}

func (o *Orch) setRunOptions(taskID string, opts RunOptions) {
	if opts.FollowUp != nil {
		fu := *opts.FollowUp
		fu.Goal = clip(fu.Goal, wire.MaxFollowUpGoalChars)
		fu.Summary = clip(fu.Summary, wire.MaxFollowUpSumChars)
		if fu.Files == nil {
			fu.Files = []string{}
		}
		opts.FollowUp = &fu
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if opts.empty() {
		delete(o.runOpts, taskID)
		return
	}
	if o.runOpts == nil {
		o.runOpts = map[string]RunOptions{}
	}
	if len(o.runOpts) >= maxRunOpts {
		for k := range o.runOpts { // drop an arbitrary old entry
			delete(o.runOpts, k)
			break
		}
	}
	o.runOpts[taskID] = opts
}

func (o *Orch) runOptions(taskID string) RunOptions {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.runOpts[taskID]
}

func (o *Orch) dropRunOptions(taskID string) {
	o.mu.Lock()
	delete(o.runOpts, taskID)
	o.mu.Unlock()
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

// pump starts queued tasks of the project while it has free run slots (its
// max_parallel; the store's claim decides). A task that cannot be dispatched is
// failed and the next one is tried. It returns the dispatch errors by task id.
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
		// Keep claiming until the store says no: on success the next free
		// max_parallel slot (if any) takes the next queued task; on failure the
		// slot is free again.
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
		default:
			o.markStarted(taskCopy)
		}
	})
	if err != nil {
		log.Printf("orch: send run to %s: %v", t.NodeID, err)
	}
	return err
}

// recheckUnacked runs after a run ack timed out. If after ackRecheckDelay the
// node still has not reported any progress for the task (no steps, still
// "running", or still "queued" for a quick chat that never started), the run is treated as lost: a stop is sent best-effort (so a late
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
		if err != nil || contracts.TaskTerminal(cur.Status) || (cur.Status != contracts.TaskRunning && cur.Status != contracts.TaskQueued) || cur.StepsDone > 0 {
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
	opts := o.runOptions(t.ID)
	// Bypass is a per-chat switch for that chat's own runs. Delegated child
	// tasks (another server, maybe another project, an agent-written goal) and
	// helper follow-ups (driven by the helper's agent-written goal and summary)
	// keep asking for approvals.
	if t.ThreadID != "" && t.ParentTaskID == "" && opts.FollowUp == nil && !IsFollowUpTask(t) {
		run.Approvals = o.ThreadApprovals(ctx, t.UserID, t.ThreadID)
	}
	if len(opts.Models) > 0 {
		run.Models = append([]wire.RunModel(nil), opts.Models...)
	}
	run.FollowUp = opts.FollowUp
	missionBlock, missionIn, isMission := o.MissionRunFor(ctx, t)
	if isMission {
		run.Mission = missionBlock
	}

	// Who the run speaks as (Phase 1 bots): the task's bot, else the thread's,
	// else the user's default bot. A node with CapBots gets run.bot; an older
	// link gets a short identity preamble on the last user message instead.
	var th contracts.Thread
	if t.ThreadID != "" {
		th, _ = o.st.GetThread(ctx, t.UserID, t.ThreadID)
	}
	bot, hasBot := botrun.Resolve(ctx, o.st, t.UserID, t.BotID, th.BotID)
	node, nerr := o.st.GetNode(ctx, t.UserID, t.NodeID)
	botsCap := nerr == nil && wire.HasCap(node.Caps, wire.CapBots)
	// Live command output (CapLiveOutput): only a link that announces it is told this hub takes
	// ephemeral step_output events; an older link never gets the field and never sends them.
	run.LiveOutput = nerr == nil && wire.HasCap(node.Caps, wire.CapLiveOutput)
	// Phase 3: bot-to-bot messages and channels (botmsg.go).
	brc := o.newBotRunCtx(ctx, t, th, bot, nerr == nil && wire.HasCap(node.Caps, wire.CapChannels))
	var freshSummary string
	rolledEpoch := -1

	var query, ownContent string
	exclude := map[string]bool{}
	if t.ParentTaskID != "" {
		run.Messages = []wire.ChatMessage{{Role: "user", Content: t.Prompt}}
		query = t.Prompt
	} else if th.Kind == contracts.ThreadKindRoutine {
		// A routine run is a fresh session that sees only its own hub-written
		// input, never the transcripts of earlier runs.
		content := t.Prompt
		if hist, err := o.st.ListMessages(ctx, t.UserID, t.ThreadID); err == nil {
			for _, m := range hist {
				if m.TaskID == t.ID && m.Role == "user" {
					content = m.Content
					break
				}
			}
		}
		run.Messages = []wire.ChatMessage{{Role: "user", Content: content}}
		run.FreshSession = true
		query, ownContent = content, content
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
			brc.ownID = own.ID
			ownContent = own.Content
			query = own.Content
			kept = append(kept, *own)
		}
		history = kept
		// DM rollover: a long or long-idle chat starts a fresh agent session
		// seeded with the rolling summary + the last messages (botrun).
		if own != nil && th.ID != "" && botsCap && o.mayRollOver(ctx, t, opts, isMission) {
			if d := botrun.Decide(history, o.rollover); d.Fresh {
				freshSummary = botrun.Summary(ctx, o.st, t.UserID, th.Summary, history[d.PrevStart:d.EpochStart], botrun.KeepMessages-1)
				rolledEpoch = botrun.RollThread(ctx, o.st, t.UserID, th, freshSummary)
				run.FreshSession = true
				history = botrun.Tail(history, d.EpochStart)
			}
		}
		if len(history) > maxHistory {
			history = history[len(history)-maxHistory:]
		}
		reacted := o.recentReactionNotes(ctx, t.UserID, t.ThreadID, history)
		for _, m := range history {
			exclude["msg:"+m.ID] = true
			if m.Role == "assistant" && strings.TrimSpace(m.Content) == "" {
				continue // empty replies would confuse the model (and some APIs reject them)
			}
			if m.Role == "user" || m.Role == "assistant" || m.Role == "system" {
				role, content := brc.render(m)
				if note := reacted[m.ID]; note != "" && role == "assistant" {
					content += "\n\n" + note
				}
				run.Messages = append(run.Messages, wire.ChatMessage{Role: role, Content: content})
			}
		}
		if own == nil && !isMission && IsRecoveryTask(t) {
			// A recovery turn stores no user bubble: its continuation text is the last turn.
			in := strings.TrimPrefix(t.Prompt, recoveryMarker)
			run.Messages = append(run.Messages, wire.ChatMessage{Role: "user", Content: in})
			query = in
		}
		if isMission && strings.TrimSpace(missionIn) != "" {
			// A cycle stores no user bubble: its continuation text is the last turn.
			run.Messages = append(run.Messages, wire.ChatMessage{Role: "user", Content: missionIn})
			query = missionIn
		}
		if query == "" && len(history) > 0 {
			query = history[len(history)-1].Content
		}
	}
	if hasBot {
		if botsCap {
			rb := botrun.RunBot(bot)
			if run.FreshSession {
				rb.Summary = freshSummary
			}
			// Phase 4: the bot's standing rules (best effort; the node fences them as user policy).
			if rs, ok := o.st.(contracts.BotRuleStore); ok {
				if br, err := rs.GetBotRules(ctx, t.UserID, bot.ID); err == nil {
					rb.Rules = strings.TrimSpace(br.Rules)
				}
			}
			run.Bot = rb
		} else {
			botrun.PrependPreamble(run.Messages, botrun.Preamble(bot))
		}
	}
	if th.Kind == contracts.ThreadKindRoutine && nerr == nil && wire.HasCap(node.Caps, wire.CapRoutines) {
		run.Routine = o.routineRunFor(ctx, t)
	}
	brc.apply(&run)
	rc := o.BuildContextFor(ctx, t.UserID, bot.ID, query, t.ProjectID, exclude)
	run.Context = &rc
	run.Attachments = o.attachmentsFor(ctx, t, ownContent)
	o.scopeRun(ctx, t, &run)
	if rolledEpoch >= 0 {
		o.link.Emit(ctx, t.UserID, t.ThreadID, botrun.KindThreadRollover, map[string]any{"thread_id": t.ThreadID, "epoch": rolledEpoch})
	}
	return run, nil
}

// mayRollOver reports whether a top-level chat run may start a fresh session:
// never mission cycles or turns (cyclesession handles them), delegated
// children, helper follow-ups or hub-written tasks.
func (o *Orch) mayRollOver(ctx context.Context, t contracts.Task, opts RunOptions, isMission bool) bool {
	if t.ParentTaskID != "" || t.ThreadID == "" || isMission || opts.FollowUp != nil || IsFollowUpTask(t) || t.Prompt != "" {
		return false
	}
	return !o.MissionActive(ctx, t.UserID, t.ThreadID)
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

// markStarted moves a quick chat from queued to running as soon as its server acks the run frame.
// The agent makes its first model call right after the run is admitted, and the hub LLM proxy only
// serves running/waiting tasks; waiting for the link's separate "running" event lost that race
// (403 "that task is not running"). Conditional on still being queued, so a task the node already
// moved on (running, waiting, finished) is left alone.
func (o *Orch) markStarted(t contracts.Task) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	running, queued := contracts.TaskRunning, contracts.TaskQueued
	nt, err := o.st.UpdateTask(ctx, t.UserID, t.ID, contracts.TaskPatch{Status: &running, IfStatus: &queued})
	if err != nil {
		if !errors.Is(err, contracts.ErrInvalidTransition) {
			log.Printf("orch: mark task %s running after ack: %v", t.ID, err)
		}
		return // already past queued (or gone): nothing to do
	}
	o.link.Emit(ctx, t.UserID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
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
	wasAuto := len(o.runOptions(t.ID).Models) > 0
	if t.ParentTaskID != "" {
		o.helpers.release(t.ID, o.helperLimit())
	}
	o.dropRunOptions(t.ID)
	o.async(func(ctx context.Context) {
		if pump && t.ProjectID != "" {
			o.pump(ctx, t.UserID, t.ProjectID)
		}
		if t.ParentTaskID != "" {
			o.childFinished(t)
		} else {
			o.botTaskFinished(ctx, t) // the answer of a bot-to-bot message goes back
			// Hub-side finishes (dispatch failures, Fail, stop of a queued task)
			// never reach the link's TaskFinished hook: reschedule a mission
			// cycle after the backoff instead of the 30-min safety net. The
			// link path calls this too; MissionTaskFinished applies once.
			o.MissionTaskFinished(ctx, t.UserID, t)
			o.RoutineTaskFinished(ctx, t.UserID, t) // routines: finish the run, post the result
			// A chat turn on Auto cut off by a model error continues on another model.
			o.wg.Add(1)
			go func() {
				defer o.wg.Done()
				rctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), 2*time.Minute)
				defer cancel()
				o.maybeAutoRecover(rctx, t, wasAuto)
			}()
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

// ---- attachments ----

const maxRunAttachments = 10

var attachedRe = regexp.MustCompile(`\[Attached file: .*? \(file_id: ([A-Za-z0-9_-]{1,64})\)\]`)

// SetFiles gives the orchestrator the file store so a message's attachments
// ("[Attached file: name (file_id: id)]" lines the web app appends) reach the
// node in run.attachments. Without it runs carry no attachments.
func (o *Orch) SetFiles(f files.Store) { o.files = f }

// attachmentsFor lists the files the task's own message attached, for a node
// that announced the files capability. Unknown ids are skipped.
func (o *Orch) attachmentsFor(ctx context.Context, t contracts.Task, content string) []wire.RunAttachment {
	if o.files == nil || content == "" {
		return nil
	}
	ms := attachedRe.FindAllStringSubmatch(content, -1)
	if len(ms) == 0 {
		return nil
	}
	node, err := o.st.GetNode(ctx, t.UserID, t.NodeID)
	if err != nil || !wire.HasCap(node.Caps, wire.CapFiles) {
		return nil
	}
	fl, err := o.files.List(ctx, t.UserID, t.ThreadID)
	if err != nil {
		return nil
	}
	byID := map[string]files.File{}
	for _, f := range fl {
		byID[f.ID] = f
	}
	var out []wire.RunAttachment
	seen := map[string]bool{}
	for _, m := range ms {
		id := m[1]
		f, ok := byID[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, wire.RunAttachment{FileID: f.ID, Name: f.Name, Mime: f.Mime, Size: f.Size})
		if len(out) == maxRunAttachments {
			break
		}
	}
	return out
}

// ---- steering a running server task ----

const steerAckWait = 10 * time.Second

// ActiveNodeTask returns the thread's live (running or waiting) task on a
// server, if any. Cloud tasks and delegated children are not included.
func (o *Orch) ActiveNodeTask(ctx context.Context, userID, threadID string) (contracts.Task, bool) {
	for _, st := range []string{contracts.TaskRunning, contracts.TaskWaiting} {
		ts, err := o.st.ListTasks(ctx, userID, st)
		if err != nil {
			continue
		}
		for _, t := range ts {
			if t.ThreadID == threadID && t.NodeID != "" && t.NodeID != cloudNodeID && t.ParentTaskID == "" {
				return t, true
			}
		}
	}
	return contracts.Task{}, false
}

// Steer sends a message the user wrote while the thread's server task runs to
// that task (steer frame). nodeReq is the request's node_id: a different explicit
// server means a separate task there (false). It returns steered=true after the
// node acked; the message is then saved on the running task and shown to the
// user's clients. steered=false with a nil error means "start a normal task":
// no live task, the server cannot steer (no steer capability, old link), or the
// task had just finished. A transport failure is returned as an error and
// nothing is saved, so the client may resend.
func (o *Orch) Steer(ctx context.Context, userID, threadID, nodeReq, content string) (contracts.Message, contracts.Task, bool, error) {
	task, ok := o.ActiveNodeTask(ctx, userID, threadID)
	if !ok {
		return contracts.Message{}, task, false, nil
	}
	if req := strings.TrimSpace(nodeReq); req != "" && req != autoNodeID && req != task.NodeID {
		return contracts.Message{}, task, false, nil
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: threadID, Role: "user", Content: content, TaskID: task.ID, CreatedAt: time.Now().UTC(), AuthorKind: contracts.AuthorUser}
	steered, err := o.steerTask(ctx, userID, task, msg, content)
	if err != nil || !steered {
		return contracts.Message{}, task, false, err
	}
	return msg, task, true, nil
}

// steerTask sends text to the running server task as a steer frame and, once the
// node acked, saves msg (the history record) and shows it to the user's clients.
// steered=false with a nil error means the task cannot be steered now (no steer
// capability, offline, or it had just finished). A transport failure is returned
// and nothing is saved.
func (o *Orch) steerTask(ctx context.Context, userID string, task contracts.Task, msg contracts.Message, text string) (bool, error) {
	node, err := o.st.GetNode(ctx, userID, task.NodeID)
	if err != nil || !wire.HasCap(node.Caps, wire.CapSteer) || !o.link.IsOnline(node.ID) {
		return false, nil
	}
	type result struct {
		ack linkhub.Ack
		err error
	}
	ch := make(chan result, 1)
	if err := o.link.RequestAsync(task.NodeID, wire.FrameSteer, wire.SteerData{TaskID: task.ID, MessageID: msg.ID, Text: text},
		steerAckWait, func(a linkhub.Ack, err error) { ch <- result{a, err} }); err != nil {
		return false, err
	}
	var res result
	select {
	case res = <-ch:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if res.err != nil {
		return false, res.err
	}
	if !res.ack.OK {
		var body struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(res.ack.Raw, &body)
		if body.Code == wire.CodeNotRunning || body.Code == wire.CodeNotImplemented || strings.Contains(res.ack.Error, "not running") {
			return false, nil
		}
		return false, errors.New("the server refused the message: " + clip(res.ack.Error, 200))
	}
	if err := o.st.SaveMessage(ctx, userID, msg); err != nil {
		// The task already has it; only the history misses it. Still report
		// success: an error would make the client resend and steer twice.
		log.Printf("orch: save steered message: %v", err)
	} else {
		o.IndexMessageAsync(userID, msg)
	}
	o.link.Emit(ctx, userID, msg.ThreadID, wire.KindMessage, wire.MessageOf(msg))
	// The server passed it as the answer to the agent's open question: it was read right now
	// (the link's own steer_read can arrive before the message is saved).
	var acked struct {
		Answered bool `json:"answered"`
	}
	if json.Unmarshal(res.ack.Raw, &acked) == nil && acked.Answered {
		at := time.Now().UTC()
		if marked, err := o.st.MarkMessagesRead(ctx, userID, msg.ThreadID, task.ID, []string{msg.ID}, at); err == nil && len(marked) > 0 {
			o.link.Emit(ctx, userID, msg.ThreadID, wire.KindMessageRead, map[string]any{
				"task_id": task.ID, "thread_id": msg.ThreadID, "message_ids": marked, "read_at": at.Unix(),
			})
		}
	}
	return true, nil
}

// reactionNoteWindow is how many of the newest assistant messages get a note
// about the user's emoji reactions.
const reactionNoteWindow = 8

// recentReactionNotes returns, by message id, "[The user reacted 👍 to this
// reply]" for the newest assistant messages of history the user reacted to.
// One query for the whole thread; empty when the store has no reactions.
// The notes go into the run only, never into the stored messages.
func (o *Orch) recentReactionNotes(ctx context.Context, userID, threadID string, history []contracts.Message) map[string]string {
	rs, ok := o.st.(contracts.ReactionStore)
	if !ok || threadID == "" {
		return nil
	}
	var recent []string
	for i := len(history) - 1; i >= 0 && len(recent) < reactionNoteWindow; i-- {
		if history[i].Role == "assistant" {
			recent = append(recent, history[i].ID)
		}
	}
	if len(recent) == 0 {
		return nil
	}
	all, err := rs.ListReactions(ctx, userID, threadID)
	if err != nil || len(all) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, id := range recent {
		var emojis []string
		for _, r := range all[id] {
			if r.Count > 0 && r.Mine {
				if e := contracts.SanitizeReactionForPrompt(r.Emoji); e != "" {
					emojis = append(emojis, e)
				}
			}
		}
		if len(emojis) > 0 {
			out[id] = "[The user reacted " + strings.Join(emojis, " ") + " to this reply]"
		}
	}
	return out
}
