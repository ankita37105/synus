package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
)

// swapLLM lets one hub (and one slow-to-build e2e harness) serve many scripted
// models: each subtest installs its own client.
type swapLLM struct {
	mu  sync.Mutex
	cur llm.Client
}

func (s *swapLLM) set(c llm.Client) { s.mu.Lock(); s.cur = c; s.mu.Unlock() }

func (s *swapLLM) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	s.mu.Lock()
	c := s.cur
	s.mu.Unlock()
	return c.Stream(ctx, req, onDelta)
}
func (s *swapLLM) ListModels(context.Context) ([]string, error) { return nil, nil }

func contractsTask(uid, id, thread string) contracts.Task {
	return contracts.Task{UserID: uid, ID: id, ThreadID: thread, NodeID: "cloud", Title: "orphan", Status: contracts.TaskQueued, Mode: "fast"}
}

func replyLLM(text string) *scriptLLM {
	return &scriptLLM{script: func(int, llm.Request) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: text}, nil
	}}
}

// ---- cloud and files switched off ----

func TestCloudAndFilesDisabled(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	if code, m := e.do("GET", "/api/files", tok, nil); code != 503 || errCodeOf(m) != "files_unavailable" {
		t.Errorf("files list: %d %v", code, m)
	}
	thread := e.newThread(tok, map[string]any{})
	code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi", "node_id": "cloud"})
	e.expectStatus(503, "cloud_unavailable", code, m, "no hub keys configured")
	code, m = e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi"})
	e.expectStatus(409, "no_server_available", code, m, "auto without cloud")
}

// ---- files routes ----

func TestFilesRoutes(t *testing.T) {
	e := cloudE2E(t, nil, 1000)
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	thread := e.newThread(tokA, map[string]any{"title": "t"})

	if code, _ := e.do("GET", "/api/files", "", nil); code != 401 {
		t.Fatalf("unauthenticated list: %d", code)
	}
	if code, _ := e.upload("", "a.txt", "text/plain", []byte("x"), nil); code != 401 {
		t.Fatalf("unauthenticated upload: %d", code)
	}

	code, m := e.upload(tokA, "../notes\\hello world.txt", "text/plain; charset=utf-8", []byte("hello files"), map[string]string{"thread_id": thread})
	e.expectStatus(201, "", code, m, "upload")
	f := m["file"].(map[string]any)
	id := f["id"].(string)
	if f["name"] != "hello world.txt" || f["mime"] != "text/plain" || f["size"] != float64(11) || f["thread_id"] != thread || f["created_at"] == nil {
		t.Errorf("file = %v", f)
	}

	// List, with and without the thread filter.
	code, m = e.do("GET", "/api/files?thread_id="+thread, tokA, nil)
	e.expectStatus(200, "", code, m, "list")
	if l := m["files"].([]any); len(l) != 1 || l[0].(map[string]any)["id"] != id {
		t.Errorf("list = %v", m)
	}
	if _, m = e.do("GET", "/api/files?thread_id=nothing", tokA, nil); len(m["files"].([]any)) != 0 {
		t.Errorf("filtered list = %v", m)
	}

	// Download: attachment + nosniff, exact bytes.
	code, hdr, body := e.download(tokA, id)
	if code != 200 || string(body) != "hello files" {
		t.Fatalf("download: %d %q", code, body)
	}
	if cd := hdr.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "hello world.txt") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") {
		t.Errorf("headers = %v", hdr)
	}

	// Hostile content types are still only ever served as attachments.
	code, m = e.upload(tokA, "evil.html", "text/html", []byte("<script>alert(1)</script>"), nil)
	e.expectStatus(201, "", code, m, "upload html")
	_, hdr, _ = e.download(tokA, m["file"].(map[string]any)["id"].(string))
	if !strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") || hdr.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(hdr.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("html download headers = %v", hdr)
	}

	// Tenant isolation.
	if code, _, _ := e.download(tokB, id); code != 404 {
		t.Errorf("B downloads A's file: %d", code)
	}
	if code, m := e.do("DELETE", "/api/files/"+id, tokB, nil); code != 404 {
		t.Errorf("B deletes A's file: %d %v", code, m)
	}
	if _, m = e.do("GET", "/api/files", tokB, nil); len(m["files"].([]any)) != 0 {
		t.Errorf("B sees A's files: %v", m)
	}
	if code, m := e.upload(tokB, "x.txt", "text/plain", []byte("x"), map[string]string{"thread_id": thread}); code != 404 {
		t.Errorf("B attaches to A's thread: %d %v", code, m)
	}
	if code, _, _ := e.download(tokA, "../"+id); code != 404 {
		t.Errorf("path-ish id: %d", code)
	}

	// Validation.
	if code, m := e.upload(tokA, "empty.txt", "text/plain", nil, nil); code != 400 || errCodeOf(m) != "empty_file" {
		t.Errorf("empty upload: %d %v", code, m)
	}
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/files", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+tokA)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 400 {
		t.Errorf("non-multipart upload: %v %v", resp, err)
	}

	// Delete.
	if code, _ := e.do("DELETE", "/api/files/"+id, tokA, nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/files/"+id, tokA, nil); code != 404 {
		t.Errorf("second delete: %d", code)
	}
	if code, _, _ := e.download(tokA, id); code != 404 {
		t.Errorf("download after delete: %d", code)
	}

	// Quotas (1000 bytes per user in this harness) are per user and freed by delete.
	tokC := e.user("c@example.com")
	code, m = e.upload(tokC, "a.bin", "application/octet-stream", make([]byte, 600), nil)
	e.expectStatus(201, "", code, m, "first upload")
	first := m["file"].(map[string]any)["id"].(string)
	code, m = e.upload(tokC, "b.bin", "", make([]byte, 600), nil)
	e.expectStatus(413, "quota_exceeded", code, m, "over quota")
	tokD := e.user("d@example.com")
	code, m = e.upload(tokD, "b.bin", "", make([]byte, 600), nil)
	e.expectStatus(201, "", code, m, "other user has their own quota")
	e.do("DELETE", "/api/files/"+first, tokC, nil)
	code, m = e.upload(tokC, "b.bin", "", make([]byte, 600), nil)
	e.expectStatus(201, "", code, m, "after delete")

	// 20 MB per file.
	code, m = e.upload(tokC, "big.bin", "", make([]byte, files.MaxFileBytes+10), nil)
	e.expectStatus(413, "file_too_large", code, m, "too big")
}

// ---- cloud runs ----

func TestCloud(t *testing.T) {
	sw := &swapLLM{}
	keys := &fakeKeys{model: "gpt-fake", client: sw}
	e := cloudE2E(t, keys, 0)

	t.Run("explicit run with a file", func(t *testing.T) {
		sw.set(&scriptLLM{script: func(n int, req llm.Request) (llm.Message, error) {
			if n == 1 {
				return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "create_file",
					Arguments: json.RawMessage(`{"kind":"docx","filename":"Summary","content":"# Summary\n\nAll good."}`)}}}, nil
			}
			return llm.Message{Role: "assistant", Content: "I made Summary.docx for you."}, nil
		}})
		tok := e.user("explicit@example.com")
		thread := e.newThread(tok, map[string]any{"title": "cloud chat"})

		code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "make a summary doc", "node_id": "cloud"})
		e.expectStatus(202, "", code, m, "post to cloud")
		task := m["task"].(map[string]any)
		taskID := task["id"].(string)
		if task["node_id"] != "cloud" || task["model"] != "gpt-fake" {
			t.Errorf("task = %v", task)
		}
		done := e.waitTask(tok, taskID, "done", "failed")
		if done["status"] != "done" || done["steps_done"] != float64(1) {
			t.Fatalf("task = %v", done)
		}

		evs := e.events(tok)
		kinds := strings.Join(kindsOf(evs), ",")
		for _, want := range []string{"message", "task_update", "step", "file", "delta"} {
			if !strings.Contains(kinds, want) {
				t.Errorf("event kinds %q lack %q", kinds, want)
			}
		}
		var fileID string
		for _, ev := range evs {
			if ev.Kind == "file" {
				f := ev.Payload["file"].(map[string]any)
				fileID = f["id"].(string)
				if ev.Payload["task_id"] != taskID || f["name"] != "Summary.docx" || ev.ThreadID != thread {
					t.Errorf("file event = %v", ev)
				}
			}
		}
		code, m = e.do("GET", "/api/threads/"+thread+"/messages", tok, nil)
		e.expectStatus(200, "", code, m, "messages")
		msgs := m["messages"].([]any)
		if len(msgs) != 2 || msgs[1].(map[string]any)["content"] != "I made Summary.docx for you." || msgs[1].(map[string]any)["role"] != "assistant" {
			t.Errorf("messages = %v", msgs)
		}
		// The generated file is downloadable and is a real docx.
		code, hdr, body := e.download(tok, fileID)
		if code != 200 || !bytes.HasPrefix(body, []byte("PK")) || !strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") {
			t.Errorf("download: %d %v", code, hdr)
		}
		_, m = e.do("GET", "/api/files?thread_id="+thread, tok, nil)
		if l := m["files"].([]any); len(l) != 1 || l[0].(map[string]any)["task_id"] != taskID {
			t.Errorf("thread files = %v", m)
		}
	})

	t.Run("auto falls back to the cloud only without a server and with a key", func(t *testing.T) {
		sw.set(replyLLM("hello from the cloud"))
		tok := e.user("auto@example.com")
		thread := e.newThread(tok, map[string]any{})
		for _, body := range []map[string]any{{"content": "hi"}, {"content": "hi again", "node_id": "auto"}} {
			task := e.say(tok, thread, body)
			if task["node_id"] != "cloud" {
				t.Fatalf("task = %v", task)
			}
			e.waitTask(tok, task["id"].(string), "done")
		}
		// No hub key: the usual 409 no_server_available.
		keys.setNone(true)
		defer keys.setNone(false)
		code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi"})
		e.expectStatus(409, "no_server_available", code, m, "no server, no key")
		// Explicit cloud without a key is a 400, not a fallback.
		code, m = e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi", "node_id": "cloud"})
		e.expectStatus(400, "no_model", code, m, "cloud without key")
		// An explicit unknown server never falls back to the cloud.
		keys.setNone(false)
		code, m = e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi", "node_id": "missing"})
		e.expectStatus(404, "node_not_found", code, m, "unknown node")
	})

	t.Run("a usable server wins over the cloud", func(t *testing.T) {
		sw.set(&scriptLLM{script: func(int, llm.Request) (llm.Message, error) {
			t.Error("the cloud agent must not run when a server is usable")
			return llm.Message{Role: "assistant", Content: "x"}, nil
		}})
		tok := e.user("server@example.com")
		node, _ := e.readyNode(tok, "alpha", 5)
		thread := e.newThread(tok, map[string]any{})
		task := e.say(tok, thread, map[string]any{"content": "hello"})
		if task["node_id"] != node.id {
			t.Errorf("task = %v", task)
		}
	})

	t.Run("a server that is not ready asks instead of falling back", func(t *testing.T) {
		sw.set(replyLLM("cloud this time"))
		tok := e.user("notready@example.com")
		node, _ := e.readyNode(tok, "beta", 5)
		thread := e.newThread(tok, map[string]any{})
		node.cancel()
		node.ws.CloseNow()
		eventually(t, "node offline", func() bool { return nodeStatusOf(e, tok, node.id) == "offline" })

		for _, body := range []map[string]any{{"content": "hi"}, {"content": "hi", "node_id": "auto"}, {"content": "hi", "node_id": node.id}} {
			code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, body)
			e.expectStatus(409, "no_server_ready", code, m, "offline server")
			d := m["error"].(map[string]any)
			if d["reason"] != "offline" || d["node_id"] != node.id || d["node_name"] != "beta" || d["cloud_available"] != true {
				t.Fatalf("detail = %v", d)
			}
		}
		if _, l := e.do("GET", "/api/tasks", tok, nil); len(l["tasks"].([]any)) != 0 {
			t.Fatal("a refused message must not leave a task behind")
		}
		// "Run in Synus cloud this time": the same message with node_id cloud.
		task := e.say(tok, thread, map[string]any{"content": "hi", "node_id": "cloud"})
		if task["node_id"] != "cloud" {
			t.Fatalf("task = %v", task)
		}
		e.waitTask(tok, task["id"].(string), "done")
		// The thread was not re-pinned to the cloud: the next plain message
		// asks again.
		code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "and again"})
		e.expectStatus(409, "no_server_ready", code, m, "after a one-off cloud run")
	})

	t.Run("thread bound to the cloud", func(t *testing.T) {
		sw.set(replyLLM("ok"))
		tok := e.user("bound@example.com")
		thread := e.newThread(tok, map[string]any{"node_id": "cloud"})
		task := e.say(tok, thread, map[string]any{"content": "follow-up without node_id"})
		if task["node_id"] != "cloud" {
			t.Errorf("task = %v", task)
		}
		e.waitTask(tok, task["id"].(string), "done")
	})

	t.Run("model selection errors", func(t *testing.T) {
		sw.set(replyLLM("ok"))
		keys.setModel("")
		defer keys.setModel("gpt-fake")
		tok := e.user("models@example.com")
		thread := e.newThread(tok, map[string]any{})
		code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi", "node_id": "cloud"})
		e.expectStatus(400, "model_required", code, m, "no model")
		code, m = e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi", "node_id": "cloud", "model_secret_id": "not-a-hub-key"})
		e.expectStatus(400, "model_unavailable", code, m, "node-stored secret")
		if strings.Contains(string(mustJSON(m)), "ErrNotHubSecret") {
			t.Errorf("internal error text leaked: %v", m)
		}
		code, m = e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "hi", "node_id": "cloud", "model": "gpt-x"})
		e.expectStatus(202, "", code, m, "explicit model")
		if m["task"].(map[string]any)["model"] != "gpt-x" {
			t.Errorf("task = %v", m["task"])
		}
		e.waitTask(tok, m["task"].(map[string]any)["id"].(string), "done")
	})

	t.Run("model failure surfaces without key material", func(t *testing.T) {
		sw.set(&scriptLLM{script: func(int, llm.Request) (llm.Message, error) {
			return llm.Message{}, errors.New("HTTP 401: invalid api key sk-live-supersecret12345")
		}})
		tok := e.user("failing@example.com")
		thread := e.newThread(tok, map[string]any{})
		task := e.say(tok, thread, map[string]any{"content": "hi", "node_id": "cloud"})
		failed := e.waitTask(tok, task["id"].(string), "failed")
		if !strings.Contains(failed["error"].(string), "rejected the API key") {
			t.Errorf("task = %v", failed)
		}
		all := string(mustJSON(e.events(tok)))
		if strings.Contains(all, "supersecret") {
			t.Errorf("key material in events: %s", all)
		}
		if !strings.Contains(all, `"state":"error"`) {
			t.Errorf("no error step: %s", all)
		}
	})

	t.Run("stop and per-user concurrency", func(t *testing.T) {
		block := &blockLLM{started: make(chan struct{}, 8)}
		sw.set(block)
		tokA := e.user("stopper@example.com")
		tokB := e.user("other@example.com")
		// One thread per run: a message to a thread with a live run joins that run.
		var ids []string
		for i := 0; i < cloudagent.MaxPerUser; i++ {
			task := e.say(tokA, e.newThread(tokA, map[string]any{}), map[string]any{"content": "long job", "node_id": "cloud"})
			ids = append(ids, task["id"].(string))
			<-block.started
		}
		for _, id := range ids {
			e.waitTask(tokA, id, "running")
		}
		// A third concurrent run is refused without creating a task.
		thread := e.newThread(tokA, map[string]any{})
		code, m := e.do("POST", "/api/threads/"+thread+"/messages", tokA, map[string]any{"content": "one more", "node_id": "cloud"})
		e.expectStatus(429, "too_many_runs", code, m, "third run")
		_, tl := e.do("GET", "/api/tasks", tokA, nil)
		if n := len(tl["tasks"].([]any)); n != cloudagent.MaxPerUser {
			t.Errorf("tasks = %d", n)
		}

		// Another user cannot stop it (and learns nothing).
		if code, _ := e.do("POST", "/api/tasks/"+ids[0]+"/stop", tokB, nil); code != 404 {
			t.Errorf("B stops A's task: %d", code)
		}
		// The owner can; a repeated stop is a conflict once it finished.
		if code, m := e.do("POST", "/api/tasks/"+ids[0]+"/stop", tokA, nil); code != 202 {
			t.Fatalf("stop: %d %v", code, m)
		}
		stopped := e.waitTask(tokA, ids[0], "stopped")
		if stopped["finished_at"] == nil {
			t.Errorf("stopped task = %v", stopped)
		}
		if code, m := e.do("POST", "/api/tasks/"+ids[0]+"/stop", tokA, nil); code != 409 || errCodeOf(m) != "task_finished" {
			t.Errorf("second stop: %d %v", code, m)
		}
		// A slot is free again.
		eventually(t, "slot free", func() bool {
			code, _ := e.do("POST", "/api/threads/"+thread+"/messages", tokA, map[string]any{"content": "now it fits", "node_id": "cloud"})
			return code == 202
		})
		<-block.started
		// Clean up: stop the rest so no run outlives the test.
		_, tl = e.do("GET", "/api/tasks", tokA, nil)
		for _, x := range tl["tasks"].([]any) {
			if id := x.(map[string]any)["id"].(string); x.(map[string]any)["status"] != "stopped" {
				e.do("POST", "/api/tasks/"+id+"/stop", tokA, nil)
			}
		}
	})

	t.Run("a task orphaned by a restart can still be stopped", func(t *testing.T) {
		tok := e.user("orphan@example.com")
		thread := e.newThread(tok, map[string]any{})
		code, m := e.do("GET", "/api/me", tok, nil)
		e.expectStatus(200, "", code, m, "me")
		uid := m["user"].(map[string]any)["id"].(string)
		if _, err := e.st.CreateTask(context.Background(), contractsTask(uid, "orphan", thread)); err != nil {
			t.Fatal(err)
		}
		if code, m := e.do("POST", "/api/tasks/orphan/stop", tok, nil); code != 202 {
			t.Fatalf("stop orphan: %d %v", code, m)
		}
		if st, _ := e.taskStatus(tok, "orphan"); st != "stopped" {
			t.Errorf("status = %q", st)
		}
	})
}
