package orch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// missionClock pins the mission clock for a test.
func missionClock(t *testing.T, at time.Time) *time.Time {
	t.Helper()
	cur := at
	old := missionNow
	missionNow = func() time.Time { return cur }
	t.Cleanup(func() { missionNow = old })
	return &cur
}

func (e *env) missionThread(node contracts.Node) contracts.Thread {
	e.t.Helper()
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "m", NodeID: node.ID})
	if err != nil {
		e.t.Fatal(err)
	}
	return th
}

func (e *env) mission(thread string) contracts.Mission {
	e.t.Helper()
	m, err := e.st.GetMission(e.ctx, e.user, thread)
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

// cycleTasks lists the thread's mission cycle tasks, newest first.
func (e *env) cycleTasks(thread string) []contracts.Task {
	ts, _ := e.st.ListTasks(e.ctx, e.user, "")
	var out []contracts.Task
	for _, t := range ts {
		if t.ThreadID == thread && IsMissionTask(t) {
			out = append(out, t)
		}
	}
	return out
}

// finishMission ends a task the way a node does (task_update + the events.go hooks).
func (e *env) finishMission(id, status string, report *wire.MissionReport) {
	e.t.Helper()
	t := e.task(id)
	if report != nil {
		raw, _ := json.Marshal(report)
		e.o.MissionReport(e.ctx, e.user, t, raw)
	}
	ft := e.finish(id, status)
	e.o.MissionTaskFinished(e.ctx, e.user, ft)
}

// didWork stores a finished write step of task id (what the link hub persists),
// so the cycle counts as productive.
func (e *env) didWork(thread, id string) {
	e.t.Helper()
	raw, _ := json.Marshal(map[string]any{"task_id": id, "step_id": "s1", "title": "write", "state": "done", "tool": "write_file"})
	if _, err := e.st.AppendEvent(e.ctx, e.user, contracts.SyncEvent{ThreadID: thread, Kind: wire.KindStep, Payload: raw, CreatedAt: time.Now().UTC()}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) missionEvents() int {
	e.link.mu.Lock()
	defer e.link.mu.Unlock()
	n := 0
	for _, s := range e.link.events {
		if s.typ == wire.KindMissionUpdated {
			n++
		}
	}
	return n
}

func TestMission_StartLaunchesFirstCycle(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)

	m, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "Grow abc.com traffic")
	if err != nil {
		t.Fatal(err)
	}
	if m.State != contracts.MissionActive || m.Cycle != 1 || m.CyclesToday != 1 || m.NodeID != n.ID || m.Day != "2026-11-21" {
		t.Fatalf("mission after start: %+v", m)
	}
	if want := now.Add(missionWatchdog).UnixMilli(); m.NextWakeAt != want {
		t.Fatalf("next wake = %d, want watchdog %d", m.NextWakeAt, want)
	}
	cyc := e.cycleTasks(th.ID)
	if len(cyc) != 1 || cyc[0].Title != "Mission · cycle 1" {
		t.Fatalf("cycle tasks: %+v", cyc)
	}
	// The task id is not offered as the --task value (the node's per-run report key is).
	if !strings.Contains(cyc[0].Prompt, "Grow abc.com traffic") || strings.Contains(cyc[0].Prompt, cyc[0].ID) || !strings.Contains(cyc[0].Prompt, "synus-mission report") {
		t.Fatalf("cycle input: %q", cyc[0].Prompt)
	}
	if e.link.count(wire.FrameRun) != 1 {
		t.Fatalf("run frames = %d", e.link.count(wire.FrameRun))
	}
	rm, input, ok := e.o.MissionRunFor(e.ctx, cyc[0])
	if !ok || rm.Goal != "Grow abc.com traffic" || rm.Cycle != 1 || rm.Tracker != "TRACKER.md" || input != cyc[0].Prompt {
		t.Fatalf("MissionRunFor: %+v %v", rm, ok)
	}
	if e.missionEvents() == 0 {
		t.Fatal("no mission_updated event")
	}
	// Starting again while the cycle runs does not launch a second run.
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := len(e.cycleTasks(th.ID)); got != 1 {
		t.Fatalf("cycles after second start = %d", got)
	}
}

func TestMission_ReportBackoffAndScheduler(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	c1 := e.cycleTasks(th.ID)[0]
	e.didWork(th.ID, c1.ID)
	e.finishMission(c1.ID, contracts.TaskDone, &wire.MissionReport{Kind: "report", Text: "wrote 3 posts"})
	eventually(t, "report applied", func() bool { return e.mission(th.ID).LastReport == "wrote 3 posts" })
	m := e.mission(th.ID)
	if m.Idle != 0 || m.NextWakeAt != now.Add(2*time.Minute).UnixMilli() {
		t.Fatalf("after report: %+v", m)
	}

	// Not due yet: nothing happens.
	e.o.missionTickOnce()
	if got := len(e.cycleTasks(th.ID)); got != 1 {
		t.Fatalf("early tick launched: %d", got)
	}
	// Due: cycle 2 starts with the last report in its input.
	*now = now.Add(3 * time.Minute)
	e.o.missionTickOnce()
	cyc := e.cycleTasks(th.ID)
	if len(cyc) != 2 || cyc[0].Title != "Mission · cycle 2" {
		t.Fatalf("cycle 2: %+v", cyc)
	}
	// The agent-written report travels in RunData.Mission, never in the user turn.
	if strings.Contains(cyc[0].Prompt, "wrote 3 posts") {
		t.Fatalf("last report pasted into the cycle input: %q", cyc[0].Prompt)
	}
	if rm, _, ok := e.o.MissionRunFor(e.ctx, cyc[0]); !ok || rm.LastReport != "wrote 3 posts" {
		t.Fatalf("mission block: %+v", rm)
	}
	// Same report (other numbers, spacing, case) again, even with work: idle -> 4 min backoff.
	e.didWork(th.ID, cyc[0].ID)
	e.finishMission(cyc[0].ID, contracts.TaskDone, &wire.MissionReport{Kind: "report", Text: "Wrote  12 posts"})
	eventually(t, "idle", func() bool { return e.mission(th.ID).Idle == 1 })
	if m := e.mission(th.ID); m.NextWakeAt != now.Add(4*time.Minute).UnixMilli() {
		t.Fatalf("idle backoff: %+v", m)
	}
	// A new report but no file and no write/terminal step: idle too (8 min).
	*now = now.Add(5 * time.Minute)
	e.o.missionTickOnce()
	cyc = e.cycleTasks(th.ID)
	if len(cyc) != 3 {
		t.Fatalf("cycle 3: %d", len(cyc))
	}
	e.finishMission(cyc[0].ID, contracts.TaskDone, &wire.MissionReport{Kind: "report", Text: "checked the analytics, nothing changed"})
	eventually(t, "idle 2", func() bool { return e.mission(th.ID).Idle == 2 })
	if m := e.mission(th.ID); m.NextWakeAt != now.Add(8*time.Minute).UnixMilli() || m.LastReport != "checked the analytics, nothing changed" {
		t.Fatalf("idle without work: %+v", m)
	}
}

func TestMission_NormReport(t *testing.T) {
	if normReport("Wrote 3 posts\n\n today") != normReport("wrote 41 posts today") {
		t.Fatal("digits/spacing/case should not count as new")
	}
	if normReport("wrote posts") == normReport("fixed the sitemap") {
		t.Fatal("different reports compared equal")
	}
	for tool, want := range map[string]bool{"write_file": true, "patch": true, "terminal": true, "execute_code": true, "read_file": false, "web_search": false, "": false} {
		if workTool(tool) != want {
			t.Errorf("workTool(%q) = %v", tool, !want)
		}
	}
}

// Only a mission cycle task may file a mission report.
func TestMission_ReportFromOtherTaskIgnored(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	user := e.chatIn(th, n, "", "hi")
	raw, _ := json.Marshal(wire.MissionReport{Kind: "done", Text: "all done"})
	if e.o.MissionReport(e.ctx, e.user, e.task(user.ID), raw) {
		t.Fatal("report from a non-mission task accepted")
	}
	e.finishMission(user.ID, contracts.TaskDone, nil)
	e.o.Wait()
	if m := e.mission(th.ID); m.State != contracts.MissionActive {
		t.Fatalf("mission after a foreign report: %+v", m)
	}
}

// A mission whose server was deleted waits for the user to pick another one.
func TestMission_NodeDeletedBlocks(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteNode(e.ctx, e.user, n.ID); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	e.o.missionTickOnce()
	m := e.mission(th.ID)
	if m.State != contracts.MissionBlocked || len(m.Needs) != 1 || m.Needs[0] != MissionNeedServer || m.NextWakeAt != 0 {
		t.Fatalf("after node deleted: %+v", m)
	}
}

// A writer that read an older row loses (optimistic concurrency on updated_at).
func TestMission_StaleWriteLoses(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	stale := e.mission(th.ID)
	if _, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionPaused}); err != nil {
		t.Fatal(err)
	}
	stale.Goal = "other"
	if err := e.o.putMission(e.ctx, &stale); err != errMissionChanged {
		t.Fatalf("stale put = %v", err)
	}
	if m := e.mission(th.ID); m.State != contracts.MissionPaused || m.Goal != "goal" {
		t.Fatalf("stale write landed: %+v", m)
	}
}

func TestMission_SummaryWhenNoReport(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	c1 := e.cycleTasks(th.ID)[0]
	if _, err := e.st.SetTaskSummary(e.ctx, e.user, c1.ID, "fixed the sitemap"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(c1.ID, contracts.TaskDone, nil)
	eventually(t, "summary used", func() bool { return e.mission(th.ID).LastReport == "fixed the sitemap" })
}

func TestMission_BlockDoneAndStop(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})

	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(e.cycleTasks(th.ID)[0].ID, contracts.TaskDone,
		&wire.MissionReport{Kind: "block", Text: "need Gmail", Needs: []string{"Connect Gmail", " "}})
	eventually(t, "blocked", func() bool { return e.mission(th.ID).State == contracts.MissionBlocked })
	if m := e.mission(th.ID); len(m.Needs) != 1 || m.Needs[0] != "Connect Gmail" || m.NextWakeAt != 0 {
		t.Fatalf("blocked: %+v", m)
	}
	// Resuming clears the needs and starts a cycle.
	m, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionActive})
	if err != nil || m.State != contracts.MissionActive || len(m.Needs) != 0 || m.Cycle != 2 {
		t.Fatalf("resume: %+v %v", m, err)
	}
	e.finishMission(e.cycleTasks(th.ID)[0].ID, contracts.TaskDone, &wire.MissionReport{Kind: "done", Text: "all done"})
	eventually(t, "done", func() bool { return e.mission(th.ID).State == contracts.MissionDone })

	th2 := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th2.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	// The user pressed stop: the loop pauses.
	c := e.task(e.cycleTasks(th2.ID)[0].ID)
	e.o.UserStopped(e.ctx, e.user, c)
	e.finishMission(c.ID, contracts.TaskStopped, nil)
	eventually(t, "paused after stop", func() bool { return e.mission(th2.ID).State == contracts.MissionPaused })

	// A stop nobody asked for (agent restart, crash) is retried after the backoff.
	th3 := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th3.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(e.cycleTasks(th3.ID)[0].ID, contracts.TaskStopped, nil)
	eventually(t, "retried after interruption", func() bool { return e.mission(th3.ID).Idle == 1 })
	if m := e.mission(th3.ID); m.State != contracts.MissionActive || m.NextWakeAt == 0 {
		t.Fatalf("interrupted cycle: %+v", m)
	}
}

func TestMission_FailedLaunchCountedOnce(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{noKey: true}) // online, but the run cannot be built
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	cyc := e.cycleTasks(th.ID)
	if len(cyc) != 1 || e.task(cyc[0].ID).Status != contracts.TaskFailed {
		t.Fatalf("cycle: %+v", cyc)
	}
	e.o.Wait() // the finish hook of the failed task has run
	if m := e.mission(th.ID); m.Idle != 1 || m.NextWakeAt != now.Add(MissionBackoff(1)).UnixMilli() {
		t.Fatalf("after failed launch: %+v", m)
	}
}

func TestMission_BlockedResumesOnReply(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(e.cycleTasks(th.ID)[0].ID, contracts.TaskDone,
		&wire.MissionReport{Kind: "block", Text: "need Gmail", Needs: []string{"Connect Gmail"}})
	eventually(t, "blocked", func() bool { return e.mission(th.ID).State == contracts.MissionBlocked })
	e.o.ResumeBlocked(e.ctx, e.user, th.ID)
	m := e.mission(th.ID)
	if m.State != contracts.MissionActive || len(m.Needs) != 0 || m.NextWakeAt == 0 {
		t.Fatalf("after reply: %+v", m)
	}
	// The reply's own task finishing schedules the next cycle.
	user := e.chatIn(th, n, "", "I connected Gmail")
	if _, err := e.st.SetTaskSummary(e.ctx, e.user, user.ID, "Gmail works now"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(user.ID, contracts.TaskDone, nil)
	eventually(t, "applied", func() bool { return e.mission(th.ID).LastReport == "Gmail works now" })
}

func TestMission_ThreadLockHoldsScheduler(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	e.link.setOnline(n.ID, true)
	_, unlock := e.o.LockThread(e.ctx, e.user, th.ID) // a message is being posted
	e.o.missionTickOnce()
	if got := len(e.cycleTasks(th.ID)); got != 0 {
		t.Fatalf("cycle started beside a posted message: %d", got)
	}
	unlock()
	*now = now.Add(time.Second)
	e.o.missionTickOnce()
	if got := len(e.cycleTasks(th.ID)); got != 1 {
		t.Fatalf("cycles after unlock = %d", got)
	}
}

func TestMission_ClaimedElsewhereIsLeftAlone(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)
	m, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal")
	if err != nil {
		t.Fatal(err)
	}
	e.link.setOnline(n.ID, true)
	// Another hub process claims the due row first.
	if ok, err := e.st.ClaimMission(e.ctx, e.user, th.ID, m.NextWakeAt, m.NextWakeAt+1); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, _ := e.st.ClaimMission(e.ctx, e.user, th.ID, m.NextWakeAt, m.NextWakeAt+5); ok {
		t.Fatal("stale claim won")
	}
	e.o.runDueMission(e.ctx, m, *now) // m is what this process read before the claim
	if got := len(e.cycleTasks(th.ID)); got != 0 {
		// runDueMission re-reads the row: it is not due any more at "now".
		t.Fatalf("launched a claimed mission: %d", got)
	}
}

func TestMission_AutoCyclesCarryRoster(t *testing.T) {
	e, n := hubAutoEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	e.link.setOnline(n.ID, true)
	th := e.missionThread(n)
	m, err := e.o.StartMissionModel(e.ctx, e.user, th.ID, "", "build a dashboard", "auto")
	if err != nil || !m.Auto {
		t.Fatalf("start: %+v %v", m, err)
	}
	runs := e.link.of(n.ID, wire.FrameRun)
	if len(runs) != 1 {
		t.Fatalf("run frames = %d", len(runs))
	}
	var run wire.RunData
	if err := json.Unmarshal(runs[0], &run); err != nil {
		t.Fatal(err)
	}
	if len(run.Models) == 0 || run.Model.SecretID == "" {
		t.Fatalf("auto cycle run: model %+v roster %+v", run.Model, run.Models)
	}
}

func TestMission_LateBlockReport(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	c1 := e.task(e.cycleTasks(th.ID)[0].ID)
	e.finishMission(c1.ID, contracts.TaskDone, nil)
	eventually(t, "finish applied", func() bool { return e.mission(th.ID).Idle == 1 })
	raw, _ := json.Marshal(wire.MissionReport{Kind: "block", Text: "need a token", Needs: []string{"GitHub token"}})
	e.o.MissionReport(e.ctx, e.user, c1, raw)
	eventually(t, "late block", func() bool { return e.mission(th.ID).State == contracts.MissionBlocked })
}

func TestMission_OfflineBusyAndDailyCap(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)
	m, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal")
	if err != nil || m.Cycle != 0 || m.NextWakeAt != now.UnixMilli() {
		t.Fatalf("offline start: %+v %v", m, err)
	}
	e.o.missionTickOnce()
	if m := e.mission(th.ID); m.Cycle != 0 || m.NextWakeAt != now.Add(missionTick).UnixMilli() {
		t.Fatalf("offline tick: %+v", m)
	}
	// Busy thread (a user task waits): pushed back, no cycle.
	e.link.setOnline(n.ID, true)
	user := e.chatIn(th, n, "", "hi")
	*now = now.Add(time.Minute)
	e.o.missionTickOnce()
	if m := e.mission(th.ID); m.Cycle != 0 || m.NextWakeAt != now.Add(missionBusyRecheck).UnixMilli() {
		t.Fatalf("busy tick: %+v", m)
	}
	e.finishMission(user.ID, contracts.TaskDone, nil) // no summary -> idle 1, 4 min
	eventually(t, "user task applied", func() bool { return e.mission(th.ID).Idle == 1 })

	// Daily cap reached: wait for the next UTC day.
	m = e.mission(th.ID)
	m.DailyCap, m.CyclesToday, m.Day, m.NextWakeAt = 1, 1, "2026-11-21", now.UnixMilli()
	if err := e.st.PutMission(e.ctx, m); err != nil {
		t.Fatal(err)
	}
	e.o.missionTickOnce()
	if m := e.mission(th.ID); m.NextWakeAt != time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC).UnixMilli() || len(e.cycleTasks(th.ID)) != 0 {
		t.Fatalf("cap: %+v", m)
	}
	// Next day: counter resets and the cycle runs.
	*now = time.Date(2026, 11, 22, 0, 0, 1, 0, time.UTC)
	e.o.missionTickOnce()
	if m := e.mission(th.ID); m.Cycle != 1 || m.CyclesToday != 1 || m.Day != "2026-11-22" {
		t.Fatalf("next day: %+v", m)
	}
}

func TestMission_PauseAndValidation(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)

	if _, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionActive}); asErr(t, err).Code != "goal_required" {
		t.Fatalf("no goal: %v", err)
	}
	if _, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionPaused}); asErr(t, err).Code != "no_mission" {
		t.Fatalf("pause none: %v", err)
	}
	if _, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: "sleeping"}); asErr(t, err).Code != "invalid_state" {
		t.Fatalf("bad state: %v", err)
	}
	bad := 0
	if _, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionActive, DailyCap: &bad}); asErr(t, err).Code != "invalid_daily_cap" {
		t.Fatalf("bad cap: %v", err)
	}
	cloudTh, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "c"})
	g := "goal"
	if _, err := e.o.SetMission(e.ctx, e.user, cloudTh.ID, MissionUpdate{Goal: &g, State: contracts.MissionActive}); asErr(t, err).Code != "mission_needs_server" {
		t.Fatalf("cloud: %v", err)
	}
	if _, err := e.o.SetMission(e.ctx, e.user, "nope", MissionUpdate{Goal: &g, State: contracts.MissionActive}); asErr(t, err).Code != "not_found" {
		t.Fatalf("missing thread: %v", err)
	}

	cap5 := 5
	m, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{Goal: &g, State: contracts.MissionActive, DailyCap: &cap5})
	if err != nil || m.DailyCap != 5 {
		t.Fatalf("start: %+v %v", m, err)
	}
	if m, err = e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionPaused}); err != nil || m.State != contracts.MissionPaused || m.NextWakeAt != 0 {
		t.Fatalf("pause: %+v %v", m, err)
	}
	e.link.setOnline(n.ID, true)
	*now = now.Add(time.Hour)
	e.o.missionTickOnce()
	if len(e.cycleTasks(th.ID)) != 0 {
		t.Fatal("paused mission launched")
	}
	got, err := e.o.Mission(e.ctx, e.user, cloudTh.ID)
	if err != nil || got != nil {
		t.Fatalf("Mission(none) = %v %v", got, err)
	}
}

func TestMission_ThreadApprovals(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if got := e.o.ThreadApprovals(e.ctx, e.user, th.ID); got != "" {
		t.Fatalf("default approvals = %q", got)
	}
	if err := e.st.PutThreadSettings(e.ctx, contracts.ThreadSettings{UserID: e.user, ThreadID: th.ID, Bypass: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.o.ThreadApprovals(e.ctx, e.user, th.ID); got != wire.ApprovalsBypass {
		t.Fatalf("bypass approvals = %q", got)
	}
}

func TestMissionInputBypassNeverBlocks(t *testing.T) {
	in := missionInput(contracts.Mission{Goal: "keep making backlinks", Cycle: 2, LastReport: "x"}, "task-42", true)
	for _, want := range []string{"never run synus-mission block", "[blocked]", "--need", "never report done"} {
		if !strings.Contains(in, want) {
			t.Fatalf("missing %q in:\n%s", want, in)
		}
	}
	if strings.Contains(in, "cannot make progress, run synus-mission block") {
		t.Fatalf("bypass input offers block:\n%s", in)
	}
}

func (e *env) bypassOn(thread string) {
	e.t.Helper()
	if err := e.st.PutThreadSettings(e.ctx, contracts.ThreadSettings{UserID: e.user, ThreadID: thread, Bypass: true}); err != nil {
		e.t.Fatal(err)
	}
}

// With Bypass a block report is a note: the mission stays active and wakes after the backoff.
func TestMission_BypassBlockStaysActive(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	e.bypassOn(th.ID)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "keep making backlinks"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(e.cycleTasks(th.ID)[0].ID, contracts.TaskDone,
		&wire.MissionReport{Kind: "block", Text: "need a login", Needs: []string{"ONE working credential"}})
	eventually(t, "needs kept", func() bool { return len(e.mission(th.ID).Needs) == 1 })
	m := e.mission(th.ID)
	if m.State != contracts.MissionActive || m.Idle != 1 || m.LastReport != "need a login" ||
		m.NextWakeAt != now.Add(MissionBackoff(1)).UnixMilli() {
		t.Fatalf("after bypass block: %+v", m)
	}
}

// With Bypass a done that lists needs does not end the mission; a plain done still does.
func TestMission_BypassDoneWithNeedsStaysActive(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	e.bypassOn(th.ID)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "keep making backlinks"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(e.cycleTasks(th.ID)[0].ID, contracts.TaskDone,
		&wire.MissionReport{Kind: "done", Text: "nothing left", Needs: []string{"a login"}})
	eventually(t, "needs kept", func() bool { return len(e.mission(th.ID).Needs) == 1 })
	m := e.mission(th.ID)
	if m.State != contracts.MissionActive || m.NextWakeAt != now.Add(MissionBackoff(m.Idle)).UnixMilli() || m.NextWakeAt <= 0 {
		t.Fatalf("after bypass done with needs: %+v", m)
	}
}

// A late block report under Bypass is a note too.
func TestMission_BypassLateBlockStaysActive(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	e.bypassOn(th.ID)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	c1 := e.task(e.cycleTasks(th.ID)[0].ID)
	e.finishMission(c1.ID, contracts.TaskDone, nil)
	eventually(t, "finish applied", func() bool { return e.mission(th.ID).Idle == 1 })
	raw, _ := json.Marshal(wire.MissionReport{Kind: "block", Text: "need a token", Needs: []string{"GitHub token"}})
	e.o.MissionReport(e.ctx, e.user, c1, raw)
	eventually(t, "late needs", func() bool { return len(e.mission(th.ID).Needs) == 1 })
	if m := e.mission(th.ID); m.State != contracts.MissionActive || m.NextWakeAt <= 0 {
		t.Fatalf("after late bypass block: %+v", m)
	}
}

// A blocked mission whose chat has Bypass on is resumed by the ticker; a server-missing block is not.
func TestMission_BypassSelfHeal(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(e.cycleTasks(th.ID)[0].ID, contracts.TaskDone,
		&wire.MissionReport{Kind: "block", Text: "need", Needs: []string{"login"}})
	eventually(t, "blocked", func() bool { return e.mission(th.ID).State == contracts.MissionBlocked })
	// No Bypass: the tick leaves it blocked.
	e.o.missionTickOnce()
	if m := e.mission(th.ID); m.State != contracts.MissionBlocked {
		t.Fatalf("no bypass: %+v", m)
	}
	e.bypassOn(th.ID)
	*now = now.Add(time.Second)
	e.o.missionTickOnce()
	m := e.mission(th.ID)
	if m.State != contracts.MissionActive || m.NextWakeAt <= 0 {
		t.Fatalf("after self-heal: %+v", m)
	}
}

func TestMission_BypassResumeKeepsServerBlock(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{offline: true})
	th := e.missionThread(n)
	e.bypassOn(th.ID)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteNode(e.ctx, e.user, n.ID); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	e.o.missionTickOnce()
	if m := e.mission(th.ID); m.State != contracts.MissionBlocked || m.Needs[0] != MissionNeedServer {
		t.Fatalf("server block: %+v", m)
	}
	*now = now.Add(time.Second)
	e.o.missionTickOnce()
	if e.o.ResumeBypassMission(e.ctx, e.user, th.ID) {
		t.Fatal("resumed a server-missing block")
	}
	if m := e.mission(th.ID); m.State != contracts.MissionBlocked {
		t.Fatalf("server block lost: %+v", m)
	}
}

func TestMissionBackoff(t *testing.T) {
	for idle, want := range map[int]time.Duration{0: 2 * time.Minute, 1: 4 * time.Minute, 3: 16 * time.Minute, 4: 30 * time.Minute, 50: 30 * time.Minute} {
		if got := MissionBackoff(idle); got != want {
			t.Errorf("MissionBackoff(%d) = %v, want %v", idle, got, want)
		}
	}
}

func TestMissionInputNamesFolderRules(t *testing.T) {
	in := missionInput(contracts.Mission{Goal: "append lines to mission-test.csv in the project folder", Cycle: 2, LastReport: "x"}, "task-42", false)
	for _, want := range []string{"absolute working folder named in your run instructions", `"the project folder" in the goal means that folder`,
		"TRACKER.md", "with your tools now", "Do not search the filesystem", "~/.synus", "cannot make progress, run synus-mission block",
		"their --task value is this run's report key, not the task id"} {
		if !strings.Contains(in, want) {
			t.Fatalf("missing %q in:\n%s", want, in)
		}
	}
	if strings.Contains(in, "task-42") {
		t.Fatalf("task id offered: %s", in)
	}
}

// chatTurn is a user-message task posted with keep_working (or into an active
// mission): httpapi marks it with MissionTurnPrompt.
func (e *env) chatTurn(th contracts.Thread, node contracts.Node, content string) contracts.Task {
	e.t.Helper()
	task, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: node.ID, Title: TaskTitle(content),
		Status: contracts.TaskQueued, Mode: "fast", Model: "model-" + node.Name, ModelSecretID: "sec-" + node.Name, Prompt: MissionTurnPrompt})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SaveMessage(e.ctx, e.user, contracts.Message{ID: "m-" + task.ID, ThreadID: th.ID, Role: "user", Content: content, TaskID: task.ID, CreatedAt: time.Now().UTC()}); err != nil {
		e.t.Fatal(err)
	}
	return task
}

// The keep_working message's own task is the mission's first cycle: its run
// carries the mission block (so the node makes a report key), and its done
// report ends the mission without another cycle.
func TestMission_KeepWorkingTurnReportsDone(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	goal := "each cycle append 3 lines to done-test.csv; when 6+ lines run synus-mission done"
	turn := e.chatTurn(th, n, goal)
	m, err := e.o.StartMission(e.ctx, e.user, th.ID, n.ID, goal)
	if err != nil {
		t.Fatal(err)
	}
	if m.Cycle != 0 || m.NextWakeAt == 0 {
		t.Fatalf("mission started beside the message's task: %+v", m)
	}
	run, err := e.o.buildRun(e.ctx, e.task(turn.ID))
	if err != nil {
		t.Fatal(err)
	}
	if run.Mission == nil || run.Mission.Goal != goal || run.Mission.Cycle != 0 {
		t.Fatalf("turn run mission block: %+v", run.Mission)
	}
	if last := run.Messages[len(run.Messages)-1]; last.Role != "user" || last.Content != goal {
		t.Fatalf("last turn = %+v, want the user's message", last)
	}
	e.finishMission(turn.ID, contracts.TaskDone, &wire.MissionReport{Kind: "done", Text: "6 lines written"})
	e.o.Wait()
	m = e.mission(th.ID)
	if m.State != contracts.MissionDone || m.NextWakeAt != 0 || m.LastReport != "6 lines written" {
		t.Fatalf("mission after the turn's done report: %+v", m)
	}
	for _, c := range e.cycleTasks(th.ID) {
		if c.ID != turn.ID {
			t.Fatalf("another cycle was scheduled: %+v", c)
		}
	}
}

// A block report from the turn blocks the mission.
func TestMission_KeepWorkingTurnBlocks(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	turn := e.chatTurn(th, n, "deploy it")
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, n.ID, "deploy it"); err != nil {
		t.Fatal(err)
	}
	e.finishMission(turn.ID, contracts.TaskDone, &wire.MissionReport{Kind: "block", Text: "no token", Needs: []string{"a deploy token"}})
	e.o.Wait()
	if m := e.mission(th.ID); m.State != contracts.MissionBlocked || m.NextWakeAt != 0 || len(m.Needs) != 1 {
		t.Fatalf("mission after the turn's block report: %+v", m)
	}
}

// Reports from runs that are not this thread's mission turn are still ignored:
// a marked task in a thread without a mission, a delegated child, a follow-up.
func TestMission_TurnReportScope(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	other := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, n.ID, "goal"); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(wire.MissionReport{Kind: "done", Text: "all done"})
	if e.o.MissionReport(e.ctx, e.user, e.chatTurn(other, n, "hi"), raw) {
		t.Fatal("report from a thread without a mission accepted")
	}
	parent := e.chatTurn(th, n, "parent")
	child, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: MissionTitlePrefix + "9",
		Status: contracts.TaskQueued, ParentTaskID: parent.ID, Prompt: MissionTurnPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if e.o.MissionReport(e.ctx, e.user, child, raw) {
		t.Fatal("report from a delegated child accepted")
	}
	fu := contracts.Task{ID: "fu", UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: FollowUpTitlePrefix + "x"}
	if e.o.MissionReport(e.ctx, e.user, fu, raw) {
		t.Fatal("report from a follow-up accepted")
	}
	// A marked task whose mission is no longer active runs as a plain chat turn.
	if _, err := e.o.SetMission(e.ctx, e.user, th.ID, MissionUpdate{State: contracts.MissionPaused}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := e.o.MissionRunFor(e.ctx, e.task(parent.ID)); ok {
		t.Fatal("paused mission still gave the turn a mission block")
	}
	if m := e.mission(th.ID); m.State != contracts.MissionPaused {
		t.Fatalf("mission changed by foreign reports: %+v", m)
	}
}
