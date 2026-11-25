// Package memory is the hub's shared memory service (docs/autonomy-contract.md
// section 7): one user-scoped memory that every agent on every server reads and
// writes, an entity/relation graph extracted from it, and a notes board per
// mission or root task.
//
// The service owns the slow parts so requests never wait on them:
//   - embeddings: the hub's local embedder (internal/embed: 384-dim MiniLM ONNX,
//     or the hashing fallback). Add tries a short synchronous embed so the
//     store's cosine dedup works; otherwise a background worker embeds it, and
//     a periodic sweep backfills anything missed. A memory is findable by
//     full-text search at once either way;
//   - extraction: a cheap model on the user's own hub key turns result /
//     decision / fact memories into entities, mentions and relations (bounded
//     queue, chunked text, batched calls, per-user rate limit, skipped when the
//     user has no key); a newer value of a single-valued relation closes the
//     older edges;
//   - recall: Search has a hard time budget and returns whatever is ready.
//
// Persistence is contracts.MemoryStore (internal/store memory.go + pg).
package memory

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

// Store is the persistence the service needs.
type Store = contracts.MemoryStore

// extractKind: the kinds the entity/relation pass runs on.
func extractKind(k string) bool {
	return k == contracts.MemResult || k == contracts.MemDecision || k == contracts.MemFact
}

// Sources recorded on a memory (who wrote it); contracts.MemoryTrust ranks them.
const (
	SourceAgent         = contracts.MemSourceAgent         // POST /api/node/memory/add
	SourceTaskSummary   = contracts.MemSourceTaskSummary   // the node's task_summary event
	SourceMissionReport = contracts.MemSourceMissionReport // a mission cycle report
	SourceWeb           = contracts.MemSourceWeb           // the user, from the panel
	SourceUser          = contracts.MemSourceUser          // the user, another session-auth path
)

func validSource(s string) bool {
	switch s {
	case SourceAgent, SourceTaskSummary, SourceMissionReport, SourceWeb, SourceUser:
		return true
	}
	return false
}

// Limits.
const (
	MaxTextRunes   = 4000
	MaxTags        = 12
	MaxTagRunes    = 40
	MaxAgentRunes  = 64
	MaxNoteRunes   = 2000
	MaxAuthorRunes = 80
	MaxK           = 20
	DefaultK       = 8
)

// ErrInvalid is returned by Add / AddNote for a bad input (the message is safe
// to show).
type ErrInvalid struct{ Msg string }

func (e *ErrInvalid) Error() string { return e.Msg }

// IsInvalid reports whether err is an input error.
func IsInvalid(err error) bool {
	var e *ErrInvalid
	return errors.As(err, &e)
}

// normalize validates and cleans a memory before it is stored.
func normalize(m contracts.Memory) (contracts.Memory, error) {
	m.Text = SanitizeText(m.Text)
	if m.Text == "" {
		return m, &ErrInvalid{"text is required"}
	}
	m.Text = clipRunes(m.Text, MaxTextRunes)
	m.Kind = strings.ToLower(strings.TrimSpace(m.Kind))
	if m.Kind == "" {
		m.Kind = contracts.MemFact
	}
	if !contracts.ValidMemoryKind(m.Kind) {
		return m, &ErrInvalid{"kind must be one of fact, decision, result, file, preference, note"}
	}
	switch {
	case m.Importance == 0:
		m.Importance = 3
	case m.Importance < 1:
		m.Importance = 1
	case m.Importance > 5:
		m.Importance = 5
	}
	m.Tags = cleanTags(m.Tags)
	m.AgentID = clipRunes(SanitizeLine(m.AgentID), MaxAgentRunes)
	if !validSource(m.Source) {
		m.Source = SourceAgent // unknown = least trusted
	}
	if !contracts.ValidMemoryScope(m.Scope) {
		return m, &ErrInvalid{"scope must be shared or bot"}
	}
	if m.Scope == "" {
		m.Scope = contracts.MemScopeShared
	}
	m.BotID = strings.TrimSpace(m.BotID)
	if m.Scope == contracts.MemScopeBot && m.BotID == "" {
		return m, &ErrInvalid{"a bot memory needs a bot"}
	}
	return m, nil
}

func cleanTags(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range in {
		t = clipRunes(strings.ToLower(SanitizeLine(t)), MaxTagRunes)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) == MaxTags {
			break
		}
	}
	return out
}

// Write-time sanitising. Memories and notes are written by agents and read
// back into other agents' prompts and the user's panel, so the hub stores
// plain text only: no terminal escape sequences, no C0/C1 control characters
// (except newline and tab), no bidi overrides/isolates (text that renders in
// a different order than it reads) and no zero-width / invisible characters
// (hidden instructions, homoglyph-free spoofing).
var (
	// ESC sequences: CSI (ESC [ params final), OSC / DCS / SOS / PM / APC
	// strings (up to BEL or ST), and two-character escapes.
	escSeqRE  = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]?|[\\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\\\)?|[ -/]*[0-~]?)")
	c1CSIRE   = regexp.MustCompile("\u009b[0-?]*[ -/]*[@-~]?")
	manyNLRE  = regexp.MustCompile("\n{3,}")
	trailSpRE = regexp.MustCompile("[ \t]+\n")
)

// invisibleRune reports format characters dropped from stored text.
func invisibleRune(r rune) bool {
	switch {
	case r == 0x00AD, // soft hyphen
		r == 0x034F,              // combining grapheme joiner
		r == 0x061C,              // arabic letter mark
		r == 0x115F, r == 0x1160, // hangul fillers
		r == 0x17B4, r == 0x17B5, // khmer inherent vowels
		r == 0x180E,                // mongolian vowel separator
		r >= 0x200B && r <= 0x200F, // zero-width space/joiners, LRM, RLM
		r >= 0x202A && r <= 0x202E, // bidi embeddings / overrides
		r >= 0x2060 && r <= 0x206F, // word joiner, invisible operators, bidi isolates, deprecated format
		r == 0x3164, r == 0xFFA0,   // hangul fillers
		r == 0xFEFF,                  // BOM / zero-width no-break space
		r >= 0xFFF9 && r <= 0xFFFB,   // interlinear annotations
		r >= 0xE0000 && r <= 0xE007F: // tag characters
		return true
	}
	return false
}

// SanitizeText cleans multi-line text: valid UTF-8, CRLF -> LF, escape
// sequences, control, bidi and invisible characters removed, trailing spaces
// on lines dropped, runs of more than two newlines collapsed, trimmed.
func SanitizeText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = escSeqRE.ReplaceAllString(s, "")
	s = c1CSIRE.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			return -1
		case invisibleRune(r):
			return -1
		}
		return r
	}, s)
	s = trailSpRE.ReplaceAllString(s, "\n")
	s = manyNLRE.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// SanitizeLine is SanitizeText for one-line fields (author, agent, tag):
// newlines and tabs become spaces, runs of spaces collapse.
func SanitizeLine(s string) string {
	return strings.Join(strings.Fields(SanitizeText(s)), " ")
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}
