package orch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

// botFake wraps the real store with an in-memory BotStore and the optional
// thread session/preview setters, plus bot ids on threads and tasks (so the
// tests do not depend on the store columns other builders are adding).
type botFake struct {
	contracts.Store
	mu         sync.Mutex
	bots       map[string]contracts.Bot
	threadBots map[string]string
	taskBots   map[string]string
	sessions   map[string]contracts.Thread // thread id -> Summary + SessionEpoch
	previews   map[string]string
	created    []contracts.Task // CreateTask inputs
}

var (
	_ contracts.BotStore   = (*botFake)(nil)
	_ botrun.SessionSetter = (*botFake)(nil)
	_ botrun.PreviewSetter = (*botFake)(nil)
)

func newBotFake(st contracts.Store) *botFake {
	return &botFake{Store: st, bots: map[string]contracts.Bot{}, threadBots: map[string]string{}, taskBots: map[string]string{},
		sessions: map[string]contracts.Thread{}, previews: map[string]string{}}
}

func (b *botFake) ListBots(_ context.Context, userID string, _ bool) ([]contracts.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []contracts.Bot
	for _, x := range b.bots {
		if x.UserID == userID {
			out = append(out, x)
		}
	}
	return out, nil
}

func (b *botFake) GetBot(_ context.Context, userID, botID string) (contracts.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	x, ok := b.bots[botID]
	if !ok || x.UserID != userID {
		return contracts.Bot{}, contracts.ErrNotFound
	}
	return x, nil
}

func (b *botFake) CreateBot(_ context.Context, x contracts.Bot) (contracts.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if x.ID == "" {
		x.ID = fmt.Sprintf("bot%d", len(b.bots)+1)
	}
	b.bots[x.ID] = x
	return x, nil
}

func (b *botFake) UpdateBot(context.Context, string, string, contracts.BotPatch) (contracts.Bot, error) {
	return contracts.Bot{}, contracts.ErrNotFound
}

func (b *botFake) DefaultBot(_ context.Context, userID string) (contracts.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, x := range b.bots {
		if x.UserID == userID && x.IsDefault {
			return x, nil
		}
	}
	x := contracts.Bot{ID: "default-" + userID, UserID: userID, Name: "Synus", Handle: "synus", IsDefault: true}
	b.bots[x.ID] = x
	return x, nil
}

func (b *botFake) ListBotFolders(context.Context, string) ([]contracts.BotFolder, error) {
	return nil, nil
}
func (b *botFake) SaveBotFolder(_ context.Context, f contracts.BotFolder) (contracts.BotFolder, error) {
	return f, nil
}
func (b *botFake) DeleteBotFolder(context.Context, string, string) error { return nil }

func (b *botFake) SetThreadSession(_ context.Context, _, threadID string, epoch int, summary string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sessions[threadID] = contracts.Thread{SessionEpoch: epoch, Summary: summary}
	return nil
}

func (b *botFake) SetThreadPreview(_ context.Context, _, threadID, preview string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.previews[threadID] = preview
	return nil
}

func (b *botFake) GetThread(ctx context.Context, userID, threadID string) (contracts.Thread, error) {
	th, err := b.Store.GetThread(ctx, userID, threadID)
	if err != nil {
		return th, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if id, ok := b.threadBots[threadID]; ok {
		th.BotID = id
	}
	if s, ok := b.sessions[threadID]; ok {
		th.SessionEpoch, th.Summary = s.SessionEpoch, s.Summary
	}
	return th, nil
}

func (b *botFake) CreateTask(ctx context.Context, t contracts.Task) (contracts.Task, error) {
	b.mu.Lock()
	b.created = append(b.created, t)
	b.mu.Unlock()
	nt, err := b.Store.CreateTask(ctx, t)
	if err == nil && t.BotID != "" {
		b.mu.Lock()
		b.taskBots[nt.ID] = t.BotID
		b.mu.Unlock()
		nt.BotID = t.BotID
	}
	return nt, err
}

func (b *botFake) GetTask(ctx context.Context, userID, taskID string) (contracts.Task, error) {
	t, err := b.Store.GetTask(ctx, userID, taskID)
	if err == nil {
		b.mu.Lock()
		if id, ok := b.taskBots[taskID]; ok {
			t.BotID = id
		}
		b.mu.Unlock()
	}
	return t, err
}

func newBotEnv(t *testing.T) (*env, *botFake) {
	t.Helper()
	st, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	bf := newBotFake(st)
	e := newEnvWith(t, bf)
	e.o.rollover = botrun.Policy{} // no rollover unless a test sets one
	return e, bf
}

func (e *env) ada(bf *botFake) contracts.Bot {
	e.t.Helper()
	b, _ := bf.CreateBot(e.ctx, contracts.Bot{ID: "ada", UserID: e.user, Handle: "ada", Name: "Ada", Label: "Researcher",
		Instructions: "Write short research briefs with sources."})
	return b
}

func (e *env) build(t contracts.Task) wire.RunData {
	e.t.Helper()
	run, err := e.o.buildRun(e.ctx, t)
	if err != nil {
		e.t.Fatal(err)
	}
	return run
}

func (e *env) rollovers() []map[string]any {
	e.link.mu.Lock()
	defer e.link.mu.Unlock()
	var out []map[string]any
	for _, s := range e.link.events {
		if s.typ == botrun.KindThreadRollover {
			var m map[string]any
			_ = json.Unmarshal(s.data, &m)
			out = append(out, m)
		}
	}
	return out
}

func TestBuildRun_BotOnCapBotsNode(t *testing.T) {
	e, bf := newBotEnv(t)
	n := e.node("a", nodeOpt{})
	e.setCaps(n, wire.CapSteer, wire.CapBots)
	ada := e.ada(bf)
	task := e.chat(n, "", "find papers on RAG")
	task.BotID = ada.ID

	run := e.build(task)
	if run.Bot == nil || run.Bot.ID != "ada" || run.Bot.Name != "Ada" || run.Bot.Label != "Researcher" || run.Bot.Handle != "ada" ||
		run.Bot.Instructions != ada.Instructions || run.Bot.Summary != "" || run.FreshSession {
		t.Fatalf("run.bot = %+v fresh=%v", run.Bot, run.FreshSession)
	}
	if last := run.Messages[len(run.Messages)-1]; last.Content != "find papers on RAG" {
		t.Fatalf("a CapBots node must get the message unchanged: %q", last.Content)
	}

	// No task bot: the thread's bot, else the default bot.
	task.BotID = ""
	bf.threadBots[task.ThreadID] = "ada"
	if run := e.build(task); run.Bot == nil || run.Bot.ID != "ada" {
		t.Fatalf("thread bot: %+v", run.Bot)
	}
	delete(bf.threadBots, task.ThreadID)
	if run := e.build(task); run.Bot == nil || run.Bot.ID != "default-"+e.user || run.Bot.Name != "Synus" {
		t.Fatalf("default bot: %+v", run.Bot)
	}
}

func TestBuildRun_OldNodeGetsPreamble(t *testing.T) {
	e, bf := newBotEnv(t)
	n := e.node("a", nodeOpt{}) // no caps: an older link
	ada := e.ada(bf)
	task := e.chat(n, "", "find papers on RAG")
	task.BotID = ada.ID

	run := e.build(task)
	if run.Bot != nil {
		t.Fatalf("old node got run.bot %+v", run.Bot)
	}
	last := run.Messages[len(run.Messages)-1].Content
	if !strings.HasPrefix(last, "[You are Ada, Researcher. In this chat your name is Ada: use it, not any other agent name from your setup. Follow these instructions from the user:") ||
		!strings.Contains(last, ada.Instructions) || !strings.HasSuffix(last, "]\n\nfind papers on RAG") {
		t.Fatalf("preamble missing: %q", last)
	}

	// Long instructions are cut to 1500 characters.
	long := ada
	long.Instructions = strings.Repeat("x", 3000)
	bf.bots["ada"] = long
	last = e.build(task).Messages[len(run.Messages)-1].Content
	if strings.Count(last, "x") != botrun.MaxPreambleInstructions {
		t.Fatalf("instructions not clipped: %d", strings.Count(last, "x"))
	}

	// The stock default bot ("Synus", no instructions) gets no preamble; a renamed one does
	// (an old node's SOUL.md name did not hold live).
	task.BotID = ""
	if got := e.build(task).Messages; got[len(got)-1].Content != "find papers on RAG" {
		t.Fatalf("stock default bot got a preamble: %q", got[len(got)-1].Content)
	}
	if !botrun.NeedsIdentity(contracts.Bot{IsDefault: true, Name: "maya"}) || botrun.NeedsIdentity(contracts.Bot{IsDefault: true, Name: "Synus"}) {
		t.Fatal("NeedsIdentity: a renamed default bot needs its name restated, the stock one does not")
	}
}

// fill adds n alternating messages of size chars, created at `at`, to the thread.
func (e *env) fill(th string, n, size int, at time.Time) {
	e.t.Helper()
	for i := 0; i < n; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		m := contracts.Message{ID: fmt.Sprintf("h-%s-%d", th, i), ThreadID: th, Role: role,
			Content: fmt.Sprintf("m%02d ", i) + strings.Repeat("y", size-4), CreatedAt: at.Add(time.Duration(i) * time.Second)}
		if err := e.st.SaveMessage(e.ctx, e.user, m); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestBuildRun_RolloverByTokens(t *testing.T) {
	e, bf := newBotEnv(t)
	n := e.node("a", nodeOpt{})
	e.setCaps(n, wire.CapBots)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "dm"})
	e.fill(th.ID, 29, 1000, time.Now().Add(-time.Hour)) // 29 x 250 tokens = 7250
	e.o.rollover = botrun.Policy{Tokens: 8000}

	small := e.chatIn(th, n, "", "short question") // 7254 tokens: stays in the session
	run := e.build(small)
	if run.FreshSession || len(run.Messages) != 30 || len(e.rollovers()) != 0 {
		t.Fatalf("under the limit: fresh=%v msgs=%d", run.FreshSession, len(run.Messages))
	}

	big := e.chatIn(th, n, "", "big "+strings.Repeat("z", 4000)) // pushes past 8000
	run = e.build(big)
	if !run.FreshSession || len(run.Messages) != botrun.KeepMessages {
		t.Fatalf("over the limit: fresh=%v msgs=%d", run.FreshSession, len(run.Messages))
	}
	if last := run.Messages[len(run.Messages)-1].Content; !strings.HasPrefix(last, "big ") {
		t.Fatalf("the task's own message must be last: %q", last[:10])
	}
	if run.Bot == nil || !strings.Contains(run.Bot.Summary, "Earlier requests") || !strings.Contains(run.Bot.Summary, "m00 ") ||
		strings.Contains(run.Bot.Summary, "m12 ") || strings.Contains(run.Bot.Summary, "short question") {
		t.Fatalf("summary = %+v", run.Bot)
	}
	evs := e.rollovers()
	if len(evs) != 1 || evs[0]["thread_id"] != th.ID || evs[0]["epoch"] != float64(1) {
		t.Fatalf("rollover events = %v", evs)
	}
	if s := bf.sessions[th.ID]; s.SessionEpoch != 1 || s.Summary != run.Bot.Summary {
		t.Fatalf("thread session = %+v", s)
	}
}

func TestBuildRun_RolloverByIdleAndExclusions(t *testing.T) {
	e, bf := newBotEnv(t)
	n := e.node("a", nodeOpt{})
	e.setCaps(n, wire.CapBots)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "dm"})
	e.fill(th.ID, 30, 40, time.Now().Add(-7*time.Hour))
	bf.sessions[th.ID] = contracts.Thread{SessionEpoch: 2, Summary: "they like tea"}
	e.o.rollover = botrun.Policy{Tokens: 60000, Idle: 6 * time.Hour}

	// An old link cannot start a fresh session: no rollover there.
	old := e.node("b", nodeOpt{})
	if run := e.build(e.chatIn(th, old, "", "hello again")); run.FreshSession || len(e.rollovers()) != 0 {
		t.Fatal("rolled over on a node without CapBots")
	}

	// A delegated child never rolls over (it carries only its goal).
	child := contracts.Task{ID: "c1", UserID: e.user, ThreadID: th.ID, NodeID: n.ID, ParentTaskID: "p", Prompt: "do x", ModelSecretID: "sec-a"}
	if run := e.build(child); run.FreshSession {
		t.Fatal("child rolled over")
	}

	th2, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "dm2"})
	e.fill(th2.ID, 30, 40, time.Now().Add(-7*time.Hour))
	bf.sessions[th2.ID] = contracts.Thread{SessionEpoch: 2, Summary: "they like tea"}
	run := e.build(e.chatIn(th2, n, "", "hello again"))
	if !run.FreshSession || len(run.Messages) != botrun.KeepMessages || run.Bot == nil || !strings.Contains(run.Bot.Summary, "they like tea") {
		t.Fatalf("idle rollover: fresh=%v msgs=%d bot=%+v", run.FreshSession, len(run.Messages), run.Bot)
	}
	if evs := e.rollovers(); len(evs) != 1 || evs[0]["epoch"] != float64(3) {
		t.Fatalf("events = %v", evs)
	}
}

func TestDecide_Rules(t *testing.T) {
	now := time.Now()
	msg := func(size int, at time.Time) contracts.Message {
		return contracts.Message{Content: strings.Repeat("a", size), CreatedAt: at}
	}
	p := botrun.Policy{Tokens: 1000, Idle: time.Hour}
	// 3 x 400 tokens: the third crosses 1000.
	ms := []contracts.Message{msg(1600, now), msg(1600, now), msg(1600, now)}
	if d := botrun.Decide(ms, p); !d.Fresh || d.Reason != "tokens" || d.EpochStart != 2 || d.PrevStart != 0 {
		t.Fatalf("tokens: %+v", d)
	}
	// An earlier boundary resets the count: 4th message is in session 2 (800 tokens).
	ms = append(ms, msg(1600, now))
	if d := botrun.Decide(ms, p); d.Fresh || d.EpochStart != 2 {
		t.Fatalf("after boundary: %+v", d)
	}
	// Idle gap before the last message.
	ms = []contracts.Message{msg(10, now.Add(-2*time.Hour)), msg(10, now)}
	if d := botrun.Decide(ms, p); !d.Fresh || d.Reason != "idle" {
		t.Fatalf("idle: %+v", d)
	}
	// A single message never rolls; zero policy never rolls.
	if d := botrun.Decide(ms[:1], p); d.Fresh {
		t.Fatal("single message rolled")
	}
	if d := botrun.Decide(ms, botrun.Policy{}); d.Fresh {
		t.Fatal("zero policy rolled")
	}
}

func TestRolloverPolicyEnv(t *testing.T) {
	t.Setenv("SYNUS_DM_ROLLOVER_TOKENS", "1234")
	t.Setenv("SYNUS_DM_ROLLOVER_IDLE", "90m")
	if p := botrun.DefaultPolicy(); p.Tokens != 1234 || p.Idle != 90*time.Minute {
		t.Fatalf("policy = %+v", p)
	}
	t.Setenv("SYNUS_DM_ROLLOVER_IDLE", "3")
	if p := botrun.DefaultPolicy(); p.Idle != 3*time.Hour {
		t.Fatalf("hours: %+v", p)
	}
	t.Setenv("SYNUS_DM_ROLLOVER_TOKENS", "")
	t.Setenv("SYNUS_DM_ROLLOVER_IDLE", "")
	if p := botrun.DefaultPolicy(); p.Tokens != 60000 || p.Idle != 6*time.Hour {
		t.Fatalf("defaults: %+v", p)
	}
}

func TestDelegate_ChildInheritsBot(t *testing.T) {
	e, bf := newBotEnv(t)
	a := e.node("a", nodeOpt{cpu: 90})
	b := e.node("b", nodeOpt{cpu: 1})
	e.setCaps(b, wire.CapBots)
	e.ada(bf)
	parent := e.running(a, "")
	bf.taskBots[parent.ID] = "ada"

	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "scrape the prices"})
	if !r.ok {
		t.Fatalf("delegate refused: %+v", r.ref)
	}
	var child contracts.Task
	for _, c := range bf.created {
		if c.ParentTaskID == parent.ID {
			child = c
		}
	}
	if child.BotID != "ada" || child.Origin != contracts.OriginDelegate {
		t.Fatalf("child = bot %q origin %q", child.BotID, child.Origin)
	}
	runs := e.link.of(b.ID, wire.FrameRun)
	if len(runs) != 1 {
		t.Fatalf("%d runs on b", len(runs))
	}
	if run := runOf(t, runs[0]); run.Bot == nil || run.Bot.ID != "ada" || run.FreshSession {
		t.Fatalf("child run bot = %+v", run.Bot)
	}
}
