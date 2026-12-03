package httpapi

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

// The automatic resume pass is disabled for every test in this package (it would race the tests
// that seed their own unfinished tasks); the test below calls resumeCloudTasks directly.
func init() { cloudResumeDelay = 100 * time.Hour }

func TestResumeCloudTasks(t *testing.T) {
	var (
		mu  sync.Mutex
		srv *server
	)
	testServerHook = func(s *server) { mu.Lock(); srv = s; mu.Unlock() }
	t.Cleanup(func() { testServerHook = nil })

	var (
		noteMu   sync.Mutex
		sawNote  bool
		noteSeen = func() bool { noteMu.Lock(); defer noteMu.Unlock(); return sawNote }
	)
	sw := &swapLLM{}
	sw.set(&scriptLLM{script: func(_ int, req llm.Request) (llm.Message, error) {
		for _, m := range req.Messages {
			if m.Role == "system" && strings.Contains(m.Content, "Synus was updated") {
				noteMu.Lock()
				sawNote = true
				noteMu.Unlock()
			}
		}
		return llm.Message{Role: "assistant", Content: "resumed reply"}, nil
	}})
	keys := &fakeKeys{model: "gpt-fake", client: sw}
	e := cloudE2E(t, keys, 0)
	mu.Lock()
	s := srv
	mu.Unlock()
	if s == nil {
		t.Fatal("server hook not called")
	}
	cs, ok := e.st.(contracts.CloudOrphanStore)
	if !ok {
		t.Fatal("store lacks CloudOrphanStore")
	}

	tok := e.user("resume@example.com")
	_, me := e.do("GET", "/api/me", tok, nil)
	uid := me["user"].(map[string]any)["id"].(string)
	ctx := context.Background()

	mkThread := func(text string) string {
		th := e.newThread(tok, map[string]any{})
		if err := e.st.SaveMessage(ctx, uid, contracts.Message{ID: "m-" + th, ThreadID: th, Role: "user", Content: text, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		return th
	}
	mkTaskMarked := func(id, thread, parent, status string, started time.Time, marker string) {
		t.Helper()
		if _, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ID: id, ThreadID: thread, NodeID: "cloud", Title: "do the thing",
			Status: status, Mode: "fast", ParentTaskID: parent, StartedAt: started, Error: marker}); err != nil {
			t.Fatal(err)
		}
	}
	mkTask := func(id, thread, parent, status string, started time.Time) {
		t.Helper()
		mkTaskMarked(id, thread, parent, status, started, cloudagent.InterruptedMarker)
	}

	past := time.Now().Add(-10 * time.Minute)
	thMain := mkThread("do the thing")
	mkTask("main", thMain, "", contracts.TaskRunning, past)
	thChild := mkThread("helper work")
	mkTask("child", thChild, "main", contracts.TaskRunning, past)
	thOld := mkThread("ancient")
	mkTask("ancient", thOld, "", contracts.TaskRunning, time.Now().Add(-cloudResumeWindow-time.Hour))
	thWait := mkThread("waiting one")
	mkTask("waiting", thWait, "", contracts.TaskWaiting, past)

	bootAt := time.Now().Add(-time.Minute).Truncate(time.Second) // after the tasks above
	// An unmarked task may still be running (this process, or the old one during a rolling
	// deploy): left alone. An unmarked one older than any run can take is a crash leftover: closed.
	thNew := mkThread("fresh")
	mkTaskMarked("fresh", thNew, "", contracts.TaskRunning, time.Now().Add(-2*time.Minute), "")
	thStale := mkThread("stale")
	mkTaskMarked("stale", thStale, "", contracts.TaskRunning, time.Now().Add(-cloudStaleAfter-time.Hour), "")

	s.resumeCloudTasks(ctx, cs, bootAt)

	if done := e.waitTask(tok, "main", "done", "failed"); done["status"] != "done" {
		t.Fatalf("main = %v", done)
	}
	e.waitTask(tok, "waiting", "done")
	if st, _ := e.taskStatus(tok, "child"); st != "stopped" {
		t.Errorf("child of a resumed parent = %q, want stopped", st)
	}
	if st, tk := e.taskStatus(tok, "ancient"); st != "failed" || !strings.Contains(tk["error"].(string), "too old") {
		t.Errorf("ancient = %q %v, want failed (too old)", st, tk)
	}
	if st, _ := e.taskStatus(tok, "fresh"); st != "running" {
		t.Errorf("fresh = %q, want untouched running", st)
	}
	if st, tk := e.taskStatus(tok, "stale"); st != "failed" || !strings.Contains(tk["error"].(string), "restarted while") {
		t.Errorf("stale = %q %v, want failed", st, tk)
	}

	// The scripted reply landed in the resumed thread, and the model was told it was resumed.
	_, m := e.do("GET", "/api/threads/"+thMain+"/messages", tok, nil)
	msgs := m["messages"].([]any)
	if len(msgs) != 2 || msgs[1].(map[string]any)["content"] != "resumed reply" {
		t.Errorf("messages = %v", msgs)
	}
	if !noteSeen() {
		t.Error("the model was not told it was resumed")
	}
	// The stopped child produced no reply.
	_, m = e.do("GET", "/api/threads/"+thChild+"/messages", tok, nil)
	if n := len(m["messages"].([]any)); n != 1 {
		t.Errorf("child thread has %d messages, want 1", n)
	}

	// A second pass changes nothing: finished tasks are not listed, fresh is unmarked and recent.
	s.resumeCloudTasks(ctx, cs, bootAt)
	if st, _ := e.taskStatus(tok, "fresh"); st != "running" {
		t.Errorf("fresh after second pass = %q", st)
	}
}
