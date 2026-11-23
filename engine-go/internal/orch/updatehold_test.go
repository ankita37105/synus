package orch

import (
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

type fakeHold struct {
	mu      sync.Mutex
	pending bool
	noted   int
}

func (f *fakeHold) UpdatePending(string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.pending }
func (f *fakeHold) NoteUpdateHold(string, string) {
	f.mu.Lock()
	f.noted++
	f.mu.Unlock()
}
func (f *fakeHold) set(p bool) { f.mu.Lock(); f.pending = p; f.mu.Unlock() }
func (f *fakeHold) notes() int { f.mu.Lock(); defer f.mu.Unlock(); return f.noted }

func TestMission_PendingUpdateHoldsNextCycle(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	h := &fakeHold{}
	e.o.SetUpdateHold(h)

	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	first := e.cycleTasks(th.ID)[0]
	e.didWork(th.ID, first.ID)
	e.finishMission(first.ID, contracts.TaskDone, &wire.MissionReport{TaskID: first.ID, Kind: "report", Text: "did a thing"})
	eventually(t, "cycle 1 applied", func() bool { return e.mission(th.ID).LastReport == "did a thing" })

	h.set(true)
	*now = now.Add(10 * time.Minute)
	e.o.missionTickOnce()
	if len(e.cycleTasks(th.ID)) != 1 || e.mission(th.ID).Cycle != 1 {
		t.Fatalf("a cycle started while an update was pending: %+v", e.mission(th.ID))
	}
	if got := e.mission(th.ID).NextWakeAt; got != now.Add(missionTick).UnixMilli() {
		t.Fatalf("next wake = %d", got)
	}
	eventually(t, "owner told once", func() bool { return h.notes() == 1 })

	// Still pending a few minutes later: still held, not told again.
	*now = now.Add(5 * time.Minute)
	e.o.missionTickOnce()
	if e.mission(th.ID).Cycle != 1 || h.notes() != 1 {
		t.Fatalf("second tick: cycle %d notes %d", e.mission(th.ID).Cycle, h.notes())
	}

	// The update finished: the cycle goes on.
	h.set(false)
	*now = now.Add(missionTick)
	e.o.missionTickOnce()
	if e.mission(th.ID).Cycle != 2 {
		t.Fatalf("cycle after the update = %d", e.mission(th.ID).Cycle)
	}
}

func TestMission_UpdateHoldGivesUpAfterMax(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	h := &fakeHold{pending: true}
	e.o.SetUpdateHold(h)
	m := contracts.Mission{ThreadID: th.ID, UserID: e.user, NodeID: n.ID, State: contracts.MissionActive, NextWakeAt: now.UnixMilli(), Day: "2026-11-21", Needs: []string{}}
	if err := e.st.PutMission(e.ctx, m); err != nil {
		t.Fatal(err)
	}
	e.o.missionTickOnce()
	if e.mission(th.ID).Cycle != 0 {
		t.Fatal("held cycle started")
	}
	*now = now.Add(updateHoldMax + time.Second)
	e.o.missionTickOnce()
	if e.mission(th.ID).Cycle != 1 {
		t.Fatalf("cycle after max hold = %d", e.mission(th.ID).Cycle)
	}
}
