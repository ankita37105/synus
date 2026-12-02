package orch

import (
	"context"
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
	resetRecoverRT()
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
	resetRecoverRT()
	e, n, th := recoveryEnv(t)
	fixed := startTurn(t, e, n, th, false)
	failTurn(t, e, fixed.ID, "HTTP 500: boom")
	auto := startTurn(t, e, n, th, true)
	failTurn(t, e, auto.ID, "stopped by the user")
	time.Sleep(200 * time.Millisecond)
	if got := recoveryTasks(e, th.ID); len(got) != 0 {
		t.Fatalf("unexpected recovery: %+v", got)
	}
}

func resetRecoverRT() {
	recoverRT.mu.Lock()
	recoverRT.tries, recoverRT.userTries, recoverRT.lastSweep = nil, nil, time.Time{}
	recoverRT.mu.Unlock()
}

func TestRecoverableFailure_Table(t *testing.T) {
	yes := []string{
		"Concurrency limit exceeded for account, please retry later",
		"HTTP 429: Request limit reached",
		"rate-limited every one of 3 attempts",
		"You exceeded your current quota",
		"Too Many Requests",
		"HTTP 503: service unavailable",
		"your model keys via Synus: provider unavailable",
		"HTTP 500: boom",
		"502 Bad Gateway",
		"the model is overloaded",
		"provider upstream request timeout",
		"model request: context deadline exceeded",
		"the AI model service did not respond in time: timed out",
		"empty response from the model",
		"model returned no content",
		"DeepSeek V4.1 reasoning_effort must be low, high, xhigh, max, or an integer within [1, 100] in chat_template_kwargs",
		"HTTP 400: unsupported parameter: thinking",
		"HTTP 404: model not found",
		"Model 'x' isn't available on OpenRouter",
		"maximum context length is 8192 tokens",
		"the prompt is too long for this model",
		"read tcp: connection reset by peer",
		"model provider: dial tcp: connection refused",
		"unexpected EOF",
		"EOF",
		"Provider said: content filter triggered",
		"OpenAI's safety filter refused this request",
	}
	no := []string{
		"", "   ",
		"stopped by the user", "task canceled", "the server is offline", "chat was deleted",
		"could not save the reply", "no model key on this server", "choose a model first",
		"daily budget exceeded", "spending limit reached", "account suspended",
		"Daily model limit reached for hub keys. Add your own key",
		"permission denied writing /etc/hosts", "syntax error in main.go", "port 5000 in use",
		"429 budget exceeded", "HTTP 401: invalid api key",
		"command timed out after 60s", "app unavailable: connection refused to localhost:3000",
		"tool error: 500 from api.example.com", "dial tcp 10.0.0.1:22: connection refused", "shell: EOF while reading",
		"npm test: timeout of 5000ms exceeded", "thinking.md not found",
	}
	for _, m := range yes {
		if !recoverableFailure(m) {
			t.Errorf("recoverableFailure(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if recoverableFailure(m) {
			t.Errorf("recoverableFailure(%q) = true, want false", m)
		}
	}
}

func TestReserveRecovery_ThreadAndUserCaps(t *testing.T) {
	resetRecoverRT()
	now := time.Now()
	for i := 0; i < autoRecoverMax; i++ {
		if n, ok := reserveRecovery("u", "u/t0", now); !ok || n != i {
			t.Fatalf("reserve %d = %d, %v", i, n, ok)
		}
	}
	if _, ok := reserveRecovery("u", "u/t0", now); ok {
		t.Fatal("thread cap not enforced")
	}
	// Other threads of the same user: 6 per hour in total (2 used above).
	for i := 1; i <= 2; i++ {
		for j := 0; j < 2; j++ {
			if _, ok := reserveRecovery("u", "u/t"+string(rune('0'+i)), now); !ok {
				t.Fatalf("thread %d try %d refused early", i, j)
			}
		}
	}
	if _, ok := reserveRecovery("u", "u/t9", now); ok {
		t.Fatal("per-user cap not enforced")
	}
	if _, ok := reserveRecovery("other", "other/t", now); !ok {
		t.Fatal("another user must not be capped")
	}
	// The thread window passes first, the user window later.
	if _, ok := reserveRecovery("u", "u/t0", now.Add(autoRecoverWindow+time.Second)); ok {
		t.Fatal("thread window reopened but the user cap (1h) still holds")
	}
	if _, ok := reserveRecovery("u", "u/t7", now.Add(autoRecoverUserWindow+time.Second)); !ok {
		t.Fatal("user window did not reopen")
	}
}

func TestReserveRecovery_SweepsAbandonedThreads(t *testing.T) {
	resetRecoverRT()
	now := time.Now()
	for i := 0; i < 5; i++ {
		reserveRecovery("u"+string(rune('a'+i)), "k"+string(rune('a'+i)), now)
	}
	later := now.Add(autoRecoverUserWindow + autoRecoverSweepEvery)
	reserveRecovery("z", "kz", later)
	recoverRT.mu.Lock()
	defer recoverRT.mu.Unlock()
	if len(recoverRT.tries) != 1 || len(recoverRT.userTries) != 1 {
		t.Fatalf("after sweep: %d thread keys, %d user keys, want 1 and 1", len(recoverRT.tries), len(recoverRT.userTries))
	}
}

func TestAutoRecover_SkippedInBypassAndWhenGateRefuses(t *testing.T) {
	resetRecoverRT()
	e, n, th := recoveryEnv(t)
	if err := e.st.PutThreadSettings(e.ctx, contracts.ThreadSettings{UserID: e.user, ThreadID: th.ID, Bypass: true}); err != nil {
		t.Fatal(err)
	}
	first := startTurn(t, e, n, th, true)
	failTurn(t, e, first.ID, "HTTP 500: boom")
	time.Sleep(200 * time.Millisecond)
	if got := recoveryTasks(e, th.ID); len(got) != 0 {
		t.Fatalf("recovery in a Bypass chat: %+v", got)
	}

	resetRecoverRT()
	e2, n2, th2 := recoveryEnv(t)
	e2.o.RecoverAllowed = func(context.Context, string) bool { return false }
	t2 := startTurn(t, e2, n2, th2, true)
	failTurn(t, e2, t2.ID, "HTTP 500: boom")
	time.Sleep(200 * time.Millisecond)
	if got := recoveryTasks(e2, th2.ID); len(got) != 0 {
		t.Fatalf("recovery for a refused user: %+v", got)
	}
}

func TestRecoveryPrompt_ChecksBeforeRepeating(t *testing.T) {
	p := recoveryPrompt("HTTP 500")
	for _, want := range []string{"FIRST check what already happened", "Never repeat an action", "payment", "deploy"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

// The quota is only used up when the recovery really starts: a no-op launch
// (a newer turn exists) books nothing.
func TestAutoRecover_NoOpLaunchDoesNotBurnQuota(t *testing.T) {
	resetRecoverRT()
	e, n, th := recoveryEnv(t)
	first := startTurn(t, e, n, th, true)
	failTurn(t, e, first.ID, "HTTP 500: boom")
	eventually(t, "recovery turn", func() bool { return len(recoveryTasks(e, th.ID)) == 1 })
	recoverRT.mu.Lock()
	got := len(recoverRT.tries[threadKey(e.user, th.ID)])
	recoverRT.mu.Unlock()
	if got != 1 {
		t.Fatalf("booked = %d, want 1", got)
	}
	// a launch for an old task finds a newer turn and books nothing
	e.o.launchRecovery(e.ctx, first)
	recoverRT.mu.Lock()
	got = len(recoverRT.tries[threadKey(e.user, th.ID)])
	recoverRT.mu.Unlock()
	if got != 1 {
		t.Fatalf("booked after no-op launch = %d, want 1", got)
	}
}
