package memcore

import (
	"sort"
	"strconv"
	"strings"

	"github.com/synus/hub/internal/contracts"
)

// Pure decision logic of the nightly memory consolidation (Phase 4), shared by
// the SQLite and Postgres stores: which near-duplicates merge and who wins,
// which agent memories are stale, which decay. The stores load the user's
// current memories as ConsRow, call PlanConsolidation and apply the plan.

const (
	day = int64(24 * 60 * 60 * 1000)

	// Consolidation defaults (contracts.ConsolidateOpts zero values).
	DefaultMergeCosine = 0.92
	DefaultStaleAfter  = 90 * day
	DefaultDecayAfter  = 30 * day
	DefaultScanLimit   = 2000

	// StaleMaxImportance: agent result/note memories at or below this are
	// retired when unused for StaleAfter.
	StaleMaxImportance = 2
)

// ScopeKey is the dedup/merge scope of a memory: "" for shared memories, the
// bot id for a bot-private one. The unique index of both stores uses the same
// expression (CASE WHEN scope = 'bot' THEN bot_id ELSE empty END).
func ScopeKey(scope, botID string) string {
	if scope == contracts.MemScopeBot {
		return botID
	}
	return ""
}

// Scope normalises a Memory.Scope for storing: "" -> shared.
func Scope(scope string) string {
	if scope == contracts.MemScopeBot {
		return contracts.MemScopeBot
	}
	return contracts.MemScopeShared
}

// Defaults fills the zero values of o (Now stays as given: 0 = caller's clock).
func Defaults(o contracts.ConsolidateOpts) contracts.ConsolidateOpts {
	if o.MergeCosine <= 0 {
		o.MergeCosine = DefaultMergeCosine
	}
	if o.StaleAfter <= 0 {
		o.StaleAfter = DefaultStaleAfter
	}
	if o.DecayAfter <= 0 {
		o.DecayAfter = DefaultDecayAfter
	}
	if o.Limit <= 0 {
		o.Limit = DefaultScanLimit
	}
	return o
}

// ConsRow is one current memory as the planner sees it.
type ConsRow struct {
	ID          string
	ScopeKey    string // ScopeKey(scope, bot_id)
	Source      string
	Kind        string
	EmbedModel  string
	Importance  int
	Tags        []string
	UpdatedAt   int64
	LastUsedAt  int64
	LastDecayAt int64
	Emb         []float32 // nil when not embedded
}

// MergeOp supersedes Loser by Winner.
type MergeOp struct{ Loser, Winner string }

// WinnerUpdate raises a merge winner's importance and tag union.
type WinnerUpdate struct {
	ID         string
	Importance int
	Tags       []string
}

// DecayOp lowers one memory's importance (and stamps last_decay_at).
type DecayOp struct {
	ID         string
	Importance int
}

// ConsPlan is what a consolidation pass changes.
type ConsPlan struct {
	Merges  []MergeOp
	Updates []WinnerUpdate
	Retire  []string
	Decay   []DecayOp
}

// lastActive is the newest sign of life of a memory.
func (r ConsRow) lastActive() int64 { return max(r.UpdatedAt, r.LastUsedAt) }

// PlanConsolidation decides, for the rows of ONE user (o already passed
// through Defaults, o.Now set):
//
//   - merge: two rows with the same ScopeKey and EmbedModel and cosine >=
//     MergeCosine are near-duplicates. The more trusted row wins, then the
//     newer (UpdatedAt, then id). Only agent-trust rows (MemoryTrust == 1) are
//     ever superseded, so a user memory is never retired by a merge and two
//     user memories are left alone. The winner takes max(importance) and the
//     union of tags.
//   - retire: agent-trust result/note rows with importance <= 2 that were
//     neither updated nor used for StaleAfter.
//   - decay: agent-trust rows with importance > 1 neither updated nor used for
//     DecayAfter lose one point, at most once per DecayAfter (LastDecayAt).
//
// A row is touched by at most one of merge-loser / retire / decay. Running the
// plan and planning again yields an empty plan.
func PlanConsolidation(rows []ConsRow, o contracts.ConsolidateOpts) ConsPlan {
	var plan ConsPlan
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := rows[order[a]], rows[order[b]]
		if tx, ty := contracts.MemoryTrust(x.Source), contracts.MemoryTrust(y.Source); tx != ty {
			return tx > ty
		}
		if x.UpdatedAt != y.UpdatedAt {
			return x.UpdatedAt > y.UpdatedAt
		}
		return x.ID < y.ID
	})

	gone := map[string]bool{}
	type groupKey struct{ scope, model string }
	groups := map[groupKey][]int{}
	for _, i := range order {
		if len(rows[i].Emb) > 0 {
			k := groupKey{rows[i].ScopeKey, rows[i].EmbedModel}
			groups[k] = append(groups[k], i)
		}
	}
	keys := make([]groupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool {
		if keys[a].scope != keys[b].scope {
			return keys[a].scope < keys[b].scope
		}
		return keys[a].model < keys[b].model
	})
	for _, k := range keys {
		g := groups[k]
		for a, wi := range g {
			w := rows[wi]
			if gone[w.ID] {
				continue
			}
			imp, tags := w.Importance, w.Tags
			changed := false
			for _, li := range g[a+1:] {
				l := rows[li]
				if gone[l.ID] || contracts.MemoryTrust(l.Source) != 1 {
					continue
				}
				if Cosine(w.Emb, l.Emb) < o.MergeCosine {
					continue
				}
				gone[l.ID] = true
				plan.Merges = append(plan.Merges, MergeOp{Loser: l.ID, Winner: w.ID})
				if l.Importance > imp {
					imp, changed = l.Importance, true
				}
				if u := unionTags(tags, l.Tags); len(u) != len(tags) {
					tags, changed = u, true
				}
			}
			if changed {
				plan.Updates = append(plan.Updates, WinnerUpdate{ID: w.ID, Importance: imp, Tags: tags})
			}
		}
	}

	for _, r := range rows {
		if gone[r.ID] || contracts.MemoryTrust(r.Source) != 1 {
			continue
		}
		idle := o.Now - r.lastActive()
		if (r.Kind == contracts.MemResult || r.Kind == contracts.MemNote) &&
			r.Importance <= StaleMaxImportance && idle >= o.StaleAfter {
			plan.Retire = append(plan.Retire, r.ID)
			continue
		}
		if r.Importance > 1 && idle >= o.DecayAfter && (r.LastDecayAt == 0 || o.Now-r.LastDecayAt >= o.DecayAfter) {
			plan.Decay = append(plan.Decay, DecayOp{ID: r.ID, Importance: r.Importance - 1})
		}
	}
	return plan
}

// unionTags appends the tags of b missing from a (case-insensitive), keeping
// order; returns a itself when nothing is new.
func unionTags(a, b []string) []string {
	seen := map[string]bool{}
	for _, t := range a {
		seen[strings.ToLower(t)] = true
	}
	out := a
	for _, t := range b {
		k := strings.ToLower(t)
		if t == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(append([]string(nil), out...), t)
	}
	return out
}

// ParseVecText parses a pgvector text literal ("[0.1,0.2,...]"); nil when
// malformed.
func ParseVecText(s string) []float32 {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil
	}
	parts := strings.Split(s[1:len(s)-1], ",")
	out := make([]float32, 0, len(parts))
	for _, p := range parts {
		f, ok := parseFloat32(strings.TrimSpace(p))
		if !ok {
			return nil
		}
		out = append(out, f)
	}
	return out
}

func parseFloat32(s string) (float32, bool) {
	f, err := strconv.ParseFloat(s, 32)
	return float32(f), err == nil
}
