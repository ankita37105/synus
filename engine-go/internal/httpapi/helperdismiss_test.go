package httpapi

import (
	"context"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestHelperDismiss_SingleBulkAndIsolation(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("hd@example.com")
	other := b.register("hd2@example.com")
	uid := userOfTok(t, b, tok)
	ctx := context.Background()
	th, err := b.st.CreateThread(ctx, uid, contracts.Thread{Title: "Chat"})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, parent, status string) {
		t.Helper()
		if _, err := b.st.CreateTask(ctx, contracts.Task{ID: id, UserID: uid, ThreadID: th.ID, NodeID: "cloud", Title: id, Status: status, ParentTaskID: parent}); err != nil {
			t.Fatal(err)
		}
	}
	mk("main", "", contracts.TaskDone)
	mk("f1", "main", contracts.TaskFailed)
	mk("f2", "main", contracts.TaskStopped)
	mk("d1", "main", contracts.TaskDone)
	mk("d2", "main", contracts.TaskDone)
	mk("w1", "main", contracts.TaskRunning)

	ids := func() map[string]bool {
		out := map[string]bool{}
		for _, x := range b.must(200, b.call("GET", "/api/tasks", tok, nil), "list")["tasks"].([]any) {
			out[x.(map[string]any)["id"].(string)] = true
		}
		return out
	}
	if got := ids(); len(got) != 6 {
		t.Fatalf("tasks = %v", got)
	}

	// one task: finished only, owner only
	b.wantErr(409, "task_active", b.call("POST", "/api/tasks/w1/dismiss", tok, nil), "running helper")
	b.wantErr(404, "task_not_found", b.call("POST", "/api/tasks/d2/dismiss", other, nil), "other user")
	b.wantErr(404, "task_not_found", b.call("POST", "/api/tasks/nope/dismiss", tok, nil), "unknown")
	b.wantErr(401, "unauthorized", b.call("POST", "/api/tasks/d2/dismiss", "", nil), "anonymous")
	m := b.must(200, b.call("POST", "/api/tasks/d2/dismiss", tok, nil), "dismiss d2")
	if m["dismissed"] != float64(1) {
		t.Fatalf("dismiss = %v", m)
	}
	b.must(200, b.call("POST", "/api/tasks/d2/dismiss", tok, nil), "dismiss again is fine")
	if got := ids(); got["d2"] || len(got) != 5 {
		t.Fatalf("after single = %v", got)
	}
	if evs := b.eventKinds("task_dismissed"); len(evs) != 2 || evs[0]["thread_id"] != th.ID {
		t.Fatalf("events = %v", evs)
	}

	// bulk
	b.wantErr(400, "invalid_status", b.call("POST", "/api/threads/"+th.ID+"/helpers/dismiss", tok, nil), "no status")
	b.wantErr(400, "invalid_status", b.call("POST", "/api/threads/"+th.ID+"/helpers/dismiss?status=x", tok, nil), "bad status")
	b.wantErr(404, "thread_not_found", b.call("POST", "/api/threads/"+th.ID+"/helpers/dismiss?status=failed", other, nil), "other user")
	m = b.must(200, b.call("POST", "/api/threads/"+th.ID+"/helpers/dismiss?status=failed", tok, nil), "failed")
	if m["dismissed"] != float64(2) {
		t.Fatalf("bulk failed = %v", m)
	}
	got := ids()
	if got["f1"] || got["f2"] || !got["d1"] || !got["w1"] || !got["main"] {
		t.Fatalf("after failed = %v", got)
	}
	// "all" clears finished helpers, never the working one or the main task
	m = b.must(200, b.call("POST", "/api/threads/"+th.ID+"/helpers/dismiss?status=all", tok, nil), "all")
	if m["dismissed"] != float64(1) {
		t.Fatalf("bulk all = %v", m)
	}
	if got := ids(); got["d1"] || !got["w1"] || !got["main"] {
		t.Fatalf("after all = %v", got)
	}
	// nothing left: no event, zero
	n := len(b.eventKinds("task_dismissed"))
	m = b.must(200, b.call("POST", "/api/threads/"+th.ID+"/helpers/dismiss?status=done", tok, nil), "done")
	if m["dismissed"] != float64(0) || len(b.eventKinds("task_dismissed")) != n {
		t.Fatalf("empty bulk = %v", m)
	}
	// history stays reachable
	if all := b.must(200, b.call("GET", "/api/tasks?include_dismissed=1", tok, nil), "all")["tasks"].([]any); len(all) != 6 {
		t.Fatalf("include_dismissed = %d", len(all))
	}
}
