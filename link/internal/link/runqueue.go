package link

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/hermes"
)

// Server capacity, queue instead of fail (docs/autonomy-contract.md 6.1). When the agent answers a
// run start with "at capacity" (429 at gateway.api_server.max_concurrent_runs, or 503 while it
// drains for a restart) the run is not failed: it waits in a FIFO queue on this link, the hub is
// told the task is queued ("Waiting for a free slot on <server>"), and the head of the queue is
// retried whenever one of this link's runs ends and every RunQueueRetry. After RunQueueMaxWait
// the task fails with a clear message. A new run never overtakes runs already waiting.

// Env overrides (server constants).
const (
	RunQueueRetryEnv   = "SYNUS_RUN_QUEUE_RETRY"    // Go duration, default 15s
	RunQueueMaxWaitEnv = "SYNUS_RUN_QUEUE_MAX_WAIT" // Go duration, default 6h
	RunQueueMaxLenEnv  = "SYNUS_RUN_QUEUE_MAX"      // waiting runs per server, default 2000
	AgentMaxRunsEnv    = "SYNUS_AGENT_MAX_RUNS"     // the agent's run cap when config.yaml cannot be read
)

const (
	defaultRunQueueRetry   = 15 * time.Second
	defaultRunQueueMaxWait = 6 * time.Hour
	defaultRunQueueMaxLen  = 2000
	agentDefaultMaxRuns    = 10 // the agent's own default for max_concurrent_runs
)

// Capacity is this server's load for the heartbeat
// (capacity: {max_runs, running, queued, max_helpers, helpers_running}).
type Capacity struct {
	MaxRuns        int `json:"max_runs"`        // the agent's concurrent-run cap (0 = no cap)
	Running        int `json:"running"`         // runs this link has started or is starting on the agent
	Queued         int `json:"queued"`          // runs waiting here for a free slot
	MaxHelpers     int `json:"max_helpers"`     // helpers one task may have tracked (SYNUS_MAX_HELPERS_PER_TASK)
	HelpersRunning int `json:"helpers_running"` // helpers working or waiting on a tool, all tasks
}

// Capacity reports the current run load (heartbeat builder).
func (h *Handler) Capacity() Capacity {
	q := h.runQ()
	q.mu.Lock()
	queued := len(q.items)
	learned := q.maxRuns
	q.mu.Unlock()
	h.mu.Lock()
	n := len(h.tasks)
	h.mu.Unlock()
	running := n - queued
	if running < 0 {
		running = 0
	}
	return Capacity{MaxRuns: h.agentMaxRuns(learned), Running: running, Queued: queued,
		MaxHelpers: maxAgentsPerTask, HelpersRunning: h.helpersRunning()}
}

type runQueue struct {
	mu      sync.Mutex
	items   []*queuedRun
	looping bool
	kick    chan struct{}
	maxRuns int // last cap the agent named in a busy answer (0 = not seen)
	cfgAt   time.Time
	cfgMax  int // max_concurrent_runs read from config.yaml (-1 = unknown)
}

type queuedRun struct {
	t        *taskState
	rr       hermes.RunRequest
	since    time.Time
	inflight bool // the dispatcher is calling StartRun for it right now
	done     chan queueResult
}

type queueResult struct {
	runID   string
	err     error
	stopped bool
}

var runQueues sync.Map // *Handler -> *runQueue

func (h *Handler) runQ() *runQueue {
	if v, ok := runQueues.Load(h); ok {
		return v.(*runQueue)
	}
	v, _ := runQueues.LoadOrStore(h, &runQueue{kick: make(chan struct{}, 1), cfgMax: -1})
	return v.(*runQueue)
}

func rqDuration(env string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(env))); err == nil && d > 0 {
		return d
	}
	return def
}

func rqInt(env string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(env))); err == nil && n > 0 {
		return n
	}
	return def
}

// agentMaxRuns is the agent's run cap: the one it last named, else config.yaml
// (gateway.api_server.max_concurrent_runs), else SYNUS_AGENT_MAX_RUNS, else the agent default.
func (h *Handler) agentMaxRuns(learned int) int {
	if learned > 0 {
		return learned
	}
	q := h.runQ()
	q.mu.Lock()
	if time.Since(q.cfgAt) > time.Minute {
		q.cfgAt = time.Now()
		q.cfgMax = readMaxConcurrentRuns(h.Home)
	}
	n := q.cfgMax
	q.mu.Unlock()
	if n >= 0 {
		return n
	}
	return rqInt(AgentMaxRunsEnv, agentDefaultMaxRuns)
}

// readMaxConcurrentRuns reads gateway.api_server.max_concurrent_runs from the agent's config.yaml
// (-1 when the file or the key is missing; 0 means the agent has no cap).
func readMaxConcurrentRuns(home string) int {
	if home == "" {
		return -1
	}
	b, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		return -1
	}
	var cfg struct {
		Gateway struct {
			APIServer struct {
				MaxConcurrentRuns *int `yaml:"max_concurrent_runs"`
			} `yaml:"api_server"`
		} `yaml:"gateway"`
	}
	if yaml.Unmarshal(b, &cfg) != nil || cfg.Gateway.APIServer.MaxConcurrentRuns == nil {
		return -1
	}
	if n := *cfg.Gateway.APIServer.MaxConcurrentRuns; n > 0 {
		return n
	}
	return 0
}

func (q *runQueue) learn(err error) {
	if n := hermes.MaxRunsFrom(err); n > 0 {
		q.mu.Lock()
		q.maxRuns = n
		q.mu.Unlock()
	}
}

// serverLabel names this server in user-facing queue text.
func (h *Handler) serverLabel() string {
	if n, err := os.Hostname(); err == nil && strings.TrimSpace(n) != "" {
		return strings.TrimSpace(n)
	}
	return firstNonEmpty(h.NodeID, "this server")
}

// kickRunQueue retries the head of the queue now (a run just ended, so a slot may be free).
func (h *Handler) kickRunQueue() {
	v, ok := runQueues.Load(h)
	if !ok {
		return
	}
	q := v.(*runQueue)
	select {
	case q.kick <- struct{}{}:
	default:
	}
}

// errQueueFull: the local queue itself is full (SYNUS_RUN_QUEUE_MAX); the hub gets a clear failure.
var errQueueFull = errors.New("queue full")

// startRun admits rr on the agent, queueing it while the agent is at capacity. acked is true when
// the run frame was already acked (as queued) so the caller must not ack it again.
func (h *Handler) startRun(f Frame, t *taskState, rr hermes.RunRequest) (runID string, acked bool, stopped bool, err error) {
	q := h.runQ()
	q.mu.Lock()
	ahead := len(q.items)
	q.mu.Unlock()
	if ahead == 0 {
		ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
		runID, err = h.startAgentRun(ctx, t, rr, time.Time{}) // bypassgrant.go: grant per start call
		cancel()
		if err == nil || !hermes.IsBusy(err) {
			return runID, false, false, err
		}
		q.learn(err)
	}
	item, pos, qerr := h.enqueueRun(q, t, rr)
	if qerr != nil {
		return "", false, false, fmt.Errorf("%d runs are already waiting for a free slot on %s; try again later", pos, h.serverLabel())
	}
	text := "Waiting for a free slot on " + h.serverLabel()
	maxRuns := h.agentMaxRuns(q.maxRunsLocked())
	h.Log.Info("agent at capacity; run queued", "task_id", t.taskID, "position", pos, "max_runs", maxRuns,
		"retry_every", rqDuration(RunQueueRetryEnv, defaultRunQueueRetry).String())
	h.sendOrQueue(TypeEvent, h.queuedEvent(t, text, pos))
	h.sendStream(event(t, KindStep, map[string]any{
		"step_id": "queue-" + t.taskID, "title": text, "state": "running", "tool": "",
		"detail":     fmt.Sprintf("All %d run slots are busy. This task starts by itself as soon as one frees up (position %d in line).", maxRuns, pos),
		"elapsed_ms": 0,
	}))
	h.ack(f, nil, map[string]any{"queued": true, "queue_position": pos, "status_text": text})
	var res queueResult
	select {
	case res = <-item.done:
	case <-h.base().Done():
		return "", true, false, errors.New("the link stopped while the task was waiting for a free slot")
	}
	if res.err == nil && !res.stopped {
		h.sendStream(event(t, KindStep, map[string]any{
			"step_id": "queue-" + t.taskID, "title": "Got a free slot on " + h.serverLabel(), "state": "done", "tool": "",
			"detail": "Waited " + time.Since(item.since).Round(time.Second).String(), "elapsed_ms": time.Since(item.since).Milliseconds(),
		}))
	}
	return res.runID, true, res.stopped, res.err
}

func (q *runQueue) maxRunsLocked() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.maxRuns
}

// enqueueRun appends to the FIFO and makes sure the dispatcher runs; pos is 1-based.
func (h *Handler) enqueueRun(q *runQueue, t *taskState, rr hermes.RunRequest) (*queuedRun, int, error) {
	item := &queuedRun{t: t, rr: rr, since: time.Now(), done: make(chan queueResult, 1)}
	q.mu.Lock()
	if len(q.items) >= rqInt(RunQueueMaxLenEnv, defaultRunQueueMaxLen) {
		n := len(q.items)
		q.mu.Unlock()
		h.Log.Warn("run queue is full", "task_id", t.taskID, "waiting", n)
		return nil, n, errQueueFull
	}
	q.items = append(q.items, item)
	pos := len(q.items)
	start := !q.looping
	q.looping = true
	q.mu.Unlock()
	if start {
		go h.runQueueLoop(q)
	} else {
		h.kickRunQueue()
	}
	return item, pos, nil
}

// dequeueStopped removes a waiting run the user stopped; false when it is not waiting (not queued,
// or the dispatcher is starting it right now: handleRun then applies the stop once it has a run id).
func (h *Handler) dequeueStopped(taskID string) bool {
	v, ok := runQueues.Load(h)
	if !ok {
		return false
	}
	q := v.(*runQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, it := range q.items {
		if it.t.taskID == taskID && !it.inflight {
			q.items = append(q.items[:i], q.items[i+1:]...)
			it.done <- queueResult{stopped: true}
			return true
		}
	}
	return false
}

// runQueueLoop retries the head of the queue on a kick (a run ended, a run was queued) and every
// RunQueueRetry; it exits when the queue is empty.
func (h *Handler) runQueueLoop(q *runQueue) {
	ctx := h.base()
	fast := 0
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.kick:
			fast = 3 // the agent may free the slot a moment after the run's last event
		case <-timer.C:
		}
		blocked, retryAfter := h.drainRunQueue(ctx, q)
		q.mu.Lock()
		if len(q.items) == 0 {
			q.looping = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		d := rqDuration(RunQueueRetryEnv, defaultRunQueueRetry)
		if blocked && fast > 0 { // 1 s, 2 s, 3 s after a kick (or the agent's Retry-After), never past the regular retry
			fd := time.Duration(4-fast) * time.Second
			if retryAfter > fd {
				fd = retryAfter
			}
			if fd < d {
				d = fd
			}
			fast--
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
}

// drainRunQueue starts waiting runs in order until the agent says it is full again. blocked is true
// when the head is still waiting.
func (h *Handler) drainRunQueue(ctx context.Context, q *runQueue) (blocked bool, retryAfter time.Duration) {
	maxWait := rqDuration(RunQueueMaxWaitEnv, defaultRunQueueMaxWait)
	for ctx.Err() == nil {
		q.mu.Lock()
		h.expireQueuedLocked(q, maxWait)
		if len(q.items) == 0 {
			q.mu.Unlock()
			return false, 0
		}
		item := q.items[0]
		if item.t.isStopping() {
			// Stopped while the dispatcher was trying it (dequeueStopped could not take it then).
			q.items = q.items[1:]
			q.mu.Unlock()
			item.done <- queueResult{stopped: true}
			continue
		}
		item.inflight = true
		q.mu.Unlock()

		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		// A queued Bypass run gets its grant only now, and only if it waited < bypassQueueMax.
		runID, err := h.startAgentRun(sctx, item.t, item.rr, item.since)
		cancel()

		q.mu.Lock()
		item.inflight = false
		if err != nil && hermes.IsBusy(err) {
			if item.t.isStopping() && len(q.items) > 0 && q.items[0] == item {
				q.items = q.items[1:]
				q.mu.Unlock()
				item.done <- queueResult{stopped: true}
				continue
			}
			q.mu.Unlock()
			q.learn(err)
			var ae *hermes.APIError
			if errors.As(err, &ae) {
				retryAfter = ae.RetryAfter
			}
			return true, retryAfter
		}
		if len(q.items) > 0 && q.items[0] == item {
			q.items = q.items[1:]
		}
		q.mu.Unlock()
		if err == nil {
			h.Log.Info("queued run got a free slot", "task_id", item.t.taskID, "waited", time.Since(item.since).Round(time.Second).String())
		}
		item.done <- queueResult{runID: runID, err: err}
	}
	return false, 0
}

// expireQueuedLocked fails runs that waited longer than maxWait (q.mu held).
func (h *Handler) expireQueuedLocked(q *runQueue, maxWait time.Duration) {
	kept := q.items[:0]
	for _, it := range q.items {
		if !it.inflight && time.Since(it.since) > maxWait {
			msg := fmt.Sprintf("no free slot on %s for %s: the server was at its limit of %d runs the whole time, so this task never started. Try again later, pick another server, or raise gateway.api_server.max_concurrent_runs.",
				h.serverLabel(), rqHuman(maxWait), h.agentMaxRunsQuick(q))
			h.Log.Warn("queued run gave up waiting for a free slot", "task_id", it.t.taskID, "waited", maxWait.String())
			it.done <- queueResult{err: errors.New(msg)}
			continue
		}
		kept = append(kept, it)
	}
	for i := len(kept); i < len(q.items); i++ {
		q.items[i] = nil
	}
	q.items = kept
}

// agentMaxRunsQuick is agentMaxRuns for a caller holding q.mu (no config read).
func (h *Handler) agentMaxRunsQuick(q *runQueue) int {
	if q.maxRuns > 0 {
		return q.maxRuns
	}
	if q.cfgMax >= 0 {
		return q.cfgMax
	}
	return rqInt(AgentMaxRunsEnv, agentDefaultMaxRuns)
}

func rqHuman(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		if d == time.Hour {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", d/time.Hour)
	}
	return d.Round(time.Second).String()
}

// queuedEvent is the task_update for a run waiting for a free slot.
func (h *Handler) queuedEvent(t *taskState, text string, pos int) map[string]any {
	ev := h.taskEvent(t, "queued", "")
	if p, ok := ev["payload"].(map[string]any); ok {
		p["status_text"] = text
		p["queue_position"] = pos
	}
	return ev
}

// isStopping reports whether the user asked to stop this task.
func (t *taskState) isStopping() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopping
}
