package cloudagent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/orch/botrun"
)

// botStore adds an in-memory BotStore and the thread session/preview setters
// to the shared store (thread bot ids and sessions live here too).
type botStore struct {
	contracts.Store
	mu         sync.Mutex
	bots       map[string]contracts.Bot
	threadBots map[string]string
	sessions   map[string]contracts.Thread
	previews   map[string]string
}

func (b *botStore) ListBots(context.Context, string, bool) ([]contracts.Bot, error) { return nil, nil }
func (b *botStore) GetBot(_ context.Context, userID, id string) (contracts.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	x, ok := b.bots[id]
	if !ok || x.UserID != userID {
		return contracts.Bot{}, contracts.ErrNotFound
	}
	return x, nil
}
func (b *botStore) CreateBot(_ context.Context, x contracts.Bot) (contracts.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bots[x.ID] = x
	return x, nil
}
func (b *botStore) UpdateBot(context.Context, string, string, contracts.BotPatch) (contracts.Bot, error) {
	return contracts.Bot{}, contracts.ErrNotFound
}
func (b *botStore) DefaultBot(_ context.Context, userID string) (contracts.Bot, error) {
	return contracts.Bot{ID: "def", UserID: userID, Name: "Jarvis", IsDefault: true}, nil
}
func (b *botStore) ListBotFolders(context.Context, string) ([]contracts.BotFolder, error) {
	return nil, nil
}
func (b *botStore) SaveBotFolder(_ context.Context, f contracts.BotFolder) (contracts.BotFolder, error) {
	return f, nil
}
func (b *botStore) DeleteBotFolder(context.Context, string, string) error { return nil }
func (b *botStore) SetThreadSession(_ context.Context, _, threadID string, epoch int, summary string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sessions[threadID] = contracts.Thread{SessionEpoch: epoch, Summary: summary}
	return nil
}
func (b *botStore) SetThreadPreview(_ context.Context, _, threadID, preview string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.previews[threadID] = preview
	return nil
}
func (b *botStore) GetThread(ctx context.Context, userID, threadID string) (contracts.Thread, error) {
	th, err := b.Store.GetThread(ctx, userID, threadID)
	if err != nil {
		return th, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	th.BotID = b.threadBots[threadID]
	if s, ok := b.sessions[threadID]; ok {
		th.SessionEpoch, th.Summary = s.SessionEpoch, s.Summary
	}
	return th, nil
}

func newBotHarness(t *testing.T, p *botrun.Policy) (*harness, *botStore) {
	t.Helper()
	var bs *botStore
	h := newHarness(t, func(c *Config) {
		bs = &botStore{Store: c.Store, bots: map[string]contracts.Bot{}, threadBots: map[string]string{},
			sessions: map[string]contracts.Thread{}, previews: map[string]string{}}
		c.Store = bs
		c.Rollover = p
	})
	h.st = bs
	return h, bs
}

func systemPrompt(t *testing.T, msgs []llm.Message) string {
	t.Helper()
	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatal("no system prompt")
	}
	return msgs[0].Content
}

func TestCloudPromptBotIdentity(t *testing.T) {
	h, bs := newBotHarness(t, &botrun.Policy{})
	ctx := context.Background()
	bs.CreateBot(ctx, contracts.Bot{ID: "ada", UserID: h.user, Name: "Ada", Label: "Researcher", Instructions: "Always cite two sources."})

	tk := h.task("find papers")
	tk.BotID = "ada"
	msgs, err := h.agent.conversation(ctx, &run{in: Input{Task: tk}})
	if err != nil {
		t.Fatal(err)
	}
	sys := systemPrompt(t, msgs)
	if !strings.HasPrefix(sys, "You are Ada (Researcher), one of the user's AI agents in Synus, running in Synus cloud.") ||
		!strings.Contains(sys, "Your job (written by the user):\n<<<\nAlways cite two sources.\n>>>") {
		t.Fatalf("system prompt:\n%s", sys)
	}

	// The default bot keeps the old wording (its name), and no job block without instructions.
	tk.BotID = ""
	msgs, _ = h.agent.conversation(ctx, &run{in: Input{Task: tk}})
	sys = systemPrompt(t, msgs)
	if !strings.HasPrefix(sys, "You are Jarvis, the user's personal AI agent, running in Synus cloud.") || strings.Contains(sys, "Your job") {
		t.Fatalf("default bot prompt:\n%s", sys)
	}

	// The thread's bot applies when the task names none.
	bs.threadBots[tk.ThreadID] = "ada"
	msgs, _ = h.agent.conversation(ctx, &run{in: Input{Task: tk}})
	if sys = systemPrompt(t, msgs); !strings.HasPrefix(sys, "You are Ada (Researcher)") {
		t.Fatalf("thread bot prompt:\n%s", sys)
	}
}

func TestCloudRollover(t *testing.T) {
	h, bs := newBotHarness(t, &botrun.Policy{Idle: 6 * time.Hour})
	ctx := context.Background()
	tk := h.task("placeholder")
	// Replace the thread's history: 30 old messages, then a new one after 7 h.
	th2, _ := h.st.CreateThread(ctx, h.user, contracts.Thread{ID: randomHex(8), Title: "dm", NodeID: NodeID})
	old := time.Now().Add(-7 * time.Hour)
	for i := 0; i < 30; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		_ = h.st.SaveMessage(ctx, h.user, contracts.Message{ID: randomHex(8), ThreadID: th2.ID, Role: role,
			Content: fmt.Sprintf("old %02d", i), CreatedAt: old.Add(time.Duration(i) * time.Second)})
	}
	tk.ThreadID = th2.ID
	_ = h.st.SaveMessage(ctx, h.user, contracts.Message{ID: randomHex(8), ThreadID: th2.ID, Role: "user", Content: "hello again", TaskID: tk.ID, CreatedAt: time.Now().UTC()})

	msgs, err := h.agent.conversation(ctx, &run{in: Input{Task: tk}})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1+botrun.KeepMessages || msgs[len(msgs)-1].Content != "hello again" {
		t.Fatalf("%d messages, last %q", len(msgs), msgs[len(msgs)-1].Content)
	}
	sys := systemPrompt(t, msgs)
	if !strings.Contains(sys, "Earlier in this chat (summary") || !strings.Contains(sys, "old 00") {
		t.Fatalf("no hand-over:\n%s", sys)
	}
	evs := h.em.ofKind(botrun.KindThreadRollover)
	if len(evs) != 1 || evs[0].Payload["thread_id"] != th2.ID || evs[0].Payload["epoch"] != float64(1) || bs.sessions[th2.ID].SessionEpoch != 1 {
		t.Fatalf("events %v sessions %v", evs, bs.sessions)
	}

	// The next run stays in the new session: no second rollover, same window + summary.
	_ = h.st.SaveMessage(ctx, h.user, contracts.Message{ID: randomHex(8), ThreadID: th2.ID, Role: "user", Content: "and more", TaskID: tk.ID, CreatedAt: time.Now().UTC()})
	msgs, _ = h.agent.conversation(ctx, &run{in: Input{Task: tk}})
	if len(h.em.ofKind(botrun.KindThreadRollover)) != 1 || len(msgs) != 1+botrun.KeepMessages+1 ||
		!strings.Contains(systemPrompt(t, msgs), bs.sessions[th2.ID].Summary) {
		t.Fatalf("second run: %d messages, %d rollovers", len(msgs), len(h.em.ofKind(botrun.KindThreadRollover)))
	}
}

func TestCloudAnswerAuthorAndPreview(t *testing.T) {
	h, bs := newBotHarness(t, &botrun.Policy{})
	tk := h.task("hi")
	tk.BotID = "ada"
	r := &run{in: Input{Task: tk}}
	m, err := h.agent.saveAssistant(r, randomHex(8), "Hello there,\n  this is a   long answer")
	if err != nil {
		t.Fatal(err)
	}
	if m.AuthorKind != contracts.AuthorBot || m.AuthorBotID != "ada" {
		t.Fatalf("message author = %q/%q", m.AuthorKind, m.AuthorBotID)
	}
	if got := bs.previews[tk.ThreadID]; got != "Hello there, this is a long answer" {
		t.Fatalf("preview = %q", got)
	}
}
