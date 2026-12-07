package templates

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/synus/hub/internal/contracts"
)

// Routines is the optional routines backend (Phase 2). Without it, export
// carries no routines and install records the suggested routines on the
// install row instead of creating them.
type Routines interface {
	// BotRoutines lists the bot's routines as template routines.
	BotRoutines(ctx context.Context, userID, botID string) ([]Routine, error)
	// CreateDisabled creates r for the bot, DISABLED, and returns its id.
	CreateDisabled(ctx context.Context, userID, botID string, r Routine) (string, error)
}

// Service exports and installs templates. Bots and Templates are required;
// everything else is optional.
type Service struct {
	Bots      contracts.BotStore
	Templates contracts.TemplateStore
	Memory    contracts.MemoryStore // nil: no playbook memories
	Routines  Routines              // nil: routines are not created (see Routines)
	// SkillKnown reports whether a skill slug exists (nil = every slug is known).
	SkillKnown func(slug string) bool
	// CatalogName returns a connector catalog entry's display name.
	CatalogName func(id string) (string, bool)
	// Connected returns the catalog ids the user has connected.
	Connected func(ctx context.Context, userID string) (map[string]bool, error)
	// Servers returns the user's server ids and names (scrubbed on export).
	Servers func(ctx context.Context, userID string) (ids, names []string)
}

// SecretError refuses an export that holds a hard secret.
type SecretError struct{ Findings []Finding }

func (e *SecretError) Error() string {
	parts := make([]string, 0, len(e.Findings))
	for _, f := range e.Findings {
		parts = append(parts, f.Field+": "+f.Reason)
	}
	return "this bot has something that looks like a secret (" + strings.Join(parts, "; ") + ")"
}

// Memory tags.
const (
	TagPlaybook  = "playbook"
	tagBotPrefix = "bot:"
	tagTplPrefix = "template:"
	// MemSourceTemplate marks imported memories (agent-level trust: never
	// supersedes anything the user wrote).
	MemSourceTemplate = "template"
)

// skillsLine is appended to installed instructions so the bot knows which
// skills to reach for, and parsed back on export.
const skillsPrefix = "Skills to prefer: "

var skillsFooterRe = regexp.MustCompile(`\n*---\nSkills to prefer: ([^\n]*)\s*$`)

// splitSkillsFooter removes the footer and returns its skills.
func splitSkillsFooter(instr string) (string, []string) {
	m := skillsFooterRe.FindStringSubmatchIndex(instr)
	if m == nil {
		return instr, nil
	}
	var skills []string
	for _, s := range strings.Split(instr[m[2]:m[3]], ",") {
		if s = strings.TrimSpace(s); s != "" {
			skills = append(skills, s)
		}
	}
	return strings.TrimRight(instr[:m[0]], "\n "), skills
}

// BotInstructions is what a bot started from m runs with: the template's
// instructions, then the caller's own part of the work (extra, may be empty),
// then the template's skills footer. Over the cap, extra is cut first.
func BotInstructions(m Manifest, extra string) string {
	instr := strings.TrimSpace(m.Instructions)
	if extra = strings.TrimSpace(extra); extra != "" {
		joined := instr + "\n\nYour part of the team's work:\n" + extra
		if room := MaxInstructions - runes(joined); room < 0 {
			r := []rune(extra)
			if keep := len(r) + room; keep > 0 {
				joined = instr + "\n\nYour part of the team's work:\n" + string(r[:keep])
			} else {
				joined = instr
			}
		}
		instr = joined
	}
	return withSkillsFooter(instr, m.Skills)
}

func withSkillsFooter(instr string, skills []string) string {
	if len(skills) == 0 {
		return instr
	}
	out := instr + "\n\n---\n" + skillsPrefix + strings.Join(skills, ", ")
	if runes(out) > MaxInstructions {
		return instr
	}
	return out
}

// ExportOptions are the share-flow choices (all optional).
type ExportOptions struct {
	MemoryIDs   []string // explicit playbook memories; nil = tagged ones
	Skills      []string // nil = from the instructions footer / last install
	Connectors  []string // nil = from the last install
	Routines    *bool    // nil = true
	Description *string
	Category    *string
}

// Export builds the manifest of a bot, scans it and saves it (re-export
// updates the bot's existing template). On a hard secret it returns a
// *SecretError and saves nothing. The returned findings are what was stripped.
func (s *Service) Export(ctx context.Context, userID, botID string, opt ExportOptions) (contracts.SavedTemplate, Manifest, []Finding, error) {
	bot, err := s.Bots.GetBot(ctx, userID, botID)
	if err != nil {
		return contracts.SavedTemplate{}, Manifest{}, nil, err
	}
	// One template per bot: re-export updates it (same id, same link) and
	// keeps the earlier share choices unless new ones are given.
	list, err := s.Templates.ListTemplates(ctx, userID)
	if err != nil {
		return contracts.SavedTemplate{}, Manifest{}, nil, err
	}
	var prev *contracts.SavedTemplate
	for i := range list {
		if list[i].BotID == bot.ID {
			prev = &list[i]
			break
		}
	}
	if prev != nil {
		if pm, err := Parse(prev.Manifest); err == nil {
			if opt.Skills == nil && pm.Skills != nil {
				opt.Skills = pm.Skills
			}
			if opt.Connectors == nil {
				opt.Connectors = pm.Connectors
			}
			if opt.Description == nil {
				opt.Description = &pm.Description
			}
			if opt.Category == nil {
				opt.Category = &pm.Category
			}
		}
	}
	m, err := s.build(ctx, userID, bot, opt)
	if err != nil {
		return contracts.SavedTemplate{}, Manifest{}, nil, err
	}
	var so ScanOptions
	if s.Servers != nil {
		so.ServerIDs, so.ServerNames = s.Servers(ctx, userID)
	}
	if bot.NodeID != "" && bot.NodeID != "cloud" {
		so.ServerIDs = append(so.ServerIDs, bot.NodeID)
	}
	findings := Scan(&m, so)
	if HasHard(findings) {
		return contracts.SavedTemplate{}, Manifest{}, nil, &SecretError{Findings: OnlyHard(findings)}
	}
	if err := m.Normalize(); err != nil {
		return contracts.SavedTemplate{}, Manifest{}, nil, err
	}
	body := m.JSON()
	if prev != nil {
		t, err := s.Templates.UpdateTemplateManifest(ctx, userID, prev.ID, m.Name, body)
		return t, m, findings, err
	}
	t, err := s.Templates.CreateTemplate(ctx, contracts.SavedTemplate{UserID: userID, BotID: bot.ID, Name: m.Name, Manifest: body})
	return t, m, findings, err
}

func (s *Service) build(ctx context.Context, userID string, bot contracts.Bot, opt ExportOptions) (Manifest, error) {
	instr, footerSkills := splitSkillsFooter(bot.Instructions)
	if strings.TrimSpace(instr) == "" {
		return Manifest{}, invalid("the bot has no instructions yet; write its job first")
	}
	m := Manifest{
		Format:       contracts.TemplateFormat,
		Slug:         Slugify(bot.Name),
		Name:         bot.Name,
		Label:        bot.Label,
		Look:         Look{Shape: bot.Avatar.Shape, Color: bot.Avatar.Color},
		Instructions: instr,
		Memories:     []Memory{},
		Routines:     []Routine{},
	}
	if runes(m.Instructions) > MaxInstructions {
		m.Instructions = string([]rune(m.Instructions)[:MaxInstructions])
	}
	if opt.Description != nil {
		m.Description = *opt.Description
	}
	if opt.Category != nil {
		m.Category = *opt.Category
	}

	var last *contracts.TemplateInstall
	if ins, err := s.Templates.ListTemplateInstalls(ctx, userID, bot.ID); err == nil && len(ins) > 0 {
		last = &ins[0]
		if m.Description == "" && opt.Description == nil {
			if g, ok := GalleryTemplate(last.Ref); ok && last.Source == contracts.TemplateSourceGallery {
				m.Description, m.Category = g.Description, firstNonEmpty(m.Category, g.Category)
			}
		}
	}
	switch {
	case opt.Skills != nil:
		m.Skills = opt.Skills
	case footerSkills != nil:
		m.Skills = footerSkills
	case last != nil:
		m.Skills = last.Skills
	}
	switch {
	case opt.Connectors != nil:
		m.Connectors = opt.Connectors
	case last != nil:
		m.Connectors = last.Connectors
	}

	if s.Memory != nil {
		mems, err := s.playbook(ctx, userID, bot.ID, opt.MemoryIDs)
		if err != nil {
			return Manifest{}, err
		}
		m.Memories = mems
	}
	if (opt.Routines == nil || *opt.Routines) && s.Routines != nil {
		rs, err := s.Routines.BotRoutines(ctx, userID, bot.ID)
		if err != nil {
			return Manifest{}, err
		}
		if len(rs) > MaxRoutines {
			rs = rs[:MaxRoutines]
		}
		m.Routines = rs
	}
	return m, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func hasTag(tags []string, t string) bool {
	for _, x := range tags {
		if strings.EqualFold(x, t) {
			return true
		}
	}
	return false
}

func exportableKind(k string) bool {
	switch k {
	case contracts.MemFact, contracts.MemDecision, contracts.MemPreference, contracts.MemNote:
		return true
	}
	return false // results and files are never exported
}

// playbook picks the memories to export: the explicit ids (must be the
// user's, current and of an exportable kind) or the current memories tagged
// "playbook" + "bot:<id>".
func (s *Service) playbook(ctx context.Context, userID, botID string, ids []string) ([]Memory, error) {
	out := []Memory{}
	if ids != nil {
		for _, id := range ids {
			mem, err := s.Memory.GetMemory(ctx, userID, id)
			if errors.Is(err, contracts.ErrNotFound) {
				return nil, invalid("memory %s not found", id)
			}
			if err != nil {
				return nil, err
			}
			if mem.ValidTo != 0 || !exportableKind(mem.Kind) {
				continue
			}
			out = append(out, Memory{Kind: mem.Kind, Text: mem.Text})
			if len(out) == MaxMemories {
				break
			}
		}
		return out, nil
	}
	list, err := s.Memory.ListMemories(ctx, userID, contracts.MemoryList{Limit: 500})
	if err != nil {
		return nil, err
	}
	for _, mem := range list {
		if !hasTag(mem.Tags, TagPlaybook) || !hasTag(mem.Tags, tagBotPrefix+botID) || !exportableKind(mem.Kind) {
			continue
		}
		t := mem.Text
		if runes(t) > MaxMemoryText {
			t = string([]rune(t)[:MaxMemoryText])
		}
		out = append(out, Memory{Kind: mem.Kind, Text: t})
		if len(out) == MaxMemories {
			break
		}
	}
	return out, nil
}

// ConnectorInfo is one connector a template asks for.
type ConnectorInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Connected bool   `json:"connected"`
	Known     bool   `json:"known"`
}

// Review is what the install review shows (nothing is created).
type Review struct {
	Manifest      Manifest        `json:"manifest"`
	Source        string          `json:"source"`
	Connectors    []ConnectorInfo `json:"connectors"`
	UnknownSkills []string        `json:"unknown_skills"`
	Stripped      []Finding       `json:"stripped"`
	Warnings      []string        `json:"warnings"`
}

// Review normalises and scans an incoming manifest (redacting anything
// secret or personal) and resolves its skills and connectors.
func (s *Service) Review(ctx context.Context, userID string, m Manifest, source string) (Review, error) {
	if err := m.Normalize(); err != nil {
		return Review{}, err
	}
	m = m.clone()
	stripped := Scan(&m, ScanOptions{})
	if err := m.Normalize(); err != nil {
		return Review{}, err
	}
	r := Review{Manifest: m, Source: source, Connectors: []ConnectorInfo{}, UnknownSkills: []string{}, Stripped: stripped, Warnings: []string{}}
	if r.Stripped == nil {
		r.Stripped = []Finding{}
	}
	if len(stripped) > 0 {
		r.Warnings = append(r.Warnings, "Some text was removed because it looked like a secret or personal data.")
	}
	for _, sk := range m.Skills {
		if s.SkillKnown != nil && !s.SkillKnown(sk) {
			r.UnknownSkills = append(r.UnknownSkills, sk)
		}
	}
	if len(r.UnknownSkills) > 0 {
		r.Warnings = append(r.Warnings, "Some skills are not on this hub; the bot will work without them.")
	}
	var conn map[string]bool
	if s.Connected != nil {
		var err error
		if conn, err = s.Connected(ctx, userID); err != nil {
			return Review{}, err
		}
	}
	for _, id := range m.Connectors {
		ci := ConnectorInfo{ID: id, Name: id, Connected: conn[id]}
		if s.CatalogName != nil {
			if n, ok := s.CatalogName(id); ok {
				ci.Name, ci.Known = n, true
			}
		}
		if !ci.Known {
			r.Warnings = appendOnce(r.Warnings, "Some connectors are not in this hub's catalog.")
		}
		r.Connectors = append(r.Connectors, ci)
	}
	if len(m.Routines) > 0 {
		r.Warnings = append(r.Warnings, "Routines are added switched off. Turn them on when you are ready.")
	}
	return r, nil
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// RoutineResult is one suggested routine after install.
type RoutineResult struct {
	Name    string `json:"name"`
	Cron    string `json:"cron"`
	When    string `json:"when,omitempty"`
	Enabled bool   `json:"enabled"`
	Created bool   `json:"created"`
	ID      string `json:"id,omitempty"`
}

// InstallResult is what Install returns (the review plus what was created).
type InstallResult struct {
	Review
	Bot               contracts.Bot   `json:"-"`
	InstallID         string          `json:"install_id"`
	MemoriesAdded     int             `json:"memories_added"`
	Routines          []RoutineResult `json:"routines"`
	MissingConnectors []ConnectorInfo `json:"missing_connectors"`
}

// Install creates a bot from m: its playbook memories (tagged, source
// "template"), its routines DISABLED (when the hub has routines) and an
// install record. name, when set, overrides the template's name.
func (s *Service) Install(ctx context.Context, userID string, m Manifest, source, ref, name string) (InstallResult, error) {
	return s.install(ctx, userID, m, source, ref, name, "")
}

// install is Install with an optional folder for the new bot.
func (s *Service) install(ctx context.Context, userID string, m Manifest, source, ref, name, folderID string) (InstallResult, error) {
	rv, err := s.Review(ctx, userID, m, source)
	if err != nil {
		return InstallResult{}, err
	}
	m = rv.Manifest
	if n := oneLine(name); n != "" {
		if runes(n) > MaxName {
			return InstallResult{}, invalid("name must be 1 to %d characters", MaxName)
		}
		m.Name = n
	}
	bot, err := s.Bots.CreateBot(ctx, contracts.Bot{
		UserID:       userID,
		FolderID:     folderID,
		Name:         m.Name,
		Label:        m.Label,
		Instructions: withSkillsFooter(m.Instructions, m.Skills),
		Avatar:       contracts.BotAvatar{Shape: m.Look.Shape, Color: m.Look.Color},
		Notify:       true,
		MemoryPolicy: contracts.MemorySharedPrivate,
	})
	if err != nil {
		return InstallResult{}, err
	}
	res := InstallResult{Review: rv, Bot: bot, Routines: []RoutineResult{}, MissingConnectors: []ConnectorInfo{}}
	res.Manifest = m

	if s.Memory != nil {
		tplTag := tagTplPrefix + firstNonEmpty(m.Slug, Slugify(m.Name))
		for _, mem := range m.Memories {
			_, _, err := s.Memory.AddMemory(ctx, contracts.Memory{
				UserID: userID, Kind: mem.Kind, Text: mem.Text, Importance: 3,
				Tags:   []string{TagPlaybook, tagBotPrefix + bot.ID, tplTag},
				Source: MemSourceTemplate,
			})
			if err != nil {
				return res, fmt.Errorf("adding memories: %w", err)
			}
			res.MemoriesAdded++
		}
	}
	for _, r := range m.Routines {
		rr := RoutineResult{Name: r.Name, Cron: r.Cron, When: r.When}
		if s.Routines != nil {
			id, err := s.Routines.CreateDisabled(ctx, userID, bot.ID, r)
			if err != nil {
				return res, fmt.Errorf("adding routine %q: %w", r.Name, err)
			}
			rr.Created, rr.ID = true, id
		}
		res.Routines = append(res.Routines, rr)
	}
	for _, c := range rv.Connectors {
		if !c.Connected {
			res.MissingConnectors = append(res.MissingConnectors, c)
		}
	}
	in, err := s.Templates.AddTemplateInstall(ctx, contracts.TemplateInstall{
		UserID: userID, BotID: bot.ID, Source: source, Ref: ref, Name: m.Name,
		Skills: m.Skills, Connectors: m.Connectors, Routines: routinesJSON(m.Routines),
	})
	if err != nil {
		return res, err
	}
	res.InstallID = in.ID
	return res, nil
}
