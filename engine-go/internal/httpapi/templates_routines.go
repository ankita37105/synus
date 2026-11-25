package httpapi

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch/routinesched"
	"github.com/synus/hub/internal/templates"
)

// quietHint is appended to a template routine marked quiet: the bot's run reports "[quiet]" when it
// has nothing worth posting, and the hub then only records the run (Phase 2 routines).
const quietHint = "If there is nothing worth reporting, reply exactly [quiet]."

// templateRoutines connects template export/install (Phase 5) to the hub's routines store
// (Phase 2). Installed routines are always created disabled.
type templateRoutines struct {
	s  *server
	rs contracts.RoutineStore
}

// templateRoutinesFor returns the routines backend for templates: the one wired in Deps, else
// the store's own routines, else nil (templates then record suggested routines without creating them).
func (s *server) templateRoutinesFor() templates.Routines {
	if s.deps.TemplateRoutines != nil {
		return s.deps.TemplateRoutines
	}
	if rs, ok := s.deps.Store.(contracts.RoutineStore); ok {
		return &templateRoutines{s: s, rs: rs}
	}
	return nil
}

func (t *templateRoutines) BotRoutines(ctx context.Context, userID, botID string) ([]templates.Routine, error) {
	list, err := t.rs.ListRoutines(ctx, userID, botID)
	if err != nil {
		return nil, err
	}
	out := make([]templates.Routine, 0, len(list))
	for _, r := range list {
		if len(r.Schedules) == 0 {
			continue // a template routine needs a schedule
		}
		prompt := strings.TrimSpace(r.Instruction)
		quiet := strings.Contains(prompt, "[quiet]")
		prompt = strings.TrimSpace(strings.TrimSuffix(prompt, quietHint))
		if prompt == "" {
			continue
		}
		if p := []rune(prompt); len(p) > templates.MaxRoutinePrompt {
			prompt = string(p[:templates.MaxRoutinePrompt])
		}
		name := r.Name
		if n := []rune(name); len(n) > templates.MaxRoutineName {
			name = string(n[:templates.MaxRoutineName])
		}
		out = append(out, templates.Routine{Name: name, Prompt: prompt, Cron: r.Schedules[0].Cron, Quiet: quiet})
	}
	return out, nil
}

func (t *templateRoutines) CreateDisabled(ctx context.Context, userID, botID string, r templates.Routine) (string, error) {
	sch, err := routinesched.Validate([]contracts.RoutineSchedule{{Cron: strings.TrimSpace(r.Cron)}})
	if err != nil {
		return "", fmt.Errorf("schedule %q: %w", r.Cron, err)
	}
	existing, err := t.rs.ListRoutines(ctx, userID, botID)
	if err != nil {
		return "", err
	}
	if len(existing) >= maxRoutinesPerBot {
		return "", fmt.Errorf("this bot has reached the routine limit (%d)", maxRoutinesPerBot)
	}
	instr := strings.TrimSpace(r.Prompt)
	if r.Quiet && !strings.Contains(instr, "[quiet]") {
		instr += "\n\n" + quietHint
	}
	rt := contracts.Routine{UserID: userID, BotID: botID, Name: strings.TrimSpace(r.Name), Instruction: instr,
		Schedules: sch, Enabled: false, CreatedBy: contracts.RoutineByUser}
	rt.NextRunAt = nextFor(rt.Schedules, false)
	out, err := t.rs.CreateRoutine(ctx, rt)
	if err != nil {
		return "", err
	}
	log.Printf("audit: routine created user=%s bot=%s routine=%s by=template", userID, botID, out.ID)
	t.s.emitRoutine(ctx, userID, out)
	return out.ID, nil
}
