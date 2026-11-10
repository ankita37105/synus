package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/nexus/engine/internal/contracts"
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
	u, err := s.CreateUser(context.Background(), email, "hash-"+email)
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
	if err := s.AddCredit(ctx, u.ID, 500); err != nil {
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
	bal, err := s2.CreditBalance(ctx, u.ID)
	if err != nil || bal != 500 {
		t.Fatalf("balance after reopen = %d, %v; want 500", bal, err)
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
	if bal, _ := s.CreditBalance(ctx, u.ID); bal != 0 {
		t.Errorf("new user balance = %d", bal)
	}
	if _, _, err := s.UserByEmail(ctx, "nobody@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	if _, err := s.CreateUser(ctx, "alice@example.com", "other"); err == nil {
		t.Error("duplicate email should fail")
	}
	if _, _, err := s.UserByEmail(ctx, "alice@example.com"); err != nil {
		t.Errorf("original user lost: %v", err)
	}
}

func TestCredits_Table(t *testing.T) {
	type op struct {
		kind string // add | debit
		amt  int64
		err  error // nil = ok; sentinel = errors.Is; errAny = any error
	}
	errAny := errors.New("any")
	tests := []struct {
		name string
		ops  []op
		want int64
	}{
		{"add then debit", []op{{"add", 1000, nil}, {"debit", 400, nil}}, 600},
		{"debit exact balance", []op{{"add", 50, nil}, {"debit", 50, nil}}, 0},
		{"insufficient", []op{{"add", 50, nil}, {"debit", 51, ErrInsufficientCredit}}, 50},
		{"debit with no balance", []op{{"debit", 1, ErrInsufficientCredit}}, 0},
		{"zero debit rejected", []op{{"add", 10, nil}, {"debit", 0, errAny}}, 10},
		{"negative debit rejected", []op{{"add", 10, nil}, {"debit", -5, errAny}}, 10},
		{"zero add rejected", []op{{"add", 0, errAny}}, 0},
		{"negative add rejected", []op{{"add", -5, errAny}}, 0},
		{"multiple adds accumulate", []op{{"add", 1, nil}, {"add", 2, nil}, {"add", 3, nil}}, 6},
		{"large amounts", []op{{"add", MaxCreditPerCall, nil}, {"debit", MaxCreditPerCall / 2, nil}}, MaxCreditPerCall / 2},
		{"add at cap accepted", []op{{"add", MaxCreditPerCall, nil}}, MaxCreditPerCall},
		{"add above cap rejected", []op{{"add", MaxCreditPerCall + 1, errAny}}, 0},
		{"add huge rejected", []op{{"add", 1 << 60, errAny}}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			u := mkUser(t, s, "c@x.io")
			for i, o := range tc.ops {
				var err error
				if o.kind == "add" {
					err = s.AddCredit(ctx, u.ID, o.amt)
				} else {
					err = s.Debit(ctx, u.ID, o.amt)
				}
				switch {
				case o.err == nil && err != nil:
					t.Fatalf("op %d: unexpected %v", i, err)
				case o.err == errAny && err == nil:
					t.Fatalf("op %d: expected error", i)
				case o.err != nil && o.err != errAny && !errors.Is(err, o.err):
					t.Fatalf("op %d: got %v want %v", i, err, o.err)
				}
			}
			bal, err := s.CreditBalance(ctx, u.ID)
			if err != nil || bal != tc.want {
				t.Fatalf("balance = %d, %v; want %d", bal, err, tc.want)
			}
		})
	}
}

func TestCredits_UnknownUser(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if bal, err := s.CreditBalance(ctx, "ghost"); err != nil || bal != 0 {
		t.Errorf("ghost balance = %d, %v", bal, err)
	}
	// credits.user_id REFERENCES users(id) with foreign_keys=ON.
	if err := s.AddCredit(ctx, "ghost", 10); err == nil {
		t.Error("AddCredit for nonexistent user succeeded; FK not enforced")
	}
}

func TestDebit_ConcurrentNeverOverdraws(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "race@x.io")
	if err := s.AddCredit(ctx, u.ID, 1000); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, insuf := 0, 0
	// 150 debits of 10 against 1000 -> exactly 100 succeed.
	for i := 0; i < 150; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.Debit(ctx, u.ID, 10)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrInsufficientCredit):
				insuf++
			default:
				t.Errorf("unexpected err: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 100 || insuf != 50 {
		t.Errorf("ok=%d insufficient=%d; want 100/50", ok, insuf)
	}
	if bal, _ := s.CreditBalance(ctx, u.ID); bal != 0 {
		t.Errorf("final balance %d, want 0", bal)
	}
}

func TestUsage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "u@x.io")
	at := time.Unix(1700000000, 0).UTC()
	tests := []struct {
		name    string
		in      contracts.Usage
		wantErr bool
	}{
		{"full", contracts.Usage{ID: "u1", UserID: u.ID, Model: "m", InTok: 1, OutTok: 2, CostMicroUSD: 3, At: at}, false},
		{"auto id and time", contracts.Usage{UserID: u.ID, Model: "m"}, false},
		{"duplicate id", contracts.Usage{ID: "u1", UserID: u.ID, Model: "m"}, true},
		{"unknown user (FK)", contracts.Usage{UserID: "ghost", Model: "m"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := s.RecordUsage(ctx, tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
	var n int
	if err := s.control.QueryRow(`SELECT COUNT(*) FROM usage`).Scan(&n); err != nil || n != 2 {
		t.Errorf("usage rows = %d, %v; want 2", n, err)
	}
	var in, out int
	var cost, ts int64
	if err := s.control.QueryRow(`SELECT in_tok,out_tok,cost_microusd,at FROM usage WHERE id='u1'`).Scan(&in, &out, &cost, &ts); err != nil {
		t.Fatal(err)
	}
	if in != 1 || out != 2 || cost != 3 || ts != at.Unix() {
		t.Errorf("row = %d %d %d %d", in, out, cost, ts)
	}
	var autoAt int64
	s.control.QueryRow(`SELECT at FROM usage WHERE id != 'u1'`).Scan(&autoAt)
	if d := time.Now().Unix() - autoAt; d < 0 || d > 5 {
		t.Errorf("auto timestamp off by %ds", d)
	}
}

func TestKeys_RoundTripAndEncryptionAtRest(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "k@x.io")
	secret := []byte("sk-super-secret-value")
	if err := s.SaveKey(ctx, contracts.APIKey{ID: "k1", UserID: u.ID, Kind: "byok", Provider: "openai", EncSecret: secret}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := s.control.QueryRow(`SELECT enc_secret FROM api_keys WHERE id='k1'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), string(secret)) {
		t.Error("secret stored in plaintext")
	}
	if len(raw) <= len(secret) {
		t.Errorf("sealed len %d should exceed plaintext %d (nonce+tag)", len(raw), len(secret))
	}
	got, err := s.ResolveKey(ctx, u.ID, "openai")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.EncSecret) != string(secret) || got.ID != "k1" || got.Kind != "byok" {
		t.Errorf("resolved %+v", got)
	}
	list, err := s.ListKeys(ctx, u.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if list[0].EncSecret != nil {
		t.Error("ListKeys leaked secret")
	}
	if _, err := s.ResolveKey(ctx, u.ID, "anthropic"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestSaveKey_SameSecretDifferentCiphertext(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "n@x.io")
	for _, id := range []string{"a", "b"} {
		if err := s.SaveKey(ctx, contracts.APIKey{ID: id, UserID: u.ID, Kind: "byok", Provider: "p", EncSecret: []byte("same")}); err != nil {
			t.Fatal(err)
		}
	}
	var a, b []byte
	s.control.QueryRow(`SELECT enc_secret FROM api_keys WHERE id='a'`).Scan(&a)
	s.control.QueryRow(`SELECT enc_secret FROM api_keys WHERE id='b'`).Scan(&b)
	if string(a) == string(b) {
		t.Error("nonce reuse: identical ciphertext for identical plaintext")
	}
}

func TestSaveKey_UpsertAndAutoID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "up@x.io")
	if err := s.SaveKey(ctx, contracts.APIKey{ID: "k", UserID: u.ID, Kind: "byok", Provider: "openai", EncSecret: []byte("v1")}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveKey(ctx, contracts.APIKey{ID: "k", UserID: u.ID, Kind: "nexus", Provider: "openai", EncSecret: []byte("v2")}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ResolveKey(ctx, u.ID, "openai")
	if err != nil || string(got.EncSecret) != "v2" || got.Kind != "nexus" {
		t.Fatalf("after upsert: %+v %v", got, err)
	}
	if l, _ := s.ListKeys(ctx, u.ID); len(l) != 1 {
		t.Errorf("upsert duplicated row: %d", len(l))
	}
	if err := s.SaveKey(ctx, contracts.APIKey{UserID: u.ID, Kind: "byok", Provider: "x", EncSecret: []byte("z")}); err != nil {
		t.Fatal(err)
	}
	g, err := s.ResolveKey(ctx, u.ID, "x")
	if err != nil || g.ID == "" {
		t.Errorf("auto id: %+v %v", g, err)
	}
	if err := s.SaveKey(ctx, contracts.APIKey{ID: "orphan", UserID: "ghost", Kind: "byok", Provider: "x", EncSecret: []byte("z")}); err == nil {
		t.Error("key for unknown user should violate FK")
	}
}

// Regression: SaveKey's upsert must not let user B overwrite user A's key row
// (kind/provider/secret) by supplying A's key id.
func TestSaveKey_CannotHijackOtherTenantsKey(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mkUser(t, s, "a@x.io")
	b := mkUser(t, s, "b@x.io")
	if err := s.SaveKey(ctx, contracts.APIKey{ID: "shared-id", UserID: a.ID, Kind: "byok", Provider: "openai", EncSecret: []byte("A-secret")}); err != nil {
		t.Fatal(err)
	}
	err := s.SaveKey(ctx, contracts.APIKey{ID: "shared-id", UserID: b.ID, Kind: "nexus", Provider: "openai", EncSecret: []byte("B-evil")})
	if !errors.Is(err, ErrKeyOwnership) {
		t.Errorf("foreign-id SaveKey err = %v, want ErrKeyOwnership", err)
	}
	got, err := s.ResolveKey(ctx, a.ID, "openai")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.EncSecret) != "A-secret" || got.Kind != "byok" || got.UserID != a.ID {
		t.Errorf("tenant A's key was modified by tenant B: %+v secret=%q", got, got.EncSecret)
	}
	if _, err := s.ResolveKey(ctx, b.ID, "openai"); !errors.Is(err, ErrNotFound) {
		t.Errorf("tenant B resolved a key it does not own: %v", err)
	}
	// The owner can still update its own row.
	if err := s.SaveKey(ctx, contracts.APIKey{ID: "shared-id", UserID: a.ID, Kind: "byok", Provider: "openai", EncSecret: []byte("A-rotated")}); err != nil {
		t.Fatalf("owner update: %v", err)
	}
	if got, _ := s.ResolveKey(ctx, a.ID, "openai"); string(got.EncSecret) != "A-rotated" {
		t.Errorf("owner update not applied: %q", got.EncSecret)
	}
}

func TestKeys_TenantIsolationAndDelete(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")
	s.SaveKey(ctx, contracts.APIKey{ID: "ka", UserID: a.ID, Kind: "byok", Provider: "openai", EncSecret: []byte("A")})
	s.SaveKey(ctx, contracts.APIKey{ID: "kb", UserID: b.ID, Kind: "byok", Provider: "openai", EncSecret: []byte("B")})

	if g, _ := s.ResolveKey(ctx, a.ID, "openai"); string(g.EncSecret) != "A" {
		t.Errorf("A got %q", g.EncSecret)
	}
	if g, _ := s.ResolveKey(ctx, b.ID, "openai"); string(g.EncSecret) != "B" {
		t.Errorf("B got %q", g.EncSecret)
	}
	if err := s.DeleteKey(ctx, b.ID, "ka"); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-tenant delete: %v", err)
	}
	if l, _ := s.ListKeys(ctx, a.ID); len(l) != 1 {
		t.Error("A's key was deleted by B")
	}
	if err := s.DeleteKey(ctx, a.ID, "ka"); err != nil {
		t.Errorf("own delete: %v", err)
	}
	if err := s.DeleteKey(ctx, a.ID, "ka"); !errors.Is(err, ErrNotFound) {
		t.Errorf("double delete: %v", err)
	}
	if _, err := s.ResolveKey(ctx, a.ID, "openai"); !errors.Is(err, ErrNotFound) {
		t.Errorf("resolve after delete: %v", err)
	}
}

func TestResolveKey_MostRecentWins(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "r@x.io")
	for i, sec := range []string{"old", "mid", "new"} {
		id := fmt.Sprintf("k%d", i)
		if err := s.SaveKey(ctx, contracts.APIKey{ID: id, UserID: u.ID, Kind: "byok", Provider: "openai", EncSecret: []byte(sec)}); err != nil {
			t.Fatal(err)
		}
		// created_at has 1s resolution; pin distinct timestamps.
		s.control.Exec(`UPDATE api_keys SET created_at=? WHERE id=?`, 1000+i, id)
	}
	g, err := s.ResolveKey(ctx, u.ID, "openai")
	if err != nil || string(g.EncSecret) != "new" {
		t.Fatalf("got %q %v", g.EncSecret, err)
	}
	l, _ := s.ListKeys(ctx, u.ID)
	if len(l) != 3 || l[0].ID != "k2" || l[2].ID != "k0" {
		t.Errorf("list order = %v", l)
	}
}

// Keys saved within the same second tie on created_at; the rowid DESC
// tiebreaker makes the later insert win deterministically.
func TestResolveKey_SameSecondTieIsDeterministic(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "tie@x.io")
	for _, k := range []struct{ id, sec string }{{"k-z", "first"}, {"k-a", "second"}, {"k-m", "third"}} {
		if err := s.SaveKey(ctx, contracts.APIKey{ID: k.id, UserID: u.ID, Kind: "byok", Provider: "p", EncSecret: []byte(k.sec)}); err != nil {
			t.Fatal(err)
		}
	}
	s.control.Exec(`UPDATE api_keys SET created_at=5`)
	for i := 0; i < 5; i++ {
		g, err := s.ResolveKey(ctx, u.ID, "p")
		if err != nil {
			t.Fatal(err)
		}
		if string(g.EncSecret) != "third" {
			t.Fatalf("tie resolved to %q, want most recently inserted %q", g.EncSecret, "third")
		}
	}
	l, err := s.ListKeys(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, k := range l {
		ids = append(ids, k.ID)
	}
	if want := []string{"k-m", "k-a", "k-z"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("ListKeys tie order = %v, want %v", ids, want)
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

func TestKeys_WrongMasterKeyFailsResolve(t *testing.T) {
	dir := t.TempDir()
	cs, _ := New(dir, []byte("key-one"))
	s := cs.(*Store)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "w@x.io", "h")
	s.SaveKey(ctx, contracts.APIKey{ID: "k", UserID: u.ID, Kind: "byok", Provider: "p", EncSecret: []byte("sec")})
	s.Close()
	cs2, _ := New(dir, []byte("key-two"))
	s2 := cs2.(*Store)
	defer s2.Close()
	if _, err := s2.ResolveKey(ctx, u.ID, "p"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("want decrypt error, got %v", err)
	}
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
	_, checks["CreditBalance"] = s.CreditBalance(ctx, id)
	checks["Debit"] = s.Debit(ctx, id, 1)
	checks["AddCredit"] = s.AddCredit(ctx, id, 1)
	_, checks["ListKeys"] = s.ListKeys(ctx, id)
	checks["DeleteKey"] = s.DeleteKey(ctx, id, "k")
	checks["SaveKey"] = s.SaveKey(ctx, contracts.APIKey{UserID: id, Kind: "byok", Provider: "p", EncSecret: []byte("s")})
	_, checks["ResolveKey"] = s.ResolveKey(ctx, id, "p")
	checks["RecordUsage"] = s.RecordUsage(ctx, contracts.Usage{UserID: id, Model: "m"})
	for name, err := range checks {
		if !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("%s err = %v, want ErrInvalidUserID", name, err)
		}
	}
}

// AddCredit must never let a balance overflow int64 (SQLite would silently
// promote the sum to REAL).
func TestAddCredit_OverflowRejected(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "ovf@x.io")
	near := int64(math.MaxInt64) - MaxCreditPerCall/2
	if _, err := s.control.Exec(`UPDATE credits SET balance_microusd=? WHERE user_id=?`, near, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCredit(ctx, u.ID, MaxCreditPerCall); !errors.Is(err, ErrCreditOverflow) {
		t.Errorf("overflowing AddCredit err = %v, want ErrCreditOverflow", err)
	}
	if bal, err := s.CreditBalance(ctx, u.ID); err != nil || bal != near {
		t.Errorf("balance after rejected overflow = %d, %v; want %d", bal, err, near)
	}
	// Reaching exactly MaxInt64 is allowed; one more micro-USD is not.
	if err := s.AddCredit(ctx, u.ID, MaxCreditPerCall/2); err != nil {
		t.Fatalf("AddCredit to exactly MaxInt64: %v", err)
	}
	if bal, _ := s.CreditBalance(ctx, u.ID); bal != math.MaxInt64 {
		t.Errorf("balance = %d, want MaxInt64", bal)
	}
	if err := s.AddCredit(ctx, u.ID, 1); !errors.Is(err, ErrCreditOverflow) {
		t.Errorf("AddCredit past MaxInt64 err = %v", err)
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
	if err := s.SaveMessage(ctx, "u", contracts.Message{ID: "m1", ThreadID: "t1", Role: "assistant", Content: "edited"}); err != nil {
		t.Fatal(err)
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
	if role != "assistant" || content != "edited" {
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
	if _, err := s.CreditBalance(context.Background(), "x"); err == nil {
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
