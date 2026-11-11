package connectortools

import (
	"strings"
	"unicode"

	"github.com/synus/hub/internal/contracts"
)

// Verdict is what the user's permission rules say about one side-effect call.
type Verdict int

const (
	// Ask: no rule allows it silently; the user must approve this call.
	Ask Verdict = iota
	// Auto: a rule with mode "auto" covers the tool; run it without asking.
	Auto
	// HandOff: a rule with mode "hand_off" covers the tool; the agent must not
	// do it and tells the user to do it themselves.
	HandOff
)

// toolPhrases maps each built-in side-effect tool to the plain-language
// phrases a rule may use for it. Matching is deliberately conservative: a rule
// must mention the exact tool name or one of these phrases.
var toolPhrases = map[string][]string{
	"gmail_send": {"send email", "send emails", "send an email", "send mail", "send gmail",
		"sending email", "sending emails", "email on my behalf", "send messages from gmail"},
	"calendar_create_event": {"create calendar event", "create calendar events", "add calendar event",
		"add calendar events", "add to my calendar", "add events to my calendar", "create event", "create events",
		"schedule meeting", "schedule meetings", "schedule events", "create meetings"},
	"calendar_update_event": {"update calendar event", "update calendar events", "edit calendar event",
		"edit calendar events", "change calendar event", "change calendar events", "update event", "update events",
		"reschedule meetings", "reschedule events", "reschedule meeting"},
	"drive_upload": {"upload to drive", "upload files to drive", "upload to google drive", "upload files to google drive",
		"upload file to google drive", "upload file to drive", "save to drive", "save files to drive",
		"save to google drive", "save files to google drive"},
	"github_create_issue": {"create issue", "create issues", "open issue", "open issues", "file issue", "file issues",
		"create github issue", "create github issues", "open github issues"},
	"github_comment": {"comment on issue", "comment on issues", "comment on pull request", "comment on pull requests",
		"comment on pr", "comment on prs", "comment on github", "post github comments", "github comment", "github comments"},
}

// Decide applies the rules to a call of tool (side-effect tools only; the
// caller skips read-only tools). The most restrictive matching rule wins:
// hand_off, then ask / when_told (both mean ask), then auto. No match: Ask.
// A rule that only names an MCP connector's label (the part before "__")
// can restrict (hand_off / ask) every tool of that connector but never
// auto-approves one: an auto rule must name the specific tool or an action.
func Decide(rules []contracts.Rule, toolName string) Verdict {
	label, remote := "", ""
	if i := strings.Index(toolName, "__"); i > 0 {
		label, remote = toolName[:i], toolName[i+2:]
	}
	auto, ask := false, false
	for _, r := range rules {
		strong, weak := ruleMatches(r.Action, toolName, label, remote)
		if !strong && !weak {
			continue
		}
		switch r.Mode {
		case "hand_off":
			return HandOff
		case "auto":
			if strong {
				auto = true
			}
		default: // ask, when_told, unknown: an explicit "ask" overrides auto
			ask = true
		}
	}
	if ask {
		return Ask
	}
	if auto {
		return Auto
	}
	return Ask
}

// ruleMatches reports whether the rule names the tool specifically (strong)
// or only its connector label (weak).
func ruleMatches(action, toolName, label, remote string) (strong, weak bool) {
	text := " " + norm(action) + " "
	if strings.TrimSpace(text) == "" {
		return false, false
	}
	has := func(phrase string) bool {
		p := norm(phrase)
		return p != "" && strings.Contains(text, " "+p+" ")
	}
	if has(toolName) {
		return true, false
	}
	if label != "" {
		if has(label) {
			// "<label> <tool>" in any order, or an explicit "all <label> tools".
			if has(remote) || has("all "+label+" tools") || has("every "+label+" tool") || has("any "+label+" tool") {
				return true, false
			}
			return false, true
		}
		return false, false
	}
	for _, p := range toolPhrases[toolName] {
		if has(p) {
			return true, false
		}
	}
	return false, false
}

// norm lower-cases s and collapses every run of non-alphanumerics into one space.
func norm(s string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}
