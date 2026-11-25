package orch

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// touchFake is a store with bots and a recording MemoryConsolidator.
type touchFake struct {
	*botFake
	mu      sync.Mutex
	touched []string
}

func (f *touchFake) MemoryUsers(context.Context) ([]string, error) { return nil, nil }
func (f *touchFake) ConsolidateMemories(context.Context, string, contracts.ConsolidateOpts) (contracts.ConsolidateReport, error) {
	return contracts.ConsolidateReport{}, nil
}
func (f *touchFake) TouchMemories(_ context.Context, _ string, ids []string, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched = append(f.touched, ids...)
	return nil
}
func (f *touchFake) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.touched...)
}

func memTotal(ms []wire.MemorySnippet) int {
	n := 0
	for _, m := range ms {
		n += len(m.Source) + len(m.Text)
	}
	return n
}

func TestBuildContextFor_ScopePassedToSearcher(t *testing.T) {
	e := newEnv(t)
	bf := newBotFake(e.st)
	e.o.st = bf
	shared, _ := bf.CreateBot(e.ctx, contracts.Bot{ID: "b1", UserID: e.user, Name: "A", MemoryPolicy: contracts.MemorySharedPrivate})
	priv, _ := bf.CreateBot(e.ctx, contracts.Bot{ID: "b2", UserID: e.user, Name: "B", MemoryPolicy: contracts.MemoryPrivate})
	def, _ := bf.DefaultBot(e.ctx, e.user)

	fs := &fakeMemSearch{hits: []MemoryHit{{Kind: "fact", Text: "hello world fact"}}}
	e.o.SetMemorySearcher(fs)

	e.o.BuildContextFor(e.ctx, e.user, shared.ID, "some question here", "", nil)
	if fs.gotScope != (MemoryScope{BotID: "b1"}) {
		t.Fatalf("shared bot scope = %+v", fs.gotScope)
	}
	e.o.BuildContextFor(e.ctx, e.user, priv.ID, "some question here", "", nil)
	if fs.gotScope != (MemoryScope{BotID: "b2", OwnOnly: true}) {
		t.Fatalf("private bot scope = %+v", fs.gotScope)
	}
	// "" resolves to the default bot.
	e.o.BuildContextFor(e.ctx, e.user, "", "some question here", "", nil)
	if fs.gotScope.BotID != def.ID || fs.gotScope.OwnOnly {
		t.Fatalf("default bot scope = %+v (default %q)", fs.gotScope, def.ID)
	}
}

func TestBuildContextFor_TouchesRecalledMemories(t *testing.T) {
	e := newEnv(t)
	tf := &touchFake{botFake: newBotFake(e.st)}
	e.o.st = tf
	e.o.SetMemorySearcher(&fakeMemSearch{hits: []MemoryHit{
		{ID: "m1", Text: "first memory"}, {ID: "m2", Text: "second memory"}, {ID: "m3", Text: "FIRST memory"}, // m3 is a dup
	}})
	rc := e.o.BuildContextFor(e.ctx, e.user, "", "a question about things", "", nil)
	if len(rc.Memory) != 2 {
		t.Fatalf("memory = %+v", rc.Memory)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(tf.got()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if g := tf.got(); len(g) != 2 || g[0] != "m1" || g[1] != "m2" {
		t.Fatalf("touched = %v", g)
	}
}

func TestMemoryBudget_NeverExceeded(t *testing.T) {
	if memoryBudgetBytes != memoryBudgetTokens*memoryBytesPerTok || memoryBudgetTokens != 1500 {
		t.Fatalf("budget = %d tokens / %d bytes", memoryBudgetTokens, memoryBudgetBytes)
	}
	cases := map[string][]MemoryHit{
		"many ascii": nil,
		"multibyte":  nil,
		"long first": {{Kind: "note", Text: strings.Repeat("x", 20000)}, {Kind: "note", Text: strings.Repeat("y", 20000)}},
	}
	for i := 0; i < 8; i++ {
		cases["many ascii"] = append(cases["many ascii"], MemoryHit{Kind: "fact", Text: strings.Repeat(string(rune('a'+i)), 900)})
		cases["multibyte"] = append(cases["multibyte"], MemoryHit{Kind: "fact", Text: strings.Repeat(string(rune('あ'+i)), 1200)})
	}
	for name, hits := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.o.SetMemorySearcher(&fakeMemSearch{hits: hits})
			rc := e.o.BuildContextFor(e.ctx, e.user, "", "pgbouncer postgres question", "", nil)
			if len(rc.Memory) == 0 {
				t.Fatal("no memory")
			}
			if n := memTotal(rc.Memory); n > memoryBudgetBytes {
				t.Fatalf("section is %d bytes, budget %d", n, memoryBudgetBytes)
			}
			for _, m := range rc.Memory {
				if !utf8.ValidString(m.Text) {
					t.Fatalf("cut inside a rune: %q", m.Text[len(m.Text)-4:])
				}
			}
		})
	}
}

func TestMemoryBudget_RecallChunksShareIt(t *testing.T) {
	e := newEnv(t)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{})
	for i := 0; i < 12; i++ {
		e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: string(rune('a' + i)), ThreadID: th.ID, Role: "user",
			Content: "pgbouncer postgres " + strings.Repeat(string(rune('a'+i)), 1100)})
	}
	rc := e.o.BuildContextFor(e.ctx, e.user, "", "pgbouncer postgres", "", nil)
	if len(rc.Memory) == 0 || memTotal(rc.Memory) > memoryBudgetBytes {
		t.Fatalf("recall = %d snippets, %d bytes", len(rc.Memory), memTotal(rc.Memory))
	}
}
