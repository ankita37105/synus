package orch

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// recoveryEnv: a chat thread on a server with two hub keys and instant recoveries.
func recoveryEnv(t *testing.T) (*env, contracts.Node, contracts.Thread) {
	e, n := hubAutoEnv(t)
	e.o.RecoverDelay = func(int) time.Duration { return 0 }
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "chat", NodeID: n.ID})
	if err != nil {
		t.Fatal(err)
	}
	return e, n, th
}

// startTurn launches a user turn on the thread (Auto when auto is set).
func startTurn(t *testing.T, e *env, n contracts.Node, th contracts.Thread, auto bool) contracts.Task {
	t.Helper()
	model := "claude-opus-5-5"
	if auto {
		model = "auto"
	}
	r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, ThreadID: th.ID, Model: model, Mode: "fast", Text: "do the work"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := e.st.CreateTask(e.ctx, contracts.Task{ID: randomHex(16), UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: "do the work",
		Status: contracts.TaskQueued, Mode: "fast", Model: r.Model, ModelSecretID: r.Secret.ID, Origin: contracts.OriginUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveMessage(e.ctx, e.user, contracts.Message{ID: randomHex(16), ThreadID: th.ID, Role: "user", Content: "do the work",
		TaskID: task.ID, CreatedAt: time.Now().UTC(), AuthorKind: contracts.AuthorUser}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.o.LaunchWith(e.ctx, task, RunOptions{Models: r.Roster}); err != nil {
		t.Fatal(err)
	}
	return task
}

func failTurn(t *testing.T, e *env, id, msg string) {
	t.Helper()
	if _, err := e.st.UpdateTask(e.ctx, e.user, id, contracts.TaskPatch{Error: &msg}); err != nil {
		t.Fatal(err)
	}
	e.finish(id, contracts.TaskFailed)
}

func recoveryTasks(e *env, thread string) []contracts.Task {
	ts, _ := e.st.ListTasks(e.ctx, e.user, "")
	var out []contracts.Task
	for _, t := range ts {
		if t.ThreadID == thread && IsRecoveryTask(t) {
			out = append(out, t)
		}
	}
	return out
}

// An Auto turn cut off by a model error continues by itself on another
// model: a recovery turn starts and tells the agent to pick up where it stopped.
func TestAutoRecover_FailedAutoTurnContinues(t *testing.T) {
	e, n, th := recoveryEnv(t)
	first := startTurn(t, e, n, th, true)
	failTurn(t, e, first.ID, "DeepSeek V4.1 reasoning_effort must be low, high, xhigh, max, or an integer within [1, 100] in chat_template_kwargs")
	eventually(t, "recovery turn", func() bool { return len(recoveryTasks(e, th.ID)) == 1 })
	rec := recoveryTasks(e, th.ID)[0]
	if !strings.HasPrefix(rec.Title, RecoveryTitlePrefix) || rec.Origin != contracts.OriginUser {
		t.Fatalf("recovery task = %+v", rec)
	}
	eventually(t, "recovery run frame", func() bool { return e.link.ranTask(rec.ID) })
	var run wire.RunData
	for _, raw := range e.link.of(n.ID, wire.FrameRun) {
		if r := runOf(t, raw); r.TaskID == rec.ID {
			run = r
		}
	}
	if len(run.Models) == 0 {
		t.Fatal("recovery run is not on Auto")
	}
	last := run.Messages[len(run.Messages)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "Continue the user's last request") || strings.Contains(last.Content, recoveryMarker) {
		t.Fatalf("last turn = %+v", last)
	}
	// The recovery fails too: one more try, then the failure stays.
	failTurn(t, e, rec.ID, "HTTP 500: boom")
	eventually(t, "second recovery", func() bool { return len(recoveryTasks(e, th.ID)) == 2 })
	rec2 := recoveryTasks(e, th.ID)[0]
	eventually(t, "second run", func() bool { return e.link.ranTask(rec2.ID) })
	failTurn(t, e, rec2.ID, "HTTP 500: boom")
	time.Sleep(200 * time.Millisecond)
	if n := len(recoveryTasks(e, th.ID)); n != 2 {
		t.Fatalf("recoveries = %d, want 2 (capped)", n)
	}
}

// A turn on a model the user picked, a user stop, or a newer message is
// never resumed by the hub.
func TestAutoRecover_OnlyAutoAndModelErrors(t *testing.T) {
	e, n, th := recoveryEnv(t)
	fixed := startTurn(t, e, n, th, false)
	failTurn(t, e, fixed.ID, "HTTP 500: boom")
	auto := startTurn(t, e, n, th, true)
	failTurn(t, e, auto.ID, "stopped by the user")
	time.Sleep(200 * time.Millisecond)
	if got := recoveryTasks(e, th.ID); len(got) != 0 {
		t.Fatalf("unexpected recovery: %+v", got)
	}
	if recoverableFailure("the server is offline") || !recoverableFailure("HTTP 429: Request limit reached") {
		t.Fatal("recoverableFailure")
	}
}
