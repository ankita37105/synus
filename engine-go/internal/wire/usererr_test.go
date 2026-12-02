package wire

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestTaskOfHidesModelErrors(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		err  string
		calm bool
	}{
		{"HTTP 429: rate limit exceeded", true},
		{"upstream provider returned 503 overloaded", true},
		{"command timed out after 60s", false},
		{"stopped by the user", false},
		{"", false},
	} {
		v := TaskOf(contracts.Task{ID: "t", StartedAt: now, Error: tc.err})
		if tc.calm {
			if v.Error == tc.err || !strings.Contains(v.Error, "model service") {
				t.Fatalf("%q leaked: %q", tc.err, v.Error)
			}
		} else if v.Error != tc.err {
			t.Fatalf("%q changed to %q", tc.err, v.Error)
		}
	}
}

func TestRoutineRunOfHidesModelErrors(t *testing.T) {
	mk := func(outcome, sum string) RoutineRun {
		return RoutineRunOf(contracts.RoutineRun{ID: "r", Outcome: outcome, Summary: sum}, "th")
	}
	if v := mk(contracts.OutcomeFailed, "HTTP 429: rate limit"); strings.Contains(v.Summary, "429") || !strings.Contains(v.Summary, "model service") {
		t.Fatalf("failed run leaked: %q", v.Summary)
	}
	if v := mk(contracts.OutcomeSkipped, "server is offline"); v.Summary != "server is offline" {
		t.Fatalf("skip reason changed: %q", v.Summary)
	}
	// A successful run's own text is never rewritten.
	if v := mk(contracts.OutcomePosted, "Summary of the rate limit docs"); v.Summary != "Summary of the rate limit docs" {
		t.Fatalf("posted text changed: %q", v.Summary)
	}
}
