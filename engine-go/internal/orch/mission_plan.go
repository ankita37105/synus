package orch

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

// Mission plan: the agent keeps a short step list for its mission. It reports
// it either as the structured MissionReport.Plan or as a fenced ```plan block
// in the report text (the least invasive path: the node's synus-mission
// command and the wire format stay as they are; the report text is already
// the agent's channel). Block lines: "- [state] title | note" or a JSON array
// of {title,state,note}. The block is cut from the stored report text.

const (
	planTitleMax = 160
	planNoteMax  = 240
	// planTotalMax caps the rendered plan (runes) so it always fits the prompt budget.
	planTotalMax = 2000
)

var planFence = regexp.MustCompile("(?s)```plan[ \t]*\r?\n(.*?)(?:```|\\z)")

var planLine = regexp.MustCompile(`^\s*(?:[-*]|\d+[.)])?\s*(\[[^\]]*\]|\([^)]*\))?\s*(.+)$`)

// isPlanState reports whether a bracketed word is a state marker (not part of
// the title like "(Backend) wire the API").
func isPlanState(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "x", ">", "!", "pending", "todo", "to do", "to-do", "open", "queued", "planned", "next",
		"done", "complete", "completed", "finished",
		"running", "doing", "active", "in progress", "in_progress", "in-progress", "wip", "now",
		"blocked", "stuck":
		return true
	}
	return false
}

// normPlanState maps free-form state words onto the four plan states.
func normPlanState(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "x", "done", "complete", "completed", "finished":
		return contracts.StepDone
	case "running", "doing", "active", "in progress", "in_progress", "in-progress", "wip", "now", ">":
		return contracts.StepRunning
	case "blocked", "stuck", "!":
		return contracts.StepBlocked
	}
	return contracts.StepPending
}

// CleanPlan trims, clips and caps a plan; nil when no step has a title.
func CleanPlan(in []contracts.PlanStep) []contracts.PlanStep {
	out := []contracts.PlanStep{}
	total := 0
	for _, s := range in {
		title := clip(strings.Join(strings.Fields(s.Title), " "), planTitleMax)
		if title == "" {
			continue
		}
		note := clip(strings.Join(strings.Fields(s.Note), " "), planNoteMax)
		st := normPlanState(s.State)
		// Rendered line is "- [state] title | note"; keep the total bounded.
		fixed := utf8.RuneCountInString(st) + 6
		room := planTotalMax - total - fixed
		if room < 1 {
			break
		}
		title = clip(title, room)
		room -= utf8.RuneCountInString(title)
		if room > 4 && note != "" {
			note = clip(note, room-3)
		} else {
			note = ""
		}
		total += fixed + utf8.RuneCountInString(title)
		if note != "" {
			total += 3 + utf8.RuneCountInString(note)
		}
		out = append(out, contracts.PlanStep{Title: title, State: st, Note: note})
		if len(out) == contracts.MaxPlanSteps {
			break
		}
	}
	return out
}

// ParsePlan cuts the first fenced ```plan block out of text. It returns the
// text without the block and the parsed plan; found=false (text unchanged)
// when there is no block. An empty block gives found=true and an empty plan
// (the agent cleared its plan).
func ParsePlan(text string) (rest string, plan []contracts.PlanStep, found bool) {
	loc := planFence.FindStringSubmatchIndex(text)
	if loc == nil {
		return text, nil, false
	}
	body := strings.TrimSpace(text[loc[2]:loc[3]])
	rest = strings.TrimSpace(text[:loc[0]] + text[loc[1]:])
	if strings.HasPrefix(body, "[") {
		var steps []contracts.PlanStep
		if json.Unmarshal([]byte(body), &steps) == nil {
			return rest, CleanPlan(steps), true
		}
	}
	var steps []contracts.PlanStep
	for _, ln := range strings.Split(body, "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		m := planLine.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		state, rest := "", m[2]
		if br := m[1]; br != "" {
			if inner := br[1 : len(br)-1]; isPlanState(inner) {
				state = inner
			} else {
				rest = br + " " + rest
			}
		}
		title, note, _ := strings.Cut(rest, "|")
		steps = append(steps, contracts.PlanStep{Title: title, State: state, Note: note})
	}
	return rest, CleanPlan(steps), true
}

// planForPrompt renders the plan for the run instructions ("" when empty).
func planForPrompt(p []contracts.PlanStep) string {
	var b strings.Builder
	for _, s := range p {
		b.WriteString("- [" + s.State + "] " + s.Title)
		if s.Note != "" {
			b.WriteString(" | " + s.Note)
		}
		b.WriteByte('\n')
	}
	return clip(b.String(), planTotalMax+200)
}
