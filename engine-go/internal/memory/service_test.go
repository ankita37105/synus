package memory

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/store"
)

// fakeEmbedder: 384-dim bag-of-words vectors; delay simulates a slow model
// (it ignores ctx on purpose, like a stuck native call).
type fakeEmbedder struct {
	delay time.Duration
	calls atomic.Int64
}

func (*fakeEmbedder) Dim() int { return 384 }

func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.calls.Add(1)
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 384)
		for _, w := range strings.Fields(strings.ToLower(t)) {
			h := fnv.New32a()
			h.Write([]byte(strings.Trim(w, ".,!?")))
			v[h.Sum32()%384] += 1
		}
		var n float64
		for _, x := range v {
			n += float64(x * x)
		}
		if n == 0 {
			v[0], n = 1, 1
		}
		for j := range v {
			v[j] = float32(float64(v[j]) / math.Sqrt(n))
		}
		out[i] = v
	}
	return out, nil
}

// fakeLLM answers extraction prompts from a table keyed by a word in the prompt.
type fakeLLM struct {
	mu      sync.Mutex
	prompts []string
	replies map[string]string
}

func (f *fakeLLM) Stream(_ context.Context, req llm.Request, _ func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	p := req.Messages[len(req.Messages)-1].Content
	f.mu.Lock()
	f.prompts = append(f.prompts, p)
	f.mu.Unlock()
	for k, v := range f.replies {
		if strings.Contains(p, k) {
			return llm.Message{Role: "assistant", Content: v}, llm.Usage{}, nil
		}
	}
	return llm.Message{Role: "assistant", Content: `{"entities":[],"relations":[]}`}, llm.Usage{}, nil
}

func (f *fakeLLM) ListModels(context.Context) ([]string, error) { return []string{"cheap"}, nil }

func (f *fakeLLM) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

type fakeKeys struct{ c *fakeLLM }

func (k fakeKeys) Default(context.Context, string) (string, bool, error) { return "k1", true, nil }
func (k fakeKeys) Client(context.Context, string, string) (llm.Client, string, error) {
	return k.c, "cheap", nil
}

func newStore(t *testing.T) (contracts.MemoryStore, string) {
	t.Helper()
	cs, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := cs.(interface{ Close() error }); ok {
		t.Cleanup(func() { c.Close() })
	}
	ms, ok := cs.(contracts.MemoryStore)
	if !ok {
		t.Fatal("sqlite store does not implement contracts.MemoryStore")
	}
	us, ok := cs.(interface {
		CreateUser(ctx context.Context, email, name, hash string) (contracts.User, error)
	})
	if !ok {
		t.Fatal("store cannot create users")
	}
	u, err := us.CreateUser(context.Background(), fmt.Sprintf("mem-%d@example.com", time.Now().UnixNano()), "N", "hash")
	if err != nil {
		t.Fatal(err)
	}
	return ms, u.ID
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestService_AddSearchExtractSupersede(t *testing.T) {
	ms, uid := newStore(t)
	fl := &fakeLLM{replies: map[string]string{
		"Postgres": "```json\n" + `{"entities":[{"name":"billing service","type":"service","summary":"Bills users","chunks":[1]},
			{"name":"Postgres","type":"tool","chunks":[1]}],
			"relations":[{"src":"billing service","rel":"uses database","dst":"Postgres","chunk":1,"exclusive":true}]}` + "\n```",
		"MySQL": `{"entities":[{"name":"MySQL","type":"tool","chunks":[1]}],
			"relations":[{"src":"billing service","rel":"uses_database","dst":"MySQL","chunk":1,"exclusive":true}]}`,
	}}
	emb := &fakeEmbedder{}
	svc := New(Config{Store: ms, Embedder: emb, Keys: fakeKeys{fl}, Logf: t.Logf})
	svc.Start()
	t.Cleanup(svc.Close)
	ctx := context.Background()

	if _, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "bogus", Text: "x"}); !IsInvalid(err) {
		t.Fatalf("bad kind: %v", err)
	}
	id, dup, err := svc.Add(ctx, contracts.Memory{UserID: uid, NodeID: "n1", Kind: "fact", Text: "The billing service uses Postgres.",
		Tags: []string{"DB", "db", " "}, AgentID: "helper\n1"})
	if err != nil || dup || id == "" {
		t.Fatalf("add: %q %v %v", id, dup, err)
	}
	got, err := ms.GetMemory(ctx, uid, id)
	if err != nil || !got.HasEmbedding || got.EmbedModel != "local-384" || len(got.Tags) != 1 || got.AgentID != "helper 1" || got.Importance != 3 {
		t.Fatalf("stored: %+v %v", got, err)
	}
	id2, dup, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: "the billing service uses postgres"})
	if err != nil || !dup || id2 != id {
		t.Fatalf("dedup: %q %v %v", id2, dup, err)
	}

	res, err := svc.Search(ctx, uid, "billing postgres", Query{K: 5}, 0)
	if err != nil || len(res.Memories) == 0 || res.Memories[0].ID != id || !res.Vector || res.Partial {
		t.Fatalf("search: %+v %v", res, err)
	}
	if res, _ := svc.Search(ctx, uid, "billing postgres", Query{K: 5, NodeID: "other"}, 0); len(res.Memories) != 0 {
		t.Fatalf("node filter: %+v", res.Memories)
	}

	var billing string
	eventually(t, "entities extracted", func() bool {
		es, _ := ms.SearchEntities(ctx, uid, "billing", 5)
		if len(es) == 0 {
			return false
		}
		billing = es[0].ID
		_, edges, _ := ms.Neighbours(ctx, uid, billing, 0, 10)
		return len(edges) == 1 && edges[0].Rel == "uses_database"
	})
	if fl.n() != 1 {
		t.Fatalf("extraction calls = %d, want 1 (the duplicate must not be extracted again)", fl.n())
	}
	if res, _ := svc.Search(ctx, uid, "billing", Query{}, 0); len(res.Entities) == 0 {
		t.Fatal("search should return the billing entity")
	}

	// A newer single-valued fact closes the old edge and supersedes the old fact.
	id3, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "fact", Text: "The billing service moved to MySQL."})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "old edge closed and old fact superseded", func() bool {
		_, edges, _ := ms.Neighbours(ctx, uid, billing, 0, 10)
		old, _ := ms.GetMemory(ctx, uid, id)
		return len(edges) == 1 && edges[0].MemoryID == id3 && old.ValidTo != 0 && old.SupersededBy == id3
	})

	// The graph view resolves an entity by name and lists the memory behind it.
	center, _, edges, err := svc.Graph(ctx, uid, "billing service", 0)
	if err != nil || center.ID != billing || len(edges) != 1 {
		t.Fatalf("graph: %+v %v %v", center, edges, err)
	}
	if mems := svc.EntityMemories(ctx, uid, center, edges, 5); len(mems) == 0 || mems[0].ID != id3 {
		t.Fatalf("entity memories: %+v", mems)
	}
	if _, _, _, err := svc.Graph(ctx, uid, "nothing-like-this", 0); err == nil {
		t.Fatal("unknown entity should be not found")
	}

	// Notes.
	if _, err := svc.AddNote(ctx, contracts.Note{UserID: uid, BoardID: "b1", Author: "main", Text: "  "}); !IsInvalid(err) {
		t.Fatalf("empty note: %v", err)
	}
	if _, err := svc.AddNote(ctx, contracts.Note{UserID: uid, BoardID: "b1", Author: "main", Text: "found the bug"}); err != nil {
		t.Fatal(err)
	}
	if ns, err := svc.Notes(ctx, uid, "b1", 0); err != nil || len(ns) != 1 || ns[0].Text != "found the bug" {
		t.Fatalf("notes: %+v %v", ns, err)
	}
}

func TestService_SearchBudgetFallsBackToFTS(t *testing.T) {
	ms, uid := newStore(t)
	emb := &fakeEmbedder{delay: 2 * time.Second}
	svc := New(Config{Store: ms, Embedder: emb, Logf: t.Logf})
	t.Cleanup(svc.Close) // workers not started: nothing embeds in the background
	ctx := context.Background()
	start := time.Now()
	id, _, err := svc.Add(ctx, contracts.Memory{UserID: uid, Kind: "decision", Text: "We deploy the hub with Coolify."})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("add waited %v on a slow embedder", d)
	}
	start = time.Now()
	res, err := svc.Search(ctx, uid, "coolify", Query{}, 0)
	if d := time.Since(start); d > SearchBudget+300*time.Millisecond {
		t.Fatalf("search took %v, over its budget", d)
	}
	if err != nil || res.Vector || len(res.Memories) != 1 || res.Memories[0].ID != id {
		t.Fatalf("FTS fallback: %+v %v", res, err)
	}
}

func TestService_ExtractionRateLimitAndNoKey(t *testing.T) {
	s := New(Config{Store: nil, ExtractPerHour: 2, Keys: fakeKeys{&fakeLLM{}}})
	if !s.allowExtract("u") || !s.allowExtract("u") || s.allowExtract("u") {
		t.Fatal("hourly allowance not enforced")
	}
	if !s.allowExtract("v") {
		t.Fatal("allowance is per user")
	}
	s.now = func() time.Time { return time.Now().Add(61 * time.Minute) }
	if !s.allowExtract("u") {
		t.Fatal("allowance should reset after an hour")
	}
	s.skipUser("w", time.Hour)
	if s.allowExtract("w") {
		t.Fatal("skipped user must not extract")
	}
}

func TestSplitChunksAndParse(t *testing.T) {
	long := strings.Repeat("Alpha beta gamma. ", 80)
	parts := splitChunks(long, chunkMaxChars)
	if len(parts) < 3 {
		t.Fatalf("chunks: %d", len(parts))
	}
	for _, p := range parts {
		if n := len([]rune(p)); n > chunkMaxChars || n == 0 {
			t.Fatalf("chunk of %d runes", n)
		}
	}
	x, err := parseExtraction("Sure! {\"entities\":[{\"name\":\"  Synus\\n hub \",\"type\":\"WEIRD\"},{\"name\":\"\"}]," +
		"\"relations\":[{\"src\":\"Synus hub\",\"rel\":\"Hosted On!\",\"dst\":\"VPS\"},{\"src\":\"a\",\"rel\":\"x\",\"dst\":\"A\"}]} done")
	if err != nil || len(x.Entities) != 1 || x.Entities[0].Name != "Synus hub" || x.Entities[0].Type != "other" ||
		len(x.Relations) != 1 || x.Relations[0].Rel != "hosted_on" {
		t.Fatalf("parse: %+v %v", x, err)
	}
	if _, err := parseExtraction("no json here"); err == nil {
		t.Fatal("want an error without JSON")
	}
}

func TestExtract_DropsToolNamesPathsAndFileNames(t *testing.T) {
	x, err := parseExtraction(`{"entities":[
		{"name":"delegate_task","type":"tool","chunks":[1]},
		{"name":"terminal","type":"tool","chunks":[1]},
		{"name":"browser_navigate","type":"tool","chunks":[1]},
		{"name":"/home/synus/.hermes/chats/abc123","type":"file","chunks":[1]},
		{"name":"C:\\Users\\me\\notes","type":"file","chunks":[1]},
		{"name":"par-1.txt","type":"file","chunks":[1]},
		{"name":"report.pdf","type":"file","chunks":[2]},
		{"name":"Postgres","type":"tool","chunks":[1]},
		{"name":"Node.js","type":"tool","chunks":[1]},
		{"name":"example.com","type":"service","chunks":[1]},
		{"name":"synus/hub","type":"repo","chunks":[1]},
		{"name":"https://github.com/a/b/c","type":"repo","chunks":[1]},
		{"name":"BLUE-HERON-77","type":"concept","chunks":[1]}],
	 "relations":[
		{"src":"BLUE-HERON-77","rel":"saved_in","dst":"par-1.txt","chunk":1},
		{"src":"Atlas","rel":"uses","dst":"write_file","chunk":1},
		{"src":"Atlas","rel":"uses_database","dst":"Postgres","chunk":1},
		{"src":"Atlas","rel":"has_report","dst":"report.pdf","chunk":2}]}`)
	if err != nil {
		t.Fatal(err)
	}
	chunks := []chunk{{memoryID: "m1", kind: contracts.MemFact, text: "a"}, {memoryID: "m2", kind: contracts.MemFile, text: "b"}}
	x = dropNoiseEntities(x, chunks)
	var names []string
	for _, e := range x.Entities {
		names = append(names, e.Name)
	}
	want := "report.pdf,Postgres,Node.js,example.com,synus/hub,https://github.com/a/b/c,BLUE-HERON-77"
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("entities = %s\nwant %s", got, want)
	}
	var rels []string
	for _, r := range x.Relations {
		rels = append(rels, r.Src+">"+r.Dst)
	}
	if got := strings.Join(rels, ","); got != "Atlas>Postgres,Atlas>report.pdf" {
		t.Fatalf("relations = %s", got)
	}
	// One chunk, no chunk numbers: the single memory's kind decides.
	one := dropNoiseEntities(extraction{Entities: []extEntity{{Name: "par-1.txt"}}}, []chunk{{memoryID: "f", kind: contracts.MemFile}})
	if len(one.Entities) != 1 {
		t.Fatalf("file name in a file memory dropped: %+v", one)
	}
}
