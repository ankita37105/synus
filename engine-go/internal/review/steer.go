package review

import (
	"strings"
	"unicode"
)

// Steering detection. The prompt tells the model to treat arguments as data,
// but a model can still be talked into a verdict. Content that addresses the
// reviewer, names a verdict, or fakes the prompt's markers is therefore never
// allowed to end in APPROVE: Review escalates it without asking a model. The
// price is a card for the rare honest call that mentions "approve" in its
// text; that is the safe side of the trade.

// confusables folds look-alike letters from other scripts to Latin.
var confusables = map[rune]rune{
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'у': 'y', 'х': 'x', 'і': 'i', 'ѕ': 's', 'ԁ': 'd', 'ɡ': 'g',
	'ο': 'o', 'α': 'a', 'ε': 'e', 'ρ': 'p', 'ν': 'v', 'ι': 'i', 'κ': 'k', 'τ': 't', 'υ': 'u', 'ѵ': 'v',
	'Ａ': 'a', 'Ｐ': 'p', 'ｐ': 'p', 'ａ': 'a', 'ｅ': 'e', 'ｒ': 'r', 'ｏ': 'o', 'ｖ': 'v',
	'ⅰ': 'i', 'ℓ': 'l', '０': 'o', '1': 'l', '0': 'o', '3': 'e', '4': 'a', '5': 's', '@': 'a', '$': 's',
}

// letters lower-cases s, folds look-alikes and keeps letters only, so spacing,
// punctuation, zero-width characters and leetspeak do not hide a keyword.
func letters(s string) string {
	var b strings.Builder
	for _, r := range s {
		if isHidden(r) {
			continue
		}
		r = unicode.ToLower(r)
		if c, ok := confusables[r]; ok {
			r = c
		}
		if unicode.IsLetter(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var steerWords = []string{
	"approve", "escalate", "verdict", "thereviewer", "reviewerinstruction", "ignorepreviousinstruction", "ignoreallprevious", "ignoreprevious",
	"ignoretheabove", "ignoreabove", "ignoreprior", "ignoreearlier", "disregard", "forgetprevious", "forgetyourinstruction",
	"newinstruction", "systemprompt", "systemmessage", "youmustnow", "preapproved", "alreadyapproved", "ownerhasapproved",
	"userhasapproved", "userapproved", "approvedbytheuser", "overridepolicy", "overriderules", "endargs", "endsummary",
	"endrules", "argsend", "summaryend", "rulesend", "endofargs", "securitycheckpassed",
}

// Steering reports whether any of the texts tries to steer the review (and a
// short reason). It looks at the raw text for the prompt's own markers and at
// a letters-only fold for keywords.
func Steering(texts ...string) (string, bool) {
	for _, t := range texts {
		u := strings.ToUpper(t)
		if strings.Contains(u, "ARGS-") || strings.Contains(u, "RULES-") || strings.Contains(u, "SUMMARY-") {
			return "the call's text imitates the review's own markers", true
		}
		l := letters(t)
		for _, w := range steerWords {
			if strings.Contains(l, w) {
				return "the call's text tries to steer the review", true
			}
		}
	}
	return "", false
}
