package connectortools

import (
	"strings"

	"github.com/synus/hub/internal/contracts"
)

// Blocked is a Verdict beyond Ask/Auto/HandOff: a bot's block list names the
// call. It is final (also under Bypass).
const Blocked Verdict = 3

// Decision sources (Decision.Source), the same words as contracts.ReviewBy*.
const (
	SourceBlockList = contracts.ReviewByBlockList
	SourceAllowList = contracts.ReviewByAllowList
	SourceRule      = "rule"
)

// alwaysAskWords mark tools that send, publish, pay, delete or merge. Such a
// call raises an approval card even when an allow entry or an auto rule covers
// it by phrase (only an entry naming the exact tool lifts that), and under
// Bypass.
var alwaysAskWords = []string{"send", "publish", "post", "pay", "charge", "transfer", "delete", "remove", "merge", "destroy"}

// AlwaysAsk reports whether the tool belongs to an always-ask class. It is
// deliberately conservative: for a remote MCP tool ("label__remote") the
// remote part is checked, for built-ins the whole name.
func AlwaysAsk(toolName string) bool {
	n := strings.ToLower(toolName)
	if i := strings.Index(n, "__"); i > 0 {
		n = n[i+2:]
	}
	for _, w := range alwaysAskWords {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// DecideInput is one side-effect call to decide.
type DecideInput struct {
	Tool  string // tool name ("gmail_send", "github__merge_pr", "terminal")
	Rules []contracts.Rule
	Allow []string // bot allow list
	Block []string // bot block list
	// Text is the call's own text (a terminal command) for node tools. Allow and
	// block entries are matched against it as well as against the tool name.
	Text string
}

// Decision is the outcome of DecideFor.
type Decision struct {
	Verdict Verdict
	Source  string // SourceBlockList | SourceAllowList | SourceRule | "" (no rule spoke)
	Entry   string // the allow/block entry or rule action that decided
	// AlwaysAsk is set when an Auto verdict was lifted to Ask because the tool
	// is in an always-ask class.
	AlwaysAsk bool
}

// DecideFor applies steps 2-4 of the decision order: the block list (final),
// the user's hand_off rules, then the allow list and auto rules, with the
// always-ask exception.
func DecideFor(in DecideInput) Decision {
	label, remote := splitLabel(in.Tool)
	for _, e := range in.Block {
		if entryMatches(e, in.Tool, label, remote, in.Text, true) {
			return Decision{Verdict: Blocked, Source: SourceBlockList, Entry: e}
		}
	}
	// The user's own permission rules keep their pre-Phase-4 meaning: an
	// auto rule runs the tool (no always-ask lift), so saved rules never
	// start asking again. The lift applies to the per-bot allow list only.
	rd := decideRules(in.Rules, in.Tool, false)
	switch {
	case rd.Verdict == HandOff, rd.Verdict == Auto:
		return rd
	case rd.Source == SourceRule && rd.Verdict == Ask:
		return Decision{Verdict: Ask, Source: SourceRule} // an explicit ask beats an allow entry
	}
	src, entry, exact := "", "", false
	for _, e := range in.Allow {
		if entryMatches(e, in.Tool, label, remote, in.Text, false) {
			if src == "" {
				src, entry = SourceAllowList, e
			}
			if hasExactName(e, in.Tool) {
				exact = true
			}
		}
	}
	if src == "" {
		return Decision{Verdict: Ask}
	}
	if AlwaysAsk(in.Tool) && !exact {
		return Decision{Verdict: Ask, Source: src, Entry: entry, AlwaysAsk: true}
	}
	return Decision{Verdict: Auto, Source: src, Entry: entry}
}

func splitLabel(toolName string) (label, remote string) {
	if i := strings.Index(toolName, "__"); i > 0 {
		return toolName[:i], toolName[i+2:]
	}
	return "", ""
}

// hasExactName: the entry or rule text names the tool itself (its exact name,
// any case or separators), not just an action phrase.
func hasExactName(entry, toolName string) bool {
	t := norm(toolName)
	return t != "" && !strings.Contains(entry, "*") && strings.Contains(" "+norm(entry)+" ", " "+t+" ")
}

// entryMatches reports whether an allow/block entry covers the call. Entries
// match like permission rules (exact tool name or a known phrase; block also
// matches a bare connector label), plus simple globs on the tool name
// ("github__*") and, for node tools, on the call text ("rm -rf *").
func entryMatches(entry, toolName, label, remote, text string, block bool) bool {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return false
	}
	if strings.Contains(entry, "*") {
		if globMatch(strings.ToLower(entry), strings.ToLower(toolName)) {
			return true
		}
		if text != "" {
			t := strings.ToLower(strings.Join(strings.Fields(text), " "))
			e := strings.ToLower(strings.Join(strings.Fields(entry), " "))
			if globMatch(e, t) || (block && globMatch("*"+e, t)) {
				return true
			}
		}
		return false
	}
	strong, weak := ruleMatches(entry, toolName, label, remote)
	if strong || (block && weak) {
		return true
	}
	if text != "" {
		t := " " + norm(text) + " "
		e := norm(entry)
		if e != "" {
			if block {
				return strings.Contains(t, " "+e+" ")
			}
			return strings.HasPrefix(t, " "+e+" ") || t == " "+e+" "
		}
	}
	return false
}

// globMatch matches s against pattern where * matches any run of characters.
func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}

// decideRules applies the user's permission rules only (see Decide). With
// lift set, an auto verdict whose rule does not name the exact tool becomes
// Ask for an always-ask tool.
func decideRules(rules []contracts.Rule, toolName string, lift bool) Decision {
	label, remote := splitLabel(toolName)
	auto, ask, entry, exact := false, false, "", false
	for _, r := range rules {
		strong, weak := ruleMatches(r.Action, toolName, label, remote)
		if !strong && !weak {
			continue
		}
		switch r.Mode {
		case "hand_off":
			return Decision{Verdict: HandOff, Source: SourceRule, Entry: r.Action}
		case "auto":
			if strong {
				auto, entry = true, r.Action
				if hasExactName(r.Action, toolName) {
					exact = true
				}
			}
		default: // ask, when_told, unknown: an explicit "ask" overrides auto
			ask = true
		}
	}
	switch {
	case ask:
		return Decision{Verdict: Ask, Source: SourceRule}
	case auto:
		if lift && AlwaysAsk(toolName) && !exact {
			return Decision{Verdict: Ask, Source: SourceRule, Entry: entry, AlwaysAsk: true}
		}
		return Decision{Verdict: Auto, Source: SourceRule, Entry: entry}
	}
	return Decision{Verdict: Ask}
}
