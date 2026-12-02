package httpapi

// channels_pick.go: who answers a channel message nobody @mentioned. Grok's
// bots "decide who answers"; here a cheap deterministic word-overlap score
// picks the best-fit member, defaulting to the lead.

import (
	"strings"
	"unicode"

	"github.com/synus/hub/internal/contracts"
)

const (
	pickNameWeight  = 3 // word found in the bot's name, handle or label
	pickInstrWeight = 1 // word found in its instructions (each distinct word once)
	pickInstrCap    = 4 // most the instructions can add
	pickMinScore    = 3 // a non-lead needs at least this
	pickMargin      = 2 // ...and to beat the lead by more than this
)

var pickStopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for are but not you your with this that have has had was were will would can could should from into about what when where which who whom how why all any some our out get got let its it's his her their them they then than there here just like want need please make made use using also very more most been being does did done one two too off over under again once only own same such nor
	a an as at be by do if in is it me my no of on or so to up us we`) {
		pickStopwords[w] = true
	}
}

// pickTokens lower-cases text and returns its distinct stemmed words, minus
// stopwords and words shorter than 3 letters.
func pickTokens(text string) map[string]bool {
	out := map[string]bool{}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		if len(w) < 3 || pickStopwords[w] {
			continue
		}
		if s := pickStem(w); len(s) >= 3 {
			out[s] = true
		}
	}
	return out
}

func pickStem(w string) string {
	for _, suf := range []string{"ing", "ers", "ies", "ed", "er", "es", "ly", "s"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 3 {
			if suf == "ies" {
				return w[:len(w)-3] + "y"
			}
			return w[:len(w)-len(suf)]
		}
	}
	return w
}

// pickScore is how well a bot fits the message words.
func pickScore(msg map[string]bool, b contracts.Bot) (score int, labelHit bool) {
	for w := range pickTokens(b.Name + " " + b.Handle + " " + b.Label) {
		if msg[w] {
			score += pickNameWeight
		}
	}
	for w := range pickTokens(b.Label) {
		if msg[w] {
			labelHit = true
		}
	}
	instr := 0
	for w := range pickTokens(b.Instructions) {
		if msg[w] {
			instr += pickInstrWeight
		}
	}
	if instr > pickInstrCap {
		instr = pickInstrCap
	}
	return score + instr, labelHit
}

// pickResponder chooses the one member who answers an unaddressed message: the
// lead, unless another member scores clearly higher. It returns the bot id and,
// when a non-lead was picked, the reason ("Engineering role" or "").
// Pure: no store, no clock.
func pickResponder(text string, members []contracts.ChannelMember, bots map[string]contracts.Bot) (id string, picked bool, reason string) {
	leadID := ""
	for _, m := range members {
		if m.IsLead {
			leadID = m.BotID
			break
		}
	}
	if leadID == "" && len(members) > 0 {
		leadID = members[0].BotID
	}
	if len(members) < 2 {
		return leadID, false, ""
	}
	msg := pickTokens(text)
	if len(msg) == 0 {
		return leadID, false, ""
	}
	leadScore := 0
	if b, ok := bots[leadID]; ok {
		leadScore, _ = pickScore(msg, b)
	}
	best, bestScore, bestLabel := leadID, leadScore, false
	for _, m := range members {
		if m.BotID == leadID {
			continue
		}
		b, ok := bots[m.BotID]
		if !ok {
			continue
		}
		s, lh := pickScore(msg, b)
		if s > bestScore { // strict: ties keep the earlier (lead, then member order)
			best, bestScore, bestLabel = m.BotID, s, lh
		}
	}
	if best == leadID || bestScore < pickMinScore || bestScore-leadScore <= pickMargin {
		return leadID, false, ""
	}
	if bestLabel {
		return best, true, bots[best].Label + " role"
	}
	return best, true, ""
}

// mentionsMember reports whether the text @mentions a member or @everyone/@all.
func mentionsMember(content string, handles map[string]string) bool {
	set := map[string]bool{}
	for _, h := range handles {
		set[strings.ToLower(h)] = true
	}
	for _, sm := range mentionRe.FindAllStringSubmatch(content, -1) {
		h := strings.ToLower(strings.TrimRight(sm[1], "-"))
		if set[h] || everyoneHandles[h] {
			return true
		}
	}
	return false
}
