package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// The /api/worker/* surface backs the Python nx_worker (worker/nx_worker/
// client.py). Flow:
//
//	POST /api/worker/login       { token, name } -> { access_token, user_id, expires_in }
//	GET  /api/worker/tasks/next?wait=N           -> 200 task JSON | 204 no work
//	POST /api/worker/events      { task_id, thread_id, node_id, kind, payload } -> 204
//	POST /api/worker/heartbeat   { name, running } -> 204
//
// login authenticates with the shared NX_WORKER_TOKEN and mints a
// worker-scoped ("w") access token for a SERVER-CONFIGURED user (NX_WORKER_USER_ID). The
// worker's requested user id is never trusted: it would flow into a per-user
// vault filename and become a path-traversal (docs/SECURITY.md §tenant
// isolation). The other three endpoints authenticate with that token via the
// workerAuth middleware, which only accepts "w" tokens; "w" tokens are in turn
// rejected on every non-worker route.

// safeUserID guards the configured worker user against path-traversal when it is
// later used to open <dataDir>/vaults/<userID>.db.
var safeUserID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ---- in-memory task queue + liveness ----
//
// STUBBED PERSISTENCE: tasks live in memory only. The Store boundary exposes no
// worker_tasks table and control.go is owned elsewhere, so a durable SQLite
// queue cannot be added from here. Nothing enqueues tasks in the current
// in-process path (POST /api/agents/run runs the Supervisor directly), so
// claim_task returns 204 until an enqueuer is wired; the queue is real and
// long-poll-correct so that enqueuer is a drop-in.

type workerTask struct {
	ID       string       `json:"id"`
	ThreadID string       `json:"thread_id,omitempty"`
	Goal     string       `json:"goal"`
	Model    string       `json:"model,omitempty"`
	NodeID   string       `json:"node_id,omitempty"`
	Context  []oaiMessage `json:"context,omitempty"`
}

type workerHub struct {
	mu       sync.Mutex
	queues   map[string][]workerTask
	lastSeen map[string]time.Time
}

func newWorkerHub() *workerHub {
	return &workerHub{
		queues:   make(map[string][]workerTask),
		lastSeen: make(map[string]time.Time),
	}
}

// enqueue appends a task for a worker user. Kept for the future dispatcher that
// will fan sub-agent nodes out to remote workers; unused by the in-process path.
func (h *workerHub) enqueue(userID string, t workerTask) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queues[userID] = append(h.queues[userID], t)
}

func (h *workerHub) pop(userID string) (workerTask, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	q := h.queues[userID]
	if len(q) == 0 {
		return workerTask{}, false
	}
	t := q[0]
	h.queues[userID] = q[1:]
	return t, true
}

// claim long-polls up to wait for the next task, polling at a light interval so
// the modest VPS is not busy-looped. Returns false when the deadline or request
// context elapses with no work.
func (h *workerHub) claim(r *http.Request, userID string, wait time.Duration) (workerTask, bool) {
	deadline := time.Now().Add(wait)
	for {
		if t, ok := h.pop(userID); ok {
			return t, true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return workerTask{}, false
		}
		interval := 500 * time.Millisecond
		if remaining < interval {
			interval = remaining
		}
		timer := time.NewTimer(interval)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return workerTask{}, false
		case <-timer.C:
		}
	}
}

func (h *workerHub) touch(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastSeen[name] = time.Now()
}

// ---- handlers ----

type workerLoginRequest struct {
	Token string `json:"token"`
	Name  string `json:"name,omitempty"`
}

func (s *server) handleWorkerLogin(w http.ResponseWriter, r *http.Request) {
	var in workerLoginRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.workerToken == "" {
		writeErr(w, http.StatusServiceUnavailable, "worker login is not enabled")
		return
	}
	// All workers share one credential, so the "account" bucket is global.
	if !s.loginLimiter.allow("wip:"+clientIP(r), "acct:worker") {
		writeErr(w, http.StatusTooManyRequests, "too many login attempts; try again later")
		return
	}
	// Constant-time compare to avoid leaking the token through timing.
	if subtle.ConstantTimeCompare([]byte(in.Token), []byte(s.workerToken)) != 1 {
		writeErr(w, http.StatusUnauthorized, "invalid worker token")
		return
	}
	if !safeUserID.MatchString(s.workerUserID) {
		// Misconfiguration: refuse rather than mint a token for an unsafe id.
		writeErr(w, http.StatusServiceUnavailable, "worker user is not configured")
		return
	}
	token := s.signer.issueScoped(s.workerUserID, scopeWorker)
	s.worker.touch(in.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": token,
		"user_id":      s.workerUserID,
		"expires_in":   int64(sessionTTL / time.Second),
	})
}

func (s *server) handleWorkerNextTask(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())

	wait := 25 * time.Second // matches the worker's default poll_wait_s
	if v := r.URL.Query().Get("wait"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			if n > 60 {
				n = 60 // cap so a request never hangs longer than a minute
			}
			wait = time.Duration(n) * time.Second
		}
	}

	task, ok := s.worker.claim(r, userID, wait)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

type workerEventRequest struct {
	TaskID   string          `json:"task_id,omitempty"`
	ThreadID string          `json:"thread_id,omitempty"`
	NodeID   string          `json:"node_id,omitempty"`
	Kind     string          `json:"kind"`
	Payload  json.RawMessage `json:"payload,omitempty"`
}

var workerEventKinds = map[string]bool{
	"message": true, "tool_call": true, "subagent_delta": true, "status": true,
}

// handleWorkerEvents persists a worker-reported progress/result event into the
// worker user's sync log, fanning it out live. This is how a remote sub-agent's
// output reaches web + Android, mirroring the in-process emit path.
func (s *server) handleWorkerEvents(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in workerEventRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if !workerEventKinds[in.Kind] {
		writeErr(w, http.StatusBadRequest, "kind must be message, tool_call, subagent_delta or status")
		return
	}
	threadID := in.ThreadID
	if threadID == "" {
		threadID = "system"
	}
	payload := []byte(in.Payload)
	if len(payload) == 0 {
		payload = []byte("null")
	}
	s.appendAndPublish(r, userID, contracts.SyncEvent{
		ThreadID: threadID, Kind: in.Kind, Payload: payload, CreatedAt: time.Now(),
	})
	w.WriteHeader(http.StatusNoContent)
}

type workerHeartbeatRequest struct {
	Name    string `json:"name,omitempty"`
	Running int    `json:"running,omitempty"`
}

func (s *server) handleWorkerHeartbeat(w http.ResponseWriter, r *http.Request) {
	var in workerHeartbeatRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	s.worker.touch(in.Name)
	w.WriteHeader(http.StatusNoContent)
}
