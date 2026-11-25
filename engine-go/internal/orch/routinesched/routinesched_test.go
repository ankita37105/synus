package routinesched

import (
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestValidate(t *testing.T) {
	ok := []contracts.RoutineSchedule{{Cron: "0  9 * * 1-5", TZ: "Europe/Berlin"}, {Cron: "*/2 * * * *"}}
	got, err := Validate(ok)
	if err != nil || got[0].Cron != "0 9 * * 1-5" {
		t.Fatalf("valid: %v %v", got, err)
	}
	for _, bad := range []contracts.RoutineSchedule{{Cron: "* * * * *"}, {Cron: "0 9 * *"}, {Cron: "@daily"}, {Cron: "0 9 * * *", TZ: "Mars/Base"}, {Cron: "61 * * * *"}} {
		if _, err := Validate([]contracts.RoutineSchedule{bad}); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestNext(t *testing.T) {
	after := time.Date(2026, 11, 24, 8, 30, 0, 0, time.UTC)
	list := []contracts.RoutineSchedule{{Cron: "0 9 * * *", TZ: "UTC"}, {Cron: "0 9 * * *", TZ: "Europe/Berlin"}}
	// 09:00 Berlin = 08:00 UTC (already past) -> tomorrow 08:00 UTC; 09:00 UTC today wins.
	want := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC).UnixMilli()
	if got := Next(list, after); got != want {
		t.Fatalf("next = %v want %v", time.UnixMilli(got).UTC(), time.UnixMilli(want).UTC())
	}
	if Next(nil, after) != 0 {
		t.Fatal("no schedules must give 0")
	}
}
