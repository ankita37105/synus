package orch

import (
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

func TestCoolingLastKeepsOrder(t *testing.T) {
	cs := []llm.Candidate{
		llm.NewCandidate("ka", "custom", "a1"), llm.NewCandidate("ka", "custom", "a2"),
		llm.NewCandidate("kb", "custom", "b1"), llm.NewCandidate("kc", "custom", "c1"),
	}
	got := coolingLast(cs, func(secretID, model string) bool { return secretID == "ka" })
	want := []string{"b1", "c1", "a1", "a2"}
	for i, c := range got {
		if c.Model != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	if got := coolingLast(cs, nil); got[0].Model != "a1" {
		t.Fatal("nil cooling must keep the order")
	}
}

// A key the hub reports as cooling (e.g. its plan quota is used up) is not
// re-picked by Auto while another key works: a mission cycle moves on.
func TestHubRun_AutoSkipsCoolingKey(t *testing.T) {
	e, n := hubAutoEnv(t)
	r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto", Mode: "deep"})
	if err != nil {
		t.Fatal(err)
	}
	first := r.Secret.ID
	e.o.SetAutoCooling(func(secretID, model string) bool { return secretID == first })
	r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto", Mode: "deep"})
	if err != nil || !r.Auto || r.Secret.ID == first {
		t.Fatalf("cooling key re-picked: %+v %v", r.Secret.ID, err)
	}
	for _, m := range r.Roster {
		if m.SecretID == first {
			t.Fatalf("roster uses the cooling key: %+v", r.Roster)
		}
	}
	got := e.o.AutoFailover(e.ctx, e.user, n.ID, "")
	if len(got) == 0 || got[0].SecretID == first || got[len(got)-1].SecretID != first {
		t.Fatalf("failover order = %+v", got)
	}
}

// A cycle that failed because the model plan's quota is used up (and no other
// key works) waits for the daily reset instead of retrying every 30 minutes.
func TestMission_QuotaFailureWaitsLongest(t *testing.T) {
	e := newEnv(t)
	now := missionClock(t, time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "goal"); err != nil {
		t.Fatal(err)
	}
	c1 := e.cycleTasks(th.ID)[0]
	msg := "HTTP 429: Request limit reached. Please upgrade your plan or wait for the daily limit to reset at 00:00 UTC."
	if _, err := e.st.UpdateTask(e.ctx, e.user, c1.ID, contracts.TaskPatch{Error: &msg}); err != nil {
		t.Fatal(err)
	}
	e.finishMission(c1.ID, contracts.TaskFailed, nil)
	eventually(t, "failure applied", func() bool { return e.mission(th.ID).Idle == 1 })
	// No other key: the mission waits for the 00:00 UTC reset (+2 min), not 30 minutes.
	if want := time.Date(2026, 11, 24, 0, 2, 0, 0, time.UTC).UnixMilli(); e.mission(th.ID).NextWakeAt != want {
		t.Fatalf("next wake = %d, want %d (now %v)", e.mission(th.ID).NextWakeAt, want, *now)
	}
	if quotaFailure("HTTP 500: boom") || !quotaFailure(msg) {
		t.Fatal("quotaFailure")
	}
}

// A model the hub put in a stale cooldown (its provider stayed silent) is not
// re-picked by the next cycle: Auto moves to another (key, model) and the
// failover list puts the cooling model last. Cooling is per model, so the
// key's other models stay eligible.
func TestHubRun_AutoSkipsStaleModelNextCycle(t *testing.T) {
	e, n := hubAutoEnv(t)
	in := ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto", Mode: "deep"}
	r, err := e.o.ResolveServer(e.ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	firstKey, firstModel := r.Secret.ID, r.Model
	e.o.SetAutoCooling(func(secretID, model string) bool { return secretID == firstKey && model == firstModel })
	r, err = e.o.ResolveServer(e.ctx, in)
	if err != nil || !r.Auto || (r.Secret.ID == firstKey && r.Model == firstModel) {
		t.Fatalf("stale model re-picked: %s/%s %v", r.Secret.ID, r.Model, err)
	}
	got := e.o.AutoFailover(e.ctx, e.user, n.ID, "")
	if len(got) < 2 || got[len(got)-1].SecretID != firstKey || got[len(got)-1].Model != firstModel {
		t.Fatalf("failover order = %+v", got)
	}
}
