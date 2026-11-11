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
	"github.com/synus/hub/internal/tools"
	"github.com/synus/hub/internal/transcribe"
	"github.com/synus/hub/internal/wire"
)

// Limits from the contract.
const (
	NodeID      = "cloud"
	MaxSteps    = 12
	MaxDuration = 10 * time.Minute
	MaxPerUser  = 2

	maxHistory     = 40
	maxToolResult  = 30000
	maxCallsPerRun = 6 // tool calls executed per model turn
	toolTimeout    = 90 * time.Second
	maxTokens      = 4096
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
	// Transcribe resolves the user's transcription provider for the
	// transcribe_audio tool (offered only when Files is set). Optional: nil
	// means the tool tells the user to add an OpenAI or Groq key.
	Transcribe TranscribeResolver
	// ApprovalWait overrides the 10 minute approval wait (tests).
	ApprovalWait time.Duration
	// MaxDuration overrides the 10 minute wall-clock limit (tests).
	MaxDuration time.Duration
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
}

type run struct {
	images   llm.ImageBudget // images shown to the model in this run
	pending  []llm.Part      // images queued by read_file/view_image for the next call
	noVision bool            // the model rejected images
	in       Input
	cancel   context.CancelCauseFunc
	clock    *clock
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
	a.emit(r, wire.KindTaskUpdate, wire.TaskOf(t))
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
	if _, ok := a.patch(r, contracts.TaskPatch{Status: &running}); !ok {
		return // stopped or deleted before it began
	}

	msgs, err := a.conversation(ctx, r)
	if err != nil {
		a.fail(r, "", "could not load the conversation")
		return
	}
	var specs []llm.Tool
	for _, s := range a.cfg.Tools.Specs() {
		specs = append(specs, llm.Tool{Name: s.Name, Description: s.Description, Parameters: s.Parameters})
	}
	if a.cfg.Files != nil {
		specs = append(specs, viewImageSpec, transcribeTool())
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
	msgID := randomHex(16)
	stepN := 0
	stepsDone := 0
	prefix := "" // shown before the answer (non-vision note)

	for turn := 1; turn <= MaxSteps; turn++ {
		if ctx.Err() != nil {
			a.ended(ctx, r)
			return
		}
		req := llm.Request{Model: r.in.Model, Messages: msgs, MaxTokens: maxTokens}
		if turn < MaxSteps {
			req.Tools = specs // the last turn must answer in text
		}
		attempt := func() (llm.Message, error) {
			co := newCoalescer(func(text string) {
				a.emit(r, wire.KindDelta, map[string]any{"task_id": t.ID, "message_id": msgID, "text": text})
			})
			reply, _, err := r.in.Client.Stream(ctx, req, func(d llm.Delta) error {
				if d.Text != "" {
					co.add(d.Text)
				}
				return ctx.Err()
			})
			co.flush()
			return reply, err
		}
		reply, err := attempt()
		if err != nil && ctx.Err() == nil && !r.noVision && llm.HasImages(msgs) && visionRejected(err) {
			// The model has no vision: retry once without the images.
			r.noVision = true
			msgs = stripImages(msgs)
			req.Messages = msgs
			r.pending = nil
			prefix = noVisionNote
			a.emit(r, wire.KindDelta, map[string]any{"task_id": t.ID, "message_id": msgID, "text": noVisionNote})
			reply, err = attempt()
		}
		if err != nil {
			if ctx.Err() != nil {
				a.ended(ctx, r)
				return
			}
			a.fail(r, "Model request", modelError(err))
			return
		}
		if len(reply.ToolCalls) == 0 {
			a.answer(ctx, r, msgID, prefix+reply.Content)
			return
		}
		if turn == MaxSteps {
			a.fail(r, "Step limit", fmt.Sprintf("stopped after %d steps without a final answer", MaxSteps))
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
				a.ended(ctx, r)
				return
			}
			stepN++
			stepID := fmt.Sprintf("%s-%d", t.ID, stepN)
			title, detail := tools.Describe(tc.Name, tc.Arguments)
			if tc.Name == "view_image" {
				title = "Viewing an image"
			}
			started := time.Now()
			a.step(r, stepID, title, "running", tc.Name, detail, started)
			text, file, terr := a.callTool(ctx, r, env, conn, tc)
			if ctx.Err() != nil {
				a.step(r, stepID, title, "error", tc.Name, "cancelled", started)
				a.ended(ctx, r)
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

func (a *Agent) callTool(ctx context.Context, r *run, env tools.Env, conn []connectortools.Tool, tc llm.ToolCall) (string, *files.File, error) {
	if tc.ArgsError != "" {
		// Truncated or malformed arguments: never run the tool on a guessed {}.
		return "", nil, fmt.Errorf("tool call rejected: %s; call it again with a complete JSON object", tc.ArgsError)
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
func (a *Agent) answer(ctx context.Context, r *run, msgID, content string) {
	t := r.in.Task
	content = strings.TrimSpace(content)
	if content == "" {
		a.fail(r, "Model request", "the model returned an empty answer")
		return
	}
	m := contracts.Message{ID: msgID, ThreadID: t.ThreadID, Role: "assistant", Content: content, TaskID: t.ID, CreatedAt: a.cfg.Now().UTC()}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(a.base), 15*time.Second)
	defer cancel()
	if err := a.cfg.Store.SaveMessage(sctx, t.UserID, m); err != nil {
		log.Printf("cloudagent: save answer of %s: %v", t.ID, err)
		a.fail(r, "", "could not save the answer")
		return
	}
	a.emit(r, wire.KindMessage, wire.MessageOf(m))
	if a.cfg.Memory != nil {
		a.cfg.Memory.IndexMessage(sctx, t.UserID, m)
	}
	if _, ok := a.finish(r, contracts.TaskDone, ""); !ok {
		return
	}
	summary := clip(content, summaryChars)
	if nt, err := a.cfg.Store.SetTaskSummary(sctx, t.UserID, t.ID, summary); err == nil {
		a.emit(r, wire.KindTaskUpdate, wire.TaskOf(nt))
		if a.cfg.Memory != nil {
			a.cfg.Memory.IndexSummary(sctx, t.UserID, nt, summary)
		}
	}
}

// fail reports a readable step error (when title is set) and fails the task.
func (a *Agent) fail(r *run, title, msg string) {
	if title != "" {
		a.step(r, fmt.Sprintf("%s-err", r.in.Task.ID), title, "error", "", clip(msg, 300), time.Now())
	}
	a.finish(r, contracts.TaskFailed, msg)
}

// ended finishes a run whose context ended: stopped by the user, timed out, or
// the hub is shutting down.
func (a *Agent) ended(ctx context.Context, r *run) {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errStopped):
		a.finish(r, contracts.TaskStopped, "")
	case errors.Is(cause, errTimeout):
		a.fail(r, "Time limit", fmt.Sprintf("stopped after %d minutes", int(MaxDuration/time.Minute)))
	default:
		a.finish(r, contracts.TaskFailed, "the hub restarted while the task was running")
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
