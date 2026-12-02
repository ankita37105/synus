package contracts

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// MaxSearchQueryRunes bounds the search text; MaxSearchTerms the words that must all match.
	MaxSearchQueryRunes = 100
	MaxSearchTerms      = 5
	// MinSearchTermRunes: shorter words are ignored (they match nearly everything and force a full scan).
	MinSearchTermRunes = 2
	// DefaultSearchLimit / MaxSearchLimit bound the hits returned.
	DefaultSearchLimit = 20
	MaxSearchLimit     = 50
	// SnippetRunes is the longest snippet (around the first match).
	SnippetRunes = 140
)

// MessageHit is one message found by message search.
type MessageHit struct {
	MessageID   string `json:"message_id"`
	ThreadID    string `json:"thread_id"`
	ThreadTitle string `json:"thread_title"`
	ThreadKind  string `json:"thread_kind,omitempty"`
	BotID       string `json:"bot_id"`
	Role        string `json:"role"`
	Snippet     string `json:"snippet"`
	// Matches are [start,end) offsets into Snippet in UTF-16 code units (what JS string
	// slicing uses), sorted and non-overlapping.
	Matches   [][2]int  `json:"matches"`
	CreatedAt time.Time `json:"created_at"`
}

// MessageSearchStore finds messages across one user's threads. Both stores implement it;
// the HTTP layer answers 501 when a store does not.
type MessageSearchStore interface {
	// SearchMessages returns the user's messages containing every term of q (case-insensitive
	// substring), newest first, at most limit. Never returns another user's messages.
	SearchMessages(ctx context.Context, userID, q string, limit int) ([]MessageHit, error)
}

// SearchTerms splits a query into at most MaxSearchTerms distinct lower-cased words of at
// least MinSearchTermRunes characters (shorter ones are dropped). An empty result means "nothing to search".
func SearchTerms(q string) []string {
	if utf8.RuneCountInString(q) > MaxSearchQueryRunes {
		q = string([]rune(q)[:MaxSearchQueryRunes])
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Fields(q) {
		f = strings.ToLower(f)
		if utf8.RuneCountInString(f) < MinSearchTermRunes {
			continue
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
		if len(out) == MaxSearchTerms {
			break
		}
	}
	return out
}

// EscapeLike escapes %, _ and the escape char \ for a LIKE/ILIKE ... ESCAPE '\' pattern.
func EscapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ClampSearchLimit applies the default and the cap.
func ClampSearchLimit(n int) int {
	if n <= 0 {
		return DefaultSearchLimit
	}
	return min(n, MaxSearchLimit)
}

// BuildSnippet cuts a window of content around the first match of any term and returns it
// with the match offsets (UTF-16 units into the snippet). Whitespace runs collapse to one
// space; an ellipsis marks a cut edge.
func BuildSnippet(content string, terms []string) (string, [][2]int) {
	rs := []rune(strings.Join(strings.FieldsFunc(content, unicode.IsSpace), " "))
	lower := make([]rune, len(rs))
	for i, r := range rs {
		lower[i] = unicode.ToLower(r)
	}
	type span struct{ a, b int }
	var spans []span
	for _, t := range terms {
		tr := []rune(t)
		if len(tr) == 0 {
			continue
		}
		for i := 0; i+len(tr) <= len(lower); {
			if runesEqual(lower[i:i+len(tr)], tr) {
				spans = append(spans, span{i, i + len(tr)})
				i += len(tr)
			} else {
				i++
			}
		}
	}
	if len(spans) == 0 {
		end := min(len(rs), SnippetRunes)
		s := string(rs[:end])
		if end < len(rs) {
			s += "…"
		}
		return s, [][2]int{}
	}
	first := spans[0].a
	for _, sp := range spans {
		first = min(first, sp.a)
	}
	start := max(0, first-SnippetRunes/4)
	end := min(len(rs), start+SnippetRunes)
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	text := prefix + string(rs[start:end])
	if end < len(rs) {
		text += "…"
	}
	// offsets: map rune index in window to UTF-16 units
	units := make([]int, end-start+1)
	pre := len(utf16.Encode([]rune(prefix)))
	for i := start; i < end; i++ {
		n := 1
		if rs[i] >= 0x10000 {
			n = 2
		}
		units[i-start+1] = units[i-start] + n
	}
	// merge overlapping spans clipped to the window
	var clipped []span
	for _, sp := range spans {
		a, b := max(sp.a, start), min(sp.b, end)
		if a < b {
			clipped = append(clipped, span{a, b})
		}
	}
	for i := 1; i < len(clipped); i++ { // insertion sort, tiny n
		for j := i; j > 0 && clipped[j].a < clipped[j-1].a; j-- {
			clipped[j], clipped[j-1] = clipped[j-1], clipped[j]
		}
	}
	out := [][2]int{}
	for _, sp := range clipped {
		a, b := pre+units[sp.a-start], pre+units[sp.b-start]
		if n := len(out); n > 0 && a <= out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], b)
			continue
		}
		out = append(out, [2]int{a, b})
	}
	return text, out
}

func runesEqual(a, b []rune) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
