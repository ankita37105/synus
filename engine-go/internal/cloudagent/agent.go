// Package cloudagent is the hub's built-in agent ("Synus cloud"): a tool loop
// over a user's hub-stored model key that emits the same task and sync events as
// a node run (docs/SYNUS-API.md "Cloud mode").
package cloudagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/tools"
	"github.com/synus/hub/internal/transcribe"
	"github.com/synus/hub/internal/wire"
)

// Limits from the contract.
const (
	NodeID      = "cloud"
	MaxSteps    = 30
	MaxDuration = 20 * time.Minute
	MaxPerUser  = 8 // concurrent cloud runs per user (autonomy-contract 6.2)

	maxHistory     = 40
	maxToolResult  = 30000
	maxCallsPerRun = 6 // tool calls executed per model turn
	toolTimeout    = 90 * time.Second
	maxTokens      = 16384 // clamped per model by llm.ClampMaxTokens
	maxContinues   = 2     // follow-up calls when a text answer hits the token limit
	summaryChars   = 2048

	// ApprovalWait is how long a side-effect tool call waits for the user.
	// The wait does not count against MaxDuration.
	ApprovalWait = 10 * time.Minute
)

// ErrBusy: the user already has MaxPerUser cloud runs in flight.
var ErrBusy = errors.New("cloudagent: too many runs in progress")

var (
	errStopped = errors.New("stopped by the user")
	errTimeout = errors.New("run timed out")
)

// Emitter publishes sync events (*linkhub.Hub implements it).
type Emitter interface {
	Emit(ctx context.Context, userID, threadID, kind string, payload any)
}

// Memory is the unified memory (*orch.Orch implements it). Optional.
type Memory interface {
	BuildContext(ctx context.Context, userID, query, projectID string, exclude map[string]bool) wire.RunContext
	IndexMessage(ctx context.Context, userID string, m contracts.Message)
	IndexSummary(ctx context.Context, userID string, t contracts.Task, summary string)
}

// Toolbox is what the agent can call (*tools.Set implements it).
type Toolbox interface {
	Specs() []tools.Spec
	Call(ctx context.Context, env tools.Env, name string, args json.RawMessage) (tools.Result, error)
}

// Config wires an Agent.
type Config struct {
	Store  contracts.Store
	Emit   Emitter
	Memory Memory
	Tools  Toolbox
	Files  files.Store // optional: lists the thread's files for the prompt
	// Now defaults to time.Now (tests).
	Now func() time.Time
	// ConnectorTools lists the user's connector tools (connectortools.ForUser).
	// Optional: nil means built-in tools only.
	ConnectorTools func(ctx context.Context, userID string) ([]connectortools.Tool, error)
	// ConnectorGate (optional) is the hub's per-bot decision for one connector
	// call (bot connector access, block/allow lists, reviewer, always-ask;
	// httpapi connectorGate). args are canonical. err = refused; ask = the
	// user decides on a card (summary, when set, replaces the default one);
	// neither = run now. Nil = the user's permission rules only (old path).
	ConnectorGate func(ctx context.Context, task contracts.Task, tool connectortools.Tool, args []byte) (ask bool, summary string, err error)
	// Fleet, when set, gives the agent the server tools (list_servers, run_on_server(s), collect, stop).
	Fleet contracts.FleetAPI
	// BotMsg, when set, gives the agent message_bot and list_bots (Phase 3: bots
	// messaging each other through the hub).
	BotMsg contracts.BotMessenger
	// OnFinish, when set, is called with every task that reaches a final state
	// (the hub uses it to return a bot-to-bot answer to its sender).
	OnFinish func(contracts.Task)
	// Transcribe resolves the user's transcription provider for the
	// transcribe_audio tool (offered only when Files is set). Optional: nil
	// means the tool tells the user to add an OpenAI or Groq key.
	Transcribe TranscribeResolver
	// ApprovalWait overrides the 10 minute approval wait (tests).
	ApprovalWait time.Duration
	// MaxDuration overrides the 20 minute wall-clock limit (tests).
	MaxDuration time.Duration
	// Rollover overrides the DM rollover policy (tests); nil = botrun.DefaultPolicy.
	Rollover *botrun.Policy
}

// Agent runs cloud tasks.
type Agent struct {
	cfg  Config
	base context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup

	mu     sync.Mutex
	perUsr map[string]int
	runs   map[string]*run // task id -> run
	pend   map[string]*pending
}

// New builds an agent; release it with Close.
func New(cfg Config) *Agent {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Agent{cfg: cfg, base: ctx, stop: cancel, perUsr: map[string]int{}, runs: map[string]*run{}, pend: map[string]*pending{}}
}

// Close cancels every run and waits for them.
func (a *Agent) Close() {
	a.stop()
	a.wg.Wait()
}

// Wait blocks until the runs started so far have finished (tests).
func (a *Agent) Wait() { a.wg.Wait() }

// Input describes one run: the (queued) task, the model client and model name,
// and the project whose memory context applies ("" for none).
type Input struct {
	Task      contracts.Task
	Client    llm.Client
	Model     string
	ProjectID string
	// Fallbacks are other models tried, in order, when Client keeps failing
	// with retryable errors (the Auto model). May be empty.
	Fallbacks []Fallback
	// Auto records that the user picked the Auto model (Model is the choice).
	Auto bool
	// SkillHints is a ready-made list of skills relevant to this message
	// (skills.Index.Hints), shown in the system prompt. May be empty.
	SkillHints string
	// Resumed: this run continues a task the previous hub process left unfinished (a redeploy
	// or a crash). The model is told to pick up where it stopped instead of starting over.
	Resumed bool
}

// Fallback is one alternative model for a run.
type Fallback struct {
	Client   llm.Client
	Model    string
	SecretID string
}

type run struct {
	images   llm.ImageBudget // images shown to the model in this run
	pending  []llm.Part      // images queued by read_file/view_image for the next call
	noVision bool            // the model rejected images
	in       Input
	cancel   context.CancelCauseFunc
	clock    *clock
	stepN    int // steps emitted so far (step ids)
	// histIDs are the messages already loaded from the thread history; an
	// injected message saved before the history load is not added twice.
	histIDs map[string]bool
	fbNext  int // next entry of in.Fallbacks to try

	// inbox holds user messages sent while the run works (Inject). closed is
	// set once the run will not read the inbox again.
	inMu   sync.Mutex
	inbox  []contracts.Message
	closed bool
}

// wireTask is the task as sent to clients, flagged when the hub chose the model.
func (r *run) wireTask(t contracts.Task) wire.Task {
	v := wire.TaskOf(t)
	v.Auto = r.in.Auto
	return v
}

// drain takes the queued messages.
func (r *run) drain() []contracts.Message {
	r.inMu.Lock()
	defer r.inMu.Unlock()
	out := r.inbox
	r.inbox = nil
	return out
}

// closeIfEmpty closes the inbox unless messages are waiting; true when closed.
func (r *run) closeIfEmpty() bool {
	r.inMu.Lock()
	defer r.inMu.Unlock()
	if len(r.inbox) > 0 {
		return false
	}
	r.closed = true
	return true
}

func (r *run) close() {
	r.inMu.Lock()
	r.closed = true
	r.inMu.Unlock()
}

func (r *run) isClosed() bool {
	r.inMu.Lock()
	defer r.inMu.Unlock()
	return r.closed
}

// retryBackoff is the wait before each same-model retry of a model turn that
// failed with a retryable error; its length is the retry budget. Tests
// shrink it.
var retryBackoff = []time.Duration{1 * time.Second, 3 * time.Second, 8 * time.Second}

// Inject hands a user message to the live run of taskID. It returns true when
// the run is live and will see msg at its next turn boundary; false when no
// such run exists here or it is already finishing (the caller should then
// treat the message as a new request). The caller saves msg itself.
func (a *Agent) Inject(taskID string, msg contracts.Message) bool {
	a.mu.Lock()
	r := a.runs[taskID]
	a.mu.Unlock()
	if r == nil || (msg.ThreadID != "" && msg.ThreadID != r.in.Task.ThreadID) {
		return false
	}
	r.inMu.Lock()
	defer r.inMu.Unlock()
	if r.closed {
		return false
	}
	r.inbox = append(r.inbox, msg)
	return true
}

// ActiveForThread returns the live run working in threadID, if any.
func (a *Agent) ActiveForThread(threadID string) (string, bool) {
	if threadID == "" {
		return "", false
	}
	a.mu.Lock()
	var cands []*run
	for _, r := range a.runs {
		if r.in.Task.ThreadID == threadID {
			cands = append(cands, r)
		}
	}
	a.mu.Unlock()
	for _, r := range cands {
		if !r.isClosed() {
			return r.in.Task.ID, true
		}
	}
	return "", false
}

// Start launches the run in the background. It returns ErrBusy when the user
// already has MaxPerUser runs going.
func (a *Agent) Start(in Input) error {
	uid := in.Task.UserID
	a.mu.Lock()
	if a.base.Err() != nil {
		a.mu.Unlock()
		return errors.New("cloudagent: shutting down")
	}
	if a.perUsr[uid] >= MaxPerUser {
		a.mu.Unlock()
		return ErrBusy
	}
	a.perUsr[uid]++
	ctx, cancel := context.WithCancelCause(a.base)
	r := &run{in: in, cancel: cancel}
	a.runs[in.Task.ID] = r
	a.wg.Add(1)
	a.mu.Unlock()
	go func() {
		defer a.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				log.Printf("cloudagent: run %s panicked: %v", in.Task.ID, p)
				a.finish(r, contracts.TaskFailed, "the agent hit an internal error")
			}
			r.close()
			cancel(nil)
			a.mu.Lock()
			delete(a.runs, in.Task.ID)
			a.perUsr[uid]--
			if a.perUsr[uid] <= 0 {
				delete(a.perUsr, uid)
			}
			a.mu.Unlock()
		}()
		a.execute(ctx, r)
	}()
	return nil
}

// Stop asks a running task to stop; false when it is not running here.
func (a *Agent) Stop(userID, taskID string) bool {
	a.mu.Lock()
	r := a.runs[taskID]
	a.mu.Unlock()
	if r == nil || r.in.Task.UserID != userID {
		return false
	}
	r.cancel(errStopped)
	return true
}

// Running reports whether the task is running on this hub.
func (a *Agent) Running(taskID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.runs[taskID] != nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("cloudagent: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func (a *Agent) emit(r *run, kind string, payload any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.base), 10*time.Second)
	defer cancel()
	a.cfg.Emit.Emit(ctx, r.in.Task.UserID, r.in.Task.ThreadID, kind, payload)
}

func (a *Agent) step(r *run, id, title, state, tool, detail string, started time.Time) {
	p := map[string]any{
		"task_id": r.in.Task.ID, "step_id": id, "title": title, "state": state,
		"elapsed_ms": time.Since(started).Milliseconds(),
	}
	if tool != "" {
		p["tool"] = tool
	}
	if detail != "" {
		p["detail"] = detail
	}
	a.emit(r, wire.KindStep, p)
}

// patch updates the task and tells the user's clients. ok=false when the
// update was refused (e.g. the task already finished).
func (a *Agent) patch(r *run, p contracts.TaskPatch) (contracts.Task, bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.base), 10*time.Second)
	defer cancel()
	t, err := a.cfg.Store.UpdateTask(ctx, r.in.Task.UserID, r.in.Task.ID, p)
	if err != nil {
		if !errors.Is(err, contracts.ErrInvalidTransition) {
			log.Printf("cloudagent: update task %s: %v", r.in.Task.ID, err)
		}
		return contracts.Task{}, false
	}
	a.emit(r, wire.KindTaskUpdate, r.wireTask(t))
	if a.cfg.OnFinish != nil && contracts.TaskTerminal(t.Status) {
		a.cfg.OnFinish(t)
	}
	return t, true
}

// finish moves the task to a terminal state.
func (a *Agent) finish(r *run, status, errMsg string) (contracts.Task, bool) {
	now := a.cfg.Now().UTC()
	p := contracts.TaskPatch{Status: &status, FinishedAt: &now}
	if errMsg != "" {
		e := clip(errMsg, 500)
		p.Error = &e
	}
	return a.patch(r, p)
}

func (a *Agent) execute(ctx context.Context, r *run) {
	t := r.in.Task
	maxDur := a.cfg.MaxDuration
	if maxDur <= 0 {
		maxDur = MaxDuration
	}
	ctx, cancelT := context.WithCancelCause(ctx)
	defer cancelT(nil)
	r.clock = newClock(maxDur, func() { cancelT(errTimeout) })
	defer r.clock.stop()

	running := contracts.TaskRunning
	startPatch := contracts.TaskPatch{Status: &running}
	if r.in.Resumed {
		none := "" // clear InterruptedMarker
		startPatch.Error = &none
	}
	if _, ok := a.patch(r, startPatch); !ok {
		return // stopped or deleted before it began
	}

	msgs, err := a.conversation(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			a.ended(ctx, r, nil) // shutting down (or stopped) while loading: not a failure
			return
		}
		a.fail(r, "", "could not load the conversation")
		return
	}
	if r.in.Resumed && len(msgs) > 0 && msgs[0].Role == "system" {
		msgs[0].Content += "\n" + resumeNote
		a.step(r, t.ID+"-resumed", "Picked up where it left off after a Synus update", "done", "", "", time.Now())
	}
	var specs []llm.Tool
	for _, s := range a.cfg.Tools.Specs() {
		specs = append(specs, llm.Tool{Name: s.Name, Description: s.Description, Parameters: s.Parameters})
	}
	if a.cfg.Files != nil {
		specs = append(specs, viewImageSpec, transcribeTool())
	}
	if a.fleetOffered(ctx, t.UserID) {
		specs = append(specs, fleetSpecs()...)
	}
	if a.cfg.BotMsg != nil {
		specs = append(specs, botMsgSpecs()...)
	}
	conn := a.connectorTools(ctx, t.UserID)
	for _, ct := range conn {
		specs = append(specs, llm.Tool{Name: ct.Name, Description: ct.Description, Parameters: ct.Params})
	}
	sideEffects := false // skill and read-only tools need no approval note
	for _, ct := range conn {
		sideEffects = sideEffects || ct.SideEffect
	}
	if sideEffects && len(msgs) > 0 && msgs[0].Role == "system" {
		msgs[0].Content += "\nYou can also use tools for the user's connected accounts (email, calendar, files, GitHub, other services). " +
			"Tools that change something outside Synus (send, create, update, upload) ask the user for approval first; if the user denies or the action is handed off to them, do not retry it, tell them instead.\n"
	}
	env := tools.Env{UserID: t.UserID, TaskID: t.ID, ThreadID: t.ThreadID}
	st := &bubble{msgID: randomHex(16)}
	stepsDone := 0
	limit := modeSteps(t.Mode)
	if isDeep(t.Mode) && len(msgs) > 0 && msgs[0].Role == "system" {
		msgs[0].Content += deepHint
	}

	for turn := 1; turn <= limit; turn++ {
		if ctx.Err() != nil {
			a.ended(ctx, r, st)
			return
		}
		msgs = a.takeInbox(r, msgs)
		var offer []llm.Tool
		if turn < limit {
			offer = specs // the last turn must answer in text
		}
		reply, err := a.modelTurn(ctx, r, st, &msgs, offer)
		if err != nil {
			if ctx.Err() != nil {
				a.ended(ctx, r, st)
				return
			}
			a.failPartial(r, st, "Model request", modelError(err))
			return
		}
		if len(reply.ToolCalls) == 0 {
			content := st.prefix + reply.Content
			if r.closeIfEmpty() {
				a.answer(ctx, r, st, content)
				return
			}
			// New messages arrived while the model answered: keep this answer
			// and go on so the model replies to them. That turn is free.
			if strings.TrimSpace(content) != "" {
				if _, err := a.saveAssistant(r, st.msgID, strings.TrimSpace(content)); err != nil {
					a.fail(r, "", "could not save the answer")
					return
				}
				msgs = append(msgs, llm.Message{Role: "assistant", Content: reply.Content})
			}
			st = &bubble{msgID: randomHex(16)}
			limit++
			continue
		}
		if turn == limit {
			a.failPartial(r, st, "Step limit", fmt.Sprintf("stopped after %d steps without a final answer", limit))
			return
		}
		calls := reply.ToolCalls
		if len(calls) > maxCallsPerRun {
			calls = calls[:maxCallsPerRun]
		}
		reply.Role = "assistant"
		reply.ToolCalls = calls
		msgs = append(msgs, reply)
		for _, tc := range calls {
			if ctx.Err() != nil {
				a.ended(ctx, r, st)
				return
			}
			stepID := a.nextStepID(r)
			title, detail := tools.Describe(tc.Name, tc.Arguments)
			if tc.Name == "view_image" {
				title = "Viewing an image"
			}
			started := time.Now()
			a.step(r, stepID, title, "running", tc.Name, detail, started)
			text, file, terr := a.callTool(ctx, r, env, conn, tc)
			if ctx.Err() != nil {
				a.step(r, stepID, title, "error", tc.Name, "cancelled", started)
				a.ended(ctx, r, st)
				return
			}
			state := "done"
			if terr != nil {
				state = "error"
				text = "Error: " + terr.Error()
				detail = clip(terr.Error(), 300)
			}
			a.step(r, stepID, title, state, tc.Name, detail, started)
			stepsDone++
			n := stepsDone
			a.patch(r, contracts.TaskPatch{StepsDone: &n})
			if file != nil {
				a.emit(r, wire.KindFile, map[string]any{"task_id": t.ID, "file": wire.FileOf(*file)})
			}
			msgs = append(msgs, llm.Message{Role: "tool", ToolCallID: tc.ID, Name: tc.Name, Content: clip(text, maxToolResult)})
		}
		if len(r.pending) > 0 {
			parts := append([]llm.Part{llm.TextPart("Image(s) from the tool call above:")}, r.pending...)
			msgs = append(msgs, llm.Message{Role: "user", Parts: parts})
			r.pending = nil
		}
	}
}

func (a *Agent) nextStepID(r *run) string {
	r.stepN++
	return fmt.Sprintf("%s-%d", r.in.Task.ID, r.stepN)
}

// takeInbox appends the user messages sent during the run to msgs.
func (a *Agent) takeInbox(r *run, msgs []llm.Message) []llm.Message {
	for _, m := range r.drain() {
		if strings.TrimSpace(m.Content) == "" || (m.ID != "" && r.histIDs[m.ID]) {
			continue
		}
		msgs = append(msgs, llm.Message{Role: "user", Content: m.Content})
		a.step(r, a.nextStepID(r), "Got your new message", "done", "", clip(m.Content, 120), time.Now())
	}
	return msgs
}

// bubble is the assistant message being streamed to the user: the text shown
// so far (earlier turns and committed parts) plus the current attempt.
type bubble struct {
	msgID  string
	shown  string          // committed text in the bubble
	cur    strings.Builder // text of the attempt in flight
	prefix string          // shown before the final answer (non-vision note)
}

func (b *bubble) partial() string { return strings.TrimSpace(b.shown + b.cur.String()) }

func (b *bubble) commit() {
	b.shown += b.cur.String()
	b.cur.Reset()
}

func (a *Agent) delta(r *run, b *bubble, text string) {
	a.emit(r, wire.KindDelta, map[string]any{"task_id": r.in.Task.ID, "message_id": b.msgID, "text": text})
}

// discard drops the text of the attempt in flight: the browser resets the
// bubble ("reset": true) and gets the committed text again.
func (a *Agent) discard(r *run, b *bubble) {
	b.cur.Reset()
	a.emit(r, wire.KindDelta, map[string]any{"task_id": r.in.Task.ID, "message_id": b.msgID, "text": "", "reset": true})
	if b.shown != "" {
		a.delta(r, b, b.shown)
	}
}

const (
	continueNote  = "Your previous reply was cut off by the output length limit. Continue exactly where it stopped: do not repeat anything and do not start over."
	emptyNote     = "Your previous reply was empty. Reply now: answer the user's request in plain text, or call a tool if you need one."
	maxBumpTokens = 32768 // output budget of the retry after reasoning used the whole budget
	truncCallNote = "Your previous reply was cut off by the output length limit while writing a tool call, so the call was lost. " +
		"Try again with a more compact call: keep the file shorter, or split the content across several smaller create_file calls."
)

// modelTurn asks the model for one reply. It retries dropped streams, falls
// back to other models, continues answers cut off by the token limit and
// retries a tool call that was cut off once.
func (a *Agent) modelTurn(ctx context.Context, r *run, b *bubble, msgs *[]llm.Message, offer []llm.Tool) (llm.Message, error) {
	build := func(extra ...llm.Message) func() llm.Request {
		return func() llm.Request {
			m := *msgs
			if len(extra) > 0 {
				m = append(append([]llm.Message(nil), m...), extra...)
			}
			return llm.Request{Model: r.in.Model, Messages: m, Tools: offer, MaxTokens: llm.ClampMaxTokens(r.in.Model, maxTokens), ReasoningEffort: modeEffort(r.in.Task.Mode)}
		}
	}
	reply, err := a.streamRetry(ctx, r, b, msgs, build())
	if err != nil {
		return reply, err
	}
	if len(reply.ToolCalls) > 0 && reply.Truncated() {
		a.discard(r, b)
		a.step(r, a.nextStepID(r), "The reply was cut off, asking for a shorter one", "done", "", "", time.Now())
		reply, err = a.streamRetry(ctx, r, b, msgs, build(llm.Message{Role: "user", Content: truncCallNote}))
		if err != nil {
			return reply, err
		}
	}
	for i := 0; i < maxContinues && reply.Truncated() && len(reply.ToolCalls) == 0 && reply.Content != ""; i++ {
		text := reply.Content
		b.commit()
		more, err := a.streamRetry(ctx, r, b, msgs, build(
			llm.Message{Role: "assistant", Content: text}, llm.Message{Role: "user", Content: continueNote}))
		if err != nil {
			if llm.KindOf(err) != llm.KindNone && ctx.Err() == nil {
				// The continuation came back empty: the text so far is the answer.
				reply = llm.Message{Role: "assistant", Content: text, StopReason: llm.StopEnd}
				break
			}
			return llm.Message{Role: "assistant", Content: text}, err
		}
		more.Content = text + more.Content
		reply = more
	}
	b.commit()
	return reply, nil
}

// streamRetry streams one request, retrying retryable failures: up to
// len(retryBackoff) times on the same model for a dropped stream (the last
// retry on the first fallback model when there is one), and straight on the
// fallback models for HTTP failures the gateway already retried. A model that
// rejects images is retried once without them.
func (a *Agent) streamRetry(ctx context.Context, r *run, b *bubble, msgs *[]llm.Message, build func() llm.Request) (llm.Message, error) {
	retries := 0
	var (
		nudge     bool // retry after an empty reply: add a short user note
		bump      bool // retry after reasoning ate the budget: more tokens, low effort
		emptyDone bool // the same-model empty retry was used on this model
		truncDone bool
	)
	for {
		req := build()
		if nudge {
			req.Messages = append(append([]llm.Message(nil), req.Messages...), llm.Message{Role: "user", Content: emptyNote})
		}
		if bump {
			req.MaxTokens = llm.ClampMaxTokens(r.in.Model, min(req.MaxTokens*2, maxBumpTokens))
			req.ReasoningEffort = "low"
		}
		reply, err := a.streamOnce(ctx, r, b, req)
		if err == nil {
			return reply, nil
		}
		if ctx.Err() != nil {
			return reply, err
		}
		if !r.noVision && llm.HasImages(req.Messages) && visionRejected(err) {
			// The model has no vision: retry once without the images.
			r.noVision = true
			*msgs = stripImages(*msgs)
			r.pending = nil
			a.discard(r, b)
			b.prefix = noVisionNote
			b.shown += noVisionNote
			a.delta(r, b, noVisionNote)
			continue
		}
		switch kind := llm.KindOf(err); kind {
		case llm.KindEmpty, llm.KindTruncatedReasoning:
			// Same model once (with a nudge, or a bigger budget), then a fallback.
			if kind == llm.KindEmpty && !emptyDone {
				emptyDone, nudge = true, true
				a.discard(r, b)
				a.step(r, a.nextStepID(r), "The model returned nothing, retrying", "done", "", clip(modelError(err), 300), time.Now())
				continue
			}
			if kind == llm.KindTruncatedReasoning && !truncDone {
				truncDone, bump = true, true
				a.discard(r, b)
				a.step(r, a.nextStepID(r), "The model ran out of room while thinking, retrying with more room", "done", "", clip(modelError(err), 300), time.Now())
				continue
			}
			failed := r.in.Model
			fb, ok := a.switchModel(r)
			if !ok {
				what := "an empty reply twice"
				if kind == llm.KindTruncatedReasoning {
					what = "no answer twice (it used all its output on thinking)"
				}
				return reply, &llm.Error{Kind: kind, Message: fmt.Sprintf(
					"%s returned %s and no fallback model is configured. Try another model or add a second key.", failed, what)}
			}
			a.discard(r, b)
			a.step(r, a.nextStepID(r), "The model returned nothing, switching to "+fb, "done", "", clip(modelError(err), 300), time.Now())
			nudge, bump, emptyDone, truncDone = false, false, false, false
			continue
		case llm.KindRefused, llm.KindFiltered:
			fb, ok := a.switchModel(r)
			if !ok {
				return reply, &llm.Error{Kind: kind, Message: "The model declined to answer (" + refusalReason(err) + ")."}
			}
			a.discard(r, b)
			a.step(r, a.nextStepID(r), "The model declined, switching to "+fb, "done", "", clip(modelError(err), 300), time.Now())
			nudge, bump, emptyDone, truncDone = false, false, false, false
			continue
		}
		if !llm.IsRetryable(err) {
			return reply, err
		}
		var le *llm.Error
		httpLevel := errors.As(err, &le) && le.Status != 0
		if httpLevel || retries >= len(retryBackoff) {
			fb, ok := a.switchModel(r)
			if !ok {
				return reply, err
			}
			a.discard(r, b)
			a.step(r, a.nextStepID(r), "The model is unavailable, switching to "+fb, "done", "", clip(modelError(err), 300), time.Now())
			retries = len(retryBackoff)
			continue
		}
		retries++
		title := fmt.Sprintf("Connection dropped, retrying (%d/%d)", retries, len(retryBackoff))
		if retries == len(retryBackoff) {
			if fb, ok := a.switchModel(r); ok {
				title += " with " + fb
			}
		}
		a.discard(r, b)
		a.step(r, a.nextStepID(r), title, "done", "", clip(modelError(err), 300), time.Now())
		select {
		case <-ctx.Done():
			return llm.Message{}, ctx.Err()
		case <-time.After(retryBackoff[retries-1]):
		}
	}
}

// refusalReason is the provider's reason for a refusal or filtered reply,
// without the "provider: " prefix.
func refusalReason(err error) string {
	var le *llm.Error
	msg := err.Error()
	if errors.As(err, &le) {
		msg = le.Message
	}
	if i := strings.Index(msg, ": "); i >= 0 && i < 24 {
		msg = msg[i+2:]
	}
	return clip(redact(msg), 200)
}

// switchModel moves the run to its next usable fallback model and records it
// on the task; it returns the new model name.
func (a *Agent) switchModel(r *run) (string, bool) {
	for r.fbNext < len(r.in.Fallbacks) {
		fb := r.in.Fallbacks[r.fbNext]
		r.fbNext++
		if fb.Client == nil || fb.Model == "" {
			continue
		}
		r.in.Client, r.in.Model = fb.Client, fb.Model
		m := fb.Model
		a.patch(r, contracts.TaskPatch{Model: &m})
		return fb.Model, true
	}
	return "", false
}

// streamOnce runs one model call, streaming its text into the bubble.
func (a *Agent) streamOnce(ctx context.Context, r *run, b *bubble, req llm.Request) (llm.Message, error) {
	co := newCoalescer(func(text string) { a.delta(r, b, text) })
	tco := newCoalescer(func(text string) { a.thinkingDelta(r, b, text) })
	reply, _, err := r.in.Client.Stream(ctx, req, func(d llm.Delta) error {
		if d.Thinking != "" {
			// Shown live, never saved as the answer.
			tco.add(d.Thinking)
		}
		if d.Text != "" {
			b.cur.WriteString(d.Text)
			co.add(d.Text)
		}
		return ctx.Err()
	})
	co.flush()
	tco.flush()
	if err == nil && len(reply.ToolCalls) == 0 && strings.TrimSpace(reply.Content) == "" {
		// A client that did not classify the empty reply itself.
		e := &llm.Error{Kind: llm.KindEmpty, Message: "the model returned an empty reply"}
		if reply.Truncated() {
			e.Kind = llm.KindTruncatedReasoning
			e.Message = "the output limit was reached before the model wrote an answer"
		}
		return reply, e
	}
	return reply, err
}

// thinkingDelta streams a chunk of the model's reasoning to the browser, in a
// separate channel so it never lands in the answer bubble.
func (a *Agent) thinkingDelta(r *run, b *bubble, text string) {
	a.emit(r, wire.KindDelta, map[string]any{"task_id": r.in.Task.ID, "message_id": b.msgID, "text": text, "channel": "thinking"})
}
func (a *Agent) callTool(ctx context.Context, r *run, env tools.Env, conn []connectortools.Tool, tc llm.ToolCall) (string, *files.File, error) {
	if tc.ArgsError != "" {
		// Truncated or malformed arguments: never run the tool on a guessed {}.
		return "", nil, fmt.Errorf("tool call rejected: %s; call it again with a complete JSON object", tc.ArgsError)
	}
	if txt, ok, ferr := a.fleetCall(ctx, r, tc.Name, tc.Arguments); ok {
		return txt, nil, ferr
	}
	if txt, ok, ferr := a.botMsgCall(ctx, r, tc.Name, tc.Arguments); ok {
		return txt, nil, ferr
	}
	if tc.Name == transcribe.ToolName {
		if a.cfg.Files == nil {
			return "", nil, fmt.Errorf("unknown tool %q", tc.Name)
		}
		txt, err := a.transcribeAudio(ctx, r, tc.Arguments)
		return txt, nil, err
	}
	if tc.Name == "read_file" || tc.Name == "view_image" {
		var fa struct {
			FileID string `json:"file_id"`
		}
		_ = json.Unmarshal(tc.Arguments, &fa)
		if txt, ok, err := a.viewImage(ctx, r, fa.FileID); ok {
			return txt, nil, err
		}
		if tc.Name == "view_image" {
			return "", nil, errors.New("that file is not an image; use read_file")
		}
	}
	if !tools.Known(tc.Name) {
		for i := range conn {
			if conn[i].Name == tc.Name {
				return a.callConnector(ctx, r, conn[i], tc)
			}
		}
		return "", nil, fmt.Errorf("unknown tool %q", tc.Name)
	}
	args := tc.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	cctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	res, err := a.cfg.Tools.Call(cctx, env, tc.Name, args)
	if err != nil {
		return "", nil, errors.New(redact(err.Error()))
	}
	return res.Text, res.File, nil
}

// answer stores the final assistant message and completes the task.
// saveAssistant stores and announces an assistant message of the run.
func (a *Agent) saveAssistant(r *run, msgID, content string) (contracts.Message, error) {
	t := r.in.Task
	m := contracts.Message{ID: msgID, ThreadID: t.ThreadID, Role: "assistant", Content: content, TaskID: t.ID, CreatedAt: a.cfg.Now().UTC(),
		AuthorKind: contracts.AuthorBot, AuthorBotID: t.BotID}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(a.base), 15*time.Second)
	defer cancel()
	if err := a.cfg.Store.SaveMessage(sctx, t.UserID, m); err != nil {
		log.Printf("cloudagent: save answer of %s: %v", t.ID, err)
		return m, err
	}
	botrun.SetPreview(sctx, a.cfg.Store, t.UserID, t.ThreadID, content)
	a.emit(r, wire.KindMessage, wire.MessageOf(m))
	if a.cfg.Memory != nil {
		a.cfg.Memory.IndexMessage(sctx, t.UserID, m)
	}
	return m, nil
}

// answer stores the final assistant message and completes the task.
func (a *Agent) answer(ctx context.Context, r *run, b *bubble, content string) {
	t := r.in.Task
	msgID := b.msgID
	r.close()
	content = strings.TrimSpace(content)
	if content == "" {
		// Keep any narration the user already saw before failing.
		a.failPartial(r, b, "Model request", "the model returned an empty answer")
		return
	}
	if _, err := a.saveAssistant(r, msgID, content); err != nil {
		a.fail(r, "", "could not save the answer")
		return
	}
	if _, ok := a.finish(r, contracts.TaskDone, ""); !ok {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(a.base), 15*time.Second)
	defer cancel()
	summary := clip(content, summaryChars)
	if nt, err := a.cfg.Store.SetTaskSummary(sctx, t.UserID, t.ID, summary); err == nil {
		a.emit(r, wire.KindTaskUpdate, r.wireTask(nt))
		if a.cfg.Memory != nil {
			a.cfg.Memory.IndexSummary(sctx, t.UserID, nt, summary)
		}
	}
}

// fail reports a readable step error (when title is set) and fails the task.
func (a *Agent) fail(r *run, title, msg string) {
	r.close()
	if title != "" {
		a.step(r, fmt.Sprintf("%s-err", r.in.Task.ID), title, "error", "", clip(msg, 300), time.Now())
	}
	a.finish(r, contracts.TaskFailed, msg)
}

// keepPartial saves the text the user already saw in the bubble as an
// assistant message, so it is not lost when the run ends early.
func (a *Agent) keepPartial(r *run, b *bubble) {
	r.close()
	if b == nil {
		return
	}
	if p := b.partial(); p != "" {
		_, _ = a.saveAssistant(r, b.msgID, p)
	}
}

// failPartial is fail after keeping the partial answer.
func (a *Agent) failPartial(r *run, b *bubble, title, msg string) {
	a.keepPartial(r, b)
	a.fail(r, title, msg)
}

// ended finishes a run whose context ended: stopped by the user, timed out, or
// the hub is shutting down. Text already shown is kept.
func (a *Agent) ended(ctx context.Context, r *run, b *bubble) {
	a.keepPartial(r, b)
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errStopped):
		a.finish(r, contracts.TaskStopped, "")
	case errors.Is(cause, errTimeout):
		a.fail(r, "Time limit", fmt.Sprintf("stopped after %d minutes", int(MaxDuration/time.Minute)))
	default:
		// The hub is shutting down (a redeploy). The task stays unfinished on purpose: the next
		// hub process continues it (httpapi resumeCloudTasks), so the user sees a pause, not a failure.
		// The marker tells the next process this task is free to continue (a task without it may
		// still be running in another hub process during a rolling deploy).
		mark := InterruptedMarker
		a.patch(r, contracts.TaskPatch{Error: &mark})
		a.step(r, fmt.Sprintf("%s-pause-%d", r.in.Task.ID, time.Now().Unix()), "Synus is updating; this continues in a moment", "done", "",
			"The work pauses while Synus restarts and picks up where it left off.", time.Now())
	}
}

// coalescer batches small deltas to keep the event log compact.
type coalescer struct {
	mu     sync.Mutex
	buf    strings.Builder
	last   time.Time
	emitFn func(string)
}

func newCoalescer(f func(string)) *coalescer { return &coalescer{emitFn: f, last: time.Now()} }

func (c *coalescer) add(s string) {
	c.mu.Lock()
	c.buf.WriteString(s)
	if c.buf.Len() >= 64 || time.Since(c.last) >= 80*time.Millisecond {
		out := c.buf.String()
		c.buf.Reset()
		c.last = time.Now()
		c.mu.Unlock()
		c.emitFn(out)
		return
	}
	c.mu.Unlock()
}

func (c *coalescer) flush() {
	c.mu.Lock()
	out := c.buf.String()
	c.buf.Reset()
	c.last = time.Now()
	c.mu.Unlock()
	if out != "" {
		c.emitFn(out)
	}
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_\-]{8,}`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_\-]{20,}`),
	regexp.MustCompile(`(?i)((?:api[_-]?)?key|token|secret)=[^&\s"']+`),
	regexp.MustCompile(`(?i)(x-api-key|authorization)"?\s*[:=]\s*"?[^\s",}]+`),
}

// redact removes anything that looks like key material from text shown to
// users or the model.
func redact(s string) string {
	for _, p := range secretPatterns {
		s = p.ReplaceAllString(s, "[redacted]")
	}
	return s
}

// modelError turns a provider/gateway error into a readable message without
// key material.
func modelError(err error) string {
	if llm.KindOf(err) != llm.KindNone {
		var le *llm.Error
		if errors.As(err, &le) && (strings.Contains(le.Message, "no fallback") || strings.HasPrefix(le.Message, "The model declined")) {
			return le.Message
		}
		if llm.KindOf(err) == llm.KindRefused || llm.KindOf(err) == llm.KindFiltered {
			return "The model declined to answer (" + refusalReason(err) + ")."
		}
		return "The model returned an empty reply."
	}
	raw := redact(err.Error())
	l := strings.ToLower(raw)
	switch {
	case strings.Contains(l, "401") || strings.Contains(l, "unauthorized") || strings.Contains(l, "invalid api key") ||
		strings.Contains(l, "incorrect api key") || strings.Contains(l, "403") || strings.Contains(l, "permission"):
		return "The model provider rejected the API key. Check the key in Settings."
	case strings.Contains(l, "429") || strings.Contains(l, "rate limit") || strings.Contains(l, "quota"):
		return "The model provider is rate limiting this key or its quota is used up. Try again later."
	case strings.Contains(l, "context deadline") || strings.Contains(l, "timeout"):
		return "The model provider did not answer in time."
	}
	return "The model request failed: " + clip(raw, 240)
}

// Active is the number of runs the user has in flight.
func (a *Agent) Active(userID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.perUsr[userID]
}

// resumeNote is added to the system prompt of a run that continues after a hub restart.
const resumeNote = "Note: Synus was updated while you were working on the user's latest request, and your work was interrupted. " +
	"Continue that same request now from where you stopped: your earlier reply text (if any) is in the history above, so do not repeat it " +
	"or start over, and do not mention the interruption unless it matters. Tool results from before the update are gone: re-check only what you need, " +
	"and never repeat an action that changes something outside Synus (sending a message or email, posting, buying, deleting) without first checking it did not already happen."

// InterruptedMarker is the error text of a cloud task a hub shutdown paused (status stays
// running): the next hub process continues exactly these (httpapi cloud_resume.go).
const InterruptedMarker = "synus:interrupted-by-restart"
