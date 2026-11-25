package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/ssh"
	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/store"
	syncpkg "github.com/synus/hub/internal/sync"
	"github.com/synus/hub/internal/wire"
)

const testPublicURL = "https://hub.example.test"

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type e2e struct {
	t         *testing.T
	st        contracts.Store
	dataDir   string
	bundleDir string
	ts        *httptest.Server
	link      *linkhub.Hub
	prov      *provision.Provisioner
	logs      *syncBuffer
	published chan contracts.SyncEvent
}

type e2eOpts struct {
	allowPrivate bool
	noPublicURL  bool
	// tweak edits the Deps before the handler is built (cloud tests).
	tweak func(*Deps)
}

func newE2E(t *testing.T, o e2eOpts) *e2e {
	t.Helper()
	logs := &syncBuffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	dir := t.TempDir()
	st, err := store.New(dir, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNUS_BUILTIN_BUNDLE_DIR", t.TempDir()) // never pick up a real /app/releases
	e := &e2e{t: t, st: st, dataDir: dir, bundleDir: t.TempDir(), logs: logs, published: make(chan contracts.SyncEvent, 4096)}
	syn := syncpkg.New()
	publish := func(uid string, ev contracts.SyncEvent) {
		syn.Publish(uid, ev)
		select {
		case e.published <- ev:
		default:
		}
	}
	e.link = linkhub.New(st, linkhub.Options{Publish: publish, PingEvery: time.Hour})
	public := testPublicURL
	if o.noPublicURL {
		public = ""
	}
	script := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(script, []byte("#!/bin/bash\necho hub=__SYNUS_HUB_URL__\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if public != "" {
		e.prov = NewProvisioner(st, e.link, provision.Config{
			AllowPrivate: o.allowPrivate, PublicURL: public, DialTimeout: 5 * time.Second,
			PollOnlineEach: 20 * time.Millisecond, WaitOnline: 10 * time.Second,
		}, script, e.bundleDir, provision.NewGoQueue(2, time.Minute))
	}
	deps := Deps{
		Store: st, WS: syn, Publish: publish, TokenSecret: testSecret,
		Link: e.link, Prov: e.prov, PublicURL: public, BundleDir: e.bundleDir, InstallScriptPath: script,
	}
	if o.tweak != nil {
		o.tweak(&deps)
	}
	h := New(deps)
	e.ts = httptest.NewServer(h)
	t.Cleanup(func() {
		e.ts.Close()
		e.link.Close()
		if e.prov != nil {
			e.prov.Close()
		}
		st.Close()
	})
	return e
}

func (e *e2e) do(method, path, tok string, body any) (int, map[string]any) {
	e.t.Helper()
	// Secret creation needs a browser-generated id; inject one unless the test sets it.
	if bm, ok := body.(map[string]any); ok && method == "POST" && path == "/api/secrets" {
		if _, has := bm["id"]; !has {
			bm["id"] = "s" + randomHex(8)
		}
	}
	code, raw := e.doRaw(method, path, tok, body, nil)
	var m map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	return code, m
}

func (e *e2e) doRaw(method, path, tok string, body any, hdr map[string]string) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (e *e2e) user(email string) string {
	e.t.Helper()
	code, m := e.do("POST", "/api/register", "", map[string]any{"email": email, "password": "correct-horse", "name": email})
	if code != 201 {
		e.t.Fatalf("register %s: %d %v", email, code, m)
	}
	return m["token"].(string)
}

func errCodeOf(m map[string]any) string {
	if eo, ok := m["error"].(map[string]any); ok {
		c, _ := eo["code"].(string)
		return c
	}
	return ""
}

func (e *e2e) expectStatus(want int, wantCode string, code int, m map[string]any, what string) {
	e.t.Helper()
	if code != want {
		e.t.Fatalf("%s: status %d (%v), want %d", what, code, m, want)
	}
	if wantCode != "" && errCodeOf(m) != wantCode {
		e.t.Fatalf("%s: error code %q, want %q (%v)", what, errCodeOf(m), wantCode, m)
	}
}

func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

type evt struct {
	Seq      int64
	ThreadID string
	Kind     string
	Payload  map[string]any
}

func (e *e2e) events(tok string) []evt {
	e.t.Helper()
	code, m := e.do("GET", "/api/events?since=0", tok, nil)
	if code != 200 {
		e.t.Fatalf("events: %d", code)
	}
	var out []evt
	for _, x := range m["events"].([]any) {
		mm := x.(map[string]any)
		p, _ := mm["payload"].(map[string]any)
		out = append(out, evt{int64(mm["seq_id"].(float64)), mm["thread_id"].(string), mm["kind"].(string), p})
	}
	return out
}

func kindsOf(evs []evt) []string {
	var k []string
	for _, x := range evs {
		k = append(k, x.Kind)
	}
	return k
}

// ---- fake node ----

type fakeNode struct {
	t      *testing.T
	e      *e2e
	pub    [32]byte
	priv   [32]byte
	id     string
	token  string
	ws     *websocket.Conn
	frames chan wire.Frame
	cancel context.CancelFunc
}

func (e *e2e) joinNode(tok, name string) (*fakeNode, string) {
	e.t.Helper()
	code, m := e.do("POST", "/api/nodes/join-token", tok, map[string]any{"name": name})
	e.expectStatus(201, "", code, m, "join-token")
	n := &fakeNode{t: e.t, e: e, id: m["node"].(map[string]any)["id"].(string)}
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		e.t.Fatal(err)
	}
	n.pub, n.priv = *pub, *priv
	return n, m["join_token"].(string)
}

func (n *fakeNode) register(joinToken string) (int, map[string]any) {
	return n.e.do("POST", "/api/node/register", "", map[string]any{
		"join_token": joinToken, "pubkey": base64.StdEncoding.EncodeToString(n.pub[:]),
		"pubkey_fingerprint": wire.PubKeyFingerprint(base64.StdEncoding.EncodeToString(n.pub[:])),
		"agent_version":      "1.0.0", "hostname": "test-host",
	})
}

func (n *fakeNode) mustRegister(joinToken string) {
	n.t.Helper()
	code, m := n.register(joinToken)
	n.e.expectStatus(200, "", code, m, "register")
	if m["node_id"] != n.id {
		n.t.Fatalf("node_id = %v want %s", m["node_id"], n.id)
	}
	n.token = m["node_token"].(string)
}

func (n *fakeNode) dial(token string) (*websocket.Conn, *http.Response, error) {
	url := "ws" + strings.TrimPrefix(n.e.ts.URL, "http") + "/api/node/link"
	return websocket.Dial(context.Background(), url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
}

func (n *fakeNode) connect() {
	n.t.Helper()
	ws, _, err := n.dial(n.token)
	if err != nil {
		n.t.Fatalf("dial link: %v", err)
	}
	n.attach(ws)
	n.send(wire.FrameHello, map[string]any{
		"node_id": n.id, "agent_version": "1.0.0",
		"resources": map[string]any{"cpu_pct": 7.5, "mem_used_mb": 512, "mem_total_mb": 4096, "disk_used_gb": 10.0, "disk_total_gb": 80.0},
	})
}

func (n *fakeNode) attach(ws *websocket.Conn) {
	n.ws = ws
	frames := make(chan wire.Frame, 128)
	n.frames = frames
	ctx, cancel := context.WithCancel(context.Background())
	n.cancel = cancel
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				close(frames)
				return
			}
			var f wire.Frame
			if json.Unmarshal(data, &f) != nil {
				continue
			}
			if f.Type == wire.FramePing {
				continue
			}
			frames <- f
		}
	}()
	n.t.Cleanup(func() { cancel(); ws.CloseNow() })
}

func (n *fakeNode) send(typ string, data any) {
	n.t.Helper()
	raw, _ := json.Marshal(data)
	b, _ := json.Marshal(wire.Frame{ID: randomHex(8), Type: typ, Data: raw})
	if err := n.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		n.t.Fatalf("node send %s: %v", typ, err)
	}
}

func (n *fakeNode) ack(f wire.Frame, ok bool, errMsg string) {
	n.t.Helper()
	d := map[string]any{"ref_id": f.ID, "ok": ok}
	if errMsg != "" {
		d["error"] = errMsg
	}
	n.send(wire.FrameAck, d)
}

func (n *fakeNode) event(taskID, kind string, payload map[string]any) {
	n.t.Helper()
	n.send(wire.FrameEvent, map[string]any{"task_id": taskID, "kind": kind, "payload": payload})
}

func (n *fakeNode) expect(typ string) wire.Frame {
	n.t.Helper()
	deadline := time.After(6 * time.Second)
	for {
		select {
		case f, ok := <-n.frames:
			if !ok {
				n.t.Fatalf("link closed while waiting for %s frame", typ)
			}
			if f.Type == typ {
				return f
			}
		case <-deadline:
			n.t.Fatalf("timed out waiting for %s frame", typ)
		}
	}
}

// answer acks the next frame of type typ in the background (for HTTP calls
// that block on the node's answer) and returns the frame.
func (n *fakeNode) answer(typ string, ok bool, errMsg string) <-chan wire.Frame {
	ch := make(chan wire.Frame, 1)
	go func() {
		deadline := time.After(6 * time.Second)
		for {
			select {
			case f, open := <-n.frames:
				if !open {
					return
				}
				if f.Type == typ {
					n.ack(f, ok, errMsg)
					ch <- f
					return
				}
			case <-deadline:
				return
			}
		}
	}()
	return ch
}

func (n *fakeNode) seal(plain string) string {
	ct, err := box.SealAnonymous(nil, []byte(plain), &n.pub, rand.Reader)
	if err != nil {
		n.t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(ct)
}

func (n *fakeNode) open(b64 string) string {
	n.t.Helper()
	ct, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		n.t.Fatal(err)
	}
	pt, ok := box.OpenAnonymous(nil, ct, &n.pub, &n.priv)
	if !ok {
		n.t.Fatal("could not open sealed secret")
	}
	return string(pt)
}

func decodeData[T any](t *testing.T, f wire.Frame) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(f.Data, &v); err != nil {
		t.Fatalf("decode %s frame: %v", f.Type, err)
	}
	return v
}

func nodeStatusOf(e *e2e, tok, id string) string {
	_, m := e.do("GET", "/api/nodes", tok, nil)
	for _, x := range m["nodes"].([]any) {
		n := x.(map[string]any)
		if n["id"] == id {
			return n["status"].(string)
		}
	}
	return ""
}

// ---- the full flow ----

func TestE2E_FullNodeLifecycle(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")

	// me: nothing yet.
	_, me := e.do("GET", "/api/me", tokA, nil)
	ob := me["onboarding"].(map[string]any)
	if ob["has_model"] != false || ob["has_node"] != false {
		t.Fatalf("onboarding = %v", ob)
	}

	// join token -> register -> link.
	node, join := e.joinNode(tokA, "my vps")
	code, m := e.do("POST", "/api/nodes/join-token", tokA, map[string]any{"name": ""})
	e.expectStatus(400, "invalid_name", code, m, "empty name")
	_, nodes := e.do("GET", "/api/nodes", tokA, nil)
	if got := nodes["nodes"].([]any)[0].(map[string]any); got["status"] != "installing" || got["pubkey"] != "" {
		t.Fatalf("fresh node = %v", got)
	}
	if code, m := e.do("GET", "/api/node/link", "", nil); code != 401 {
		t.Fatalf("link without token: %d %v", code, m)
	}
	if code, _ := e.do("GET", "/api/node/link", join, nil); code != 401 {
		t.Fatalf("join token must not open the link: %d", code)
	}
	node.mustRegister(join)
	code, m = node.register(join)
	e.expectStatus(401, "invalid_join_token", code, m, "join token reuse")
	if _, me := e.do("GET", "/api/me", tokA, nil); me["onboarding"].(map[string]any)["has_node"] != true {
		t.Fatal("has_node should be true once a node registered")
	}

	// Rules + agent name exist before the node connects: they are pushed on connect.
	code, m = e.do("PUT", "/api/agent", tokA, map[string]any{"name": "Nova"})
	e.expectStatus(200, "", code, m, "agent")
	code, m = e.do("PUT", "/api/rules", tokA, map[string]any{"rules": []any{map[string]any{"action": "spend money", "mode": "ask"}}})
	e.expectStatus(200, "", code, m, "rules")

	// A seal made while the node is offline stays pending and is delivered on connect.
	code, m = e.do("POST", "/api/secrets", tokA, map[string]any{
		"kind": "model", "label": "OpenAI", "meta": map[string]any{"provider": "openai", "default_model": "gpt-test"},
		"sealed": map[string]string{node.id: node.seal("sk-test-key-123456")},
	})
	e.expectStatus(201, "", code, m, "create secret")
	secID := m["secret"].(map[string]any)["id"].(string)
	if p := m["secret"].(map[string]any)["pending_nodes"].([]any); len(p) != 1 {
		t.Fatalf("pending_nodes = %v", p)
	}
	if _, me := e.do("GET", "/api/me", tokA, nil); me["onboarding"].(map[string]any)["has_model"] != false {
		t.Fatal("has_model must wait for the node's ack")
	}

	node.connect()
	eventually(t, "node online", func() bool { return nodeStatusOf(e, tokA, node.id) == "online" })
	pf := node.expect(wire.FramePushSecret) // pending secrets go first, then the config
	cfg := decodeData[wire.PushConfigData](t, node.expect(wire.FramePushConfig))
	if cfg.AgentName != "Nova" || len(cfg.Rules) != 1 || cfg.Rules[0].Mode != "ask" || cfg.Rules[0].ID == "" {
		t.Fatalf("push_config = %+v", cfg)
	}
	ps := decodeData[wire.PushSecretData](t, pf)
	if ps.SecretID != secID || ps.Kind != "model" || ps.Label != "OpenAI" || node.open(ps.Sealed) != "sk-test-key-123456" {
		t.Fatalf("push_secret = %+v", ps)
	}
	// Until the node acks the ciphertext is retained, afterwards it is gone.
	if p, _ := e.st.PendingSecrets(context.Background(), node.id); len(p) != 1 {
		t.Fatalf("pending before ack = %d", len(p))
	}
	node.ack(pf, true, "")
	eventually(t, "ciphertext deleted after ack", func() bool {
		p, _ := e.st.PendingSecrets(context.Background(), node.id)
		return len(p) == 0
	})
	_, secs := e.do("GET", "/api/secrets", tokA, nil)
	sec := secs["secrets"].([]any)[0].(map[string]any)
	if len(sec["nodes"].([]any)) != 1 || sec["nodes"].([]any)[0] != node.id || len(sec["pending_nodes"].([]any)) != 0 {
		t.Fatalf("secret after ack = %v", sec)
	}
	if bytes.Contains(mustJSON(secs), []byte("sealed")) || bytes.Contains(mustJSON(secs), []byte("ciphertext")) {
		t.Fatalf("secret listing exposes ciphertext: %s", mustJSON(secs))
	}
	if _, me := e.do("GET", "/api/me", tokA, nil); me["onboarding"].(map[string]any)["has_model"] != true {
		t.Fatal("has_model should be true after the ack")
	}
	// Node resources landed on the row.
	_, nodes = e.do("GET", "/api/nodes", tokA, nil)
	row := nodes["nodes"].([]any)[0].(map[string]any)
	if row["agent_version"] != "1.0.0" || row["resources"].(map[string]any)["mem_total_mb"].(float64) != 4096 || row["last_seen"] == nil {
		t.Fatalf("node row = %v", row)
	}

	// Chat: thread -> message -> run frame.
	code, m = e.do("POST", "/api/threads", tokA, map[string]any{"title": "Tetris", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	threadID := m["thread"].(map[string]any)["id"].(string)

	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tokA, map[string]any{"content": "make a Tetris game", "mode": "turbo"})
	e.expectStatus(400, "invalid_mode", code, m, "bad mode")
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tokA, map[string]any{"content": "   "})
	e.expectStatus(400, "invalid_content", code, m, "blank content")

	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tokA, map[string]any{"content": "make a Tetris game", "mode": "deep"})
	e.expectStatus(202, "", code, m, "post message")
	taskID := m["task"].(map[string]any)["id"].(string)
	if m["task"].(map[string]any)["status"] != "queued" || m["message"].(map[string]any)["role"] != "user" ||
		m["message"].(map[string]any)["task_id"] != taskID {
		t.Fatalf("response = %v", m)
	}
	rf := node.expect(wire.FrameRun)
	run := decodeData[wire.RunData](t, rf)
	if run.TaskID != taskID || run.ThreadID != threadID || run.Mode != "deep" ||
		run.Model.SecretID != secID || run.Model.Model != "gpt-test" ||
		len(run.Messages) != 1 || !strings.HasSuffix(run.Messages[0].Content, "make a Tetris game") {
		// (an old node gets the renamed default bot's name restated in front: botrun.Preamble)
		t.Fatalf("run = %+v", run)
	}
	node.ack(rf, true, "")

	// Node streams the run.
	node.event(taskID, "task_update", map[string]any{"id": taskID, "status": "running", "steps_done": 0})
	node.event(taskID, "delta", map[string]any{"message_id": "asst-1", "text": "Sure, "})
	node.event(taskID, "step", map[string]any{"step_id": "s1", "title": "write file", "state": "done", "tool": "write_file", "elapsed_ms": 40})
	node.event(taskID, "subagent_delta", map[string]any{"subagent_id": "sa1", "goal": "design", "state": "running"})
	node.event(taskID, "approval_request", map[string]any{"approval_id": "ap1", "summary": "Run npm install", "command": "npm install"})
	node.event(taskID, "task_update", map[string]any{"id": taskID, "status": "waiting"})
	eventually(t, "task waiting", func() bool {
		_, l := e.do("GET", "/api/tasks?status=waiting", tokA, nil)
		return len(l["tasks"].([]any)) == 1
	})

	// Approve from the browser side.
	code, m = e.do("POST", "/api/tasks/"+taskID+"/respond", tokA, map[string]any{"approval_id": "ap1", "decision": "maybe"})
	e.expectStatus(400, "invalid_decision", code, m, "bad decision")
	got := node.answer(wire.FrameRespond, true, "")
	code, m = e.do("POST", "/api/tasks/"+taskID+"/respond", tokA, map[string]any{"approval_id": "ap1", "decision": "approve", "text": "go"})
	e.expectStatus(202, "", code, m, "respond")
	rd := decodeData[wire.RespondData](t, <-got)
	if rd.TaskID != taskID || rd.ApprovalID != "ap1" || rd.Decision != "approve" || rd.Text != "go" {
		t.Fatalf("respond = %+v", rd)
	}

	node.event(taskID, "task_update", map[string]any{"id": taskID, "status": "running"})
	node.event(taskID, "delta", map[string]any{"message_id": "asst-1", "text": "done!"})
	node.event(taskID, "message", map[string]any{"id": "asst-1", "thread_id": "ignored-by-hub", "role": "user", "content": "Here is your Tetris game", "created_at": "2026-01-01T00:00:00Z"})
	node.event(taskID, "task_update", map[string]any{"id": taskID, "status": "done", "steps_done": 2, "finished_at": time.Now().UTC().Format(time.RFC3339)})
	// A late "running" update after done must not resurrect the task.
	node.event(taskID, "task_update", map[string]any{"id": taskID, "status": "running"})
	eventually(t, "task done", func() bool {
		_, l := e.do("GET", "/api/tasks?status=done", tokA, nil)
		return len(l["tasks"].([]any)) == 1
	})
	_, l := e.do("GET", "/api/tasks", tokA, nil)
	task := l["tasks"].([]any)[0].(map[string]any)
	if task["status"] != "done" || task["steps_done"].(float64) != 2 || task["finished_at"] == nil || task["thread_id"] != threadID ||
		task["node_id"] != node.id || task["mode"] != "deep" || task["model"] != "gpt-test" || task["title"] != "make a Tetris game" {
		t.Fatalf("task = %v", task)
	}
	// Final assistant message stored (role forced to assistant, thread forced to the task's).
	_, msgs := e.do("GET", "/api/threads/"+threadID+"/messages", tokA, nil)
	ml := msgs["messages"].([]any)
	if len(ml) != 2 {
		t.Fatalf("messages = %v", ml)
	}
	am := ml[1].(map[string]any)
	if am["role"] != "assistant" || am["id"] != "asst-1" || am["content"] != "Here is your Tetris game" || am["task_id"] != taskID || am["thread_id"] != threadID {
		t.Fatalf("assistant message = %v", am)
	}
	// Events persisted for replay in the right shapes.
	evs := e.events(tokA)
	seen := map[string]int{}
	for _, x := range evs {
		seen[x.Kind]++
		if x.Kind == "delta" || x.Kind == "step" || x.Kind == "approval_request" {
			if x.Payload["task_id"] != taskID || x.ThreadID != threadID {
				t.Errorf("%s event = %+v", x.Kind, x)
			}
		}
	}
	for kind, min := range map[string]int{"delta": 2, "step": 1, "subagent_delta": 1, "approval_request": 1, "task_update": 5, "message": 2, "node_status": 2, "secret_ack": 1} {
		if seen[kind] < min {
			t.Errorf("event kind %s: %d, want >= %d (all kinds: %v)", kind, seen[kind], min, kindsOf(evs))
		}
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].Seq <= evs[i-1].Seq {
			t.Fatalf("seq ids not increasing: %v", kindsOf(evs))
		}
	}
	var final evt
	for _, x := range evs {
		if x.Kind == "task_update" && x.Payload["status"] == "done" {
			final = x
		}
	}
	if final.Payload["id"] != taskID || final.Payload["steps_done"].(float64) != 2 {
		t.Fatalf("final task_update = %+v", final.Payload)
	}
	// Live publish happened too.
	var livePublished bool
loop:
	for {
		select {
		case ev := <-e.published:
			if ev.Kind == "message" {
				livePublished = true
				break loop
			}
		default:
			break loop
		}
	}
	if !livePublished {
		t.Error("events were not published to live clients")
	}

	// A finished task cannot be stopped; unknown tasks 404.
	code, m = e.do("POST", "/api/tasks/"+taskID+"/stop", tokA, nil)
	e.expectStatus(409, "task_finished", code, m, "stop finished")
	code, m = e.do("POST", "/api/tasks/nope/stop", tokA, nil)
	e.expectStatus(404, "task_not_found", code, m, "stop unknown")

	// Second run: stop it.
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tokA, map[string]any{"content": "and a snake game too"})
	e.expectStatus(202, "", code, m, "second message")
	task2 := m["task"].(map[string]any)["id"].(string)
	run2 := decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	if len(run2.Messages) != 3 || run2.Messages[1].Role != "assistant" || run2.Mode != "fast" {
		t.Fatalf("run2 history = %+v", run2)
	}
	node.event(task2, "task_update", map[string]any{"id": task2, "status": "running"})
	eventually(t, "task2 running", func() bool {
		_, l := e.do("GET", "/api/tasks?status=running", tokA, nil)
		return len(l["tasks"].([]any)) == 1
	})
	sg := node.answer(wire.FrameStop, true, "")
	code, m = e.do("POST", "/api/tasks/"+task2+"/stop", tokA, nil)
	e.expectStatus(202, "", code, m, "stop")
	if decodeData[wire.StopData](t, <-sg).TaskID != task2 {
		t.Fatal("stop frame has wrong task")
	}
	node.event(task2, "task_update", map[string]any{"id": task2, "status": "stopped"})
	eventually(t, "task2 stopped", func() bool {
		_, l := e.do("GET", "/api/tasks?status=stopped", tokA, nil)
		return len(l["tasks"].([]any)) == 1
	})

	// A node that refuses the run fails the task.
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tokA, map[string]any{"content": "third"})
	e.expectStatus(202, "", code, m, "third message")
	task3 := m["task"].(map[string]any)["id"].(string)
	rf3 := node.expect(wire.FrameRun)
	node.ack(rf3, false, "agent is down")
	eventually(t, "task3 failed", func() bool {
		_, l := e.do("GET", "/api/tasks?status=failed", tokA, nil)
		ts := l["tasks"].([]any)
		return len(ts) == 1 && ts[0].(map[string]any)["id"] == task3 && strings.Contains(ts[0].(map[string]any)["error"].(string), "agent is down")
	})

	// Schedules: mirrored from the node, toggled via the node.
	node.send(wire.FrameSchedules, map[string]any{"schedules": []any{
		map[string]any{"id": "job1", "name": "nightly backup", "cron": "0 3 * * *", "enabled": true, "next_run": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "last_status": "ok"},
		map[string]any{"id": "job2", "name": "weekly", "cron": "0 4 * * 1", "enabled": false, "next_run": time.Now().Add(2 * time.Hour).Unix()},
	}})
	eventually(t, "schedules mirrored", func() bool {
		_, s := e.do("GET", "/api/schedules", tokA, nil)
		return len(s["schedules"].([]any)) == 2
	})
	_, s := e.do("GET", "/api/schedules", tokA, nil)
	s1 := s["schedules"].([]any)[0].(map[string]any)
	if s1["id"] != "job1" || s1["enabled"] != true || s1["node_id"] != node.id || s1["cron"] != "0 3 * * *" || s1["last_status"] != "ok" || s1["next_run"] == nil {
		t.Fatalf("schedule = %v", s1)
	}
	ss := node.answer(wire.FrameScheduleSet, true, "")
	code, m = e.do("POST", "/api/schedules/job1/disable", tokA, nil)
	e.expectStatus(202, "", code, m, "disable")
	if d := decodeData[wire.ScheduleSetData](t, <-ss); d.ScheduleID != "job1" || d.Enabled {
		t.Fatalf("schedule_set = %+v", d)
	}
	_, s = e.do("GET", "/api/schedules", tokA, nil)
	if s["schedules"].([]any)[0].(map[string]any)["enabled"] != false {
		t.Fatal("schedule not disabled in the mirror")
	}
	// A node that rejects the toggle leaves the mirror alone.
	rej := node.answer(wire.FrameScheduleSet, false, "unknown frame type")
	code, m = e.do("POST", "/api/schedules/job2/enable", tokA, nil)
	e.expectStatus(502, "node_error", code, m, "enable rejected")
	<-rej
	_, s = e.do("GET", "/api/schedules", tokA, nil)
	if s["schedules"].([]any)[1].(map[string]any)["enabled"] != false {
		t.Fatal("rejected toggle changed the mirror")
	}
	code, m = e.do("POST", "/api/schedules/zzz/enable", tokA, nil)
	e.expectStatus(404, "schedule_not_found", code, m, "unknown schedule")

	// Rules: persisted and pushed to online nodes.
	code, m = e.do("PUT", "/api/rules", tokA, map[string]any{"rules": []any{
		map[string]any{"id": "r1", "action": "deploy to prod", "mode": "ask"},
		map[string]any{"action": "read project files", "mode": "auto"},
	}})
	e.expectStatus(200, "", code, m, "put rules")
	cfg2 := decodeData[wire.PushConfigData](t, node.expect(wire.FramePushConfig))
	if len(cfg2.Rules) != 2 || cfg2.Rules[0].ID != "r1" || cfg2.AgentName != "Nova" {
		t.Fatalf("push_config after PUT = %+v", cfg2)
	}
	_, rules := e.do("GET", "/api/rules", tokA, nil)
	if len(rules["rules"].([]any)) != 2 {
		t.Fatalf("rules = %v", rules)
	}
	for _, bad := range []any{
		[]any{map[string]any{"action": "x", "mode": "bogus"}},
		[]any{map[string]any{"action": "", "mode": "auto"}},
		[]any{map[string]any{"id": "d", "action": "x", "mode": "auto"}, map[string]any{"id": "d", "action": "y", "mode": "ask"}},
	} {
		if code, m := e.do("PUT", "/api/rules", tokA, map[string]any{"rules": bad}); code != 400 {
			t.Errorf("bad rules accepted: %d %v", code, m)
		}
	}
	// Agent rename pushes config too.
	e.do("PUT", "/api/agent", tokA, map[string]any{"name": "Orion"})
	if c := decodeData[wire.PushConfigData](t, node.expect(wire.FramePushConfig)); c.AgentName != "Orion" {
		t.Fatalf("push_config after rename = %+v", c)
	}

	// Secret update + delete relay.
	code, m = e.do("PUT", "/api/secrets/"+secID, tokA, map[string]any{"label": "OpenAI (work)", "sealed": map[string]string{node.id: node.seal("sk-rotated-key-999999")}})
	e.expectStatus(200, "", code, m, "update secret")
	pf2 := node.expect(wire.FramePushSecret)
	if decodeData[wire.PushSecretData](t, pf2).Label != "OpenAI (work)" || node.open(decodeData[wire.PushSecretData](t, pf2).Sealed) != "sk-rotated-key-999999" {
		t.Fatal("rotated secret not delivered")
	}
	node.ack(pf2, true, "")
	eventually(t, "rotated ack", func() bool { p, _ := e.st.PendingSecrets(context.Background(), node.id); return len(p) == 0 })
	ds := node.answer(wire.FrameDeleteSecret, true, "")
	_ = ds
	code, _ = e.do("DELETE", "/api/secrets/"+secID, tokA, nil)
	if code != 204 {
		t.Fatalf("delete secret: %d", code)
	}
	if d := decodeData[wire.DeleteSecretData](t, <-ds); d.SecretID != secID {
		t.Fatalf("delete_secret = %+v", d)
	}

	// Update: bundle manifest, sha, ack flow, plus bundle downloads.
	if code, m := e.do("POST", "/api/nodes/"+node.id+"/update", tokA, nil); code != 503 || errCodeOf(m) != "no_bundle" {
		t.Fatalf("update without bundles: %d %v", code, m)
	}
	bundle := []byte("fake-tar-gz-bytes")
	sum := sha256.Sum256(bundle)
	writeFile(t, filepath.Join(e.bundleDir, "synus-agent-1.2.3.tar.gz"), bundle)
	writeFile(t, filepath.Join(e.bundleDir, "synus-link-linux-amd64"), []byte("ELF-amd64"))
	writeFile(t, filepath.Join(e.bundleDir, "manifest.json"), mustJSON(map[string]any{
		"agent": map[string]any{"version": "1.2.3", "file": "synus-agent-1.2.3.tar.gz"},
		"link":  map[string]any{"version": "0.4.0", "linux-amd64": map[string]any{"file": "synus-link-linux-amd64"}},
	}))
	code, m = e.do("POST", "/api/nodes/"+node.id+"/update", tokA, map[string]any{"version": "../x"})
	e.expectStatus(400, "invalid_version", code, m, "bad version")
	code, m = e.do("POST", "/api/nodes/"+node.id+"/update", tokA, map[string]any{"version": "0.0.1"})
	e.expectStatus(404, "unknown_version", code, m, "unknown version")
	code, m = e.do("POST", "/api/nodes/"+node.id+"/update", tokA, nil)
	e.expectStatus(202, "", code, m, "update")
	uf := node.expect(wire.FrameUpdate)
	up := decodeData[wire.UpdateData](t, uf)
	if up.Component != "agent" || up.Version != "1.2.3" || up.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("update frame = %+v", up)
	}
	if nodeStatusOf(e, tokA, node.id) != "updating" {
		t.Fatalf("status during update = %s", nodeStatusOf(e, tokA, node.id))
	}
	node.ack(uf, true, "")
	eventually(t, "back online after update", func() bool { return nodeStatusOf(e, tokA, node.id) == "online" })

	// Bundle + link-binary downloads.
	hdr := func(tok string) (int, http.Header, []byte) {
		req, _ := http.NewRequest("GET", e.ts.URL+"/api/node/bundle?version=latest", nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, b
	}
	if c, _, _ := hdr(""); c != 401 {
		t.Fatalf("bundle without token: %d", c)
	}
	if c, _, _ := hdr(tokA); c != 401 {
		t.Fatalf("a user session must not download bundles: %d", c)
	}
	c, h, b := hdr(node.token)
	if c != 200 || !bytes.Equal(b, bundle) || h.Get("X-Synus-SHA256") != hex.EncodeToString(sum[:]) || h.Get("X-Synus-Version") != "1.2.3" {
		t.Fatalf("bundle = %d %v", c, h)
	}
	node2, join2 := e.joinNode(tokA, "second")
	_ = node2
	if c, h, _ := hdr(join2); c != 200 || h.Get("X-Synus-Version") != "1.2.3" {
		t.Fatalf("bundle with a valid join token: %d", c)
	}
	node2.mustRegister(join2)
	if c, _, _ := hdr(join2); c != 401 {
		t.Fatalf("a used join token must not download bundles: %d", c)
	}
	lc, raw := e.doRaw("GET", "/api/node/link-binary?os=linux&arch=amd64", "", nil, nil)
	if lc != 200 || string(raw) != "ELF-amd64" {
		t.Fatalf("link-binary = %d %q", lc, raw)
	}
	if lc, _ := e.doRaw("GET", "/api/node/link-binary?os=linux&arch=arm64", "", nil, nil); lc != 404 {
		t.Fatalf("missing arch: %d", lc)
	}
	if lc, _ := e.doRaw("GET", "/api/node/link-binary?os=windows&arch=amd64", "", nil, nil); lc != 400 {
		t.Fatalf("bad os: %d", lc)
	}

	// install.sh templating.
	ic, script := e.doRaw("GET", "/install.sh", "", nil, nil)
	if ic != 200 || !strings.Contains(string(script), "hub="+testPublicURL) || strings.Contains(string(script), "__SYNUS_HUB_URL__") {
		t.Fatalf("install.sh = %d %q", ic, script)
	}

	// Disconnect: offline detection, 409 node_offline, reconnect works with pending delivery.
	node.cancel()
	node.ws.CloseNow()
	eventually(t, "node offline", func() bool { return nodeStatusOf(e, tokA, node.id) == "offline" })
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tokA, map[string]any{"content": "are you there"})
	e.expectStatus(409, "no_server_ready", code, m, "post to offline node")
	if d := m["error"].(map[string]any); d["reason"] != "offline" || d["node_id"] != node.id || d["cloud_available"] != false {
		t.Fatalf("no_server_ready detail = %v", d)
	}
	if _, l := e.do("GET", "/api/tasks", tokA, nil); len(l["tasks"].([]any)) != 3 {
		t.Fatal("a rejected message must not leave a task behind")
	}
	code, m = e.do("POST", "/api/secrets", tokA, map[string]any{
		"kind": "env", "label": "GitHub", "meta": map[string]any{"site_url": "https://github.com"},
		"sealed": map[string]string{node.id: node.seal(`{"username":"u","password":"p"}`)},
	})
	e.expectStatus(201, "", code, m, "env secret while offline")
	node.connect()
	pf3 := node.expect(wire.FramePushSecret)
	if d := decodeData[wire.PushSecretData](t, pf3); d.Kind != "env" || node.open(d.Sealed) != `{"username":"u","password":"p"}` {
		t.Fatalf("resent secret = %+v", d)
	}
	node.ack(pf3, false, "disk full")
	eventually(t, "failed ack recorded", func() bool {
		p, _ := e.st.PendingSecrets(context.Background(), node.id)
		return len(p) == 0
	})
	// the event is published just after the store row is acked, so wait for it
	eventually(t, "failed secret_ack event", func() bool {
		for _, x := range e.events(tokA) {
			if x.Kind == "secret_ack" && x.Payload["ok"] == false && x.Payload["error"] == "disk full" {
				return true
			}
		}
		return false
	})

	// Delete the node: uninstall relayed, token dies.
	un := node.answer(wire.FrameUninstall, true, "")
	code, _ = e.do("DELETE", "/api/nodes/"+node.id, tokA, nil)
	if code != 204 {
		t.Fatalf("delete node: %d", code)
	}
	<-un
	if _, resp, err := node.dial(node.token); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("deleted node's token still works (err=%v resp=%v)", err, resp)
	}
	code, m = e.do("DELETE", "/api/nodes/"+node.id, tokA, nil)
	e.expectStatus(404, "node_not_found", code, m, "delete twice")
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// ---- tenant isolation ----

func TestE2E_TenantIsolation(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA, tokB := e.user("a@example.com"), e.user("b@example.com")

	nodeA, join := e.joinNode(tokA, "a-vps")
	nodeA.mustRegister(join)
	nodeA.connect()
	eventually(t, "A online", func() bool { return nodeStatusOf(e, tokA, nodeA.id) == "online" })
	nodeA.expect(wire.FramePushConfig)

	code, m := e.do("POST", "/api/secrets", tokA, map[string]any{
		"kind": "model", "label": "k", "meta": map[string]any{"provider": "openai", "default_model": "m"},
		"sealed": map[string]string{nodeA.id: nodeA.seal("sk-aaaaaaaaaaaaaaaa")},
	})
	e.expectStatus(201, "", code, m, "A secret")
	secA := m["secret"].(map[string]any)["id"].(string)
	pf := nodeA.expect(wire.FramePushSecret)
	nodeA.ack(pf, true, "")
	eventually(t, "A secret acked", func() bool {
		_, me := e.do("GET", "/api/me", tokA, nil)
		return me["onboarding"].(map[string]any)["has_model"] == true
	})

	_, m = e.do("POST", "/api/threads", tokA, map[string]any{"node_id": nodeA.id})
	threadA := m["thread"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads/"+threadA+"/messages", tokA, map[string]any{"content": "hello"})
	e.expectStatus(202, "", code, m, "A message")
	taskA := m["task"].(map[string]any)["id"].(string)
	nodeA.ack(nodeA.expect(wire.FrameRun), true, "")
	nodeA.event(taskA, "task_update", map[string]any{"id": taskA, "status": "running"})
	nodeA.event(taskA, "approval_request", map[string]any{"approval_id": "ap1", "summary": "x"})
	nodeA.event(taskA, "task_update", map[string]any{"id": taskA, "status": "waiting"})
	nodeA.send(wire.FrameSchedules, map[string]any{"schedules": []any{map[string]any{"id": "jobA", "name": "n", "cron": "* * * * *", "enabled": true}}})
	eventually(t, "A schedule", func() bool { _, s := e.do("GET", "/api/schedules", tokA, nil); return len(s["schedules"].([]any)) == 1 })
	e.do("PUT", "/api/rules", tokA, map[string]any{"rules": []any{map[string]any{"id": "ra", "action": "x", "mode": "auto"}}})
	nodeA.expect(wire.FramePushConfig)

	// B sees nothing of A's.
	for _, c := range []struct{ path, key string }{
		{"/api/nodes", "nodes"}, {"/api/secrets", "secrets"}, {"/api/tasks", "tasks"},
		{"/api/schedules", "schedules"}, {"/api/threads", "threads"}, {"/api/rules", "rules"},
	} {
		code, m := e.do("GET", c.path, tokB, nil)
		if code != 200 || len(m[c.key].([]any)) != 0 {
			t.Errorf("B GET %s = %d %v; want empty", c.path, code, m)
		}
	}
	if _, me := e.do("GET", "/api/me", tokB, nil); me["onboarding"].(map[string]any)["has_node"] != false || me["onboarding"].(map[string]any)["has_model"] != false {
		t.Errorf("B onboarding leaks A's state: %v", me)
	}
	if evs := e.events(tokB); len(evs) != 0 {
		t.Errorf("B sees %d of A's events", len(evs))
	}

	// B cannot act on A's objects. 404 everywhere (never 403: no existence oracle).
	cases := []struct {
		name, method, path string
		body               any
		code               string
	}{
		{"delete node", "DELETE", "/api/nodes/" + nodeA.id, nil, "node_not_found"},
		{"update node", "POST", "/api/nodes/" + nodeA.id + "/update", nil, "node_not_found"},
		{"confirm host", "POST", "/api/nodes/" + nodeA.id + "/confirm-host", map[string]any{"fingerprint": "SHA256:x"}, "node_not_found"},
		{"put secret", "PUT", "/api/secrets/" + secA, map[string]any{"label": "pwn"}, "secret_not_found"},
		{"delete secret", "DELETE", "/api/secrets/" + secA, nil, "secret_not_found"},
		{"stop task", "POST", "/api/tasks/" + taskA + "/stop", nil, "task_not_found"},
		{"respond task", "POST", "/api/tasks/" + taskA + "/respond", map[string]any{"approval_id": "ap1", "decision": "approve"}, "task_not_found"},
		{"enable schedule", "POST", "/api/schedules/jobA/enable", nil, "schedule_not_found"},
		{"disable schedule", "POST", "/api/schedules/jobA/disable", nil, "schedule_not_found"},
		{"post to A's thread", "POST", "/api/threads/" + threadA + "/messages", map[string]any{"content": "hi"}, "not_found"},
		{"read A's thread", "GET", "/api/threads/" + threadA + "/messages", nil, "not_found"},
		{"seal to A's node", "POST", "/api/secrets", map[string]any{"kind": "model", "label": "x",
			"meta": map[string]any{"provider": "openai"}, "sealed": map[string]string{nodeA.id: nodeA.seal("sk-bbbbbbbbbbbbbbbb")}}, "node_not_found"},
	}
	for _, c := range cases {
		code, m := e.do(c.method, c.path, tokB, c.body)
		if code != 404 || errCodeOf(m) != c.code {
			t.Errorf("%s: %d %v; want 404 %s", c.name, code, m, c.code)
		}
	}
	// B's own thread bound to A's node id cannot run there.
	_, m = e.do("POST", "/api/threads", tokB, map[string]any{"node_id": nodeA.id})
	threadB := m["thread"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads/"+threadB+"/messages", tokB, map[string]any{"content": "run on A's box", "node_id": nodeA.id})
	e.expectStatus(404, "node_not_found", code, m, "B run on A's node")
	select {
	case f := <-nodeA.frames:
		t.Fatalf("A's node received a frame caused by B: %s", f.Type)
	case <-time.After(150 * time.Millisecond):
	}
	// B cannot mint tokens that touch A's node, nor register against A's join state.
	code, m = (&fakeNode{t: t, e: e}).register("snj_notarealtoken")
	e.expectStatus(401, "invalid_join_token", code, m, "bogus join token")

	// A is untouched.
	if nodeStatusOf(e, tokA, nodeA.id) != "online" {
		t.Fatal("A's node was disturbed")
	}
	if _, s := e.do("GET", "/api/secrets", tokA, nil); s["secrets"].([]any)[0].(map[string]any)["label"] != "k" {
		t.Fatal("A's secret was modified by B")
	}
	if _, l := e.do("GET", "/api/tasks?status=waiting", tokA, nil); len(l["tasks"].([]any)) != 1 {
		t.Fatal("A's task was disturbed")
	}

	// A node cannot write into another user's task, nor into a sibling node's task.
	nodeB, joinB := e.joinNode(tokB, "b-vps")
	nodeB.mustRegister(joinB)
	taskB, err := e.st.CreateTask(context.Background(), contracts.Task{
		UserID: userIDOf(t, e, tokB), ThreadID: threadB, NodeID: nodeB.id, Status: contracts.TaskRunning, Title: "b-task",
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeA.event(taskB.ID, "task_update", map[string]any{"id": taskB.ID, "status": "done"})
	nodeA.event(taskB.ID, "delta", map[string]any{"text": "injected"})
	nodeA.event(taskB.ID, "message", map[string]any{"id": "evil", "content": "injected"})
	// A's node reporting on A's own task id still works afterwards (ordering barrier).
	nodeA.event(taskA, "task_update", map[string]any{"id": taskA, "status": "running"})
	eventually(t, "barrier", func() bool {
		_, l := e.do("GET", "/api/tasks?status=running", tokA, nil)
		return len(l["tasks"].([]any)) == 1
	})
	got, _ := e.st.GetTask(context.Background(), userIDOf(t, e, tokB), taskB.ID)
	if got.Status != contracts.TaskRunning {
		t.Fatalf("A's node changed B's task to %s", got.Status)
	}
	for _, x := range e.events(tokB) { // B's log may only hold B's own node_status events
		if x.Kind != "node_status" {
			t.Errorf("B received a foreign event: %+v", x)
		}
	}
	for _, x := range e.events(tokA) {
		if x.Payload["text"] == "injected" {
			t.Errorf("foreign node event leaked into A's log: %+v", x)
		}
	}
	// B's node token cannot open A's node's link or impersonate it: its link is B's.
	nodeB.connect()
	eventually(t, "B online", func() bool { return nodeStatusOf(e, tokB, nodeB.id) == "online" })
	if nodeStatusOf(e, tokA, nodeA.id) != "online" {
		t.Fatal("B's node connecting displaced A's")
	}
}

func userIDOf(t *testing.T, e *e2e, tok string) string {
	t.Helper()
	_, m := e.do("GET", "/api/me", tok, nil)
	return m["user"].(map[string]any)["id"].(string)
}

// ---- validation of secrets ----

func TestE2E_SecretValidation(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "vps")
	pending, _ := e.joinNode(tok, "not registered yet")
	node.mustRegister(join)
	good := node.seal("sk-aaaaaaaaaaaaaaaa")
	meta := map[string]any{"provider": "openai"}
	post := func(body map[string]any) (int, map[string]any) { return e.do("POST", "/api/secrets", tok, body) }
	cases := []struct {
		name string
		body map[string]any
		want int
		code string
	}{
		{"bad kind", map[string]any{"kind": "x", "label": "l", "meta": meta, "sealed": map[string]string{node.id: good}}, 400, "invalid_kind"},
		{"empty label", map[string]any{"kind": "model", "label": " ", "meta": meta, "sealed": map[string]string{node.id: good}}, 400, "invalid_label"},
		{"bad provider", map[string]any{"kind": "model", "label": "l", "meta": map[string]any{"provider": "evilcorp"}, "sealed": map[string]string{node.id: good}}, 400, "invalid_meta"},
		{"meta smuggling", map[string]any{"kind": "model", "label": "l", "meta": map[string]any{"provider": "openai", "api_key": "sk-123"}, "sealed": map[string]string{node.id: good}}, 400, "invalid_meta"},
		{"bad base_url", map[string]any{"kind": "model", "label": "l", "meta": map[string]any{"provider": "custom", "base_url": "file:///etc/passwd"}, "sealed": map[string]string{node.id: good}}, 400, "invalid_meta"},
		{"env needs site_url", map[string]any{"kind": "env", "label": "l", "meta": map[string]any{}, "sealed": map[string]string{node.id: good}}, 400, "invalid_meta"},
		{"no sealed", map[string]any{"kind": "model", "label": "l", "meta": meta}, 400, "invalid_sealed"},
		{"not base64", map[string]any{"kind": "model", "label": "l", "meta": meta, "sealed": map[string]string{node.id: "!!!notbase64!!!"}}, 400, "invalid_sealed"},
		{"too short (plaintext?)", map[string]any{"kind": "model", "label": "l", "meta": meta, "sealed": map[string]string{node.id: base64.StdEncoding.EncodeToString([]byte("sk-plaintext-key"))}}, 400, "invalid_sealed"},
		{"too big", map[string]any{"kind": "model", "label": "l", "meta": meta, "sealed": map[string]string{node.id: base64.StdEncoding.EncodeToString(make([]byte, 20<<10))}}, 400, "invalid_sealed"},
		{"unknown node", map[string]any{"kind": "model", "label": "l", "meta": meta, "sealed": map[string]string{"nope": good}}, 404, "node_not_found"},
		{"node without key", map[string]any{"kind": "model", "label": "l", "meta": meta, "sealed": map[string]string{pending.id: good}}, 409, "node_not_ready"},
		{"unknown field", map[string]any{"kind": "model", "label": "l", "meta": meta, "sealed": map[string]string{node.id: good}, "plaintext": "sk-x"}, 400, "invalid_json"},
	}
	for _, c := range cases {
		code, m := post(c.body)
		if code != c.want || errCodeOf(m) != c.code {
			t.Errorf("%s: %d %v; want %d %s", c.name, code, m, c.want, c.code)
		}
	}
	if _, s := e.do("GET", "/api/secrets", tok, nil); len(s["secrets"].([]any)) != 0 {
		t.Fatal("rejected requests left secrets behind")
	}
	// Valid, and canonical meta only.
	code, m := post(map[string]any{"kind": "model", "label": "l", "meta": map[string]any{"provider": "custom", "base_url": "http://localhost:11434/v1", "default_model": "llama"}, "sealed": map[string]string{node.id: good}})
	if code != 201 {
		t.Fatalf("valid secret: %d %v", code, m)
	}
	if code, m := e.do("PUT", "/api/secrets/"+m["secret"].(map[string]any)["id"].(string), tok, map[string]any{}); code != 400 || errCodeOf(m) != "nothing_to_update" {
		t.Fatalf("empty PUT: %d %v", code, m)
	}
}

// ---- provisioning over HTTP ----

var tokenInCmd = regexp.MustCompile(`'(snj_[A-Za-z0-9_-]+)'`)

func TestE2E_ProvisionSSRFRejected(t *testing.T) {
	e := newE2E(t, e2eOpts{allowPrivate: false})
	tok := e.user("a@example.com")
	srv := startFakeSSH(t, "root", "pw-1234567890", func(string, []byte, io.Writer) int { return 0 })
	for _, host := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1", "localhost", "::1", "metadata.google.internal"} {
		code, m := e.do("POST", "/api/nodes", tok, map[string]any{
			"name": "x", "host": host, "port": srv.port, "username": "root", "auth": map[string]any{"type": "password", "password": "pw-1234567890"},
		})
		if code != 400 || errCodeOf(m) != "host_not_allowed" {
			t.Errorf("host %s: %d %v; want 400 host_not_allowed", host, code, m)
		}
	}
	if srv.auths.Load() != 0 || len(srv.commands()) != 0 {
		t.Fatal("hub connected to a denied host")
	}
	if _, l := e.do("GET", "/api/nodes", tok, nil); len(l["nodes"].([]any)) != 0 {
		t.Fatal("denied hosts left node rows behind")
	}
}

func TestE2E_ProvisionFlowAndCredentialsNeverPersisted(t *testing.T) {
	e := newE2E(t, e2eOpts{allowPrivate: true})
	tok := e.user("a@example.com")

	const password = "Zq9-never-store-me-7731"
	// A real ed25519 key (PEM) with a passphrase for the key-auth probe.
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("KeyPassphrase-8842"))
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(blk))
	keyBody := strings.Split(strings.TrimSpace(keyPEM), "\n")[1]

	nodeReady := make(chan *fakeNode, 1)
	connErr := make(chan error, 1)
	srv := startFakeSSH(t, "root", password, func(cmd string, stdin []byte, out io.Writer) int {
		switch {
		case strings.Contains(cmd, "id -u"):
			fmt.Fprintln(out, "SYNUS_UID=0")
		case strings.Contains(cmd, "bash -s --"):
			if strings.Contains(cmd, "SYNUS_JOIN_TOKEN") || strings.Contains(cmd, "snj_") {
				connErr <- fmt.Errorf("join token visible in argv %q", cmd)
				return 1
			}
			m := tokenInCmd.FindStringSubmatch(string(stdin))
			if m == nil {
				connErr <- fmt.Errorf("no join token on stdin (cmd %q)", cmd)
				return 1
			}
			fmt.Fprintln(out, "[synus-install] SYNUS_PHASE installing_deps")
			fmt.Fprintln(out, "[synus-install] installing system packages")
			fmt.Fprintf(out, "debug dump: password=%s token=%s\n", password, m[1])
			fmt.Fprintln(out, "[synus-install] SYNUS_PHASE installing_agent")
			go func() { // the installed agent registers and connects, as the real one would
				n := &fakeNode{t: t, e: e}
				pub, pr, _ := box.GenerateKey(rand.Reader)
				n.pub, n.priv = *pub, *pr
				code, resp := n.register(m[1])
				if code != 200 {
					connErr <- fmt.Errorf("register: %d %v", code, resp)
					return
				}
				n.id, n.token = resp["node_id"].(string), resp["node_token"].(string)
				ws, _, err := n.dial(n.token)
				if err != nil {
					connErr <- err
					return
				}
				n.attach(ws)
				nodeReady <- n
			}()
		}
		return 0
	})

	create := func(name string, auth map[string]any) (int, map[string]any) {
		return e.do("POST", "/api/nodes", tok, map[string]any{"name": name, "host": "127.0.0.1", "port": srv.port, "username": "root", "auth": auth})
	}
	// Input validation.
	if code, m := create("x", map[string]any{"type": "agent"}); code != 400 || errCodeOf(m) != "invalid_auth" {
		t.Fatalf("bad auth type: %d %v", code, m)
	}
	if code, m := create("x", map[string]any{"type": "key", "private_key": "-----BEGIN OPENSSH PRIVATE KEY-----\nGARBAGEGARBAGEGARBAGE\n-----END OPENSSH PRIVATE KEY-----"}); code != 400 || strings.Contains(string(mustJSON(m)), "GARBAGE") {
		t.Fatalf("garbage key: %d %v", code, m)
	}

	// Key-auth probe (never confirmed): credentials only live in memory.
	code, m := create("keyed", map[string]any{"type": "key", "private_key": keyPEM, "passphrase": "KeyPassphrase-8842"})
	e.expectStatus(202, "", code, m, "key probe")
	keyedID := m["node"].(map[string]any)["id"].(string)

	// Password flow.
	code, m = create("my box", map[string]any{"type": "password", "password": password})
	e.expectStatus(202, "", code, m, "probe")
	n := m["node"].(map[string]any)
	nodeID, fp := n["id"].(string), n["host_fingerprint"].(string)
	wantFP := ssh.FingerprintSHA256(srv.currentKey().PublicKey())
	if n["status"] != "pending_host_confirm" || fp != wantFP {
		t.Fatalf("node after probe = %v (want fingerprint %s)", n, wantFP)
	}
	if srv.auths.Load() != 0 {
		t.Fatal("credentials were sent before the host key was confirmed")
	}
	// Events carry the fingerprint for the UI.
	var sawFP bool
	for _, x := range e.events(tok) {
		if x.Kind == "node_status" && strings.Contains(fmt.Sprint(x.Payload["log_line"]), wantFP) {
			sawFP = true
		}
	}
	if !sawFP {
		t.Error("no node_status event showing the fingerprint")
	}

	code, m = e.do("POST", "/api/nodes/"+nodeID+"/confirm-host", tok, map[string]any{"fingerprint": "SHA256:nottherightone"})
	e.expectStatus(400, "fingerprint_mismatch", code, m, "wrong fingerprint")
	code, m = e.do("POST", "/api/nodes/"+nodeID+"/confirm-host", tok, map[string]any{"fingerprint": fp})
	e.expectStatus(202, "", code, m, "confirm")
	if st := m["node"].(map[string]any)["status"]; st != "installing" {
		t.Fatalf("status after confirm = %v", st)
	}
	code, m = e.do("POST", "/api/nodes/"+nodeID+"/confirm-host", tok, map[string]any{"fingerprint": fp})
	e.expectStatus(409, "invalid_state", code, m, "double confirm")

	var agent *fakeNode
	select {
	case agent = <-nodeReady:
	case err := <-connErr:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("installer never ran")
	}
	agent.send(wire.FrameHello, map[string]any{"node_id": agent.id, "agent_version": "1.0.0"})
	eventually(t, "node online after install", func() bool { return nodeStatusOf(e, tok, nodeID) == "online" })
	if agent.id != nodeID {
		t.Fatalf("registered node %s, want %s", agent.id, nodeID)
	}
	if prov := e.prov.PendingCount(); prov != 1 { // the key-auth probe is still waiting
		t.Fatalf("pending credential sets = %d, want 1 (the unconfirmed key probe)", prov)
	}
	if cmds := srv.commands(); len(cmds) != 2 || cmds[1] != "exec bash -s -- --hub '"+testPublicURL+"'" {
		t.Fatalf("commands = %q", cmds)
	}
	// Progress events: phases + redacted log lines.
	var phases []string
	var logLines []string
	for _, x := range e.events(tok) {
		if x.Kind == "node_status" {
			if p, _ := x.Payload["phase"].(string); p != "" {
				phases = append(phases, p)
			}
			if l, _ := x.Payload["log_line"].(string); l != "" {
				logLines = append(logLines, l)
			}
		}
	}
	for _, want := range []string{"connecting", "installing_deps", "installing_agent", "starting"} {
		if !contains(phases, want) {
			t.Errorf("phase %q missing from %v", want, phases)
		}
	}
	if j := strings.Join(logLines, "\n"); strings.Contains(j, "installing system packages") || strings.Contains(j, "debug dump") {
		t.Errorf("installer output must not be forwarded, only phases and status: %v", logLines)
	}

	// Drop the unconfirmed key probe: credentials are discarded.
	if code, _ := e.do("DELETE", "/api/nodes/"+keyedID, tok, nil); code != 204 {
		t.Fatalf("delete keyed node: %d", code)
	}
	if e.prov.PendingCount() != 0 {
		t.Fatal("deleting a node must discard its held credentials")
	}

	// THE check: no credential or key material anywhere the hub persists or logs.
	secrets := []string{password, "KeyPassphrase-8842", keyBody}
	var corpus [][2]string // name, content
	corpus = append(corpus, [2]string{"logs", e.logs.String()})
	for _, x := range e.events(tok) {
		corpus = append(corpus, [2]string{"event " + x.Kind, string(mustJSON(x.Payload))})
	}
	err = filepath.Walk(e.dataDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		corpus = append(corpus, [2]string{"file " + filepath.Base(p), string(b)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var sawDB bool
	for _, c := range corpus {
		if strings.HasPrefix(c[0], "file control.db") {
			sawDB = true
		}
		for _, s := range secrets {
			if strings.Contains(c[1], s) {
				t.Errorf("secret %q found in %s", s, c[0])
			}
		}
	}
	if !sawDB {
		t.Fatal("test did not scan control.db")
	}
	// Also in every node listing.
	for _, p := range []string{"/api/nodes", "/api/events?since=0"} {
		_, raw := e.doRaw("GET", p, tok, nil, nil)
		for _, s := range secrets {
			if bytes.Contains(raw, []byte(s)) {
				t.Errorf("secret %q returned by GET %s", s, p)
			}
		}
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestE2E_ProvisionHostKeyChangeAndExpiry(t *testing.T) {
	e := newE2E(t, e2eOpts{allowPrivate: true})
	tok := e.user("a@example.com")
	srv := startFakeSSH(t, "root", "pw-1234567890", func(cmd string, _ []byte, out io.Writer) int {
		if strings.Contains(cmd, "id -u") {
			fmt.Fprintln(out, "SYNUS_UID=0")
		}
		return 0
	})
	code, m := e.do("POST", "/api/nodes", tok, map[string]any{"name": "x", "host": "127.0.0.1", "port": srv.port, "username": "root",
		"auth": map[string]any{"type": "password", "password": "pw-1234567890"}})
	e.expectStatus(202, "", code, m, "probe")
	id, fp := m["node"].(map[string]any)["id"].(string), m["node"].(map[string]any)["host_fingerprint"].(string)
	// MITM: the server presents another key by the time the user confirms.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	sg, _ := ssh.NewSignerFromKey(other)
	srv.setHostKey(sg)
	code, m = e.do("POST", "/api/nodes/"+id+"/confirm-host", tok, map[string]any{"fingerprint": fp})
	e.expectStatus(202, "", code, m, "confirm")
	eventually(t, "install fails on pin mismatch", func() bool { return nodeStatusOf(e, tok, id) == "error" })
	if srv.auths.Load() != 0 || len(srv.commands()) != 0 {
		t.Fatalf("credentials/commands reached a host with a different key (auths=%d cmds=%v)", srv.auths.Load(), srv.commands())
	}
	if e.prov.PendingCount() != 0 {
		t.Fatal("credentials not dropped after the failed install")
	}
	// Confirm on a node whose credentials are gone.
	code, m = e.do("POST", "/api/nodes/"+id+"/confirm-host", tok, map[string]any{"fingerprint": fp})
	e.expectStatus(409, "invalid_state", code, m, "confirm after failure")
}

func TestE2E_ConfigRequirementsAndRateLimits(t *testing.T) {
	e := newE2E(t, e2eOpts{noPublicURL: true})
	tok := e.user("a@example.com")
	code, m := e.do("POST", "/api/nodes", tok, map[string]any{"name": "x", "host": "93.184.216.34", "username": "root", "auth": map[string]any{"type": "password", "password": "p"}})
	e.expectStatus(503, "public_url_not_configured", code, m, "create without public url")
	code, m = e.do("POST", "/api/nodes/join-token", tok, map[string]any{"name": "x"})
	e.expectStatus(503, "public_url_not_configured", code, m, "join-token without public url")
	if c, _ := e.doRaw("GET", "/install.sh", "", nil, nil); c != 503 {
		t.Fatalf("install.sh without public url: %d", c)
	}

	e2 := newE2E(t, e2eOpts{})
	tok2 := e2.user("b@example.com")
	for i := 0; i < nodeCreateMax; i++ {
		if code, m := e2.do("POST", "/api/nodes/join-token", tok2, map[string]any{"name": fmt.Sprintf("n%d", i)}); code != 201 {
			t.Fatalf("join-token %d: %d %v", i, code, m)
		}
	}
	code, m = e2.do("POST", "/api/nodes/join-token", tok2, map[string]any{"name": "one too many"})
	e2.expectStatus(429, "rate_limited", code, m, "node creation limit")

	e3 := newE2E(t, e2eOpts{})
	var last int
	for i := 0; i <= registerMax; i++ {
		last, _ = e3.do("POST", "/api/node/register", "", map[string]any{"join_token": "snj_bogus", "pubkey": base64.StdEncoding.EncodeToString(make([]byte, 32))})
	}
	if last != 429 {
		t.Fatalf("register flood: last status %d, want 429", last)
	}
}

func TestE2E_RegisterValidation(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "v")
	for name, body := range map[string]map[string]any{
		"short pubkey": {"join_token": join, "pubkey": base64.StdEncoding.EncodeToString(make([]byte, 16))},
		"bad pubkey":   {"join_token": join, "pubkey": "***"},
		"no token":     {"pubkey": base64.StdEncoding.EncodeToString(make([]byte, 32))},
	} {
		if code, m := e.do("POST", "/api/node/register", "", body); code != 400 {
			t.Errorf("%s: %d %v", name, code, m)
		}
	}
	// A rejected attempt must not burn the token.
	node.mustRegister(join)
	// Node pubkey is stored as standard padded base64 of 32 bytes.
	_, l := e.do("GET", "/api/nodes", tok, nil)
	if pk := l["nodes"].([]any)[0].(map[string]any)["pubkey"].(string); pk != base64.StdEncoding.EncodeToString(node.pub[:]) {
		t.Fatalf("pubkey = %q", pk)
	}
	if h := l["nodes"].([]any)[0].(map[string]any)["host"]; h != "test-host" {
		t.Fatalf("host = %v (should adopt the reported hostname when unknown)", h)
	}
}

func (e *e2e) rawHeaders(path, bearer string) (int, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header
}

func TestE2E_StopTaskOnOfflineNode(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "my vps")
	node.mustRegister(join)
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{
		"kind": "model", "label": "OpenAI", "meta": map[string]any{"provider": "openai", "default_model": "gpt-test"},
		"sealed": map[string]string{node.id: node.seal("sk-test-key-123456")},
	})
	e.expectStatus(201, "", code, m, "create secret")
	node.connect()
	eventually(t, "node online", func() bool { return nodeStatusOf(e, tok, node.id) == "online" })
	node.ack(node.expect(wire.FramePushSecret), true, "")

	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "t", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	threadID := m["thread"].(map[string]any)["id"].(string)
	node.ws.CloseNow()
	eventually(t, "node offline", func() bool { return nodeStatusOf(e, tok, node.id) != "online" })
	// A task row the hub still believes is running (e.g. created just before the drop).
	tk, err := e.st.CreateTask(context.Background(), contracts.Task{
		UserID: userIDOf(t, e, tok), ThreadID: threadID, NodeID: node.id, Status: contracts.TaskRunning, Title: "work",
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID := tk.ID

	code, m = e.do("POST", "/api/tasks/"+taskID+"/stop", tok, nil)
	e.expectStatus(202, "", code, m, "stop offline task")
	_, l := e.do("GET", "/api/tasks?status=stopped", tok, nil)
	ts := l["tasks"].([]any)
	if len(ts) != 1 || ts[0].(map[string]any)["id"] != taskID || ts[0].(map[string]any)["finished_at"] == nil {
		t.Fatalf("stopped tasks = %v", ts)
	}
	code, m = e.do("POST", "/api/tasks/"+taskID+"/stop", tok, nil)
	e.expectStatus(409, "task_finished", code, m, "stop again")
}
