// Package routinesched validates routine schedules (5-field cron + IANA
// timezone) and computes the next run time. Shared by orch (the routine
// ticker) and httpapi (create/patch validation, next_run_at).
package routinesched

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/synus/hub/internal/contracts"
)

// MinInterval is the shortest allowed gap between two runs of one schedule.
// "* * * * *" (every minute) is refused; every 2 minutes is the floor (the
// live check of the plan uses a 2-minute routine).
const MinInterval = 2 * time.Minute

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ErrInvalid wraps every validation failure.
var ErrInvalid = errors.New("invalid schedule")

// Parse returns the parsed schedule of s.
func Parse(s contracts.RoutineSchedule) (cron.Schedule, *time.Location, error) {
	expr := strings.Join(strings.Fields(s.Cron), " ")
	if n := len(strings.Fields(expr)); n != 5 {
		return nil, nil, fmt.Errorf("%w: cron needs 5 fields (minute hour day month weekday), got %d", ErrInvalid, n)
	}
	if strings.HasPrefix(expr, "@") || strings.Contains(expr, "TZ=") {
		return nil, nil, fmt.Errorf("%w: use a plain 5-field cron", ErrInvalid)
	}
	loc := time.UTC
	if tz := strings.TrimSpace(s.TZ); tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: unknown timezone %q", ErrInvalid, tz)
		}
		loc = l
	}
	sch, err := parser.Parse(expr)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return sch, loc, nil
}

// Validate checks every schedule (at most contracts.MaxRoutineSchedules) and
// refuses schedules that fire more often than MinInterval. It returns the
// normalised list (cron whitespace collapsed, tz trimmed).
func Validate(list []contracts.RoutineSchedule) ([]contracts.RoutineSchedule, error) {
	if len(list) > contracts.MaxRoutineSchedules {
		return nil, fmt.Errorf("%w: at most %d schedules", ErrInvalid, contracts.MaxRoutineSchedules)
	}
	out := make([]contracts.RoutineSchedule, 0, len(list))
	for _, s := range list {
		sch, loc, err := Parse(s)
		if err != nil {
			return nil, err
		}
		// Look at a few consecutive gaps from a fixed point.
		t := sch.Next(time.Date(2026, 1, 5, 0, 0, 0, 0, loc))
		for i := 0; i < 5 && !t.IsZero(); i++ {
			n := sch.Next(t)
			if n.IsZero() {
				break
			}
			if n.Sub(t) < MinInterval {
				return nil, fmt.Errorf("%w: runs more often than every %d minutes", ErrInvalid, int(MinInterval.Minutes()))
			}
			t = n
		}
		out = append(out, contracts.RoutineSchedule{Cron: strings.Join(strings.Fields(s.Cron), " "), TZ: strings.TrimSpace(s.TZ)})
	}
	return out, nil
}

// Next returns the earliest run time strictly after `after` over all
// schedules, in unix ms; 0 when there is none (no schedules, or none valid).
func Next(list []contracts.RoutineSchedule, after time.Time) int64 {
	var best time.Time
	for _, s := range list {
		sch, loc, err := Parse(s)
		if err != nil {
			continue
		}
		n := sch.Next(after.In(loc))
		if n.IsZero() {
			continue
		}
		if best.IsZero() || n.Before(best) {
			best = n
		}
	}
	if best.IsZero() {
		return 0
	}
	return best.UnixMilli()
}
