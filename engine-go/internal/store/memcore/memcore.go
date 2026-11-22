// Package memcore holds the backend-neutral parts of the shared memory store
// (docs/autonomy-contract.md 7.1) used by both the SQLite store and the
// Postgres store: text normalisation + dedup hash, FTS query tokens, float32
// embedding codecs, cosine, and the Reciprocal Rank Fusion scorer.
package memcore

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

// RRFK is the Reciprocal Rank Fusion damping constant.
const RRFK = 60.0

// CandidateCap bounds each prefilter list (FTS top N, recent N, vector top N).
const CandidateCap = 200

// DedupCosine is the cosine at/above which two memories count as the same.
const DedupCosine = 0.95

// Normalise lowercases, collapses whitespace and drops trailing punctuation,
// so "Deploy uses Coolify." and "deploy  uses coolify" are the same memory.
func Normalise(s string) string {
	s = strings.ToLower(strings.Join(strings.Fields(s), " "))
	return strings.TrimRightFunc(s, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSpace(r) })
}

// Hash is the dedup key of a memory text.
func Hash(s string) string {
	h := sha256.Sum256([]byte(Normalise(s)))
	return hex.EncodeToString(h[:])
}

// NameKey normalises an entity name for the (user, type, name) unique key.
func NameKey(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Tokens splits a free-text query into at most 32 distinct lowercase
// letter/digit tokens (used to match entity names for graph expansion).
func Tokens(q string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if seen[f] || len(f) > 64 {
			continue
		}
		seen[f] = true
		out = append(out, f)
		if len(out) == 32 {
			break
		}
	}
	return out
}

// DecodeF32 unpacks a little-endian float32 BLOB (the sqlite-vec / store
// encodeVec format); nil when malformed.
func DecodeF32(b []byte) []float32 {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

// Cosine similarity; 0 when lengths differ or a vector is zero.
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// Dim is the embedding dimension shared with the chunk store (vec_chunks
// float[384], pg halfvec(384)): internal/embed (all-MiniLM-L6-v2 or its
// hashing fallback). There is one embedding format in the hub.
const Dim = 384

// ValidVector rejects vectors that are not Dim long or hold NaN/Inf.
func ValidVector(v []float32) bool {
	if len(v) != Dim {
		return false
	}
	for _, f := range v {
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return false
		}
	}
	return true
}

// Candidate is one prefiltered row going into Fuse. Ranks are 1-based; 0
// means "not in that list".
type Candidate struct {
	ID         string
	FTSRank    int
	VecRank    int
	ExpandRank int
	UpdatedAt  int64 // unix ms
	Importance int
}

// Fuse scores candidates with RRF over the FTS, vector and expansion lists
// (expansion weighted 0.5) plus a small recency (30-day half-life-ish decay)
// and importance boost. Candidates in no list are dropped unless none of
// the lists was used (pure recency browse). Returns ids best first with
// their scores.
func Fuse(cands []Candidate, now time.Time, k int) ([]string, map[string]float64) {
	used := false
	for _, c := range cands {
		if c.FTSRank > 0 || c.VecRank > 0 || c.ExpandRank > 0 {
			used = true
			break
		}
	}
	nowMs := now.UnixMilli()
	unit := 1 / (RRFK + 1)
	scores := map[string]float64{}
	ids := make([]string, 0, len(cands))
	for _, c := range cands {
		var s float64
		if c.FTSRank > 0 {
			s += 1 / (RRFK + float64(c.FTSRank))
		}
		if c.VecRank > 0 {
			s += 1 / (RRFK + float64(c.VecRank))
		}
		if c.ExpandRank > 0 {
			s += 0.5 / (RRFK + float64(c.ExpandRank))
		}
		if used && s == 0 {
			continue
		}
		ageDays := float64(nowMs-c.UpdatedAt) / float64(24*time.Hour/time.Millisecond)
		if ageDays < 0 {
			ageDays = 0
		}
		s += 0.3 * unit * math.Exp(-ageDays/30)
		imp := c.Importance
		if imp < 1 || imp > 5 {
			imp = 3
		}
		s += 0.1 * unit * float64(imp-3) / 2
		scores[c.ID] = s
		ids = append(ids, c.ID)
	}
	sort.SliceStable(ids, func(i, j int) bool {
		if scores[ids[i]] != scores[ids[j]] {
			return scores[ids[i]] > scores[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if k > 0 && len(ids) > k {
		ids = ids[:k]
	}
	return ids, scores
}

// RankByCosine returns 1-based ranks of ids by cosine against q (only rows
// with a positive similarity are ranked).
func RankByCosine(q []float32, embs map[string][]float32) map[string]int {
	type sc struct {
		id string
		c  float64
	}
	var list []sc
	for id, e := range embs {
		if c := Cosine(q, e); c > 0 {
			list = append(list, sc{id, c})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].c != list[j].c {
			return list[i].c > list[j].c
		}
		return list[i].id < list[j].id
	})
	out := make(map[string]int, len(list))
	for i, s := range list {
		if i >= CandidateCap {
			break
		}
		out[s.id] = i + 1
	}
	return out
}

// SearchK clamps MemorySearch.K.
func SearchK(k int) int {
	switch {
	case k <= 0:
		return 10
	case k > 50:
		return 50
	}
	return k
}

// Importance clamps to 1-5 (0 = 3).
func Importance(i int) int {
	switch {
	case i == 0:
		return 3
	case i < 1:
		return 1
	case i > 5:
		return 5
	}
	return i
}

// EncodeStrings stores a string list as a JSON array ("[]" when empty).
func EncodeStrings(v []string) string {
	if len(v) == 0 {
		return "[]"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// DecodeStrings is the inverse of EncodeStrings (never nil).
func DecodeStrings(s []byte) []string {
	out := []string{}
	if len(s) > 0 {
		_ = json.Unmarshal(s, &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// MergeAliases unions b into a, case-insensitively, skipping blanks and name.
func MergeAliases(name string, a, b []string) []string {
	seen := map[string]bool{NameKey(name): true}
	out := []string{}
	for _, l := range [][]string{a, b} {
		for _, s := range l {
			s = strings.TrimSpace(s)
			k := NameKey(s)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}

// LikeEscape escapes % _ and \ for LIKE ... ESCAPE '\'.
func LikeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
