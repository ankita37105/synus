package orch

import (
	"encoding/json"
	"regexp"
	"strings"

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
)

var planFence = regexp.MustCompile("(?s)```plan[ \t]*\r?\n(.*?)```")

var planLine = regexp.MustCompile(`^\s*(?:[-*]|\d+[.)])?\s*(?:\[\s*([A-Za-z_ -]*?)\s*\]|\(\s*([A-Za-z_ -]*?)\s*\))?\s*(.+)$`)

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
	for _, s := range in {
		title := clip(strings.Join(strings.Fields(s.Title), " "), planTitleMax)
		if title == "" {
			continue
		}
		out = append(out, contracts.PlanStep{Title: title, State: normPlanState(s.State),
			Note: clip(strings.Join(strings.Fields(s.Note), " "), planNoteMax)})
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
		state := m[1]
		if state == "" {
			state = m[2]
		}
		title, note, _ := strings.Cut(m[3], "|")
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
	return strings.TrimSpace(b.String())
}
