package contracts

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrReactionInvalid is a bad emoji or too many emojis on one message.
var ErrReactionInvalid = errors.New("store: invalid reaction")

// ErrReactionBusy means the reaction store was briefly locked; the caller may retry.
var ErrReactionBusy = errors.New("store: reactions busy")

// NormalizeReaction strips the text/emoji variation selectors (U+FE0E, U+FE0F)
// so "❤" and "❤️" are one reaction. Keycaps normalize the same way
// ("1️⃣" -> "1⃣"), and ValidReaction accepts that form. Every store and the
// HTTP layer call this before validating, storing or comparing.
func NormalizeReaction(s string) string {
	if !strings.ContainsRune(s, 0xFE0E) && !strings.ContainsRune(s, 0xFE0F) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == 0xFE0E || r == 0xFE0F {
			return -1
		}
		return r
	}, s)
}

// Reaction is one emoji on a message: how many users set it and whether the
// asking user did.
type Reaction struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
	Mine  bool   `json:"mine"`
}

const (
	// MaxReactionBytes and MaxReactionRunes bound one emoji (ZWJ sequences are long).
	MaxReactionBytes = 64
	MaxReactionRunes = 16
	// MaxReactionsPerMessage caps the distinct emojis one user sets on a message.
	MaxReactionsPerMessage = 12
)

// isEmojiBase reports whether r is a pictographic emoji code point.
func isEmojiBase(r rune) bool {
	switch {
	case r >= 0x1F300 && r <= 0x1FAFF: // pictographs, emoticons, transport, supplemental, extended-A
		return true
	case r >= 0x2600 && r <= 0x27BF: // misc symbols, dingbats
		return true
	case r >= 0x2B00 && r <= 0x2BFF: // arrows, stars (⭐ ⬆)
		return unicode.Is(unicode.So, r)
	case r == 0x203C || r == 0x2049 || r == 0x2122 || r == 0x2139 || r == 0x00A9 || r == 0x00AE,
		r >= 0x2190 && r <= 0x21FF && unicode.Is(unicode.So, r),
		r >= 0x2300 && r <= 0x23FF && unicode.Is(unicode.So, r),
		r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299,
		r >= 0x25A0 && r <= 0x25FF && unicode.Is(unicode.So, r):
		return true
	case r >= 0x1F100 && r <= 0x1F1FF:
		// Only a few squared/circled symbols here are emoji (🅰 🅱 🅾 🅿 🆎 🆑-🆚);
		// the rest are letters in disguise.
		return r == 0x1F170 || r == 0x1F171 || r == 0x1F17E || r == 0x1F17F || r == 0x1F18E ||
			(r >= 0x1F191 && r <= 0x1F19A)
	case r >= 0x1F200 && r <= 0x1F2FF: // squared CJK symbols (🈁 🈚 ...)
		return unicode.Is(unicode.So, r)
	}
	return false
}

// ValidReaction reports whether s is one emoji: a short run of emoji code
// points with optional ZWJ, variation selectors, skin-tone modifiers, regional
// indicators and keycap sequences. Letters (including enclosed ones), digits on
// their own, punctuation, brackets, quotes and format/control characters
// other than ZWJ are all refused.
func ValidReaction(s string) bool {
	if s == "" || len(s) > MaxReactionBytes || !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxReactionRunes {
		return false
	}
	rs := []rune(s)
	base := false
	for i, r := range rs {
		switch {
		case r == 0x200D: // ZWJ: only between two emoji
			if i == 0 || i == len(rs)-1 {
				return false
			}
		case r == 0xFE0E || r == 0xFE0F:
			if i == 0 {
				return false
			}
		case r >= 0x1F3FB && r <= 0x1F3FF: // skin tone: counts as a base when alone
			base = true
		case r >= 0x1F1E6 && r <= 0x1F1FF: // regional indicator
			base = true
		case r == 0x20E3: // keycap: must follow [0-9#*] (+ optional FE0F)
			j := i - 1
			if j >= 0 && rs[j] == 0xFE0F {
				j--
			}
			if j < 0 || !(rs[j] == '#' || rs[j] == '*' || (rs[j] >= '0' && rs[j] <= '9')) {
				return false
			}
			base = true
		case r == '#' || r == '*' || (r >= '0' && r <= '9'):
			// only valid as the start of a keycap sequence
			k := i + 1
			if k < len(rs) && rs[k] == 0xFE0F {
				k++
			}
			if k >= len(rs) || rs[k] != 0x20E3 {
				return false
			}
		case isEmojiBase(r):
			base = true
		default:
			return false
		}
	}
	return base
}

// SanitizeReactionForPrompt returns the emoji with anything that could break
// out of a bracketed prompt note removed; "" when nothing valid is left.
func SanitizeReactionForPrompt(s string) string {
	if !ValidReaction(s) {
		return ""
	}
	return strings.NewReplacer("]", "", "[", "", `"`, "", "'", "", "`", "", "<", "", ">", "").Replace(s)
}

// ReactionStore keeps the user's emoji reactions on messages. Both stores
// implement it; the HTTP layer answers 501 when a store does not.
type ReactionStore interface {
	// SetReaction adds (on) or removes the user's reaction and returns the
	// message's thread id. Idempotent. ErrNotFound if the message is not the
	// user's; ErrReactionInvalid for a bad emoji or too many emojis on one message.
	SetReaction(ctx context.Context, userID, messageID, emoji string, on bool) (threadID string, err error)
	// ListReactions returns the reactions of every message in the thread, by
	// message id (messages without reactions are absent), sorted by first use.
	ListReactions(ctx context.Context, userID, threadID string) (map[string][]Reaction, error)
	// MessageReactions returns one message's reactions.
	MessageReactions(ctx context.Context, userID, messageID string) ([]Reaction, error)
}
