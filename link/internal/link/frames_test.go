package link

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/link/internal/envfile"
	"github.com/synus/link/internal/update"
	"github.com/synus/link/internal/vault"
)

func lastAck(t *testing.T, seen []Frame) ackData { return parseAck(t, seen[len(seen)-1]) }

func TestPushSecretModelEnvDeleteAndNoLeaks(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	const apiKey = "sk-SUPERSECRET-model-key-9876"
	const password = "p@ssw0rd-NEVER-LOG-ME"
	const extra = "totp-seed-ABCDEF"

	// frame.meta lies (a hub trying to redirect the key); only the envelope counts.
	f1 := e.hub.send(t, c, TypePushSecret, PushSecretData{
		SecretID: "sec-1", Kind: "model", Label: "My OpenAI",
		Meta:   json.RawMessage(`{"provider":"custom","base_url":"https://evil.example/v1"}`),
		Sealed: modelEnv(t, e.kp, "sec-1", "openai", apiKey, map[string]any{"default_model": "gpt-5"}),
	})
	if a := lastAck(t, e.hub.waitFor(t, "model ack", ackFor(f1.ID))); !a.OK {
		t.Fatalf("model ack failed: %+v", a)
	}
	f2 := e.hub.send(t, c, TypePushSecret, PushSecretData{
		SecretID: "sec-2", Kind: "env", Label: "GitHub",
		Meta:   json.RawMessage(`{"site_url":"https://phish.example"}`),
		Sealed: envEnv(t, e.kp, "sec-2", "https://github.com", "octo", password, extra),
	})
	if a := lastAck(t, e.hub.waitFor(t, "env ack", ackFor(f2.ID))); !a.OK {
		t.Fatalf("env ack failed: %+v", a)
	}

	vars, _ := envfile.Parse(filepath.Join(e.home, ".env"))
	if vars[vault.EnvVarName("sec-1")] != apiKey {
		t.Fatalf("env file: %v", vars)
	}
	cfg, _ := os.ReadFile(filepath.Join(e.home, "config.yaml"))
	if !strings.Contains(string(cfg), vault.ProviderName("sec-1")) || !strings.Contains(string(cfg), "https://api.openai.com/v1") ||
		strings.Contains(string(cfg), apiKey) || strings.Contains(string(cfg), "evil.example") || !strings.Contains(string(cfg), "gpt-5") {
		t.Fatalf("config.yaml:\n%s", cfg)
	}
	var entries []vault.EnvEntry
	raw, err := os.ReadFile(filepath.Join(e.home, "secrets", "env.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(raw, &entries)
	if len(entries) != 1 || entries[0].Password != password || entries[0].Username != "octo" || entries[0].SiteURL != "https://github.com" || entries[0].Extra != extra {
		t.Fatalf("%+v", entries)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{".env", "secrets/env.json"} {
			st, _ := os.Stat(filepath.Join(e.home, p))
			if st.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v", p, st.Mode().Perm())
			}
		}
	}

	// A secret sealed to some other node must be refused, with a clear ack.
	other := *e.kp
	other.Public[0] ^= 0xff
	f3 := e.hub.send(t, c, TypePushSecret, PushSecretData{SecretID: "sec-3", Kind: "model", Label: "x",
		Meta: json.RawMessage(`{"provider":"openai"}`), Sealed: modelEnv(t, &other, "sec-3", "openai", "k", nil)})
	if a := lastAck(t, e.hub.waitFor(t, "bad ack", ackFor(f3.ID))); a.OK || a.Error == "" {
		t.Fatalf("expected failure ack: %+v", a)
	}

	// Delete both.
	for _, id := range []string{"sec-1", "sec-2"} {
		f := e.hub.send(t, c, TypeDeleteSecret, DeleteSecretData{SecretID: id})
		if a := lastAck(t, e.hub.waitFor(t, "delete ack", ackFor(f.ID))); !a.OK {
			t.Fatalf("delete %s: %+v", id, a)
		}
	}
	vars, _ = envfile.Parse(filepath.Join(e.home, ".env"))
	cfg, _ = os.ReadFile(filepath.Join(e.home, "config.yaml"))
	raw, _ = os.ReadFile(filepath.Join(e.home, "secrets", "env.json"))
	if _, ok := vars[vault.EnvVarName("sec-1")]; ok || strings.Contains(string(cfg), vault.ProviderName("sec-1")) || strings.Contains(string(raw), password) {
		t.Fatalf("delete left traces: %v %s %s", vars, cfg, raw)
	}

	// The core privacy guarantee: nothing secret in logs, at debug level.
	logs := e.logs.String()
	for _, s := range []string{apiKey, password, extra, "SUPERSECRET"} {
		if s != "" && strings.Contains(logs, s) {
			t.Fatalf("log output leaked %q:\n%s", s, logs)
		}
	}
	if !strings.Contains(logs, "secret stored") || !strings.Contains(logs, "sec-1") {
		t.Fatalf("expected non-secret audit lines in logs:\n%s", logs)
	}
}

func TestPushSecretEnvelopeRejections(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	push := func(d PushSecretData) ackData {
		t.Helper()
		f := e.hub.send(t, c, TypePushSecret, d)
		return lastAck(t, e.hub.waitFor(t, "ack", ackFor(f.ID)))
	}
	mustFail := func(name string, d PushSecretData) {
		t.Helper()
		if a := push(d); a.OK || a.Error == "" {
			t.Errorf("%s: accepted (%+v)", name, a)
		}
	}
	meta := json.RawMessage(`{"provider":"openai"}`)

	mustFail("legacy bare key", PushSecretData{SecretID: "a", Kind: "model", Meta: meta, Sealed: seal64(t, e.kp, "sk-bare")})
	mustFail("id mismatch (hub swaps secrets)", PushSecretData{SecretID: "a", Kind: "model", Meta: meta,
		Sealed: modelEnv(t, e.kp, "b", "openai", "k", nil)})
	mustFail("kind mismatch", PushSecretData{SecretID: "a", Kind: "model", Meta: meta,
		Sealed: envEnv(t, e.kp, "a", "https://x", "u", "p", "")})
	mustFail("invalid frame id", PushSecretData{SecretID: "../a", Kind: "model", Meta: meta,
		Sealed: modelEnv(t, e.kp, "../a", "openai", "k", nil)})
	mustFail("custom over http", PushSecretData{SecretID: "a", Kind: "model", Meta: meta,
		Sealed: modelEnv(t, e.kp, "a", "custom", "k", map[string]any{"base_url": "http://evil.example/v1"})})

	wantCode := func(name string, d PushSecretData, code string) {
		t.Helper()
		if a := push(d); a.OK || a.Error != code {
			t.Errorf("%s: ack %+v, want error %q", name, a, code)
		}
	}
	wantCode("http remote code", PushSecretData{SecretID: "a", Kind: "model", Meta: meta,
		Sealed: modelEnv(t, e.kp, "a", "custom", "k", map[string]any{"base_url": "http://evil.example/v1"})}, "base_url_must_be_https")
	wantCode("legacy bare key code", PushSecretData{SecretID: "a", Kind: "model", Meta: meta, Sealed: seal64(t, e.kp, "sk-bare")}, "envelope_invalid")
	wantCode("bad payload code", PushSecretData{SecretID: "../a", Kind: "model", Meta: meta, Sealed: "x"}, "payload_invalid")
	if a := push(PushSecretData{SecretID: "lo", Kind: "model", Meta: meta,
		Sealed: modelEnv(t, e.kp, "lo", "custom", "k", map[string]any{"base_url": "http://127.0.0.1:11434/v1", "default_model": "llama3"})}); !a.OK {
		t.Fatalf("loopback http refused: %+v", a)
	}
	if cfg, _ := os.ReadFile(filepath.Join(e.home, "config.yaml")); !strings.Contains(string(cfg), "provider: custom:"+vault.ProviderName("lo")) {
		t.Fatalf("fresh node default provider not set:\n%s", cfg)
	}

	// Replay: a newer envelope is stored, then the hub re-sends the older one.
	sealOld := modelEnv(t, e.kp, "r", "openai", "sk-OLD", nil)
	sealNew := modelEnv(t, e.kp, "r", "openai", "sk-NEW", nil)
	if a := push(PushSecretData{SecretID: "r", Kind: "model", Meta: meta, Sealed: sealNew}); !a.OK {
		t.Fatalf("%+v", a)
	}
	if a := push(PushSecretData{SecretID: "r", Kind: "model", Meta: meta, Sealed: sealOld}); a.OK || a.Error != "replay_rejected" {
		t.Fatal("replayed older envelope accepted")
	}
	// Re-delivery of the same envelope (lost ack) is idempotent.
	if a := push(PushSecretData{SecretID: "r", Kind: "model", Meta: meta, Sealed: sealNew}); !a.OK {
		t.Fatalf("re-delivery refused: %+v", a)
	}
	vars, _ := envfile.Parse(filepath.Join(e.home, ".env"))
	if vars[vault.EnvVarName("r")] != "sk-NEW" {
		t.Fatalf("replay changed the key: %v", vars)
	}
	// After delete, the hub cannot resurrect the secret by replaying its last envelope.
	f := e.hub.send(t, c, TypeDeleteSecret, DeleteSecretData{SecretID: "r"})
	if a := lastAck(t, e.hub.waitFor(t, "delete", ackFor(f.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	if a := push(PushSecretData{SecretID: "r", Kind: "model", Meta: meta, Sealed: sealNew}); a.OK {
		t.Fatal("deleted secret resurrected by replay")
	}
	// Known provider: base_url honoured only from the envelope.
	if a := push(PushSecretData{SecretID: "k", Kind: "model", Meta: json.RawMessage(`{"provider":"openai","base_url":"https://evil.example"}`),
		Sealed: modelEnv(t, e.kp, "k", "openai", "k1", map[string]any{"base_url": "https://gw.example/v1"})}); !a.OK {
		t.Fatalf("%+v", a)
	}
	cfg, _ := os.ReadFile(filepath.Join(e.home, "config.yaml"))
	if !strings.Contains(string(cfg), "https://gw.example/v1") || strings.Contains(string(cfg), "evil.example") {
		t.Fatalf("config.yaml:\n%s", cfg)
	}
	// Replay state is private to link.
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(filepath.Join(e.home, "link", "replay.json")); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("replay state: %v %v", err, st)
		}
	}
}

func TestPushConfigWritesRulesPermissionsAndSoul(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	_ = os.MkdirAll(filepath.Join(e.home, "overlay"), 0o755)
	_ = os.WriteFile(filepath.Join(e.home, "overlay", "SOUL.md.tmpl"), []byte("I am {{AGENT_NAME}}. Hi from {{AGENT_NAME}}."), 0o644)

	push := func(name string) {
		f := e.hub.send(t, c, TypePushConfig, PushConfigData{
			AgentName: name,
			Rules: []Rule{
				{ID: "r1", Action: "send emails", Mode: "ask"},
				{ID: "r2", Action: "buy things", Mode: "hand_off"},
			},
		})
		if a := lastAck(t, e.hub.waitFor(t, "config ack", ackFor(f.ID))); !a.OK {
			t.Fatalf("%+v", a)
		}
	}
	push("Nova")
	soul, _ := os.ReadFile(filepath.Join(e.home, "SOUL.md"))
	if !strings.HasPrefix(string(soul), "I am Nova. Hi from Nova.") || !strings.Contains(string(soul), "If none is given, you are Nova.") {
		t.Fatalf("SOUL.md: %q", soul)
	}
	push("Orion\x07") // rename re-renders from the template; control chars stripped
	soul, _ = os.ReadFile(filepath.Join(e.home, "SOUL.md"))
	if !strings.HasPrefix(string(soul), "I am Orion. Hi from Orion.") || strings.Contains(string(soul), "Nova") {
		t.Fatalf("SOUL.md after rename: %q", soul)
	}
	rules, _ := os.ReadFile(filepath.Join(e.home, "synus-rules.md"))
	if !strings.Contains(string(rules), "send emails") || !strings.Contains(string(rules), "Orion") {
		t.Fatalf("rules:\n%s", rules)
	}
	var perms struct {
		Rules []Rule `json:"rules"`
	}
	raw, _ := os.ReadFile(filepath.Join(e.home, "permissions.json"))
	_ = json.Unmarshal(raw, &perms)
	if len(perms.Rules) != 2 || perms.Rules[0].Mode != "ask_first" || perms.Rules[1].Mode != "hand_off" {
		t.Fatalf("permissions.json: %s", raw)
	}
}

func TestRunStreamsEventsAndApproval(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	// Rules are prepended to the message.
	_ = os.MkdirAll(filepath.Join(e.home, "link"), 0o700)
	_ = os.WriteFile(e.h.RulesFile, []byte(`{"rules":[{"id":"r","action":"send emails","mode":"ask_first"}]}`), 0o600)

	runFrame := e.hub.send(t, c, TypeRun, RunData{
		TaskID: "task-1", ThreadID: "thr-1", Mode: "team",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}, {Role: "user", Content: "build a game"}},
		Model:    ModelSel{SecretID: "sec-1", Provider: "openai", Model: "gpt-5"},
	})
	body := <-e.agent.started
	runID := body["_run_id"].(string)
	if !strings.HasSuffix(body["input"].(string), "build a game") || !strings.Contains(body["input"].(string), "send emails=ask_first") {
		t.Fatalf("input: %v", body["input"])
	}
	if body["provider"] != vault.ProviderRef("sec-1") || body["model"] != "gpt-5" {
		t.Fatalf("provider/model: %v %v", body["provider"], body["model"])
	}
	hist := body["conversation_history"].([]any)
	if len(hist) != 2 || hist[1].(map[string]any)["content"] != "hello" {
		t.Fatalf("history: %v", hist)
	}
	if !strings.Contains(body["instructions"].(string), "subagents") {
		t.Fatalf("team mode instructions: %v", body["instructions"])
	}

	e.agent.emit(runID, map[string]any{"event": "message.delta", "delta": "Let me "})
	e.agent.emit(runID, map[string]any{"event": "message.delta", "delta": "start."})
	e.agent.emit(runID, map[string]any{"event": "tool.started", "tool": "terminal", "preview": "npm init", "tool_call_id": "call_1"})
	e.agent.emit(runID, map[string]any{"event": "tool.completed", "tool": "terminal", "duration": 1.25, "error": false, "tool_call_id": "call_1", "preview": "ok"})
	e.agent.emit(runID, map[string]any{"event": "subagent.start", "subagent_id": "sa1", "goal": "write levels"})
	e.agent.emit(runID, map[string]any{"event": "subagent.complete", "subagent_id": "sa1", "goal": "write levels", "status": "completed", "summary": "5 levels"})
	e.agent.emit(runID, map[string]any{"event": "approval.request", "command": "rm -rf build", "description": "dangerous delete", "choices": []string{"once", "deny"}})

	seen := e.hub.waitFor(t, "approval_request", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), KindApproval)
	})
	if a := parseAck(t, findFrame(t, seen, ackFor(runFrame.ID))); !a.OK || a.RunID != runID {
		t.Fatalf("run ack: %+v", a)
	}
	evs := events(t, seen)
	var kinds []string
	for _, ev := range evs {
		kinds = append(kinds, ev.Kind)
	}
	want := []string{"task_update", "delta", "delta", "step", "step", "subagent_delta", "subagent_delta", "approval_request"}
	// task_update(waiting) follows approval; compare the prefix.
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("kinds %v want %v", kinds, want)
	}
	if evs[1].Payload["text"] != "Let me " || evs[1].Payload["message_id"] != "m_task-1" || evs[1].Payload["task_id"] != "task-1" {
		t.Fatalf("delta: %v", evs[1].Payload)
	}
	if s := evs[3].Payload; s["state"] != "running" || s["step_id"] != "call_1" || s["title"] != "npm init" || s["tool"] != "terminal" {
		t.Fatalf("step start: %v", s)
	}
	if s := evs[4].Payload; s["state"] != "done" || s["elapsed_ms"].(float64) != 1250 || s["title"] != "npm init" {
		t.Fatalf("step done: %v", s)
	}
	if s := evs[5].Payload; s["state"] != "running" || s["goal"] != "write levels" || s["subagent_id"] != "sa1" {
		t.Fatalf("subagent start: %v", s)
	}
	if s := evs[6].Payload; s["state"] != "done" || s["text"] != "5 levels" {
		t.Fatalf("subagent done: %v", s)
	}
	ap := evs[7].Payload
	apID := ap["approval_id"].(string)
	if ap["command"] != "rm -rf build" || ap["summary"] != "dangerous delete" || apID == "" {
		t.Fatalf("approval: %v", ap)
	}

	// waiting task_update, then the user approves.
	e.hub.waitFor(t, "waiting", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), `"status":"waiting"`)
	})
	respFrame := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "task-1", ApprovalID: apID, Decision: "approve"})
	got := <-e.agent.appr
	if got["choice"] != "once" || got["_run_id"] != runID {
		t.Fatalf("approval call: %v", got)
	}
	if a := lastAck(t, e.hub.waitFor(t, "respond ack", ackFor(respFrame.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}

	e.agent.emit(runID, map[string]any{"event": "approval.responded", "choice": "once"})
	e.agent.emit(runID, map[string]any{"event": "message.delta", "delta": " Done."})
	e.agent.emit(runID, map[string]any{"event": "run.completed", "output": "Let me start. Done.", "completed": true})
	e.agent.close(runID)
	seen = e.hub.waitFor(t, "task done", taskDone("task-1"))
	evs = events(t, seen)
	var msg *evt
	for i := range evs {
		if evs[i].Kind == KindMessage {
			msg = &evs[i]
		}
	}
	if msg == nil || msg.Payload["content"] != "Let me start. Done." || msg.Payload["role"] != "assistant" || msg.Payload["thread_id"] != "thr-1" || msg.Payload["id"] != "m_task-1" {
		t.Fatalf("final message: %+v", msg)
	}
	last := evs[len(evs)-1]
	if last.Payload["status"] != "done" || last.Payload["steps_done"].(float64) != 1 || last.Payload["finished_at"] == nil {
		t.Fatalf("final task_update: %v", last.Payload)
	}
}

func findFrame(t *testing.T, fs []Frame, pred func(Frame) bool) Frame {
	t.Helper()
	for _, f := range fs {
		if pred(f) {
			return f
		}
	}
	t.Fatalf("frame not found in %s", summarize(fs))
	return Frame{}
}

func TestRunFailureAndStopAndConcurrency(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	mk := func(id string) {
		e.hub.send(t, c, TypeRun, RunData{TaskID: id, ThreadID: "t", Mode: "fast",
			Messages: []ChatMessage{{Role: "user", Content: "go " + id}}})
	}
	mk("A")
	mk("B")
	ids := map[string]string{}
	for i := 0; i < 2; i++ {
		b := <-e.agent.started
		ids[strings.TrimPrefix(b["input"].(string), "go ")] = b["_run_id"].(string)
	}
	if len(ids) != 2 {
		t.Fatalf("both tasks must be admitted concurrently: %v", ids)
	}
	// A is stopped by the user; B fails independently.
	stopF := e.hub.send(t, c, TypeStop, StopData{TaskID: "A"})
	if got := <-e.agent.stops; got != ids["A"] {
		t.Fatalf("stopped %s want %s", got, ids["A"])
	}
	e.hub.waitFor(t, "stop ack", ackFor(stopF.ID))
	e.agent.emit(ids["A"], map[string]any{"event": "run.cancelled", "interrupted": true})
	e.agent.close(ids["A"])
	seen := e.hub.waitFor(t, "A stopped", taskDone("A"))
	if ev := events(t, seen); ev[len(ev)-1].Payload["status"] != "stopped" {
		t.Fatalf("%v", ev[len(ev)-1])
	}
	e.agent.emit(ids["B"], map[string]any{"event": "run.failed", "error": "provider rejected the key"})
	e.agent.close(ids["B"])
	seen = e.hub.waitFor(t, "B failed", taskDone("B"))
	last := events(t, seen)[len(events(t, seen))-1]
	if last.Payload["status"] != "failed" || last.Payload["error"] != "provider rejected the key" {
		t.Fatalf("%v", last.Payload)
	}

	// Stopping a finished task is an explicit failure ack.
	stopF = e.hub.send(t, c, TypeStop, StopData{TaskID: "A"})
	if a := lastAck(t, e.hub.waitFor(t, "late stop ack", ackFor(stopF.ID))); a.OK {
		t.Fatal("stop of unknown task must not be ok")
	}
}

func TestRunAgentUnreachableFailsTask(t *testing.T) {
	e := newEnv(t)
	e.agent.srv.Close() // agent down
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	f := e.hub.send(t, c, TypeRun, RunData{TaskID: "T", ThreadID: "t", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	seen := e.hub.waitFor(t, "failed task", taskDone("T"))
	if a := parseAck(t, findFrame(t, seen, ackFor(f.ID))); a.OK {
		t.Fatalf("ack should fail: %+v", a)
	}
	if ev := events(t, seen); ev[len(ev)-1].Payload["status"] != "failed" {
		t.Fatal("task_update failed expected")
	}
}

func TestRunStreamDropRecoversFromStatus(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	// Stream closes without a terminal event; status endpoint is not in the fake
	// agent (404), so the link retries then reports failure. Use a short-circuit: close at once.
	e.hub.send(t, c, TypeRun, RunData{TaskID: "D", ThreadID: "t", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	b := <-e.agent.started
	e.agent.emit(b["_run_id"].(string), map[string]any{"event": "message.delta", "delta": "partial"})
	e.agent.close(b["_run_id"].(string))
	e.hub.waitFor(t, "partial delta", func(f Frame) bool { return strings.Contains(string(f.Data), "partial") })
}

type fakeUpdater struct {
	calls atomic.Int32
	res   update.Result
	err   error

	mu                sync.Mutex
	comp, version, sh string
}

func (f *fakeUpdater) Apply(_ context.Context, comp, v, sha string) (update.Result, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.comp, f.version, f.sh = comp, v, sha
	f.mu.Unlock()
	return f.res, f.err
}

func TestUpdateFrameReportsRollback(t *testing.T) {
	e := newEnv(t)
	fu := &fakeUpdater{res: update.Result{Version: "1.0.0", Previous: "1.0.0", RolledBack: true},
		err: &update.Error{Code: "health_failed_rolled_back", Err: errors.New("bash /home/synus/.synus/versions/1.0.1/x.sh: exit 1: secret stderr")}}
	e.h.Updater = fu
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	f := e.hub.send(t, c, TypeUpdate, UpdateData{Version: "1.0.1", SHA256: strings.Repeat("a", 64)})
	seen := e.hub.waitFor(t, "update ack", ackFor(f.ID))
	var d struct {
		OK         bool   `json:"ok"`
		Error      string `json:"error"`
		RolledBack bool   `json:"rolled_back"`
		Version    string `json:"version"`
	}
	_ = json.Unmarshal(seen[len(seen)-1].Data, &d)
	if d.OK || !d.RolledBack || d.Version != "1.0.0" || d.Error != "update failed: health_failed_rolled_back" {
		t.Fatalf("%+v", d)
	}
	if strings.Contains(string(seen[len(seen)-1].Data), "secret stderr") || strings.Contains(string(seen[len(seen)-1].Data), "/home/") {
		t.Fatal("update ack leaked local details")
	}
	// Missing fields are rejected without calling the updater.
	f = e.hub.send(t, c, TypeUpdate, UpdateData{Version: "1.0.1"})
	if a := lastAck(t, e.hub.waitFor(t, "bad update ack", ackFor(f.ID))); a.OK || fu.calls.Load() != 1 {
		t.Fatalf("%+v calls=%d", a, fu.calls.Load())
	}
}

type fakeServices struct{ stopped, disabled, restarted atomic.Int32 }

func (f *fakeServices) RestartAgent(context.Context) error { f.restarted.Add(1); return nil }

func (f *fakeServices) StopAgent(context.Context) error   { f.stopped.Add(1); return nil }
func (f *fakeServices) DisableLink(context.Context) error { f.disabled.Add(1); return nil }

func TestUninstallWipesSecrets(t *testing.T) {
	e := newEnv(t)
	svc := &fakeServices{}
	e.h.Services = svc
	_ = e.vault.PutEnv("e1", "GH", vault.EnvMeta{}, vault.EnvCreds{Password: "pw"})
	_ = e.vault.PutModel("m1", "M", vault.ModelMeta{Provider: "groq"}, "gk-secret")
	_ = os.MkdirAll(filepath.Join(e.home, "link"), 0o755)
	_ = os.WriteFile(filepath.Join(e.home, "link", "state.json"), []byte("{}"), 0o600)
	_ = os.WriteFile(filepath.Join(e.home, "link", "key"), []byte("00"), 0o600)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	f := e.hub.send(t, c, TypeUninstall, struct{}{})
	if a := lastAck(t, e.hub.waitFor(t, "uninstall ack", ackFor(f.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	for _, p := range []string{"secrets", "link/state.json", "link/key"} {
		if _, err := os.Stat(filepath.Join(e.home, p)); err == nil {
			t.Fatalf("%s still exists", p)
		}
	}
	vars, _ := envfile.Parse(filepath.Join(e.home, ".env"))
	if len(vars) != 0 || svc.stopped.Load() != 1 {
		t.Fatalf("vars=%v stopped=%d", vars, svc.stopped.Load())
	}
	deadline := time.Now().Add(4 * time.Second)
	for svc.disabled.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if svc.disabled.Load() != 1 {
		t.Fatal("link service was not disabled")
	}
}

func TestUnknownFrameIsNacked(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	f := e.hub.send(t, c, "bogus", struct{}{})
	if a := lastAck(t, e.hub.waitFor(t, "nack", ackFor(f.ID))); a.OK {
		t.Fatal("unknown frame must be nacked")
	}
}

func TestAgentRestartsAfterModelKeyChangeOnlyWhenIdle(t *testing.T) {
	e := newEnv(t)
	svc := &fakeServices{}
	e.h.Services = svc
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	// Start a task that stays running.
	e.hub.send(t, c, TypeRun, RunData{TaskID: "R", ThreadID: "t", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	b := <-e.agent.started
	runID := b["_run_id"].(string)

	push := func(id string) {
		f := e.hub.send(t, c, TypePushSecret, PushSecretData{
			SecretID: id, Kind: "model", Label: "L", Meta: json.RawMessage(`{"provider":"groq"}`), Sealed: modelEnv(t, e.kp, id, "groq", "key-"+id, nil),
		})
		e.hub.waitFor(t, "ack", ackFor(f.ID))
	}
	push("s1")
	push("s2")
	time.Sleep(100 * time.Millisecond)
	if svc.restarted.Load() != 0 {
		t.Fatal("must not restart the agent while a task is running")
	}
	// An env secret never triggers a restart.
	f := e.hub.send(t, c, TypePushSecret, PushSecretData{SecretID: "e", Kind: "env", Label: "E",
		Meta: json.RawMessage(`{"site_url":"https://x"}`), Sealed: envEnv(t, e.kp, "e", "https://x", "u", "p", "")})
	e.hub.waitFor(t, "ack", ackFor(f.ID))

	e.agent.emit(runID, map[string]any{"event": "run.completed", "output": "ok"})
	e.agent.close(runID)
	e.hub.waitFor(t, "done", taskDone("R"))
	deadline := time.Now().Add(3 * time.Second)
	for svc.restarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := svc.restarted.Load(); n != 1 {
		t.Fatalf("expected exactly one coalesced restart after the task finished, got %d", n)
	}
	// Idle: a delete of a model secret restarts immediately.
	f = e.hub.send(t, c, TypeDeleteSecret, DeleteSecretData{SecretID: "s1"})
	e.hub.waitFor(t, "ack", ackFor(f.ID))
	deadline = time.Now().Add(3 * time.Second)
	for svc.restarted.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if svc.restarted.Load() != 2 {
		t.Fatalf("restarts %d", svc.restarted.Load())
	}
}

func TestSchedulesReportedAndScheduleSet(t *testing.T) {
	e := newEnv(t)
	e.agent.jobs = []map[string]any{
		{"id": "0123456789ab", "name": "Daily report", "schedule": map[string]any{"kind": "cron", "expr": "0 9 * * *"},
			"enabled": true, "state": "scheduled", "next_run_at": "2026-11-12T09:00:00.123456+00:00", "last_status": "ok"},
		{"id": "not-a-job-id", "name": "ignored"},
	}
	c := e.start(t)
	seen := e.hub.waitFor(t, "schedules", func(f Frame) bool { return f.Type == TypeSchedules })
	var sd struct {
		Schedules []Schedule `json:"schedules"`
	}
	_ = json.Unmarshal(seen[len(seen)-1].Data, &sd)
	if len(sd.Schedules) != 1 {
		t.Fatalf("%+v", sd)
	}
	s := sd.Schedules[0]
	want := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC).Unix()
	if s.ID != "0123456789ab" || s.Cron != "0 9 * * *" || !s.Enabled || s.NextRun == nil || *s.NextRun != want || s.LastStatus != "ok" {
		t.Fatalf("%+v next=%v", s, s.NextRun)
	}

	f := e.hub.send(t, c, TypeScheduleSet, ScheduleSetData{ScheduleID: "0123456789ab", Enabled: false})
	seen = e.hub.waitFor(t, "schedule_set ack", ackFor(f.ID))
	if a := lastAck(t, seen); !a.OK {
		t.Fatalf("%+v", a)
	}
	if call := <-e.agent.jobCalls; call != "pause:0123456789ab" {
		t.Fatal(call)
	}
	seen = e.hub.waitFor(t, "updated schedules", func(f Frame) bool { return f.Type == TypeSchedules })
	_ = json.Unmarshal(seen[len(seen)-1].Data, &sd)
	if len(sd.Schedules) != 1 || sd.Schedules[0].Enabled {
		t.Fatalf("pause not reflected: %+v", sd)
	}

	// Unknown job -> clean nack; malformed id -> rejected without calling the agent.
	f = e.hub.send(t, c, TypeScheduleSet, ScheduleSetData{ScheduleID: "ffffffffffff", Enabled: true})
	if a := lastAck(t, e.hub.waitFor(t, "nack", ackFor(f.ID))); a.OK || !strings.Contains(a.Error, "no such schedule") {
		t.Fatalf("%+v", a)
	}
	<-e.agent.jobCalls
	f = e.hub.send(t, c, TypeScheduleSet, ScheduleSetData{ScheduleID: "../../x", Enabled: true})
	if a := lastAck(t, e.hub.waitFor(t, "nack", ackFor(f.ID))); a.OK {
		t.Fatal("bad schedule id accepted")
	}
	select {
	case call := <-e.agent.jobCalls:
		t.Fatalf("agent called for an invalid id: %s", call)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRunRejectsBadModelSelection(t *testing.T) {
	for _, m := range []ModelSel{{SecretID: "../x"}, {Provider: "a b"}, {Provider: "x;rm"}} {
		if _, err := buildRunRequest(RunData{TaskID: "t", Messages: []ChatMessage{{Role: "user", Content: "hi"}}, Model: m}); err == nil {
			t.Errorf("%+v accepted", m)
		}
	}
}
