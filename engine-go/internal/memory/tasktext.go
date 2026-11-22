package memory

import (
	"regexp"
	"strings"
	"unicode"
)

// Auto-saved task memories (contract 7.2): the hub saves what a run reported,
// but only when it is worth recalling later. A task summary is the run's final
// reply, so it carries chat (offers, questions back, remarks about the model)
// that would only add noise to every later run's context.

const (
	// TaskMemoryMaxChars caps an auto-saved task summary memory, prefix included.
	TaskMemoryMaxChars = 500
	// taskTitleRunes is how much of the task title goes into the prefix.
	taskTitleRunes = 60
)

// Unknown tool count: the hub did not see the whole run (e.g. it restarted).
const ToolStepsUnknown = -1

var (
	// Remarks about the model, its maker or its identity.
	chatterIdentity = regexp.MustCompile(`(?i)(\b(false|my|your|real|true|different) identity|(which|what) model (i|you)\b|` +
		`\bi (run|am running) on\b|underlying model|stale template|` +
		`\bi('| a)m (claude|gpt|qwen|gemini|llama|deepseek|minimax|an ai|a language model|an assistant)\b|` +
		`made by (anthropic|openai|google|alibaba|meta)\b|\bas an ai\b|` +
		`(part of|meant as) (a|the) test|was (this|that) (line|message) (a|part of)|injected rather than)`)
	// Offers and sign-offs aimed at the user.
	chatterOffer = regexp.MustCompile(`(?i)^\W*(if you('d)? (want|like|need|prefer|wish)|if that'?s|let me know|want me to|would you like|` +
		`shall i|should i|do you want|feel free|happy to (help|proceed|continue)|i can also|i could also|tell me (if|how|whether|what)|` +
		`just say|anything else)\b`)
	// Questions back to the user.
	chatterQuestion = regexp.MustCompile(`(?i)(\byou\b|\byour\b|^\W*(shall|should|can|could|do|would|want) i\b)`)
	// A decision or result worth keeping even when the run used no tools.
	decisionMarker = regexp.MustCompile(`(?i)\b(decided|decision|agreed|we('ll| will) (use|go with)|going with|chose|chosen|` +
		`from now on|the plan is|root cause|result:|outcome:|conclusion:|verdict:)`)
)

// TaskMemoryText returns the text to save for a task's report, or ok=false when
// it should not be saved. source is SourceTaskSummary or SourceMissionReport;
// toolSteps is how many tool steps (commands, file writes, helpers) the run
// made, or ToolStepsUnknown.
//
// Mission reports are kept as written. A task summary is cleaned of chatter,
// skipped when the run made no tool steps and the summary states no decision
// or result (a plain Q&A), and capped at TaskMemoryMaxChars.
func TaskMemoryText(source, title, text string, toolSteps int) (string, bool) {
	text = strings.TrimSpace(text)
	prefix := taskPrefix(title)
	if source == SourceMissionReport {
		if text == "" {
			return "", false
		}
		return prefix + text, true
	}
	text = strings.TrimSpace(strings.TrimSuffix(text, "[...trimmed]"))
	text = StripChatter(text)
	if text == "" {
		return "", false
	}
	if toolSteps == 0 && !decisionMarker.MatchString(text) {
		return "", false
	}
	room := TaskMemoryMaxChars - len([]rune(prefix))
	return prefix + clipAtBoundary(text, room), true
}

func taskPrefix(title string) string {
	title = strings.Join(strings.Fields(SanitizeLine(title)), " ")
	if title == "" {
		return ""
	}
	if r := []rune(title); len(r) > taskTitleRunes {
		title = strings.TrimRightFunc(string(r[:taskTitleRunes]), unicode.IsSpace) + "…"
	}
	return "Task \"" + title + "\": "
}

// StripChatter drops the sentences of a reply that talk about the model or its
// identity, offer more help, or ask the user something; the rest is kept as is.
func StripChatter(text string) string {
	var out []string
	blank := false
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			blank = len(out) > 0
			continue
		}
		var keep []string
		for _, s := range sentences(line) {
			if !isChatter(s) {
				keep = append(keep, s)
			}
		}
		if len(keep) == 0 {
			continue
		}
		kept := strings.Join(keep, " ")
		if lead := leadingSpace(line); lead != "" && !strings.HasPrefix(kept, lead) {
			kept = lead + strings.TrimLeftFunc(kept, unicode.IsSpace)
		}
		if blank {
			out = append(out, "")
			blank = false
		}
		out = append(out, strings.TrimRightFunc(kept, unicode.IsSpace))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func isChatter(s string) bool {
	t := strings.TrimSpace(s)
	core := strings.TrimSpace(strings.Trim(t, "()*_ "))
	if core == "" {
		return true
	}
	if chatterIdentity.MatchString(core) || chatterOffer.MatchString(core) {
		return true
	}
	return strings.HasSuffix(strings.TrimRight(core, ")*_ "), "?") && chatterQuestion.MatchString(core)
}

// sentences splits one line after ., ! or ? followed by a space (closing
// brackets and quotes stay with their sentence).
func sentences(line string) []string {
	r := []rune(line)
	var out []string
	start := 0
	for i := 0; i < len(r); i++ {
		if r[i] != '.' && r[i] != '!' && r[i] != '?' {
			continue
		}
		j := i + 1
		for j < len(r) && strings.ContainsRune(")]\"'*_”’", r[j]) {
			j++
		}
		if j < len(r) && r[j] == ' ' {
			out = append(out, string(r[start:j]))
			start = j + 1
			i = j
		}
	}
	if start < len(r) {
		out = append(out, string(r[start:]))
	}
	return out
}

func leadingSpace(s string) string {
	return s[:len(s)-len(strings.TrimLeftFunc(s, unicode.IsSpace))]
}

// clipAtBoundary cuts text to at most max runes (an ellipsis included), ending
// on a line or sentence when that keeps at least 60%, else on a word.
func clipAtBoundary(text string, max int) string {
	r := []rune(text)
	if max < 1 {
		return ""
	}
	if len(r) <= max {
		return text
	}
	cut := string(r[:max-1])
	floor := len(cut) * 6 / 10
	if i := strings.LastIndex(cut, "\n"); i >= floor {
		cut = cut[:i]
	} else if i := lastSentenceEnd(cut); i >= floor {
		cut = cut[:i]
	} else if i := strings.LastIndexFunc(cut, unicode.IsSpace); i >= floor {
		cut = cut[:i]
	}
	return strings.TrimRightFunc(cut, unicode.IsSpace) + "…"
}

func lastSentenceEnd(s string) int {
	best := -1
	for _, sep := range []string{". ", "! ", "? "} {
		if i := strings.LastIndex(s, sep); i >= 0 && i+1 > best {
			best = i + 1
		}
	}
	return best
}
