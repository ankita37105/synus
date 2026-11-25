package templates

import (
	"encoding/json"
	"hash/fnv"
	"strings"
	"unicode"

	"github.com/synus/hub/internal/contracts"
)

// The "New bot" interview: the default bot asks what the new bot should do,
// when, with which apps and what to call it; Propose turns the answers into a
// manifest. It is deterministic (no model call): it starts from the closest
// gallery starter and fills in the answers. The user reviews and edits the
// proposal before anything is created.

// Answers are the interview answers.
type Answers struct {
	Job  string   `json:"job"`
	When string   `json:"when,omitempty"` // on_request | morning | weekdays | weekly | free text
	Apps []string `json:"apps,omitempty"` // connector ids or app names
	Name string   `json:"name,omitempty"`
}

// MaxJob caps the job answer.
const MaxJob = 2000

// FindConnector resolves an app name or id to a catalog id.
type FindConnector func(q string) (id string, ok bool)

var stop = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true, "from": true,
	"into": true, "your": true, "you": true, "our": true, "all": true, "any": true, "every": true,
	"bot": true, "want": true, "need": true, "should": true, "would": true, "can": true, "help": true,
	"me": true, "my": true, "about": true, "keep": true, "make": true, "please": true, "who": true,
	"what": true, "when": true, "them": true, "they": true, "will": true, "get": true, "also": true,
	"then": true, "each": true, "day": true, "week": true, "daily": true, "weekly": true,
}

func words(s string) []string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	out := f[:0]
	for _, w := range f {
		if len(w) >= 3 && !stop[w] {
			out = append(out, strings.TrimSuffix(w, "s"))
		}
	}
	return out
}

// closest returns the gallery starter that shares the most words with job.
func closest(job string, list []Manifest) (Manifest, int) {
	jw := map[string]bool{}
	for _, w := range words(job) {
		jw[w] = true
	}
	best, bestScore := Manifest{}, 0
	for _, m := range list {
		score := 0
		for _, w := range words(m.Name + " " + m.Label) {
			if jw[w] {
				score += 3
			}
		}
		seen := map[string]bool{}
		for _, w := range words(m.Description + " " + m.Category) {
			if jw[w] && !seen[w] {
				score++
				seen[w] = true
			}
		}
		if score > bestScore {
			best, bestScore = m, score
		}
	}
	return best, bestScore
}

// scheduleFor maps the "when" answer to a cron and its human text.
func scheduleFor(when string) (cron, text string) {
	w := strings.ToLower(strings.TrimSpace(when))
	switch {
	case w == "" || w == "on_request" || strings.Contains(w, "ask") || strings.Contains(w, "request"):
		return "", ""
	case w == "weekdays" || strings.Contains(w, "weekday") || strings.Contains(w, "work day"):
		return "0 9 * * 1-5", "Weekdays at 9:00"
	case w == "weekly" || strings.Contains(w, "week") || strings.Contains(w, "monday"):
		return "0 9 * * 1", "Mondays at 9:00"
	case w == "morning" || strings.Contains(w, "morning") || strings.Contains(w, "daily") || strings.Contains(w, "every day"):
		return "0 8 * * *", "Every day at 8:00"
	case strings.Contains(w, "hour"):
		return "0 * * * *", "Every hour"
	case strings.Contains(w, "evening") || strings.Contains(w, "night"):
		return "0 18 * * *", "Every day at 18:00"
	}
	return "", ""
}

func titleFrom(job string) string {
	ws := words(job)
	if len(ws) > 3 {
		ws = ws[:3]
	}
	for i, w := range ws {
		ws[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	t := strings.Join(ws, " ")
	if t == "" {
		t = "New bot"
	}
	if runes(t) > MaxName {
		t = string([]rune(t)[:MaxName])
	}
	return strings.TrimSpace(t)
}

func lookFor(name string) Look {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(name)))
	v := h.Sum32()
	return Look{Shape: Shapes[v%uint32(len(Shapes))], Color: int(v/8%10) + 1}
}

// Propose builds a manifest from the interview answers. basedOn is the slug
// of the starter it began from ("" when none fit).
func Propose(a Answers, find FindConnector) (Manifest, string, error) {
	job := strings.TrimSpace(a.Job)
	if job == "" {
		return Manifest{}, "", invalid("say what the new bot should do")
	}
	if runes(job) > MaxJob {
		job = string([]rune(job)[:MaxJob])
	}
	list, _ := Gallery()
	base, score := closest(job, list)
	basedOn := ""
	if score >= 2 {
		basedOn = base.Slug
	} else {
		base = Manifest{}
	}

	name := oneLine(a.Name)
	if name == "" {
		if basedOn != "" {
			name = base.Name
		} else {
			name = titleFrom(job)
		}
	}
	if runes(name) > MaxName {
		name = string([]rune(name)[:MaxName])
	}

	var b strings.Builder
	b.WriteString("Your job, in the words of the person you work for:\n")
	b.WriteString(job)
	b.WriteString("\n\n")
	if basedOn != "" {
		b.WriteString(base.Instructions)
	} else {
		b.WriteString("How you work:\n" +
			"- Start by checking you understand the task; ask one short question when something important is unclear.\n" +
			"- Do the work step by step and keep a short note of what you did.\n" +
			"- Ask before anything that leaves the building: sending messages or email, posting, buying, deleting.\n" +
			"- Report back briefly: what you did, what you found, and what needs a decision.")
	}
	instr := b.String()
	if runes(instr) > MaxInstructions {
		instr = string([]rune(instr)[:MaxInstructions])
	}

	m := Manifest{
		Format:       contracts.TemplateFormat,
		Slug:         Slugify(name),
		Name:         name,
		Label:        base.Label,
		Description:  oneLine(job),
		Category:     base.Category,
		Author:       "",
		Look:         base.Look,
		Instructions: instr,
		Memories:     append([]Memory{}, base.Memories...),
		Skills:       append([]string{}, base.Skills...),
		Connectors:   []string{},
		Routines:     []Routine{},
	}
	if runes(m.Description) > MaxDescription {
		m.Description = string([]rune(m.Description)[:MaxDescription-1]) + "…"
	}
	if basedOn == "" || a.Name != "" {
		m.Look = lookFor(name)
	}

	if cron, when := scheduleFor(a.When); cron != "" {
		r := Routine{Name: "Scheduled check", Prompt: "Do your regular work now: " + oneLine(job), Cron: cron, When: when, Quiet: true}
		if len(base.Routines) > 0 {
			r.Name, r.Prompt, r.Quiet = base.Routines[0].Name, base.Routines[0].Prompt, base.Routines[0].Quiet
		}
		if runes(r.Prompt) > MaxRoutinePrompt {
			r.Prompt = string([]rune(r.Prompt)[:MaxRoutinePrompt])
		}
		m.Routines = append(m.Routines, r)
	}

	apps := a.Apps
	if len(apps) == 0 {
		apps = base.Connectors
	}
	seen := map[string]bool{}
	for _, app := range apps {
		app = strings.TrimSpace(app)
		if app == "" || strings.EqualFold(app, "none") {
			continue
		}
		id := ""
		if find != nil {
			id, _ = find(app)
		}
		if id != "" && !seen[id] && len(m.Connectors) < MaxConnectors {
			seen[id] = true
			m.Connectors = append(m.Connectors, id)
		}
	}
	if err := m.Normalize(); err != nil {
		return Manifest{}, "", err
	}
	return m, basedOn, nil
}

func routinesJSON(rs []Routine) []byte {
	if rs == nil {
		rs = []Routine{}
	}
	b, _ := json.Marshal(rs)
	return b
}
