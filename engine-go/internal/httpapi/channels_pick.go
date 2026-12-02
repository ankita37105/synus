package httpapi

// channels_pick.go: who answers a channel message nobody @mentioned. Grok's
// bots "decide who answers"; here a cheap deterministic word-overlap score
// picks the best-fit member, defaulting to the lead.

import (
	"context"
	"strings"
	"time"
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
		if len(w) < 3 || pickStopwords[w] || isDigits(w) {
			continue
		}
		if s := pickStem(w); len(s) >= 3 {
			out[s] = true
		}
	}
	return out
}

// pickStem trims a plural or verb ending so "bugs" matches "bug". Words of
// three letters or fewer are left alone, four-letter words lose only a plain
// plural s ("bugs" -> "bug"), "order"/"early" keep their ending, and
// -es is only stripped after s/x/z/ch/sh ("boxes" -> "box", "files" -> "file").
func pickStem(w string) string {
	if len(w) <= 3 {
		return w
	}
	for _, suf := range []string{"ing", "ers", "ies", "ed", "er", "es", "ly", "s"} {
		if !strings.HasSuffix(w, suf) || len(w)-len(suf) < 3 {
			continue
		}
		if len(w) == 4 && suf != "s" { // short words: only a plain plural comes off
			continue
		}
		if (suf == "er" || suf == "ed" || suf == "ly") && len(w)-len(suf) < 4 {
			continue // "order", "need", "early" are not inflections
		}
		stem := w[:len(w)-len(suf)]
		switch suf {
		case "ies":
			return stem + "y"
		case "es":
			if strings.HasSuffix(stem, "s") || strings.HasSuffix(stem, "x") || strings.HasSuffix(stem, "z") ||
				strings.HasSuffix(stem, "ch") || strings.HasSuffix(stem, "sh") {
				return stem
			}
			continue // "files": let the plain -s rule handle it
		case "s":
			if strings.HasSuffix(w, "ss") || strings.HasSuffix(w, "us") || strings.HasSuffix(w, "is") {
				return w
			}
		}
		return stem
	}
	return w
}

func isDigits(w string) bool {
	for _, r := range w {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return w != ""
}

// pickEligible: a bot that may be picked is known and not archived.
func pickEligible(bots map[string]contracts.Bot, id string) bool {
	b, ok := bots[id]
	return ok && b.ArchivedAt == nil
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
// lead, unless another member scores clearly higher. Archived members are never
// picked. prevBot is the bot that answered the previous channel message a short
// while ago ("" if none): when nobody scores above the threshold it keeps the
// conversation instead of bouncing back to the lead. It returns the bot id and,
// when a non-lead was picked, the reason ("Engineering role" or "").
// Pure: no store, no clock.
func pickResponder(text string, members []contracts.ChannelMember, bots map[string]contracts.Bot, prevBot string) (id string, picked bool, reason string) {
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
	if !pickEligible(bots, leadID) { // archived lead: first live member stands in
		for _, m := range members {
			if pickEligible(bots, m.BotID) {
				leadID = m.BotID
				break
			}
		}
	}
	if len(members) < 2 {
		return leadID, false, ""
	}
	msg := pickTokens(text)
	leadScore := 0
	if b, ok := bots[leadID]; ok && len(msg) > 0 {
		leadScore, _ = pickScore(msg, b)
	}
	best, bestScore, bestLabel := leadID, leadScore, false
	if len(msg) > 0 {
		for _, m := range members {
			if m.BotID == leadID || !pickEligible(bots, m.BotID) {
				continue
			}
			s, lh := pickScore(msg, bots[m.BotID])
			if s > bestScore { // strict: ties keep the earlier (lead, then member order)
				best, bestScore, bestLabel = m.BotID, s, lh
			}
		}
		if best != leadID && bestScore >= pickMinScore && bestScore-leadScore > pickMargin {
			if bestLabel {
				return best, true, bots[best].Label + " role"
			}
			return best, true, ""
		}
	}
	// No clear topical winner. Keep talking to the bot that just answered,
	// unless the lead itself is a real match for the words.
	if prevBot != "" && prevBot != leadID && leadScore < pickMinScore && pickEligible(bots, prevBot) {
		for _, m := range members {
			if m.BotID == prevBot {
				return prevBot, true, ""
			}
		}
	}
	return leadID, false, ""
}

// emitPickedLine posts the "X picked this up" system line; busy means the bot
// was already working and got the message as a steer.
func (s *server) emitPickedLine(ctx context.Context, userID, threadID string, b contracts.Bot, reason string, busy bool) {
	if s.orch == nil {
		return
	}
	text := b.Name + " picked this up"
	if busy {
		text = "Sent to " + b.Name + ", who is working on it"
	}
	if reason != "" {
		text += " — matches its " + reason
	}
	s.orch.EmitLine(ctx, userID, threadID, contracts.SystemLine{Line: contracts.LinePicked, Bots: []string{b.ID}, Text: text}, text)
}

// prevChannelBot is the bot that wrote the latest bot message in msgs when it
// is no older than window, else "".
func prevChannelBot(msgs []contracts.Message, now time.Time, window time.Duration) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.AuthorBotID == "" || m.Role == "user" {
			continue
		}
		if now.Sub(m.CreatedAt) <= window {
			return m.AuthorBotID
		}
		return ""
	}
	return ""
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
