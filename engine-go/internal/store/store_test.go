package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/synus/hub/internal/contracts"
)

// needFTS5 fails when go-sqlite3 was built without the sqlite_fts5 tag. The vault
// schema requires FTS5, so every vault operation fails without it. All builds
// (Makefile, Dockerfile, scripts, CI) pass -tags sqlite_fts5, so a missing tag
// is a build-config error, not something to skip past.
func needFTS5(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE VIRTUAL TABLE t USING fts5(x)`); err != nil {
		t.Fatalf("SQLite built without FTS5 (run with -tags sqlite_fts5): %v", err)
	}
}

func newVaultStore(t *testing.T) *Store {
	t.Helper()
	needFTS5(t)
	return newTestStore(t)
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	cs, err := New(t.TempDir(), []byte("test-master-key"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s := cs.(*Store)
	t.Cleanup(func() { s.Close() })
	return s
}

func mkUser(t *testing.T, s *Store, email string) contracts.User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), email, "N", "hash-"+email)
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", email, err)
	}
	return u
}

func TestNew_Validation(t *testing.T) {
	tests := []struct {
		name string
		dir  string
		key  []byte
	}{
		{"empty dir", "", []byte("k")},
		{"nil key", t.TempDir(), nil},
		{"zero-length key", t.TempDir(), []byte{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if s, err := New(tc.dir, tc.key); err == nil {
				s.(*Store).Close()
				t.Fatal("expected error")
			}
		})
	}
}

func TestNew_CreatesLayoutAndIsReopenable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	cs, err := New(dir, []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	s := cs.(*Store)
	for _, p := range []string{"control.db", "vaults"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	ctx := context.Background()
	u := mkUser(t, s, "a@x.io")
	if err := s.SaveAgentProfile(ctx, u.ID, contracts.AgentProfile{Name: "Sy", Shape: "orb", Color: "#112233"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	cs2, err := New(dir, []byte("k"))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	s2 := cs2.(*Store)
	defer s2.Close()
	p, err := s2.GetAgentProfile(ctx, u.ID)
	if err != nil || !p.Exists || p.Name != "Sy" {
		t.Fatalf("profile after reopen = %+v, %v", p, err)
	}
}

func TestUsers(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "alice@example.com")
	if len(u.ID) != 32 {
		t.Errorf("bad id %q", u.ID)
	}
	got, hash, err := s.UserByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != u.ID || hash != "hash-alice@example.com" || got.Email != u.Email {
		t.Errorf("got %+v hash=%q", got, hash)
	}
	if got.Name != "N" {
		t.Errorf("name = %q", got.Name)
	}
	if p, err := s.GetAgentProfile(ctx, u.ID); err != nil || p.Exists {
		t.Errorf("fresh profile = %+v, %v", p, err)
	}
	if _, _, err := s.UserByEmail(ctx, "nobody@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	if _, err := s.CreateUser(ctx, "alice@example.com", "x", "other"); err == nil {
		t.Error("duplicate email should fail")
	}
	if _, _, err := s.UserByEmail(ctx, "alice@example.com"); err != nil {
		t.Errorf("original user lost: %v", err)
	}
}

func TestCrypto(t *testing.T) {
	s := newTestStore(t)
	tests := []struct {
		name string
		pt   []byte
	}{
		{"short", []byte("a")},
		{"empty", []byte{}},
		{"binary", []byte{0, 1, 2, 0xff, 0}},
		{"large", []byte(strings.Repeat("x", 1<<16))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sealed, err := s.seal(tc.pt)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.open(sealed)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(tc.pt) {
				t.Error("round trip mismatch")
			}
		})
	}
	sealed, _ := s.seal([]byte("hello"))
	t.Run("tamper", func(t *testing.T) {
		bad := append([]byte(nil), sealed...)
		bad[len(bad)-1] ^= 1
		if _, err := s.open(bad); err == nil {
			t.Error("tampered ciphertext accepted")
		}
	})
	t.Run("too short", func(t *testing.T) {
		if _, err := s.open([]byte{1, 2, 3}); err == nil {
			t.Error("expected error")
		}
		if _, err := s.open(nil); err == nil {
			t.Error("expected error for nil")
		}
	})
	t.Run("wrong key", func(t *testing.T) {
		other := newTestStore(t)
		other.masterKey = normalizeKey([]byte("different"))
		if _, err := other.open(sealed); err == nil {
			t.Error("opened with wrong key")
		}
	})
	t.Run("normalizeKey", func(t *testing.T) {
		for _, in := range [][]byte{[]byte("a"), []byte(strings.Repeat("z", 100))} {
			if len(normalizeKey(in)) != 32 {
				t.Error("key not 32 bytes")
			}
		}
		if !reflect.DeepEqual(normalizeKey([]byte("a")), normalizeKey([]byte("a"))) {
			t.Error("not deterministic")
		}
		if reflect.DeepEqual(normalizeKey([]byte("a")), normalizeKey([]byte("b"))) {
			t.Error("collision")
		}
	})
}

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := newID()
		if len(id) != 32 || seen[id] {
			t.Fatalf("bad/duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestEncodeVec(t *testing.T) {
	if got := encodeVec(nil); len(got) != 0 {
		t.Errorf("nil -> %v", got)
	}
	got := encodeVec([]float32{1, -2.5})
	want := []byte{0x00, 0x00, 0x80, 0x3f, 0x00, 0x00, 0x20, 0xc0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got % x want % x", got, want)
	}
}

func TestSplitStatements(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
	}{
		{"empty", "", 0},
		{"only comments", "-- a\n-- b\n", 0},
		{"two stmts", "CREATE TABLE a(x);\nCREATE TABLE b(y);", 2},
		{"trailing semicolon + blanks", "SELECT 1;\n\n;\n  ;", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := splitStatements(tc.in); len(got) != tc.want {
				t.Errorf("got %d (%q) want %d", len(got), got, tc.want)
			}
		})
	}
	t.Run("embedded schemas parse", func(t *testing.T) {
		if n := len(splitStatements(schemaVault)); n < 6 {
			t.Errorf("vault stmts = %d", n)
		}
		for _, st := range splitStatements(schemaVault) {
			if strings.HasPrefix(strings.TrimSpace(st), "--") {
				t.Errorf("comment leaked: %q", st)
			}
		}
	})
}

func TestVault_Isolation_Lifecycle_AndIDs(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	if _, err := s.vault(""); err == nil {
		t.Error("empty userID should fail")
	}
	if _, err := s.AppendEvent(ctx, "", contracts.SyncEvent{}); err == nil {
		t.Error("AppendEvent empty user")
	}
	if _, err := s.EventsSince(ctx, "", 0); err == nil {
		t.Error("EventsSince empty user")
	}
	if err := s.SaveMessage(ctx, "", contracts.Message{}); err == nil {
		t.Error("SaveMessage empty user")
	}
	if _, err := s.HybridSearch(ctx, "", "q", nil, 3); err == nil {
		t.Error("HybridSearch empty user")
	}

	for _, u := range []string{"alice", "bob"} {
		if _, err := s.AppendEvent(ctx, u, contracts.SyncEvent{ThreadID: "t", Kind: "message", Payload: []byte(`{"u":"` + u + `"}`)}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertChunk(ctx, u, "c1", "t", "secret of "+u, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []string{"alice", "bob"} {
		if _, err := os.Stat(filepath.Join(s.dataDir, "vaults", u+".db")); err != nil {
			t.Errorf("vault file for %s: %v", u, err)
		}
		evs, _ := s.EventsSince(ctx, u, 0)
		if len(evs) != 1 || !strings.Contains(string(evs[0].Payload), u) {
			t.Errorf("%s events = %+v", u, evs)
		}
	}
	res, _ := s.HybridSearch(ctx, "alice", "bob", nil, 5)
	if len(res) != 0 {
		t.Errorf("alice sees bob's chunk: %+v", res)
	}
	v1, _ := s.vault("alice")
	v2, _ := s.vault("alice")
	if v1 != v2 {
		t.Error("vault handle not cached")
	}
}

// Regression: userID is joined into a filesystem path, so malformed ids must be
// rejected before any file is created.
func TestVault_PathTraversalRejected(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	outside := filepath.Join(s.dataDir, "escaped.db")
	_, err := s.AppendEvent(ctx, "../escaped", contracts.SyncEvent{ThreadID: "t", Kind: "message", Payload: []byte("{}")})
	if !errors.Is(err, ErrInvalidUserID) {
		t.Errorf("AppendEvent(../escaped) err = %v, want ErrInvalidUserID", err)
	}
	if _, statErr := os.Stat(outside); statErr == nil {
		t.Errorf("userID '../escaped' created %s outside vaults dir", outside)
	}
	bad := []string{
		"", "..", "../escaped", `..\escaped`, "a/b", `a\b`, "C:evil", "a.b", "a b",
		"a\x00b", "a\n", strings.Repeat("a", 129), "ü",
	}
	for _, id := range bad {
		if _, err := s.vault(id); !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("vault(%q) err = %v, want ErrInvalidUserID", id, err)
		}
		if _, err := s.EventsSince(ctx, id, 0); !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("EventsSince(%q) err = %v", id, err)
		}
		if err := s.SaveMessage(ctx, id, contracts.Message{}); !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("SaveMessage(%q) err = %v", id, err)
		}
		if err := s.UpsertChunk(ctx, id, "c", "t", "b", nil); !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("UpsertChunk(%q) err = %v", id, err)
		}
		if _, err := s.HybridSearch(ctx, id, "q", nil, 3); !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("HybridSearch(%q) err = %v", id, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(s.dataDir, "vaults"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("rejected ids created vault files: %v", entries)
	}
	for _, id := range []string{"a", "A-z_0-9", strings.Repeat("x", 128)} {
		if _, err := s.vault(id); err != nil {
			t.Errorf("vault(%q) unexpectedly rejected: %v", id, err)
		}
	}
}

// Every exported control-plane per-user entry point validates userID too.
func TestControl_InvalidUserIDRejected(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id := "../x"
	checks := map[string]error{}
	_, checks["UserByID"] = s.UserByID(ctx, id)
	_, checks["GetAgentProfile"] = s.GetAgentProfile(ctx, id)
	checks["SaveAgentProfile"] = s.SaveAgentProfile(ctx, id, contracts.AgentProfile{})
	for name, err := range checks {
		if !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("%s err = %v, want ErrInvalidUserID", name, err)
		}
	}
}

func TestEvents_AppendAndReplay(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	const u = "u1"
	if evs, err := s.EventsSince(ctx, u, 0); err != nil || len(evs) != 0 {
		t.Fatalf("fresh vault events: %v %v", evs, err)
	}
	ts := time.Unix(1700000123, 0).UTC()
	var seqs []int64
	for i := 0; i < 5; i++ {
		seq, err := s.AppendEvent(ctx, u, contracts.SyncEvent{
			ThreadID: "th", Kind: "status", Payload: []byte(fmt.Sprintf(`{"i":%d}`, i)), CreatedAt: ts,
		})
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, seq)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] != seqs[i-1]+1 {
			t.Fatalf("seqs not contiguous: %v", seqs)
		}
	}
	tests := []struct {
		name  string
		since int64
		want  int
	}{
		{"from zero", 0, 5},
		{"negative", -10, 5},
		{"mid", seqs[1], 3},
		{"strictly greater (last)", seqs[4], 0},
		{"beyond", seqs[4] + 100, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			evs, err := s.EventsSince(ctx, u, tc.since)
			if err != nil || len(evs) != tc.want {
				t.Fatalf("len=%d err=%v want %d", len(evs), err, tc.want)
			}
			for i := 1; i < len(evs); i++ {
				if evs[i].SeqID <= evs[i-1].SeqID {
					t.Error("not ordered")
				}
			}
		})
	}
	evs, _ := s.EventsSince(ctx, u, 0)
	if evs[0].ThreadID != "th" || evs[0].Kind != "status" || string(evs[0].Payload) != `{"i":0}` || !evs[0].CreatedAt.Equal(ts) {
		t.Errorf("event fields: %+v", evs[0])
	}
	seq, _ := s.AppendEvent(ctx, u, contracts.SyncEvent{ThreadID: "t", Kind: "k", Payload: []byte("{}")})
	last, _ := s.EventsSince(ctx, u, seq-1)
	if len(last) != 1 || last[0].CreatedAt.IsZero() {
		t.Errorf("auto timestamp missing: %+v", last)
	}
}

// AUTOINCREMENT: even after deleting the tail, seq ids must not be reused,
// otherwise a client cursor could skip events.
func TestEvents_SeqNeverReused(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	a, _ := s.AppendEvent(ctx, "u", contracts.SyncEvent{ThreadID: "t", Kind: "k", Payload: []byte("1")})
	v, _ := s.vault("u")
	v.db.Exec(`DELETE FROM sync_events`)
	b, _ := s.AppendEvent(ctx, "u", contracts.SyncEvent{ThreadID: "t", Kind: "k", Payload: []byte("2")})
	if b <= a {
		t.Errorf("seq reused: %d then %d", a, b)
	}
}

func TestEvents_ConcurrentAppend(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	const n = 40
	var wg sync.WaitGroup
	seqs := make(chan int64, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			seq, err := s.AppendEvent(ctx, "u", contracts.SyncEvent{ThreadID: "t", Kind: "k", Payload: []byte(fmt.Sprint(i))})
			if err != nil {
				t.Error(err)
				return
			}
			seqs <- seq
		}(i)
	}
	wg.Wait()
	close(seqs)
	seen := map[int64]bool{}
	for q := range seqs {
		if seen[q] {
			t.Errorf("duplicate seq %d", q)
		}
		seen[q] = true
	}
	if evs, _ := s.EventsSince(ctx, "u", 0); len(evs) != n {
		t.Errorf("replayed %d want %d", len(evs), n)
	}
}

func TestVault_ConcurrentFirstOpenSameUser(t *testing.T) {
	s := newVaultStore(t)
	var wg sync.WaitGroup
	hs := make([]*vaultDB, 8)
	for i := range hs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h, err := s.vault("same")
			if err != nil {
				t.Error(err)
			}
			hs[i] = h
		}(i)
	}
	wg.Wait()
	for _, h := range hs {
		if h != hs[0] {
			t.Fatal("multiple handles opened for same user")
		}
	}
}

func TestSaveMessage(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	if err := s.SaveMessage(ctx, "u", contracts.Message{ID: "m1", ThreadID: "t1", Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMessage(ctx, "u", contracts.Message{ID: "m1", ThreadID: "t1", Role: "user", Content: "edited"}); err != nil {
		t.Fatal(err)
	}
	// An id can no longer change role (or thread/task): that would hijack the row.
	if err := s.SaveMessage(ctx, "u", contracts.Message{ID: "m1", ThreadID: "t1", Role: "assistant", Content: "x"}); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("role change err = %v", err)
	}
	if err := s.SaveMessage(ctx, "u", contracts.Message{ThreadID: "t1", Role: "user", Content: "auto id"}); err != nil {
		t.Fatal(err)
	}
	v, _ := s.vault("u")
	var n int
	v.db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&n)
	if n != 2 {
		t.Errorf("rows = %d want 2", n)
	}
	var role, content string
	v.db.QueryRow(`SELECT role, content FROM messages WHERE id='m1'`).Scan(&role, &content)
	if role != "user" || content != "edited" {
		t.Errorf("upsert: %s/%s", role, content)
	}
	var emptyIDs int
	v.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE id=''`).Scan(&emptyIDs)
	if emptyIDs != 0 {
		t.Error("auto id not generated")
	}
}

func TestBuildFTSMatch(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"!!!", ""},
		{"hello", `"hello"`},
		{"hello world", `"hello" OR "world"`},
		{`foo"bar`, `"foo" OR "bar"`},
		{"a AND b NOT c", `"a" OR "AND" OR "b" OR "NOT" OR "c"`},
		{"snake_case-dash", `"snake_case" OR "dash"`},
		{"NEAR(x y)", `"NEAR" OR "x" OR "y"`},
		{"col:val*", `"col" OR "val"`},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			if got := buildFTSMatch(tc.in); got != tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
	// Caps: duplicates (any case) once, at most maxFTSTerms terms, long terms clipped.
	if got := buildFTSMatch("Go go GO rust"); got != `"Go" OR "rust"` {
		t.Errorf("dedup: %q", got)
	}
	var many []string
	for i := 0; i < 500; i++ {
		many = append(many, fmt.Sprintf("w%d", i))
	}
	got := buildFTSMatch(strings.Join(many, " ") + " " + strings.Repeat("x", 5000))
	if n := strings.Count(got, " OR ") + 1; n != maxFTSTerms {
		t.Errorf("terms = %d, want %d", n, maxFTSTerms)
	}
	if got := buildFTSMatch(strings.Repeat("y", 5000)); len(got) != maxFTSTermBytes+2 {
		t.Errorf("long term not clipped: %d bytes", len(got))
	}
}

func TestHybridSearch_KeywordRanking(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	docs := map[string]string{
		"go":     "golang concurrency goroutines channels",
		"py":     "python asyncio coroutines",
		"gomore": "golang golang golang everywhere golang",
		"misc":   "cooking pasta with tomato",
	}
	for id, body := range docs {
		if err := s.UpsertChunk(ctx, "u", id, "th", body, nil); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name  string
		query string
		k     int
		want  []string
		none  bool
	}{
		{"single term", "golang", 10, []string{"go", "gomore"}, false},
		{"other term", "pasta", 10, []string{"misc"}, false},
		{"or semantics", "pasta python", 10, []string{"misc", "py"}, false},
		{"no match", "zzzzqqq", 10, nil, true},
		{"empty query", "", 10, nil, true},
		{"punctuation only", "?!*()", 10, nil, true},
		{"fts operators are inert", `golang" OR NEAR(`, 10, []string{"go", "gomore"}, false},
		{"k limit", "golang python pasta", 2, nil, false},
		{"k zero defaults to 10", "golang", 0, []string{"go", "gomore"}, false},
		{"k negative defaults to 10", "golang", -3, []string{"go", "gomore"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := s.HybridSearch(ctx, "u", tc.query, nil, tc.k)
			if err != nil {
				t.Fatal(err)
			}
			if tc.none {
				if len(res) != 0 {
					t.Fatalf("want none, got %+v", res)
				}
				return
			}
			if tc.k == 2 && len(res) != 2 {
				t.Fatalf("k=2 returned %d", len(res))
			}
			if tc.want != nil {
				got := map[string]bool{}
				for _, c := range res {
					got[c.ID] = true
					if c.Score <= 0 || c.ThreadID != "th" || c.Body == "" {
						t.Errorf("bad chunk %+v", c)
					}
				}
				if len(got) != len(tc.want) {
					t.Errorf("got %v want %v", got, tc.want)
				}
				for _, w := range tc.want {
					if !got[w] {
						t.Errorf("missing %s in %v", w, got)
					}
				}
			}
			for i := 1; i < len(res); i++ {
				if res[i].Score > res[i-1].Score {
					t.Errorf("not sorted by score: %+v", res)
				}
			}
		})
	}
	res, _ := s.HybridSearch(ctx, "u", "golang", nil, 5)
	if len(res) == 2 && res[0].ID != "gomore" {
		t.Errorf("BM25 order: %s first, want gomore", res[0].ID)
	}
}

func TestUpsertChunk_Idempotent(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := s.UpsertChunk(ctx, "u", "c", "t", "alpha content", nil); err != nil {
			t.Fatal(err)
		}
	}
	if res, _ := s.HybridSearch(ctx, "u", "alpha", nil, 10); len(res) != 1 {
		t.Fatalf("duplicates after re-upsert: %+v", res)
	}
	if err := s.UpsertChunk(ctx, "u", "c", "t2", "beta content", nil); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.HybridSearch(ctx, "u", "alpha", nil, 10); len(res) != 0 {
		t.Errorf("stale fts row: %+v", res)
	}
	res, _ := s.HybridSearch(ctx, "u", "beta", nil, 10)
	if len(res) != 1 || res[0].ID != "c" || res[0].ThreadID != "t2" || res[0].Body != "beta content" {
		t.Errorf("after update: %+v", res)
	}
	v, _ := s.vault("u")
	var chunks, fts int
	v.db.QueryRow(`SELECT COUNT(*) FROM chunks`).Scan(&chunks)
	v.db.QueryRow(`SELECT COUNT(*) FROM fts_chunks`).Scan(&fts)
	if chunks != 1 || fts != 1 {
		t.Errorf("chunks=%d fts=%d want 1/1", chunks, fts)
	}
}

func TestHybridSearch_VectorHalf(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	v, _ := s.vault("u")
	if !v.vec {
		t.Skip("sqlite-vec not loadable in this environment; FTS-only path covered elsewhere")
	}
	mk := func(hot int) []float32 {
		e := make([]float32, 384)
		e[hot] = 1
		return e
	}
	s.UpsertChunk(ctx, "u", "near", "t", "unrelated words one", mk(0))
	s.UpsertChunk(ctx, "u", "far", "t", "unrelated words two", mk(7))
	res, err := s.HybridSearch(ctx, "u", "", mk(0), 2)
	if err != nil || len(res) == 0 || res[0].ID != "near" {
		t.Fatalf("vector search: %+v %v", res, err)
	}
}

func TestHybridSearch_DegradesWithoutVec(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	s.UpsertChunk(ctx, "u", "a", "t", "needle in haystack", nil)
	v, _ := s.vault("u")
	v.vec = false // simulate missing extension
	if err := s.UpsertChunk(ctx, "u", "b", "t", "another needle", make([]float32, 384)); err != nil {
		t.Fatalf("upsert with emb sans vec: %v", err)
	}
	res, err := s.HybridSearch(ctx, "u", "needle", make([]float32, 384), 5)
	if err != nil || len(res) != 2 {
		t.Fatalf("degraded search: %+v %v", res, err)
	}
}

func TestHybridSearch_ContextCancelled(t *testing.T) {
	s := newVaultStore(t)
	s.UpsertChunk(context.Background(), "u", "a", "t", "needle", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.HybridSearch(ctx, "u", "needle", nil, 5); err == nil {
		t.Error("expected error on cancelled context")
	}
}

func TestClose(t *testing.T) {
	needFTS5(t)
	cs, _ := New(t.TempDir(), []byte("k"))
	s := cs.(*Store)
	s.AppendEvent(context.Background(), "u", contracts.SyncEvent{ThreadID: "t", Kind: "k", Payload: []byte("{}")})
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(s.vaults) != 0 {
		t.Error("vault cache not cleared")
	}
	if _, err := s.UserByID(context.Background(), "x"); err == nil {
		t.Error("use after close should error")
	}
}

func TestVecExtensionCandidates(t *testing.T) {
	t.Setenv("SQLITE_VEC_PATH", "")
	base := vecExtensionCandidates()
	if len(base) == 0 {
		t.Fatal("no defaults")
	}
	t.Setenv("SQLITE_VEC_PATH", "/opt/vec.so")
	c := vecExtensionCandidates()
	if c[0] != "/opt/vec.so" || len(c) != len(base)+1 {
		t.Errorf("env override not first: %v", c)
	}
}

func TestThreads_CreateListMessagesDelete(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	const u = "u1"
	th, err := s.CreateThread(ctx, u, contracts.Thread{Title: "hello", NodeID: "n1"})
	if err != nil || th.ID == "" || th.NodeID != "n1" {
		t.Fatalf("CreateThread = %+v, %v", th, err)
	}
	th2, _ := s.CreateThread(ctx, u, contracts.Thread{Title: "second", CreatedAt: time.Unix(1700000000, 0)})
	if err := s.SaveMessage(ctx, u, contracts.Message{ThreadID: th2.ID, Role: "user", Content: "hi", CreatedAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListThreads(ctx, u)
	if err != nil || len(list) != 2 || list[0].ID != th2.ID {
		t.Fatalf("ListThreads = %+v, %v (message should bump th2 to top)", list, err)
	}
	if err := s.SaveMessage(ctx, u, contracts.Message{ThreadID: th2.ID, Role: "assistant", Content: "yo", TaskID: "t9", CreatedAt: time.Now().Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, u, th2.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].TaskID != "t9" {
		t.Fatalf("ListMessages = %+v, %v", msgs, err)
	}
	if _, err := s.ListMessages(ctx, u, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing thread err = %v", err)
	}
	if _, err := s.AppendEvent(ctx, u, contracts.SyncEvent{ThreadID: th2.ID, Kind: "message", Payload: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteThread(ctx, u, th2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteThread(ctx, u, th2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
	if evs, _ := s.EventsSince(ctx, u, 0); len(evs) != 0 {
		t.Fatalf("events survived thread delete: %v", evs)
	}
	if list, _ := s.ListThreads(ctx, u); len(list) != 1 || list[0].ID != th.ID {
		t.Fatalf("after delete: %+v", list)
	}
	// Tenant isolation: another user's vault does not see the thread.
	if _, err := s.ListMessages(ctx, "u2", th.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant err = %v", err)
	}
}

func TestAgentProfile_Upsert(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "p@x.io")
	for _, name := range []string{"A", "B"} {
		if err := s.SaveAgentProfile(ctx, u.ID, contracts.AgentProfile{Name: name, Shape: "spark", Color: "#abcdef"}); err != nil {
			t.Fatal(err)
		}
	}
	p, _ := s.GetAgentProfile(ctx, u.ID)
	if p.Name != "B" || p.Shape != "spark" || !p.Exists {
		t.Fatalf("profile = %+v", p)
	}
	got, err := s.UserByID(ctx, u.ID)
	if err != nil || got.Email != "p@x.io" {
		t.Fatalf("UserByID = %+v, %v", got, err)
	}
}

func TestMessages_MarkReadRoundtrip(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	const u = "u1"
	th, _ := s.CreateThread(ctx, u, contracts.Thread{Title: "t"})
	for _, m := range []contracts.Message{
		{ID: "u-a", ThreadID: th.ID, Role: "user", Content: "a", TaskID: "t1"},
		{ID: "u-b", ThreadID: th.ID, Role: "user", Content: "b", TaskID: "t2"},
		{ID: "a-1", ThreadID: th.ID, Role: "assistant", Content: "c", TaskID: "t1"},
	} {
		if err := s.SaveMessage(ctx, u, m); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Unix(1794487300, 0)
	got, err := s.MarkMessagesRead(ctx, u, th.ID, "t1", []string{"u-a", "u-b", "a-1", "nope"}, at)
	if err != nil || len(got) != 1 || got[0] != "u-a" {
		t.Fatalf("marked = %v, %v", got, err)
	}
	if again, _ := s.MarkMessagesRead(ctx, u, th.ID, "t1", []string{"u-a"}, at.Add(time.Hour)); len(again) != 0 {
		t.Fatalf("re-marked: %v", again)
	}
	if wrong, _ := s.MarkMessagesRead(ctx, u, "other-thread", "t2", []string{"u-b"}, at); len(wrong) != 0 {
		t.Fatalf("wrong thread marked: %v", wrong)
	}
	if wrong, _ := s.MarkMessagesRead(ctx, "u2", th.ID, "t2", []string{"u-b"}, at); len(wrong) != 0 {
		t.Fatalf("other user marked: %v", wrong)
	}
	msgs, _ := s.ListMessages(ctx, u, th.ID)
	for _, m := range msgs {
		if m.ID == "u-a" {
			if m.ReadAt == nil || m.ReadAt.Unix() != at.Unix() {
				t.Fatalf("u-a read_at = %v", m.ReadAt)
			}
		} else if m.ReadAt != nil {
			t.Fatalf("%s should be unread", m.ID)
		}
	}
}
