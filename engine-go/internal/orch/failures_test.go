package orch

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func TestQuotaWake(t *testing.T) {
	for _, c := range []struct{ now, want time.Time }{
		{time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC), time.Date(2026, 11, 24, 0, 2, 0, 0, time.UTC)},
		{time.Date(2026, 11, 23, 23, 59, 0, 0, time.UTC), time.Date(2026, 11, 24, 0, 2, 0, 0, time.UTC)},
		{time.Date(2026, 11, 24, 0, 1, 0, 0, time.UTC), time.Date(2026, 11, 24, 0, 2, 0, 0, time.UTC)},
		{time.Date(2026, 11, 24, 0, 30, 0, 0, time.UTC), time.Date(2026, 11, 25, 0, 2, 0, 0, time.UTC)},
	} {
		if got := quotaWake(c.now); !got.Equal(c.want) {
			t.Errorf("quotaWake(%v) = %v, want %v", c.now, got, c.want)
		}
	}
}

func TestProviderFailure(t *testing.T) {
	for msg, want := range map[string]bool{
		"model unresponsive for 5 consecutive stale attempts": true,
		"HTTP 503: upstream down":                             true,
		"HTTP 429: Request limit reached. daily limit":        false, // quota, not a provider failure
		"the agent failed to parse the file":                  false,
		"":                                                    false,
	} {
		if got := providerFailure(msg); got != want {
			t.Errorf("providerFailure(%q) = %v", msg, got)
		}
	}
}

// failCycle fails the thread's newest cycle with msg and waits until it is applied.
func (e *env) failCycle(th contracts.Thread, msg string, appliedIdle int) {
	e.t.Helper()
	c := e.cycleTasks(th.ID)[0]
	if _, err := e.st.UpdateTask(e.ctx, e.user, c.ID, contracts.TaskPatch{Error: &msg}); err != nil {
		e.t.Fatal(err)
	}
	e.finishMission(c.ID, contracts.TaskFailed, nil)
	eventually(e.t, "failure applied", func() bool { return e.mission(th.ID).Idle == appliedIdle })
}

func (e *env) nodeNotes() []string {
	e.link.mu.Lock()
	defer e.link.mu.Unlock()
	var out []string
	for _, s := range e.link.events {
		if s.typ != wire.KindNodeStatus {
			continue
		}
		var m struct {
			Line string `json:"log_line"`
		}
		if json.Unmarshal(s.data, &m) == nil && m.Line != "" {
			out = append(out, m.Line)
		}
	}
	return out
}

func TestMission_QuotaWaitsForResetAndTellsOnce(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	quota := "HTTP 429: Request limit reached. Please wait for the daily limit to reset at 00:00 UTC."
	e.failCycle(th, quota, 1)
	reset := time.Date(2026, 11, 24, 0, 2, 0, 0, time.UTC)
	if got := e.mission(th.ID).NextWakeAt; got != reset.UnixMilli() {
		t.Fatalf("next wake = %d, want %d", got, reset.UnixMilli())
	}
	eventually(t, "one notice", func() bool { return len(e.nodeNotes()) == 1 })
	if got := e.nodeNotes()[0]; got != "Paused until 00:02 UTC: your model key hit its daily limit. Add another key to continue now." {
		t.Fatalf("notice = %q", got)
	}
	// No cycle before the reset; at the reset one runs, and failing again the same day tells nothing new.
	*now = now.Add(9 * time.Hour)
	e.o.missionTickOnce()
	if len(e.cycleTasks(th.ID)) != 1 {
		t.Fatal("a cycle ran before the quota reset")
	}
	*now = reset
	e.o.missionTickOnce()
	if len(e.cycleTasks(th.ID)) != 2 {
		t.Fatal("no cycle at the reset")
	}
	e.failCycle(th, quota, 2)
	time.Sleep(100 * time.Millisecond)
	if got := len(e.nodeNotes()); got != 1 { // told once, not once per cycle
		t.Fatalf("notices = %d: %v", got, e.nodeNotes())
	}
}

func TestMission_ProviderFailureStreakBacksOff(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	msg := "model unresponsive for 5 consecutive stale attempts"
	for i, want := range []time.Duration{MissionBackoff(1), MissionBackoff(2), 15 * time.Minute, 30 * time.Minute, 60 * time.Minute, 60 * time.Minute} {
		if i > 0 {
			*now = time.UnixMilli(e.mission(th.ID).NextWakeAt).UTC()
			e.o.missionTickOnce()
		}
		e.failCycle(th, msg, i+1)
		if got := e.mission(th.ID).NextWakeAt; got != now.Add(want).UnixMilli() {
			t.Fatalf("failure %d: wake in %v, want %v", i+1, time.UnixMilli(got).Sub(*now), want)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if notes := e.nodeNotes(); len(notes) != 1 {
		t.Fatalf("notices = %v, want one for the streak", notes)
	}
}
