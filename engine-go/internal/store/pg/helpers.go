package pg

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/synus/hub/internal/contracts"
)

// Store-level errors that have no contracts sentinel.
var (
	// ErrInvalidUserID: the user id is empty or malformed (same rule as the SQLite store).
	ErrInvalidUserID = errors.New("store: invalid userID")
	// ErrConflict is contracts.ErrConflict; every unique-constraint violation wraps it.
	ErrConflict = contracts.ErrConflict
	// ErrEmailTaken is returned by CreateUser for a duplicate email (it also satisfies ErrConflict).
	ErrEmailTaken = fmt.Errorf("%w: email already registered", ErrConflict)
)

// EmbeddingDim is the vector width of memory_chunks.embedding (all-MiniLM-L6-v2).
const EmbeddingDim = 384

// rrfK is the Reciprocal Rank Fusion damping constant (same as the SQLite store).
const rrfK = 60

// hybridCandidates is the per-half candidate count fused by RRF.
const hybridCandidates = 20

const hnswEfSearch = 64

var userIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func validateUserID(userID string) error {
	if !userIDPattern.MatchString(userID) {
		return fmt.Errorf("%w: %q", ErrInvalidUserID, userID)
	}
	return nil
}

// newID returns a random 128-bit hex identifier (same shape as the SQLite store).
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("pg: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// nowSec is the current UTC time truncated to whole seconds (the SQLite store
// persisted unix seconds; keeping that precision keeps round-trips identical).
func nowSec() time.Time { return time.Now().UTC().Truncate(time.Second) }

// nullTime maps the zero time to SQL NULL.
func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}

// utcOrZero converts a nullable timestamptz to time.Time (zero when NULL).
func utcOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

// mapErr converts driver errors to the store's sentinel errors.
func mapErr(op string, err error) error {
	if err == nil {
		return nil
	}
	for _, s := range []error{contracts.ErrNotFound, contracts.ErrInvalidTransition, contracts.ErrTokenInvalid, ErrInvalidUserID} {
		if errors.Is(err, s) {
			return err
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505": // unique_violation
			if pe.ConstraintName == "users_email_key" {
				return fmt.Errorf("store: %s: %w: %w", op, ErrEmailTaken, err)
			}
			return fmt.Errorf("store: %s: %w: %w", op, ErrConflict, err)
		case "23503": // foreign_key_violation: the owning user/node/secret does not exist
			return fmt.Errorf("store: %s: %w: %w", op, contracts.ErrNotFound, err)
		}
	}
	return fmt.Errorf("store: %s: %w", op, err)
}

// vecLiteral renders a float32 slice as a pgvector text literal "[a,b,c]"
// (bound as text and cast with ::text::halfvec, so no pgvector Go dependency).
func vecLiteral(v []float32) (string, error) {
	var sb strings.Builder
	sb.Grow(len(v)*10 + 2)
	sb.WriteByte('[')
	for i, f := range v {
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return "", fmt.Errorf("store: embedding[%d] is not finite", i)
		}
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	sb.WriteByte(']')
	return sb.String(), nil
}

// versionAtLeast reports whether a dotted version ("0.8.1") is >= major.minor.
func versionAtLeast(v string, major, minor int) bool {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(strings.TrimRight(parts[1], "abcdefghijklmnopqrstuvwxyz-+"))
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > major || (ma == major && mi >= minor)
}

// hybridSpec describes one hybrid-search query.
type hybridSpec struct {
	userID string
	vec    string // pgvector literal; "" = no vector half
	text   string // raw user query; blank = no keyword half
	k      int    // result count
	cand   int    // per-half candidates
}

// buildHybrid builds the RRF hybrid query. Params are numbered densely in the
// order they are referenced, and only referenced params are returned, so the
// vector or keyword half can be dropped without leaving gaps. It returns ""
// when neither half is requested.
//
//	vec_raw: HNSW top-N for the user (MATERIALIZED + "distance + 0" re-sort makes
//	         relaxed_order iterative scans exactly ordered again)
//	fts:     websearch_to_tsquery('simple') top-N ranked by ts_rank_cd
//	fused:   score = sum 1/(rrfK + pos), pos 0-based, exactly like the SQLite store
func buildHybrid(sp hybridSpec) (string, []any) {
	hasVec := sp.vec != ""
	hasText := strings.TrimSpace(sp.text) != ""
	if !hasVec && !hasText {
		return "", nil
	}
	args := []any{sp.userID}
	add := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	candP := add(sp.cand)

	var ctes, unions []string
	if hasVec {
		vp := add(sp.vec)
		ctes = append(ctes, fmt.Sprintf(`vec_raw AS MATERIALIZED (
  SELECT id, embedding <=> %[1]s::text::halfvec AS distance
  FROM memory_chunks
  WHERE user_id = $1 AND embedding IS NOT NULL
  ORDER BY embedding <=> %[1]s::text::halfvec
  LIMIT %[2]s
)`, vp, candP), `vec AS (
  SELECT id, row_number() OVER (ORDER BY distance + 0, id) - 1 AS pos FROM vec_raw
)`)
		unions = append(unions, fmt.Sprintf(`SELECT id, 1.0 / (%d + pos) AS s FROM vec`, rrfK))
	}
	if hasText {
		tp := add(sp.text)
		ctes = append(ctes, fmt.Sprintf(`fts AS (
  SELECT id, row_number() OVER (ORDER BY rk DESC, id) - 1 AS pos FROM (
    SELECT c.id, ts_rank_cd(c.tsv, q.query) AS rk
    FROM memory_chunks c, websearch_to_tsquery('simple', %[1]s::text) AS q(query)
    WHERE c.user_id = $1 AND c.tsv @@ q.query
    ORDER BY rk DESC
    LIMIT %[2]s
  ) r
)`, tp, candP))
		unions = append(unions, fmt.Sprintf(`SELECT id, 1.0 / (%d + pos) AS s FROM fts`, rrfK))
	}
	kp := add(sp.k)
	q := "WITH " + strings.Join(ctes, ",\n") + `,
ranked AS (
  ` + strings.Join(unions, "\n  UNION ALL\n  ") + `
),
fused AS (
  SELECT id, sum(s)::float8 AS score FROM ranked GROUP BY id
)
SELECT c.id, c.thread_id, c.body, f.score
FROM fused f
JOIN memory_chunks c ON c.user_id = $1 AND c.id = f.id
ORDER BY f.score DESC, c.ord ASC
LIMIT ` + kp
	return q, args
}

// setList builds the SET clause of a patch UPDATE with dense $n placeholders.
// Column names are always compile-time constants at the call sites.
type setList struct {
	sets []string
	args []any
}

func (l *setList) add(col string, v any) {
	l.args = append(l.args, v)
	l.sets = append(l.sets, col+" = $"+strconv.Itoa(len(l.args)))
}

func (l *setList) empty() bool { return len(l.sets) == 0 }

// update renders "UPDATE table SET ... WHERE k1 = $n AND k2 = $n+1 [RETURNING r]".
func (l *setList) update(table string, keyCols []string, keyArgs []any, returning string) (string, []any) {
	args := append([]any(nil), l.args...)
	conds := make([]string, len(keyCols))
	for i, c := range keyCols {
		args = append(args, keyArgs[i])
		conds[i] = c + " = $" + strconv.Itoa(len(args))
	}
	q := "UPDATE " + table + " SET " + strings.Join(l.sets, ", ") + " WHERE " + strings.Join(conds, " AND ")
	if returning != "" {
		q += " RETURNING " + returning
	}
	return q, args
}

// prefixCols turns "a, b" into "p.a, p.b".
func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = prefix + "." + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

// maxFTSTerms bounds the keyword half of a hybrid query.
const maxFTSTerms = 32

// ftsOr turns free text into a websearch_to_tsquery expression that matches ANY
// of its words ("a or b or c"), like the SQLite store's OR-ed FTS5 query. Plain
// websearch_to_tsquery ANDs every word, so a long natural-language message (the
// hub's memory lookups) would match nothing. Punctuation and operator characters
// are dropped, so the result can never be malformed. "" when nothing is left.
func ftsOr(query string) string {
	words := strings.FieldsFunc(query, func(r rune) bool {
		return !(r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	seen := make(map[string]bool, len(words))
	terms := make([]string, 0, len(words))
	for _, w := range words {
		lw := strings.ToLower(w)
		if lw == "or" || seen[lw] {
			continue // "or" is the websearch operator
		}
		seen[lw] = true
		terms = append(terms, lw)
		if len(terms) == maxFTSTerms {
			break
		}
	}
	return strings.Join(terms, " or ")
}
