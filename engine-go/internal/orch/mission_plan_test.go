package orch

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func TestParsePlan_FencedBlock(t *testing.T) {
	txt := "Did the thing.\n```plan\n- [done] Scaffold app\n- [running] Write tests | half way\n- Deploy\n* (blocked) Domain | needs DNS\n```\nBye"
	rest, plan, found := ParsePlan(txt)
	if !found || strings.Contains(rest, "plan") || !strings.Contains(rest, "Did the thing.") || !strings.Contains(rest, "Bye") {
		t.Fatalf("rest=%q found=%v", rest, found)
	}
	want := []contracts.PlanStep{
		{Title: "Scaffold app", State: "done"}, {Title: "Write tests", State: "running", Note: "half way"},
		{Title: "Deploy", State: "pending"}, {Title: "Domain", State: "blocked", Note: "needs DNS"},
	}
	if len(plan) != len(want) {
		t.Fatalf("plan=%+v", plan)
	}
	for i := range want {
		if plan[i] != want[i] {
			t.Fatalf("step %d: %+v want %+v", i, plan[i], want[i])
		}
	}
	if r, p, f := ParsePlan("no block"); f || p != nil || r != "no block" {
		t.Fatal("no block must not match")
	}
	_, p, f := ParsePlan("x\n```plan\n[{\"title\":\"A\",\"state\":\"done\"}]\n```")
	if !f || len(p) != 1 || p[0].State != "done" {
		t.Fatalf("json plan: %+v", p)
	}
}

func TestCleanPlan_CapsSteps(t *testing.T) {
	var in []contracts.PlanStep
	for i := 0; i < 20; i++ {
		in = append(in, contracts.PlanStep{Title: "s", State: "weird"})
	}
	in = append(in, contracts.PlanStep{Title: "   "})
	out := CleanPlan(in)
	if len(out) != contracts.MaxPlanSteps || out[0].State != contracts.StepPending {
		t.Fatalf("%d %+v", len(out), out[0])
	}
}

func TestMission_PlanFromReportStoredAndFed(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	if m := e.mission(th.ID); m.Plan == nil || len(m.Plan) != 0 {
		t.Fatalf("new mission plan must be empty, not nil: %#v", m.Plan)
	}
	c1 := e.cycleTasks(th.ID)[0]
	e.didWork(th.ID, c1.ID)
	e.finishMission(c1.ID, contracts.TaskDone, &wire.MissionReport{Kind: "report",
		Text: "made progress\n```plan\n- [done] one\n- [running] two | now\n```"})
	eventually(t, "plan stored", func() bool { return len(e.mission(th.ID).Plan) == 2 })
	m := e.mission(th.ID)
	if m.Plan[1].State != "running" || m.Plan[1].Note != "now" || strings.Contains(m.LastReport, "plan") {
		t.Fatalf("mission: %+v", m)
	}
	rm, _, ok := e.o.MissionRunFor(e.ctx, c1)
	if !ok || !strings.Contains(rm.LastReport, "[running] two | now") {
		t.Fatalf("plan not fed back: %+v", rm)
	}
}
