package link

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

// fakeSubagentAgent serves the run-scoped subagent routes for run r1.
type fakeSubagentAgent struct {
	mu    sync.Mutex
	calls []string
	body  []map[string]any
	list  string
	spawn int
}

func (f *fakeSubagentAgent) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.body = append(f.body, m)
	list := f.list
	f.spawn++
	n := f.spawn
	f.mu.Unlock()
	p := r.URL.Path
	switch {
	case !strings.HasPrefix(p, "/v1/runs/r1/"):
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"message":"Run not found","code":"run_not_found"}}`))
	case p == "/v1/runs/r1/subagents" && r.Method == "GET":
		if list == "" {
			list = `{"subagents":[],"all_paused":false}`
		}
		_, _ = w.Write([]byte(list))
	case p == "/v1/runs/r1/subagents" && r.Method == "POST":
		if m["goal"] == "too many" {
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":{"message":"limit","code":"limit"}}`))
			return
		}
		w.WriteHeader(202)
		_ = json.NewEncoder(w).Encode(map[string]any{"subagent_id": "new" + string(rune('0'+n%10)), "goal": m["goal"], "model": "m1"})
	case strings.HasSuffix(p, "/steer"):
		_, _ = w.Write([]byte(`{"status":"queued"}`))
	case strings.Contains(p, "/subagents/ghost/"):
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"message":"Subagent not found","code":"subagent_not_found"}}`))
	default:
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{}`))
	}
}

func (f *fakeSubagentAgent) called(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func newAgentsHandler(t *testing.T) (*Handler, *capSender, *taskState, *fakeSubagentAgent) {
	t.Helper()
	fa := &fakeSubagentAgent{}
	srv := httptest.NewServer(http.HandlerFunc(fa.handler))
	t.Cleanup(srv.Close)
	h := &Handler{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Base: context.Background(), NodeID: "n1",
		Agent: &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}}
	cs := &capSender{}
	h.SetSession(cs)
	ts := &taskState{taskID: "T1", threadID: "th1", runID: "r1", messageID: "m_T1", lastSeq: -1,
		approvals: map[string]pendingControl{}, stepTitle: map[string]string{}}
	h.tasks = map[string]*taskState{"T1": ts}
	t.Cleanup(func() { agentBooks.Delete(ts); agentProbes.Delete(h) })
	return h, cs, ts, fa
}

func sev(seq int, name string, kv ...any) hermes.Event {
	f := map[string]any{"event": name, "seq": float64(seq)}
	for i := 0; i+1 < len(kv); i += 2 {
		f[kv[i].(string)] = kv[i+1]
	}
	return hermes.Event{Seq: seq, Name: name, Fields: f}
}

// agentEvents returns the event frames of the given kind (all agent_* when kind is "").
func agentEvents(cs *capSender, kind string) []map[string]any {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var out []map[string]any
	for _, f := range cs.frames {
		k, _ := f["kind"].(string)
		if f["_type"] != TypeEvent || (kind == "" && !strings.HasPrefix(k, "agent_")) || (kind != "" && k != kind) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func payload(f map[string]any) map[string]any { m, _ := f["payload"].(map[string]any); return m }

// fold rebuilds agent snapshots the way the hub / web do: spawned replaces, updated merges.
func fold(cs *capSender) map[string]map[string]any {
	st := map[string]map[string]any{}
	for _, f := range agentEvents(cs, "") {
		p := payload(f)
		switch f["kind"] {
		case KindAgentSpawned:
			a := map[string]any{}
			for k, v := range p["agent"].(map[string]any) {
				a[k] = v
			}
			st[a["id"].(string)] = a
		case KindAgentUpdated:
			a := st[p["agent_id"].(string)]
			for k, v := range p["patch"].(map[string]any) {
				a[k] = v
			}
		case KindAgentFinished:
			a := st[p["agent_id"].(string)]
			a["status"] = p["status"]
			a["summary"] = p["summary"]
		}
	}
	return st
}

func findAck(t *testing.T, cs *capSender, ref string) map[string]any {
	t.Helper()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, f := range cs.frames {
		if f["_type"] == TypeAck && f["ref_id"] == ref {
			return f
		}
	}
	t.Fatalf("no ack for %s", ref)
	return nil
}

func control(t *testing.T, h *Handler, cs *capSender, d AgentControlData) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(d)
	f := Frame{ID: NewID(), Type: FrameAgentControl, Data: raw}
	h.Dispatch(f)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cs.mu.Lock()
		for _, fr := range cs.frames {
			if fr["_type"] == TypeAck && fr["ref_id"] == f.ID {
				cs.mu.Unlock()
				return fr
			}
		}
		cs.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no ack for %s", d.Action)
	return nil
}

func TestAgentEventsLifecycle(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	evs := []hermes.Event{
		sev(1, "subagent.spawn_requested", "subagent_id", "sa1", "goal", "Keyword research", "role", "leaf"),
		sev(2, "subagent.start", "subagent_id", "sa1", "model", "gpt-x"),
		sev(3, "subagent.tool", "subagent_id", "sa1", "tool_name", "web_fetch", "preview", "https://abc.com", "tool_call_id", "c1", "state", "started"),
		sev(4, "subagent.tool", "subagent_id", "sa1", "tool_name", "web_fetch", "tool_call_id", "c1", "state", "completed", "duration", 1.5),
		sev(5, "subagent.text", "subagent_id", "sa1", "text", "hello "),
		sev(6, "subagent.text", "subagent_id", "sa1", "text", "world"),
		sev(7, "approval.request", "subagent_id", "sa1", "prompt_id", "p1", "command", "rm -rf build"),
	}
	for _, ev := range evs {
		if h.mapEvent(ts, ev) {
			t.Fatal("run ended early")
		}
	}
	// The approval goes out tagged with the subagent.
	apr := agentEvents(cs, KindApproval)
	if len(apr) != 1 || payload(apr[0])["agent_id"] != "sa1" {
		t.Fatalf("approval %v", apr)
	}
	time.Sleep(650 * time.Millisecond) // coalesced updates flush
	a := fold(cs)["sa1"]
	if a == nil || a["name"] != "Agent 1" || a["goal"] != "Keyword research" || a["role"] != "leaf" || a["model"] != "gpt-x" {
		t.Fatalf("snapshot %v", a)
	}
	if a["status"] != agentWaiting || a["pending_approval"] != "p1" {
		t.Fatalf("want waiting on p1, got %v / %v", a["status"], a["pending_approval"])
	}
	// Settled: back to running.
	h.mapEvent(ts, sev(8, "approval.settled", "prompt_id", "p1"))
	h.mapEvent(ts, sev(9, "subagent.update", "subagent_id", "sa1", "status", "paused", "input_tokens", 120.0))
	time.Sleep(650 * time.Millisecond)
	a = fold(cs)["sa1"]
	if a["status"] != agentPaused || a["pending_approval"] != nil {
		t.Fatalf("want paused, got %v (%v)", a["status"], a["pending_approval"])
	}
	can, _ := json.Marshal(a["can"])
	if string(can) != `["resume","stop","message"]` {
		t.Fatalf("can %s", can)
	}
	h.mapEvent(ts, sev(10, "subagent.update", "subagent_id", "sa1", "status", "running"))
	h.mapEvent(ts, sev(11, "subagent.complete", "subagent_id", "sa1", "status", "completed", "summary", "found 40 keywords",
		"input_tokens", 500.0, "output_tokens", 80.0, "cost_usd", 0.012, "files_written", []any{"seo/keywords.csv"}, "files_read", []any{"a.md"}))

	steps := agentEvents(cs, KindAgentStep)
	if len(steps) != 2 {
		t.Fatalf("steps %v", steps)
	}
	s0 := payload(steps[0])["step"].(map[string]any)
	s1 := payload(steps[1])["step"].(map[string]any)
	if s0["state"] != "running" || s0["step_id"] != "c1" || s0["tool"] != "web_fetch" || s1["state"] != "done" || s1["elapsed_ms"].(float64) != 1500 {
		t.Fatalf("step events %v %v", s0, s1)
	}
	var text strings.Builder
	var roles []string
	for _, m := range agentEvents(cs, KindAgentMessage) {
		line := payload(m)["line"].(map[string]any)
		if line["role"] == "agent" {
			text.WriteString(line["text"].(string))
		} else {
			roles = append(roles, line["role"].(string)+":"+line["text"].(string))
		}
	}
	if text.String() != "hello world" {
		t.Fatalf("output text %q", text.String())
	}
	if strings.Join(roles, ",") != "system:Paused,system:Resumed" {
		t.Fatalf("notes %v", roles)
	}
	fin := agentEvents(cs, KindAgentFinished)
	if len(fin) != 1 {
		t.Fatalf("finished %v", fin)
	}
	p := payload(fin[0])
	files, _ := json.Marshal(p["files"])
	if p["status"] != agentDone || p["summary"] != "found 40 keywords" || p["tokens_in"].(float64) != 500 || p["tokens_out"].(float64) != 80 ||
		p["cost_usd"].(float64) != 0.012 || p["task_id"] != "T1" ||
		string(files) != `[{"action":"read","path":"a.md"},{"action":"written","path":"seo/keywords.csv"}]` {
		t.Fatalf("finished payload %v", p)
	}
	// The first agent event is the spawn, queued.
	all := agentEvents(cs, "")
	if all[0]["kind"] != KindAgentSpawned || payload(all[0])["agent"].(map[string]any)["status"] != agentQueued {
		t.Fatalf("first agent event %v", all[0])
	}
	// The legacy event is still sent.
	if len(agentEvents(cs, KindSubagentDelta)) != 2 {
		t.Fatal("legacy subagent_delta missing")
	}
}

func TestAgentFailedStatusAndRunEndStopsOpenAgents(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "a", "goal", "A"))
	h.mapEvent(ts, sev(2, "subagent.start", "subagent_id", "b", "goal", "B", "parent_id", "a"))
	h.mapEvent(ts, sev(3, "subagent.start", "subagent_id", "c", "goal", "C"))
	h.mapEvent(ts, sev(4, "subagent.complete", "subagent_id", "c", "status", "timeout", "summary", "took too long"))
	h.mapEvent(ts, sev(5, "subagent.tool", "subagent_id", "a", "tool_name", "terminal", "preview", "lighthouse abc.com"))
	if !h.mapEvent(ts, sev(6, "run.completed", "output", "all done")) {
		t.Fatal("run.completed did not end the run")
	}
	st := fold(cs)
	if st["b"]["parent_id"] != "a" || st["b"]["name"] != "Agent 2" {
		t.Fatalf("grandchild %v", st["b"])
	}
	fin := map[string]map[string]any{}
	for _, f := range agentEvents(cs, KindAgentFinished) {
		p := payload(f)
		fin[p["agent_id"].(string)] = p
	}
	if fin["c"]["status"] != agentFailed || fin["c"]["error"] != "took too long" && fin["c"]["error"] != "timeout" {
		t.Fatalf("c %v", fin["c"])
	}
	if fin["a"]["status"] != agentStopped || fin["b"]["status"] != agentStopped || len(fin) != 3 {
		t.Fatalf("open agents not stopped: %v", fin)
	}
	// a's running step was closed before the agent finished.
	steps := agentEvents(cs, KindAgentStep)
	if last := payload(steps[len(steps)-1])["step"].(map[string]any); last["state"] != "done" {
		t.Fatalf("running step left open: %v", last)
	}
	// agent_finished precedes the final task_update.
	cs.mu.Lock()
	lastKind := cs.frames[len(cs.frames)-1]["kind"]
	cs.mu.Unlock()
	if lastKind != KindTaskUpdate {
		t.Fatalf("last frame %v", lastKind)
	}
	if _, ok := agentBooks.Load(ts); ok {
		t.Fatal("book kept after the run ended")
	}
}

func TestAgentTextCoalescing(t *testing.T) {
	h, cs, ts, _ := newAgentsHandler(t)
	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "a"))
	var want strings.Builder
	for i := 0; i < 50; i++ {
		s := "chunk" + string(rune('a'+i%26)) + " "
		want.WriteString(s)
		h.mapEvent(ts, sev(2+i, "subagent.text", "subagent_id", "a", "text", s))
	}
	if n := len(agentEvents(cs, KindAgentMessage)); n > 1 {
		t.Fatalf("%d messages sent at once, want <= 1", n)
	}
	time.Sleep(650 * time.Millisecond)
	msgs := agentEvents(cs, KindAgentMessage)
	if len(msgs) != 2 {
		t.Fatalf("want 2 coalesced messages, got %d", len(msgs))
	}
	var got strings.Builder
	for _, m := range msgs {
		got.WriteString(payload(m)["line"].(map[string]any)["text"].(string))
	}
	if got.String() != want.String() {
		t.Fatalf("text %q", got.String())
	}
	// A burst over 4 KB keeps its newest part.
	h.mapEvent(ts, sev(100, "subagent.text", "subagent_id", "a", "text", strings.Repeat("x", 3000)))
	h.mapEvent(ts, sev(101, "subagent.text", "subagent_id", "a", "text", strings.Repeat("y", 3000)))
	time.Sleep(650 * time.Millisecond)
	msgs = agentEvents(cs, KindAgentMessage)
	for _, m := range msgs {
		if l := len(payload(m)["line"].(map[string]any)["text"].(string)); l > maxAgentMsgBytes {
			t.Fatalf("message of %d bytes", l)
		}
	}
	last := payload(msgs[len(msgs)-1])["line"].(map[string]any)["text"].(string)
	if !strings.HasSuffix(last, "yyy") {
		t.Fatal("newest text dropped")
	}
}

func TestAgentEventsNeedCapability(t *testing.T) {
	// An agent without the subagent routes: only the legacy event.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer srv.Close()
	h := &Handler{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Agent: &hermes.Client{BaseURL: srv.URL}}
	cs := &capSender{}
	h.SetSession(cs)
	ts := &taskState{taskID: "T9", runID: "r9", lastSeq: -1, approvals: map[string]pendingControl{}, stepTitle: map[string]string{}}
	defer agentProbes.Delete(h)
	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "a"))
	if len(agentEvents(cs, "")) != 0 || len(agentEvents(cs, KindSubagentDelta)) != 1 {
		t.Fatalf("frames %v", cs.frames)
	}
	for _, c := range h.Caps() {
		if c == CapAgents {
			t.Fatal("agents cap announced without the routes")
		}
	}
}

func TestAgentCapsAnnounced(t *testing.T) {
	h, _, _, _ := newAgentsHandler(t)
	found := false
	for _, c := range h.Caps() {
		found = found || c == CapAgents
	}
	if !found {
		t.Fatal("agents cap missing")
	}
}

func TestAgentControl(t *testing.T) {
	h, cs, ts, fa := newAgentsHandler(t)
	h.mapEvent(ts, sev(1, "subagent.start", "subagent_id", "sa1", "goal", "Audit"))
	h.mapEvent(ts, sev(2, "subagent.start", "subagent_id", "sa2", "goal", "Crawl"))
	h.mapEvent(ts, sev(3, "subagent.complete", "subagent_id", "sa2", "status", "failed", "error", "boom"))

	// Unknown task, bad ids, bad bodies.
	if a := control(t, h, cs, AgentControlData{TaskID: "nope", Action: "list"}); a["ok"] != false || a["code"] != CodeNotRunning {
		t.Fatalf("unknown task %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "pause", AgentID: "../x"}); a["ok"] != false {
		t.Fatalf("bad id %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "spawn"}); a["ok"] != false {
		t.Fatalf("spawn without goal %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "spawn", Goal: "x", Model: "bad model!"}); a["ok"] != false {
		t.Fatalf("bad model %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "explode"}); a["ok"] != false {
		t.Fatalf("bad action %v", a)
	}

	// list merges the agent's view (sa1 paused, an unseen sa3) with the book.
	fa.mu.Lock()
	fa.list = `{"subagents":[{"subagent_id":"sa1","status":"running","paused":true,"accepting_steer":false},{"subagent_id":"sa3","goal":"Schema","status":"running","started_at":1700000000}],"all_paused":true}`
	fa.mu.Unlock()
	a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "list"})
	agents, _ := a["agents"].([]any)
	if a["ok"] != true || len(agents) != 3 || a["all_paused"] != true {
		t.Fatalf("list %v", a)
	}
	byID := map[string]map[string]any{}
	for _, x := range agents {
		m := x.(map[string]any)
		byID[m["id"].(string)] = m
	}
	if byID["sa1"]["status"] != agentPaused || byID["sa1"]["goal"] != "Audit" || byID["sa3"]["name"] != "Agent 3" || byID["sa3"]["started_at"].(float64) != 1700000000000 {
		t.Fatalf("list rows %v", byID)
	}

	// message: steered and logged as a user line.
	a = control(t, h, cs, AgentControlData{TaskID: "T1", Action: "message", AgentID: "sa1", Text: "  focus on mobile  "})
	if a["ok"] != true || a["status"] != "queued" {
		t.Fatalf("message %v", a)
	}
	userLine := false
	for _, m := range agentEvents(cs, KindAgentMessage) {
		l := payload(m)["line"].(map[string]any)
		userLine = userLine || (l["role"] == "user" && l["text"] == "focus on mobile" && payload(m)["agent_id"] == "sa1")
	}
	if !userLine {
		t.Fatal("user message not logged")
	}

	// Controls on a final agent are refused locally; retry on a running one too.
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "stop", AgentID: "sa2"}); a["code"] != CodeAgentFinished {
		t.Fatalf("stop final %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "retry", AgentID: "sa1"}); a["code"] != CodeAgentRunning {
		t.Fatalf("retry running %v", a)
	}
	// Unknown to the agent: 404 -> agent_not_found.
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "pause", AgentID: "ghost"}); a["code"] != CodeAgentNotFound {
		t.Fatalf("ghost %v", a)
	}

	for _, act := range []string{"pause", "resume", "stop"} {
		if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: act, AgentID: "sa1"}); a["ok"] != true {
			t.Fatalf("%s %v", act, a)
		}
		if !fa.called("POST /v1/runs/r1/subagents/sa1/" + act) {
			t.Fatalf("%s not forwarded", act)
		}
	}
	// A stopped agent's interrupted completion ends as stopped.
	h.mapEvent(ts, sev(4, "subagent.complete", "subagent_id", "sa1", "status", "interrupted"))

	// retry: a new agent replacing sa2, same goal, attempt 2, note on the old one.
	a = control(t, h, cs, AgentControlData{TaskID: "T1", Action: "retry", AgentID: "sa2", Model: "openai/gpt-5"})
	na, _ := a["agent"].(map[string]any)
	if a["ok"] != true || na["retry_of"] != "sa2" || na["attempt"].(float64) != 2 || na["goal"] != "Crawl" || !na["user_spawned"].(bool) {
		t.Fatalf("retry %v", a)
	}
	fa.mu.Lock()
	rb := fa.body[len(fa.body)-1]
	fa.mu.Unlock()
	if rb["retry_of"] != "sa2" || rb["goal"] != "Crawl" || rb["model"] != "openai/gpt-5" {
		t.Fatalf("retry body %v", rb)
	}
	noted := false
	for _, m := range agentEvents(cs, KindAgentMessage) {
		l := payload(m)["line"].(map[string]any)
		noted = noted || (payload(m)["agent_id"] == "sa2" && strings.HasPrefix(l["text"].(string), "Retried as Agent 4"))
	}
	if !noted {
		t.Fatal("retry note missing")
	}

	// spawn with a name; the agent's own start event later does not re-announce it.
	a = control(t, h, cs, AgentControlData{TaskID: "T1", Action: "spawn", Goal: "Backlinks", Name: "Links"})
	na, _ = a["agent"].(map[string]any)
	if a["ok"] != true || na["name"] != "Links" || na["status"] != agentQueued || na["kind"] != "hermes" {
		t.Fatalf("spawn %v", a)
	}
	spawned := len(agentEvents(cs, KindAgentSpawned))
	h.mapEvent(ts, sev(5, "subagent.start", "subagent_id", na["id"], "user_spawned", true))
	if len(agentEvents(cs, KindAgentSpawned)) != spawned {
		t.Fatal("user-spawned agent announced twice")
	}
	// Agent-side limit.
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "spawn", Goal: "too many"}); a["code"] != CodeLimit {
		t.Fatalf("limit %v", a)
	}

	// *_all.
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "pause_all"}); a["ok"] != true || a["all_paused"] != true || !fa.called("POST /v1/runs/r1/subagents/pause-all") {
		t.Fatalf("pause_all %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "resume_all"}); a["ok"] != true || !fa.called("POST /v1/runs/r1/subagents/resume-all") {
		t.Fatalf("resume_all %v", a)
	}
	if a := control(t, h, cs, AgentControlData{TaskID: "T1", Action: "stop_all"}); a["ok"] != true || !fa.called("POST /v1/runs/r1/subagents/stop-all") {
		t.Fatalf("stop_all %v", a)
	}
	time.Sleep(650 * time.Millisecond)
	st := fold(cs)
	if st["sa1"]["status"] != agentStopped {
		t.Fatalf("sa1 %v", st["sa1"]["status"])
	}
}

func TestAgentControlNoRouteMapsNotSupported(t *testing.T) {
	cases := map[int]string{404: CodeNotSupported, 405: CodeNotSupported, 501: CodeNotSupported}
	for status, want := range cases {
		err := agentAPIErr(&hermes.APIError{Status: status}, false)
		var ae *agentAckErr
		if e, ok := err.(*agentAckErr); ok {
			ae = e
		}
		if ae == nil || ae.code != want {
			t.Errorf("%d -> %v", status, err)
		}
	}
	if e, _ := agentAPIErr(&hermes.APIError{Status: 409, Code: "not_running"}, true).(*agentAckErr); e == nil || e.code != CodeNotRunning {
		t.Error("409 not_running")
	}
	if e, _ := agentAPIErr(&hermes.APIError{Status: 409}, true).(*agentAckErr); e == nil || e.code != CodeBusy {
		t.Error("409 without code")
	}
	if _, ok := agentAPIErr(&hermes.APIError{Status: 500, Message: "x"}, true).(*agentAckErr); ok {
		t.Error("500 should carry no code (hub: node_error)")
	}
}

func TestAgentResumedTaskSeedsBook(t *testing.T) {
	h, cs, ts, fa := newAgentsHandler(t)
	fa.mu.Lock()
	fa.list = `{"subagents":[{"subagent_id":"old1","goal":"Earlier","status":"running"}],"all_paused":false}`
	fa.mu.Unlock()
	ts.lastSeq = 40 // re-attached after a link restart
	h.mapEvent(ts, sev(41, "subagent.tool", "subagent_id", "old1", "tool_name", "browser"))
	if n := len(agentEvents(cs, KindAgentSpawned)); n != 0 {
		t.Fatalf("known agent re-announced (%d spawned)", n)
	}
	h.mapEvent(ts, sev(42, "subagent.start", "subagent_id", "fresh"))
	sp := agentEvents(cs, KindAgentSpawned)
	if len(sp) != 1 || payload(sp[0])["agent"].(map[string]any)["name"] != "Agent 2" {
		t.Fatalf("spawned %v", sp)
	}
}
