package pg

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/synus/hub/internal/contracts"
)

func TestVecLiteral(t *testing.T) {
	got, err := vecLiteral([]float32{1, 0.5, -0.25, 1e-8})
	if err != nil {
		t.Fatal(err)
	}
	if got != "[1,0.5,-0.25,1e-08]" {
		t.Errorf("got %q", got)
	}
	if got, _ := vecLiteral(nil); got != "[]" {
		t.Errorf("empty = %q", got)
	}
	for _, bad := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		if _, err := vecLiteral([]float32{0, bad}); err == nil {
			t.Errorf("vecLiteral accepted %v", bad)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		v    string
		want bool
	}{
		{"0.8.0", true}, {"0.8.1", true}, {"0.10.0", true}, {"1.0.0", true},
		{"0.7.4", false}, {"0.5.1", false}, {"", false}, {"garbage", false}, {"0.8", true},
	}
	for _, c := range cases {
		if got := versionAtLeast(c.v, 0, 8); got != c.want {
			t.Errorf("versionAtLeast(%q) = %v, want %v", c.v, got, c.want)
		}
	}
}

func TestValidateUserID(t *testing.T) {
	for _, ok := range []string{"u", "abc-DEF_123", strings.Repeat("a", 128)} {
		if err := validateUserID(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../x", "a b", "a/b", strings.Repeat("a", 129), "a\x00"} {
		if err := validateUserID(bad); !errors.Is(err, ErrInvalidUserID) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}

func TestMapErr(t *testing.T) {
	if mapErr("x", nil) != nil {
		t.Error("nil should stay nil")
	}
	if !errors.Is(mapErr("x", pgx.ErrNoRows), contracts.ErrNotFound) {
		t.Error("ErrNoRows -> ErrNotFound")
	}
	// Sentinels pass through, even wrapped.
	w := fmt.Errorf("%w: a -> b", contracts.ErrInvalidTransition)
	if mapErr("x", w) != w {
		t.Error("sentinel should pass through unchanged")
	}
	if !errors.Is(mapErr("x", contracts.ErrTokenInvalid), contracts.ErrTokenInvalid) {
		t.Error("token sentinel lost")
	}

	email := mapErr("insert user", &pgconn.PgError{Code: "23505", ConstraintName: "users_email_key"})
	if !errors.Is(email, ErrEmailTaken) || !errors.Is(email, contracts.ErrConflict) {
		t.Errorf("email unique: %v", email)
	}
	other := mapErr("insert node", &pgconn.PgError{Code: "23505", ConstraintName: "nodes_pkey"})
	if !errors.Is(other, ErrConflict) || errors.Is(other, ErrEmailTaken) {
		t.Errorf("generic unique: %v", other)
	}
	fk := mapErr("insert node", &pgconn.PgError{Code: "23503"})
	if !errors.Is(fk, contracts.ErrNotFound) {
		t.Errorf("fk: %v", fk)
	}
	var pe *pgconn.PgError
	if !errors.As(email, &pe) {
		t.Error("original PgError should remain reachable")
	}
	plain := mapErr("op", errors.New("boom"))
	if plain == nil || !strings.Contains(plain.Error(), "boom") {
		t.Errorf("plain: %v", plain)
	}
}

func TestBuildHybridNeither(t *testing.T) {
	if q, a := buildHybrid(hybridSpec{userID: "u", text: "   ", k: 5, cand: 20}); q != "" || a != nil {
		t.Errorf("expected empty query, got %q %v", q, a)
	}
}

func TestBuildHybridBoth(t *testing.T) {
	q, args := buildHybrid(hybridSpec{userID: "u1", vec: "[1,2]", text: "hello world", k: 7, cand: 20})
	// $1 user, $2 cand, $3 vec, $4 text, $5 k
	want := []any{"u1", 20, "[1,2]", "hello world", 7}
	if len(args) != len(want) {
		t.Fatalf("args = %v", args)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Errorf("arg[%d] = %v, want %v", i, args[i], want[i])
		}
	}
	for _, frag := range []string{
		"vec_raw AS MATERIALIZED", "embedding <=> $3::text::halfvec", "LIMIT $2",
		"websearch_to_tsquery('simple', $4::text)", "1.0 / (60 + pos)", "UNION ALL",
		"LIMIT $5", "c.user_id = $1", "ORDER BY f.score DESC, c.ord ASC", "distance + 0",
	} {
		if !strings.Contains(q, frag) {
			t.Errorf("query missing %q:\n%s", frag, q)
		}
	}
	// Every WHERE touching memory_chunks must be tenant scoped.
	if strings.Count(q, "user_id = $1") != 3 {
		t.Errorf("want user_id = $1 in vec, fts and final join; got %d\n%s", strings.Count(q, "user_id = $1"), q)
	}
	assertDensePlaceholders(t, q, len(args))
}

func TestBuildHybridSingleHalf(t *testing.T) {
	q, args := buildHybrid(hybridSpec{userID: "u", vec: "[1]", k: 3, cand: 20})
	if strings.Contains(q, "websearch_to_tsquery") || strings.Contains(q, "UNION ALL") {
		t.Errorf("vector-only query contains fts:\n%s", q)
	}
	if len(args) != 4 { // user, cand, vec, k
		t.Errorf("args = %v", args)
	}
	assertDensePlaceholders(t, q, len(args))

	q, args = buildHybrid(hybridSpec{userID: "u", text: "x", k: 3, cand: 20})
	if strings.Contains(q, "halfvec") || strings.Contains(q, "UNION ALL") {
		t.Errorf("text-only query contains vector:\n%s", q)
	}
	if len(args) != 4 { // user, cand, text, k
		t.Errorf("args = %v", args)
	}
	assertDensePlaceholders(t, q, len(args))
}

// assertDensePlaceholders checks that $1..$n are all referenced and nothing beyond.
func assertDensePlaceholders(t *testing.T, q string, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		if !strings.Contains(q, fmt.Sprintf("$%d", i)) {
			t.Errorf("placeholder $%d unused in query", i)
		}
	}
	if strings.Contains(q, fmt.Sprintf("$%d", n+1)) {
		t.Errorf("query references $%d but only %d args", n+1, n)
	}
}

func TestSetList(t *testing.T) {
	var sl setList
	if !sl.empty() {
		t.Error("new list not empty")
	}
	sl.add("name", "n")
	sl.add("port", 2222)
	q, args := sl.update("nodes", []string{"id", "user_id"}, []any{"nid", "uid"}, "id, name")
	want := "UPDATE nodes SET name = $1, port = $2 WHERE id = $3 AND user_id = $4 RETURNING id, name"
	if q != want {
		t.Errorf("q = %q\nwant %q", q, want)
	}
	if len(args) != 4 || args[0] != "n" || args[1] != 2222 || args[2] != "nid" || args[3] != "uid" {
		t.Errorf("args = %v", args)
	}
	// update must not mutate the list (it can be rendered twice).
	q2, _ := sl.update("nodes", []string{"id"}, []any{"x"}, "")
	if q2 != "UPDATE nodes SET name = $1, port = $2 WHERE id = $3" {
		t.Errorf("q2 = %q", q2)
	}
	if len(sl.args) != 2 {
		t.Errorf("list mutated: %v", sl.args)
	}
}

func TestPrefixCols(t *testing.T) {
	if got := prefixCols("n", "id, user_id,\n\tname"); got != "n.id, n.user_id, n.name" {
		t.Errorf("got %q", got)
	}
}

func TestRulesRoundTrip(t *testing.T) {
	in := []contracts.Rule{{ID: "b", Action: "send email", Mode: "ask"}, {ID: "a", Action: "buy", Mode: "hand_off"}}
	b, err := encodeRules(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := decodeRules(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0] != in[0] || out[1] != in[1] {
		t.Errorf("order/contents changed: %v", out)
	}
	empty, _ := encodeRules(nil)
	if string(empty) != "[]" {
		t.Errorf("nil rules encode to %q, want []", empty)
	}
	if _, err := decodeRules([]byte("{")); err == nil {
		t.Error("bad json accepted")
	}
}

func TestNullTime(t *testing.T) {
	if nullTime(time.Time{}) != nil {
		t.Error("zero time should map to NULL")
	}
	if nullTime(nowSec()) == nil {
		t.Error("non-zero time should not be NULL")
	}
}

func TestMetaArg(t *testing.T) {
	if metaArg(nil) != nil || metaArg([]byte{}) != nil {
		t.Error("empty meta should be NULL (keep)")
	}
	if metaArg([]byte(`{"a":1}`)) != `{"a":1}` {
		t.Error("meta text lost")
	}
}
