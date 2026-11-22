package link

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/seal"
	"github.com/synus/link/internal/sysinfo"
	"github.com/synus/link/internal/vault"
)

const testNodeToken = "node-token-xyz"

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// ---- fake hub ----

type fakeHub struct {
	srv    *httptest.Server
	frames chan Frame
	conns  chan *websocket.Conn
	auths  chan string
	// dropFirst closes the first connection right after the handshake.
	dropFirst bool
	mu        sync.Mutex
	accepted  int
}

func newFakeHub(t *testing.T) *fakeHub {
	h := &fakeHub{frames: make(chan Frame, 256), conns: make(chan *websocket.Conn, 8), auths: make(chan string, 8)}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/node/link" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testNodeToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.auths <- r.Header.Get("Authorization")
		h.mu.Lock()
		h.accepted++
		n := h.accepted
		h.mu.Unlock()
		if h.dropFirst && n == 1 {
			c.CloseNow()
			return
		}
		h.conns <- c
		for {
			_, data, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var f Frame
			if json.Unmarshal(data, &f) == nil {
				h.frames <- f
			}
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHub) wsURL() string {
	return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/api/node/link"
}

func (h *fakeHub) conn(t *testing.T) *websocket.Conn {
	t.Helper()
	select {
	case c := <-h.conns:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("link never connected to the hub")
		return nil
	}
}

func (h *fakeHub) send(t *testing.T, c *websocket.Conn, typ string, data any) Frame {
	t.Helper()
	raw, _ := json.Marshal(data)
	f := Frame{ID: NewID(), Type: typ, Data: raw}
	b, _ := json.Marshal(f)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
	return f
}

// waitFor reads frames until pred matches (returning all frames seen, last one matching).
func (h *fakeHub) waitFor(t *testing.T, what string, pred func(Frame) bool) []Frame {
	t.Helper()
	var seen []Frame
	deadline := time.After(8 * time.Second)
	for {
		select {
		case f := <-h.frames:
			seen = append(seen, f)
			if pred(f) {
				return seen
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s; saw %d frames: %s", what, len(seen), summarize(seen))
		}
	}
}

func summarize(fs []Frame) string {
	var parts []string
	for _, f := range fs {
		parts = append(parts, f.Type+":"+string(f.Data))
	}
	return strings.Join(parts, " | ")
}

func ackFor(id string) func(Frame) bool {
	return func(f Frame) bool {
		if f.Type != TypeAck {
			return false
		}
		var d struct {
			RefID string `json:"ref_id"`
		}
		_ = json.Unmarshal(f.Data, &d)
		return d.RefID == id
	}
}

type ackData struct {
	RefID string `json:"ref_id"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	RunID string `json:"run_id"`
}

func parseAck(t *testing.T, f Frame) ackData {
	t.Helper()
	var a ackData
	if err := json.Unmarshal(f.Data, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

type evt struct {
	TaskID  string         `json:"task_id"`
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload"`
}

func parseEvent(t *testing.T, f Frame) evt {
	t.Helper()
	var e evt
	if err := json.Unmarshal(f.Data, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func events(t *testing.T, fs []Frame) []evt {
	var out []evt
	for _, f := range fs {
		if f.Type == TypeEvent {
			out = append(out, parseEvent(t, f))
		}
	}
	return out
}

func taskDone(taskID string) func(Frame) bool {
	return func(f Frame) bool {
		if f.Type != TypeEvent {
			return false
		}
		var e evt
		_ = json.Unmarshal(f.Data, &e)
		if e.Kind != KindTaskUpdate || e.TaskID != taskID {
			return false
		}
		s, _ := e.Payload["status"].(string)
		return s == "done" || s == "failed" || s == "stopped"
	}
}

// ---- fake agent (Hermes API server) ----

type fakeAgent struct {
	srv     *httptest.Server
	key     string
	mu      sync.Mutex
	next    int
	streams map[string]chan map[string]any
	started chan map[string]any
	stops   chan string
	appr    chan map[string]any
	healthy bool
	badAuth chan struct{}
	// cron jobs API
	jobsMu   sync.Mutex
	jobs     []map[string]any
	jobCalls chan string
	// onStart, when set, sees each POST /v1/runs (body and request) before it is answered.
	onStart func(body map[string]any, r *http.Request)
}

func newFakeAgent(t *testing.T, key string) *fakeAgent {
	a := &fakeAgent{
		key: key, streams: map[string]chan map[string]any{}, started: make(chan map[string]any, 8),
		stops: make(chan string, 8), appr: make(chan map[string]any, 8), healthy: true, badAuth: make(chan struct{}, 8),
		jobCalls: make(chan string, 16),
	}
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+a.key {
			a.badAuth <- struct{}{}
			http.Error(w, `{"error":{"message":"bad key","code":"invalid_api_key"}}`, http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if !a.healthy {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		a.next++
		id := fmt.Sprintf("run_%d", a.next)
		a.streams[id] = make(chan map[string]any, 64)
		a.mu.Unlock()
		a.mu.Lock()
		hook := a.onStart
		a.mu.Unlock()
		if hook != nil {
			hook(body, r)
		}
		body["_run_id"] = id
		a.started <- body
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"run_id":"` + id + `","status":"started","replayed":false}`))
	})
	mux.HandleFunc("GET /v1/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		a.mu.Lock()
		ch := a.streams[r.PathValue("id")]
		a.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		_, _ = w.Write([]byte(": open\n\n"))
		fl.Flush()
		seq := 0
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					_, _ = w.Write([]byte(": stream closed\n\n"))
					fl.Flush()
					return
				}
				ev["seq"] = seq
				ev["run_id"] = r.PathValue("id")
				b, _ := json.Marshal(ev)
				fmt.Fprintf(w, "id: %d\ndata: %s\n\n", seq, b)
				fl.Flush()
				seq++
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("POST /v1/runs/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		a.stops <- r.PathValue("id")
		_, _ = w.Write([]byte(`{"run_id":"` + r.PathValue("id") + `","status":"stopping"}`))
	})
	mux.HandleFunc("POST /v1/runs/{id}/approval", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		body["_run_id"] = r.PathValue("id")
		a.appr <- body
		_, _ = w.Write([]byte(`{"object":"hermes.run.approval_response","resolved":1}`))
	})
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		a.jobsMu.Lock()
		b, _ := json.Marshal(map[string]any{"jobs": a.jobs})
		a.jobsMu.Unlock()
		_, _ = w.Write(b)
	})
	mux.HandleFunc("POST /api/jobs/{id}/{verb}", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		id, verb := r.PathValue("id"), r.PathValue("verb")
		a.jobsMu.Lock()
		found := false
		for _, j := range a.jobs {
			if j["id"] == id {
				found = true
				j["enabled"] = verb == "resume"
				if verb == "pause" {
					j["state"] = "paused"
				} else {
					j["state"] = "scheduled"
				}
			}
		}
		a.jobsMu.Unlock()
		a.jobCalls <- verb + ":" + id
		if !found {
			http.Error(w, `{"error":"Job not found"}`, http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"job":{}}`))
	})
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

func (a *fakeAgent) emit(runID string, ev map[string]any) {
	a.mu.Lock()
	ch := a.streams[runID]
	a.mu.Unlock()
	ch <- ev
}

func (a *fakeAgent) close(runID string) {
	a.mu.Lock()
	ch := a.streams[runID]
	a.mu.Unlock()
	close(ch)
}

// ---- full environment ----

type env struct {
	vault *vault.Vault
	hub   *fakeHub
	agent *fakeAgent
	h     *Handler
	c     *Client
	kp    *seal.Keypair
	home  string
	logs  *syncBuf
	after chan time.Duration
}

func newEnv(t *testing.T) *env {
	t.Helper()
	// Not t.TempDir: a task still running when the test ends finishes asynchronously after the
	// cancel below and may write runs.json into home/link, which made TempDir's single RemoveAll
	// fail on Windows ("directory is not empty"). Remove after the handler is idle, with retries.
	home, err := os.MkdirTemp("", "synus-link-test-")
	if err != nil {
		t.Fatal(err)
	}
	var e *env
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for e != nil && e.h != nil && time.Now().Before(deadline) {
			e.h.mu.Lock()
			n := len(e.h.tasks)
			e.h.mu.Unlock()
			if n == 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		for i := 0; ; i++ {
			if err := os.RemoveAll(home); err == nil || i >= 50 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	kp, err := seal.Generate()
	if err != nil {
		t.Fatal(err)
	}
	e = &env{hub: newFakeHub(t), agent: newFakeAgent(t, "agent-key-123"), kp: kp, home: home, logs: &syncBuf{}, after: make(chan time.Duration, 16)}
	log := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.vault = &vault.Vault{Home: home}
	linkDir := filepath.Join(home, "link")
	e.h = &Handler{
		Log: log, NodeID: "node-1", LinkVersion: "test",
		AgentVersion: func() string { return "1.2.3" },
		Seal:         kp, Store: &DirectStore{Vault: e.vault, Home: home}, Home: home, Base: ctx,
		Replay:    &envelope.Replay{Path: filepath.Join(linkDir, "replay.json")},
		RulesFile: filepath.Join(linkDir, "rules.json"),
		LinkFiles: []string{filepath.Join(linkDir, "state.json"), filepath.Join(linkDir, "key")},
		Agent:     &hermes.Client{BaseURL: e.agent.srv.URL, Key: func() string { return "agent-key-123" }},
	}
	e.c = &Client{
		URL: e.hub.wsURL(), Token: testNodeToken, Log: log, H: e.h, HeartbeatEvery: time.Hour,
		Backoff: &Backoff{Min: time.Second, Max: 8 * time.Second, Rand: func() float64 { return 0 }},
		After: func(d time.Duration) <-chan time.Time {
			e.after <- d
			ch := make(chan time.Time, 1)
			ch <- time.Now()
			return ch
		},
		Sample: func() sysinfo.Resources { return sysinfo.Resources{CPUPct: 1.5, MemTotalMB: 100} },
	}
	return e
}

// subdir is a fresh directory inside the env home. Use it instead of t.TempDir for files the
// handler writes (rules.json, runs.json beside it): t.TempDir is removed before the handler stops.
func (e *env) subdir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp(e.home, "sub-")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *env) start(t *testing.T) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e.hub.conn(t)
}

// tsNow is a strictly increasing envelope timestamp for tests.
var tsCounter atomic.Int64

func nextTS() int64 { return time.Now().Unix()*1000 + tsCounter.Add(1) }

// modelEnv seals a v1 model envelope.
func modelEnv(t *testing.T, kp *seal.Keypair, id, provider, key string, extra map[string]any) string {
	t.Helper()
	m := map[string]any{"v": 1, "id": id, "kind": "model", "provider": provider, "value": key, "ts": nextTS()}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return seal64(t, kp, string(b))
}

// envEnv seals a v1 env envelope.
func envEnv(t *testing.T, kp *seal.Keypair, id, site, user, pass, extra string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"v": 1, "id": id, "kind": "env", "site_url": site, "ts": nextTS(),
		"value": map[string]string{"username": user, "password": pass, "extra": extra}})
	return seal64(t, kp, string(b))
}

func seal64(t *testing.T, kp *seal.Keypair, plaintext string) string {
	t.Helper()
	ct, err := box.SealAnonymous(nil, []byte(plaintext), &kp.Public, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(ct)
}
