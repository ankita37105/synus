package link

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/synus/link/internal/hermes"
)

const cronTestKey = "agent-key-123"

// cronAgent is a stand-in for the agent's /api/jobs with the Synus overlay fields.
type cronAgent struct {
	mu    sync.Mutex
	jobs  []map[string]any
	posts chan map[string]string // POST /api/jobs/{id}/run: {id, prompt}
	srv   *httptest.Server
}

func newCronAgent(t *testing.T) *cronAgent {
	a := &cronAgent{posts: make(chan map[string]string, 8)}
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+cronTestKey {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		a.mu.Lock()
		b, _ := json.Marshal(map[string]any{"jobs": a.jobs})
		a.mu.Unlock()
		_, _ = w.Write(b)
	})
	mux.HandleFunc("POST /api/jobs/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var body struct {
			Prompt string `json:"prompt"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		a.posts <- map[string]string{"id": r.PathValue("id"), "prompt": body.Prompt}
		_, _ = w.Write([]byte(`{"job":{}}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

func (a *cronAgent) set(jobs ...map[string]any) {
	a.mu.Lock()
	a.jobs = jobs
	a.mu.Unlock()
}

func cronJob(id, name string, extra map[string]any) map[string]any {
	j := map[string]any{"id": id, "name": name, "schedule": map[string]any{"kind": "cron", "expr": "0 9 * * *"},
		"enabled": true, "state": "scheduled"}
	for k, v := range extra {
		j[k] = v
	}
	return j
}

func cronEnv(t *testing.T) (*env, *cronAgent) {
	e := newEnv(t)
	a := newCronAgent(t)
	t.Setenv("SYNUS_CRON_DECISIONS_DIR", t.TempDir())
	e.h.Agent = &hermes.Client{BaseURL: a.srv.URL, Key: func() string { return cronTestKey }}
	e.c.ScheduleEvery = 100 * time.Millisecond
	return e, a
}

// ackRun answers one schedule_run frame like the hub does.
func ackRun(t *testing.T, e *env, c *websocket.Conn, f Frame, taskID, threadID string) {
	t.Helper()
	e.hub.send(t, c, TypeScheduleRunAck, ScheduleRunAckData{RefID: f.ID, OK: true, TaskID: taskID, ThreadID: threadID})
}

func isType(typ string) func(Frame) bool { return func(f Frame) bool { return f.Type == typ } }

func eventKind(kind string) func(Frame) bool {
	return func(f Frame) bool {
		if f.Type != TypeEvent {
			return false
		}
		var e struct {
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(f.Data, &e)
		return e.Kind == kind
	}
}

type cronEvt struct {
	TaskID  string         `json:"task_id"`
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload"`
}

func asCronEvt(t *testing.T, f Frame) cronEvt {
	t.Helper()
	var e cronEvt
	if err := json.Unmarshal(f.Data, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestCronRunIsReportedToTheScheduledThread(t *testing.T) {
	e, a := cronEnv(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	a.set(cronJob("0123456789ab", "Morning report", map[string]any{
		"synus_run": map[string]any{"seq": 3, "at": now, "ok": true, "status": "ok",
			"output": "Three things happened.\nkey sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"},
	}))
	c := e.start(t)

	seen := e.hub.waitFor(t, "schedule_run", isType(TypeScheduleRun))
	run := seen[len(seen)-1]
	var d ScheduleRunData
	_ = json.Unmarshal(run.Data, &d)
	if d.ScheduleID != "0123456789ab" || d.Name != "Morning report" || !strings.HasPrefix(d.RequestID, "0123456789ab-3-") || d.StartedAt == 0 {
		t.Fatalf("%+v", d)
	}
	ackRun(t, e, c, run, "task-1", "thread-1")

	seen = e.hub.waitFor(t, "message", eventKind(KindMessage))
	m := asCronEvt(t, seen[len(seen)-1])
	content, _ := m.Payload["content"].(string)
	if m.TaskID != "task-1" || m.Payload["thread_id"] != "thread-1" || m.Payload["role"] != "assistant" ||
		!strings.Contains(content, "Three things happened.") || strings.Contains(content, "sk-ant-api03") {
		t.Fatalf("%+v", m)
	}
	var statuses []string
	for _, f := range seen {
		if eventKind(KindTaskUpdate)(f) {
			statuses = append(statuses, asCronEvt(t, f).Payload["status"].(string))
		}
	}
	if len(statuses) == 0 || statuses[0] != "running" {
		t.Fatalf("statuses %v", statuses)
	}
	seen = e.hub.waitFor(t, "task done", func(f Frame) bool {
		return eventKind(KindTaskUpdate)(f) && asCronEvt(t, f).Payload["status"] == "done"
	})
	_ = seen

	// The same run is not announced again; a new seq is.
	select {
	case f := <-e.hub.frames:
		if f.Type == TypeScheduleRun {
			t.Fatal("run announced twice")
		}
	case <-time.After(500 * time.Millisecond):
	}
	a.set(cronJob("0123456789ab", "Morning report", map[string]any{
		"synus_run": map[string]any{"seq": 4, "at": time.Now().UTC().Format(time.RFC3339Nano), "ok": false, "status": "error", "error": "boom", "output": ""},
	}))
	seen = e.hub.waitFor(t, "second schedule_run", isType(TypeScheduleRun))
	ackRun(t, e, c, seen[len(seen)-1], "task-2", "thread-1")
	seen = e.hub.waitFor(t, "failed", func(f Frame) bool {
		return eventKind(KindTaskUpdate)(f) && asCronEvt(t, f).Payload["status"] == "failed"
	})
	if msg, _ := asCronEvt(t, seen[len(seen)-1]).Payload["error"].(string); msg != "boom" {
		t.Fatalf("%v", asCronEvt(t, seen[len(seen)-1]))
	}
}

func TestCronRunOlderThanTheBackfillWindowIsNotNews(t *testing.T) {
	e, a := cronEnv(t)
	old := time.Now().Add(-5 * time.Hour).UTC().Format(time.RFC3339Nano)
	a.set(cronJob("0123456789ab", "Old", map[string]any{
		"synus_run": map[string]any{"seq": 9, "at": old, "ok": true, "output": "stale"},
	}))
	e.start(t)
	select {
	case f := <-e.hub.frames:
		for f.Type != TypeScheduleRun {
			select {
			case f = <-e.hub.frames:
			case <-time.After(600 * time.Millisecond):
				return
			}
		}
		t.Fatal("a run from five hours ago was reported")
	case <-time.After(600 * time.Millisecond):
	}
}

func TestCronRunRefusedByAnOlderHubIsDropped(t *testing.T) {
	e, a := cronEnv(t)
	a.set(cronJob("0123456789ab", "J", map[string]any{
		"synus_run": map[string]any{"seq": 1, "at": time.Now().UTC().Format(time.RFC3339Nano), "ok": true, "output": "x"},
	}))
	c := e.start(t)
	seen := e.hub.waitFor(t, "schedule_run", isType(TypeScheduleRun))
	e.hub.send(t, c, TypeScheduleRunAck, ScheduleRunAckData{RefID: seen[len(seen)-1].ID, Code: CodeNotImplemented, Error: "no"})
	deadline := time.After(700 * time.Millisecond)
	for {
		select {
		case f := <-e.hub.frames:
			if f.Type == TypeScheduleRun || eventKind(KindMessage)(f) {
				t.Fatalf("frame after a refusal: %s", f.Type)
			}
		case <-deadline:
			return
		}
	}
}

func TestCronApprovalCardIsAnsweredThroughTheAgent(t *testing.T) {
	e, a := cronEnv(t)
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	a.set(cronJob("0123456789ab", "Nightly cleanup", map[string]any{
		"synus_pending_approvals": []map[string]any{
			{"id": "deadbeef0001", "command": "rm -rf /var/tmp/cache", "description": "recursive delete", "expires_at": exp},
		},
	}))
	c := e.start(t)
	seen := e.hub.waitFor(t, "schedule_run for the card", isType(TypeScheduleRun))
	var d ScheduleRunData
	_ = json.Unmarshal(seen[len(seen)-1].Data, &d)
	if d.RequestID != "0123456789ab-deadbeef0001" || !strings.Contains(d.Name, "needs approval") {
		t.Fatalf("%+v", d)
	}
	ackRun(t, e, c, seen[len(seen)-1], "task-a", "thread-s")

	seen = e.hub.waitFor(t, "approval_request", eventKind(KindApproval))
	ev := asCronEvt(t, seen[len(seen)-1])
	if ev.TaskID != "task-a" || ev.Payload["source"] != "schedule" || ev.Payload["approval_id"] != "0123456789ab-deadbeef0001" ||
		ev.Payload["command"] != "rm -rf /var/tmp/cache" || ev.Payload["kind"] != "command" || ev.Payload["expires_at"] == nil {
		t.Fatalf("%+v", ev)
	}
	if ch, _ := ev.Payload["choices"].([]any); len(ch) != 2 {
		t.Fatalf("choices %v", ev.Payload["choices"])
	}
	e.hub.waitFor(t, "waiting", func(f Frame) bool {
		return eventKind(KindTaskUpdate)(f) && asCronEvt(t, f).Payload["status"] == "waiting"
	})

	// A wrong task id is not a cron answer.
	if e.h.handleScheduleRespond(Frame{ID: "x", Type: TypeRespond, Data: mustJSON(RespondData{TaskID: "other", ApprovalID: "0123456789ab-deadbeef0001", Decision: "approve"})}) {
		t.Fatal("answer accepted for the wrong task")
	}
	if e.h.handleScheduleRespond(Frame{ID: "y", Type: TypeRespond, Data: mustJSON(RespondData{TaskID: "task-a", ApprovalID: "unknown", Decision: "approve"})}) {
		t.Fatal("unknown approval accepted")
	}

	f := Frame{ID: NewID(), Type: TypeRespond, Data: mustJSON(RespondData{TaskID: "task-a", ApprovalID: "0123456789ab-deadbeef0001", Decision: "approve"})}
	if !e.h.handleScheduleRespond(f) {
		t.Fatal("cron approval not recognised")
	}
	// The answer is a file the agent can read but not write; nothing is sent to the agent's API.
	file := filepath.Join(os.Getenv("SYNUS_CRON_DECISIONS_DIR"), "deadbeef0001.json")
	raw, err := os.ReadFile(file)
	if err != nil || string(raw) != `{"decision":"once"}` {
		t.Fatalf("%q %v", raw, err)
	}
	if st, _ := os.Stat(file); runtime.GOOS != "windows" && st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	select {
	case p := <-a.posts:
		t.Fatalf("decision was posted to the agent: %v", p)
	default:
	}
	if ack := lastAck(t, e.hub.waitFor(t, "respond ack", ackFor(f.ID))); !ack.OK {
		t.Fatalf("%+v", ack)
	}

	// The agent drops the card once the job moved on; the task is closed with the outcome.
	a.set(cronJob("0123456789ab", "Nightly cleanup", nil))
	seen = e.hub.waitFor(t, "closing message", eventKind(KindMessage))
	text, _ := asCronEvt(t, seen[len(seen)-1]).Payload["content"].(string)
	if !strings.HasPrefix(text, "Approved.") {
		t.Fatalf("%q", text)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("decision file left behind: %v", err)
	}
	e.hub.waitFor(t, "card task done", func(f Frame) bool {
		return eventKind(KindTaskUpdate)(f) && asCronEvt(t, f).TaskID == "task-a" && asCronEvt(t, f).Payload["status"] == "done"
	})
}

func TestCronDecisionRefusesBadIDsAndMissingDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SYNUS_CRON_DECISIONS_DIR", dir)
	for _, bad := range []string{"", "../x", "a/b", "a b"} {
		if writeCronDecision(bad, "once") == nil {
			t.Fatalf("accepted id %q", bad)
		}
	}
	t.Setenv("SYNUS_CRON_DECISIONS_DIR", filepath.Join(dir, "nope"))
	if writeCronDecision("abc123", "deny") == nil {
		t.Fatal("wrote into a missing directory")
	}
	t.Setenv("SYNUS_CRON_DECISIONS_DIR", dir)
	old := filepath.Join(dir, "stale.json")
	_ = os.WriteFile(old, []byte("{}"), 0o644)
	_ = os.Chtimes(old, time.Now().Add(-48*time.Hour), time.Now().Add(-48*time.Hour))
	if err := writeCronDecision("abc123", "deny"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("stale answer not pruned")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("leftover temp files: %v", ents)
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
