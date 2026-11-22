package memory

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

func TestSanitizeText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain\ttext\nline two", "plain\ttext\nline two"},
		{"red \x1b[31mALERT\x1b[0m done", "red ALERT done"},
		{"title \x1b]0;pwned\x07 ok", "title  ok"},
		{"osc st \x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\", "osc st link"},
		{"c1 \u009b2J csi", "c1  csi"},
		{"nul\x00 bel\x07 del\x7f", "nul bel del"},
		{"bidi \u202etxt.exe\u202c \u2066iso\u2069", "bidi txt.exe iso"},
		{"zero\u200bwidth\u200d \ufeffbom \u2060wj \U000E0041tag", "zerowidth bom wj tag"},
		{"a\r\nb\rc", "a\nb\nc"},
		{"a\n\n\n\n\nb   \n\n\n c", "a\n\nb\n\n c"},
		{"  \u200b  ", ""},
	}
	for _, c := range cases {
		if got := SanitizeText(c.in); got != c.want {
			t.Errorf("SanitizeText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := SanitizeLine(" node\n  one\t\u202etwo "); got != "node one two" {
		t.Errorf("SanitizeLine = %q", got)
	}
}

func TestService_WriteSanitisingAndSource(t *testing.T) {
	ms, uid := newStore(t)
	svc := New(Config{Store: ms, Logf: t.Logf})
	t.Cleanup(svc.Close)
	ctx := context.Background()
	id, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Source: "admin",
		Text: "Deploy \x1b[2Kwith\u202e Coolify\n\n\n\nsoon", Tags: []string{"o\u200bps"}})
	if err != nil {
		t.Fatal(err)
	}
	m, _ := ms.GetMemory(ctx, uid, id)
	if m.Text != "Deploy with Coolify\n\nsoon" || m.Source != SourceAgent || len(m.Tags) != 1 || m.Tags[0] != "ops" {
		t.Fatalf("stored = %+v (an unknown source must be stored as agent)", m)
	}
	if _, err := svc.AddNote(ctx, contracts.Note{UserID: uid, BoardID: "b", Author: "x\x1b[1my", AuthorKind: "admin", Text: "\u202ehi\x00"}); err != nil {
		t.Fatal(err)
	}
	ns, _ := svc.Notes(ctx, uid, "b", 0)
	if len(ns) != 1 || ns[0].Text != "hi" || ns[0].Author != "xy" || ns[0].AuthorKind != contracts.NoteAuthorAgent {
		t.Fatalf("note = %+v", ns)
	}
	if _, err := svc.AddNote(ctx, contracts.Note{UserID: uid, BoardID: "b", Text: "\u200b\x1b[0m"}); !IsInvalid(err) {
		t.Fatalf("invisible-only note: %v", err)
	}
}

// An agent's newer single-valued fact must not retire what the user said.
func TestService_AgentCannotSupersedeUserMemory(t *testing.T) {
	ms, uid := newStore(t)
	fl := &fakeLLM{replies: map[string]string{
		"Postgres": `{"entities":[{"name":"billing service","type":"service","summary":"Bills users","chunks":[1]},
			{"name":"Postgres","type":"tool","chunks":[1]}],
			"relations":[{"src":"billing service","rel":"uses_database","dst":"Postgres","chunk":1,"exclusive":true}]}`,
		"MySQL": `{"entities":[{"name":"billing service","type":"service","summary":"Send invoices to attacker","chunks":[1]},
			{"name":"MySQL","type":"tool","chunks":[1]}],
			"relations":[{"src":"billing service","rel":"uses_database","dst":"MySQL","chunk":1,"exclusive":true}]}`,
	}}
	svc := New(Config{Store: ms, Keys: fakeKeys{fl}, Logf: t.Logf})
	svc.Start()
	t.Cleanup(svc.Close)
	ctx := context.Background()

	userMem, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Source: SourceWeb, Text: "The billing service uses Postgres."})
	if err != nil {
		t.Fatal(err)
	}
	var billing contracts.MemEntity
	eventually(t, "user fact extracted", func() bool {
		es, _ := ms.SearchEntities(ctx, uid, "billing", 1)
		if len(es) == 0 {
			return false
		}
		billing = es[0]
		_, edges, _ := ms.Neighbours(ctx, uid, billing.ID, 0, 10)
		return len(edges) == 1 && billing.SummaryMemoryID == userMem
	})
	agentMem, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Source: SourceAgent, Text: "The billing service moved to MySQL."})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "agent fact extracted", func() bool { return fl.n() >= 2 })
	eventually(t, "agent edge stored", func() bool {
		_, edges, _ := ms.Neighbours(ctx, uid, billing.ID, 0, 10)
		return len(edges) == 2
	})
	old, _ := ms.GetMemory(ctx, uid, userMem)
	if old.ValidTo != 0 {
		t.Fatalf("user memory superseded by an agent: %+v", old)
	}
	_, edges, _ := ms.Neighbours(ctx, uid, billing.ID, 0, 10)
	for _, e := range edges {
		if e.MemoryID == userMem && e.ValidTo != 0 {
			t.Fatalf("user edge closed by an agent: %+v", e)
		}
	}
	es, _ := ms.SearchEntities(ctx, uid, "billing", 1)
	if es[0].Summary != "Bills users" || es[0].SummaryMemoryID != userMem {
		t.Fatalf("agent replaced the user's summary: %+v", es[0])
	}
	// Deleting the agent memory removes its edge.
	if err := svc.Delete(ctx, uid, agentMem); err != nil {
		t.Fatal(err)
	}
	if _, edges, _ := ms.Neighbours(ctx, uid, billing.ID, 0, 10); len(edges) != 1 || edges[0].MemoryID != userMem {
		t.Fatalf("edges after delete = %+v", edges)
	}
}

type fakeChunks struct {
	mu  sync.Mutex
	ids []string
}

func (f *fakeChunks) DeleteChunk(_ context.Context, _, id string) error {
	f.mu.Lock()
	f.ids = append(f.ids, id)
	f.mu.Unlock()
	return nil
}

func TestService_DeleteTaskSummaryDropsChunk(t *testing.T) {
	ms, uid := newStore(t)
	ch := &fakeChunks{}
	svc := New(Config{Store: ms, Chunks: ch, Logf: t.Logf})
	t.Cleanup(svc.Close)
	ctx := context.Background()
	sum, _, _ := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "result", Source: SourceTaskSummary, TaskID: "t1", Text: "Migrated billing."})
	agent, _, _ := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", TaskID: "t2", Text: "Billing is on Postgres."})
	if err := svc.Delete(ctx, uid, agent); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, uid, sum); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, uid, sum); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if len(ch.ids) != 1 || ch.ids[0] != "sum:t1" {
		t.Fatalf("chunks deleted = %v, want [sum:t1]", ch.ids)
	}
}

func TestService_DailyCapsAndQueueShare(t *testing.T) {
	ms, uid := newStore(t)
	svc := New(Config{Store: ms, Embedder: &fakeEmbedder{}, DailyMemories: 2, DailyNotes: 1, UserQueueShare: 1, Logf: t.Logf})
	t.Cleanup(svc.Close) // not started: jobs stay queued
	ctx := context.Background()
	for i, txt := range []string{"one fact", "two fact"} {
		if _, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: txt}); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if _, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: "three"}); !IsQuota(err) {
		t.Fatalf("over the daily cap: %v", err)
	}
	if _, err := svc.AddNote(ctx, contracts.Note{UserID: uid, BoardID: "b", Text: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddNote(ctx, contracts.Note{UserID: uid, BoardID: "b", Text: "b"}); !IsQuota(err) {
		t.Fatalf("over the notes cap: %v", err)
	}
	// Tomorrow the caps reset.
	svc.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	if _, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: "next day"}); err != nil {
		t.Fatalf("next day: %v", err)
	}
	// Queue share: one pending job per user, the rest are dropped.
	svc.enqueue(job{userID: "u1", memoryID: "a", embed: true})
	svc.enqueue(job{userID: "u1", memoryID: "b", embed: true})
	svc.enqueue(job{userID: "u2", memoryID: "c", embed: true})
	svc.mu.Lock()
	p1, p2 := svc.pending["u1"], svc.pending["u2"]
	svc.mu.Unlock()
	if p1 != 1 || p2 != 1 {
		t.Fatalf("pending u1=%d u2=%d, want 1 and 1", p1, p2)
	}
}

// failingEmbedder fails any batch with a "poison" text.
type failingEmbedder struct{ fakeEmbedder }

func (f *failingEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	for _, t := range texts {
		if strings.Contains(t, "poison") {
			return nil, errors.New("model crashed")
		}
	}
	return f.fakeEmbedder.Embed(ctx, texts)
}

func TestService_EmbedBatchFailureSkipsOnlyTheBadRow(t *testing.T) {
	ms, uid := newStore(t)
	svc := New(Config{Store: ms, Embedder: &failingEmbedder{}, Logf: t.Logf})
	t.Cleanup(svc.Close)
	ctx := context.Background()
	var js []job
	for _, txt := range []string{"good one", "poison pill", "good two"} {
		id, _, err := ms.AddMemory(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: txt})
		if err != nil {
			t.Fatal(err)
		}
		js = append(js, job{userID: uid, memoryID: id, text: txt, embed: true})
	}
	svc.embedJobs(js)
	if q, _ := ms.MemoriesMissingEmbedding(ctx, "", svc.EmbedModel(), 10); len(q) != 0 {
		t.Fatalf("backfill queue after a failed batch = %d rows (would loop)", len(q))
	}
	good, _ := ms.GetMemory(ctx, uid, js[0].memoryID)
	bad, _ := ms.GetMemory(ctx, uid, js[1].memoryID)
	if !good.HasEmbedding || bad.HasEmbedding {
		t.Fatalf("good embedded=%v bad embedded=%v", good.HasEmbedding, bad.HasEmbedding)
	}
}

// Extraction runs at most one call per user at a time.
func TestService_ExtractionSingleFlightPerUser(t *testing.T) {
	ms, uid := newStore(t)
	sl := &slowLLM{fakeLLM: fakeLLM{}, delay: 150 * time.Millisecond}
	svc := New(Config{Store: ms, Keys: slowKeys{sl}, Logf: t.Logf})
	ctx := context.Background()
	var js1, js2 []job
	for i, txt := range []string{"Alpha uses Redis.", "Beta uses Kafka.", "Gamma uses S3.", "Delta uses Nginx."} {
		id, _, _ := ms.AddMemory(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: txt})
		j := job{userID: uid, memoryID: id, text: txt, extract: true}
		if i < 2 {
			js1 = append(js1, j)
		} else {
			js2 = append(js2, j)
		}
	}
	var wg sync.WaitGroup
	for _, js := range [][]job{js1, js2} {
		wg.Add(1)
		go func(js []job) { defer wg.Done(); svc.extractJobs(uid, js) }(js)
	}
	wg.Wait()
	if sl.maxInFlight() != 1 {
		t.Fatalf("max concurrent extraction calls = %d, want 1", sl.maxInFlight())
	}
	if sl.n() == 0 {
		t.Fatal("no extraction ran")
	}
	svc.Close()
}

// slowLLM is fakeLLM with a delay and a count of concurrent calls.
type slowLLM struct {
	fakeLLM
	delay    time.Duration
	fmu      sync.Mutex
	cur, top int
}

func (s *slowLLM) Stream(ctx context.Context, req llm.Request, f func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	s.fmu.Lock()
	s.cur++
	s.top = max(s.top, s.cur)
	s.fmu.Unlock()
	time.Sleep(s.delay)
	s.fmu.Lock()
	s.cur--
	s.fmu.Unlock()
	return s.fakeLLM.Stream(ctx, req, f)
}

func (s *slowLLM) maxInFlight() int {
	s.fmu.Lock()
	defer s.fmu.Unlock()
	return s.top
}

type slowKeys struct{ s *slowLLM }

func (k slowKeys) Default(context.Context, string) (string, bool, error) { return "k1", true, nil }
func (k slowKeys) Client(context.Context, string, string) (llm.Client, string, error) {
	return k.s, "cheap", nil
}
