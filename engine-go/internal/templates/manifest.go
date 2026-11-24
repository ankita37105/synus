// Package templates implements bot templates (Phase 5 of the bot-first plan):
// the open "synus.bot/v1" manifest, the secret scanner, export of a bot, the
// install of a template as a new bot, the built-in gallery (bot-templates/ at
// the repo root, embedded here) and the deterministic "New bot" proposal.
// Format and API: docs/specs/BOT-TEMPLATES.md.
package templates

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

// Limits (docs/specs/BOT-TEMPLATES.md "Manifest").
const (
	MaxFileBytes        = 256 << 10
	MaxName             = 40
	MaxLabel            = 24
	MaxDescription      = 280
	MaxAuthor           = 60
	MaxInstructions     = 8000
	MaxMemories         = 30
	MaxMemoryText       = 500
	MaxSkills           = 20
	MaxConnectors       = 12
	MaxRoutines         = 8
	MaxRoutineName      = 60
	MaxRoutinePrompt    = 2000
	MaxRoutineWhen      = 60
	maxSlug             = 48
	maxSkillOrConnector = 100
)

// Categories a template may declare ("" = none).
var Categories = []string{"General", "Sales", "Marketing", "Support", "Engineering", "Ops", "Personal"}

// Shapes are the bot avatar shapes (same set as httpapi bots).
var Shapes = []string{"orb", "square", "blob", "spark", "diamond", "hex", "petal", "ring"}

// Look is the bot's avatar.
type Look struct {
	Shape string `json:"shape"`
	Color int    `json:"color"`
}

// Memory is one playbook memory.
type Memory struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Routine is a suggested routine. It is always installed disabled.
type Routine struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	Cron   string `json:"cron"`
	When   string `json:"when,omitempty"`
	Quiet  bool   `json:"quiet,omitempty"`
}

// Manifest is a synus.bot/v1 template.
type Manifest struct {
	Format       string    `json:"format"`
	Slug         string    `json:"slug,omitempty"`
	Name         string    `json:"name"`
	Label        string    `json:"label,omitempty"`
	Description  string    `json:"description,omitempty"`
	Category     string    `json:"category,omitempty"`
	Author       string    `json:"author,omitempty"`
	Look         Look      `json:"look"`
	Instructions string    `json:"instructions"`
	Memories     []Memory  `json:"memories"`
	Skills       []string  `json:"skills"`
	Connectors   []string  `json:"connectors"`
	Routines     []Routine `json:"routines"`
}

// ErrInvalid wraps every validation error.
var ErrInvalid = errors.New("templates: invalid manifest")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

var (
	slugRe  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	idRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:-]*$`)
	cronFld = regexp.MustCompile(`^[0-9*/,\-A-Za-z?LW#]+$`)
)

// Parse decodes and normalises a manifest from JSON (unknown fields ignored).
func Parse(b []byte) (Manifest, error) {
	if len(b) > MaxFileBytes {
		return Manifest{}, invalid("file is larger than %d KB", MaxFileBytes>>10)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, invalid("not a JSON template: %v", err)
	}
	if err := m.Normalize(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// JSON encodes the manifest (indented, stable field order).
func (m Manifest) JSON() []byte {
	b, _ := json.MarshalIndent(m, "", "  ")
	return b
}

func runes(s string) int { return utf8.RuneCountInString(s) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Normalize trims fields, fills defaults (nil lists become empty, an unknown
// look falls back to orb / 1) and checks every limit.
func (m *Manifest) Normalize() error {
	m.Format = strings.TrimSpace(m.Format)
	if m.Format != contracts.TemplateFormat {
		return invalid("format must be %q", contracts.TemplateFormat)
	}
	m.Slug = strings.ToLower(strings.TrimSpace(m.Slug))
	if m.Slug != "" && (len(m.Slug) > maxSlug || !slugRe.MatchString(m.Slug)) {
		return invalid("slug must be lowercase letters, digits and dashes (max %d)", maxSlug)
	}
	m.Name = oneLine(m.Name)
	if m.Name == "" || runes(m.Name) > MaxName {
		return invalid("name must be 1 to %d characters", MaxName)
	}
	m.Label = oneLine(m.Label)
	if runes(m.Label) > MaxLabel {
		return invalid("label must be at most %d characters", MaxLabel)
	}
	m.Description = oneLine(m.Description)
	if runes(m.Description) > MaxDescription {
		return invalid("description must be at most %d characters", MaxDescription)
	}
	m.Author = oneLine(m.Author)
	if runes(m.Author) > MaxAuthor {
		return invalid("author must be at most %d characters", MaxAuthor)
	}
	m.Category = strings.TrimSpace(m.Category)
	if m.Category != "" {
		found := ""
		for _, c := range Categories {
			if strings.EqualFold(c, m.Category) {
				found = c
			}
		}
		if found == "" {
			return invalid("category must be one of %s", strings.Join(Categories, ", "))
		}
		m.Category = found
	}
	m.Look.Shape = strings.ToLower(strings.TrimSpace(m.Look.Shape))
	okShape := false
	for _, s := range Shapes {
		if s == m.Look.Shape {
			okShape = true
		}
	}
	if !okShape {
		m.Look.Shape = "orb"
	}
	if m.Look.Color < 1 || m.Look.Color > 10 {
		m.Look.Color = 1
	}
	m.Instructions = strings.TrimSpace(strings.ReplaceAll(m.Instructions, "\r\n", "\n"))
	if m.Instructions == "" || runes(m.Instructions) > MaxInstructions {
		return invalid("instructions must be 1 to %d characters", MaxInstructions)
	}

	if len(m.Memories) > MaxMemories {
		return invalid("at most %d memories", MaxMemories)
	}
	mems := make([]Memory, 0, len(m.Memories))
	for i, x := range m.Memories {
		x.Kind = strings.ToLower(strings.TrimSpace(x.Kind))
		if x.Kind == "" {
			x.Kind = contracts.MemNote
		}
		switch x.Kind {
		case contracts.MemFact, contracts.MemDecision, contracts.MemPreference, contracts.MemNote:
		default:
			return invalid("memories[%d]: kind must be fact, decision, preference or note", i)
		}
		x.Text = strings.TrimSpace(x.Text)
		if x.Text == "" {
			continue
		}
		if runes(x.Text) > MaxMemoryText {
			return invalid("memories[%d]: text must be at most %d characters", i, MaxMemoryText)
		}
		mems = append(mems, x)
	}
	m.Memories = mems

	var err error
	if m.Skills, err = cleanIDs("skills", m.Skills, MaxSkills, true); err != nil {
		return err
	}
	if m.Connectors, err = cleanIDs("connectors", m.Connectors, MaxConnectors, false); err != nil {
		return err
	}

	if len(m.Routines) > MaxRoutines {
		return invalid("at most %d routines", MaxRoutines)
	}
	rs := make([]Routine, 0, len(m.Routines))
	for i, r := range m.Routines {
		r.Name = oneLine(r.Name)
		r.Prompt = strings.TrimSpace(r.Prompt)
		r.Cron = oneLine(r.Cron)
		r.When = oneLine(r.When)
		if r.Name == "" || runes(r.Name) > MaxRoutineName {
			return invalid("routines[%d]: name must be 1 to %d characters", i, MaxRoutineName)
		}
		if r.Prompt == "" || runes(r.Prompt) > MaxRoutinePrompt {
			return invalid("routines[%d]: prompt must be 1 to %d characters", i, MaxRoutinePrompt)
		}
		if !ValidCron(r.Cron) {
			return invalid("routines[%d]: cron must have 5 fields", i)
		}
		if runes(r.When) > MaxRoutineWhen {
			return invalid("routines[%d]: when must be at most %d characters", i, MaxRoutineWhen)
		}
		rs = append(rs, r)
	}
	m.Routines = rs
	return nil
}

// ValidCron reports whether s looks like a 5-field cron expression.
func ValidCron(s string) bool {
	f := strings.Fields(s)
	if len(f) != 5 {
		return false
	}
	for _, x := range f {
		if !cronFld.MatchString(x) {
			return false
		}
	}
	return true
}

func cleanIDs(field string, in []string, max int, lower bool) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if lower {
			s = strings.ToLower(s)
		}
		if s == "" || seen[s] {
			continue
		}
		if len(s) > maxSkillOrConnector || !idRe.MatchString(s) {
			return nil, invalid("%s: %q is not a valid id", field, s)
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) > max {
		return nil, invalid("at most %d %s", max, field)
	}
	return out, nil
}

// Slugify makes a slug from a name ("Chief of Staff" -> "chief-of-staff").
func Slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
		if b.Len() >= maxSlug {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}
