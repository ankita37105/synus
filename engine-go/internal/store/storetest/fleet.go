package storetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// FleetStore is what RunFleet needs.
type FleetStore interface {
	contracts.Store
	contracts.FleetStore
}

// RunFleet runs the fleet persistence suite (node tags/role, plans and lanes,
// task lane tags, expiring claims) against st.
func RunFleet(t *testing.T, st FleetStore) {
	ctx := context.Background()
	var seq atomic.Int64
	user := func(t *testing.T) string {
		t.Helper()
		u, err := st.CreateUser(ctx, fmt.Sprintf("f-%d-%d@example.com", time.Now().UnixNano(), seq.Add(1)), "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	node := func(t *testing.T, uid, name string) contracts.Node {
		t.Helper()
		n, err := st.CreateNode(ctx, contracts.Node{UserID: uid, Name: name, Status: contracts.NodeStatusOnline, PubKey: "pk-" + name})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("node tags and role", func(t *testing.T) {
		a, b := user(t), user(t)
		n := node(t, a, "web-1")
		if f, err := st.GetNodeFleet(ctx, a, n.ID); err != nil || len(f.Tags) != 0 || f.Role != "" {
			t.Fatalf("fresh node = %+v %v", f, err)
		}
		if err := st.SetNodeFleet(ctx, a, n.ID, contracts.NodeFleet{Tags: []string{"eu", "web"}, Role: "web"}); err != nil {
			t.Fatal(err)
		}
		f, err := st.GetNodeFleet(ctx, a, n.ID)
		if err != nil || len(f.Tags) != 2 || f.Tags[0] != "eu" || f.Role != "web" || !f.HasTag("WEB") {
			t.Fatalf("got %+v %v", f, err)
		}
		all, err := st.ListNodeFleet(ctx, a)
		if err != nil || len(all) != 1 || all[n.ID].Role != "web" {
			t.Fatalf("list %+v %v", all, err)
		}
		// the Node row is untouched by tags
		if got, err := st.GetNode(ctx, a, n.ID); err != nil || got.Name != "web-1" {
			t.Fatalf("node %+v %v", got, err)
		}
		if err := st.SetNodeFleet(ctx, b, n.ID, contracts.NodeFleet{Tags: []string{"x"}}); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("other user's set: %v", err)
		}
		if _, err := st.GetNodeFleet(ctx, b, n.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("other user's get: %v", err)
		}
		if all, _ := st.ListNodeFleet(ctx, b); len(all) != 0 {
			t.Fatalf("leak: %+v", all)
		}
		if err := st.SetNodeFleet(ctx, a, n.ID, contracts.NodeFleet{}); err != nil {
			t.Fatal(err)
		}
		if all, _ := st.ListNodeFleet(ctx, a); len(all) != 0 {
			t.Fatalf("cleared tags still listed: %+v", all)
		}
	})

	t.Run("plans lanes and task tags", func(t *testing.T) {
		a, b := user(t), user(t)
		n := node(t, a, "web-1")
		th, err := st.CreateThread(ctx, a, contracts.Thread{Title: "t"})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := st.CreatePlan(ctx, contracts.Plan{ID: "plan-" + th.ID, UserID: a, ThreadID: th.ID, ParentTaskID: "p", MaxParallel: 3,
			Lanes: []contracts.LaneSpec{{Label: "web-1", Target: "web-1", Goal: "g"}, {Label: "web-2", Target: "tag:web", Goal: "g"}}})
		if err != nil || plan.Status != contracts.PlanRunning {
			t.Fatalf("%+v %v", plan, err)
		}
		if _, err := st.CreatePlan(ctx, contracts.Plan{ID: plan.ID, UserID: a, ThreadID: th.ID}); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("duplicate plan id: %v", err)
		}
		got, err := st.GetPlan(ctx, a, plan.ID)
		if err != nil || len(got.Lanes) != 2 || got.Lanes[1].Target != "tag:web" || got.MaxParallel != 3 {
			t.Fatalf("%+v %v", got, err)
		}
		if _, err := st.GetPlan(ctx, b, plan.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("cross-user plan: %v", err)
		}
		mk := func(title string) contracts.Task {
			tk, err := st.CreateTask(ctx, contracts.Task{UserID: a, ThreadID: th.ID, NodeID: n.ID, Title: title, Status: contracts.TaskQueued, ParentTaskID: "p"})
			if err != nil {
				t.Fatal(err)
			}
			return tk
		}
		t1, t1b := mk("first try"), mk("second try")
		if err := st.TagTask(ctx, a, t1.ID, plan.ID, "web-1", 1); err != nil {
			t.Fatal(err)
		}
		if err := st.TagTask(ctx, a, t1b.ID, plan.ID, "web-1", 2); err != nil {
			t.Fatal(err)
		}
		if err := st.TagTask(ctx, b, t1.ID, "x", "y", 1); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("cross-user tag: %v", err)
		}
		if pid, label, attempt, err := st.GetTaskLane(ctx, a, t1b.ID); err != nil || pid != plan.ID || label != "web-1" || attempt != 2 {
			t.Fatalf("lane of task = %q %q %d %v", pid, label, attempt, err)
		}
		if _, _, _, err := st.GetTaskLane(ctx, a, "nope"); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("missing task: %v", err)
		}
		plain := mk("not a lane")
		if _, _, _, err := st.GetTaskLane(ctx, a, plain.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("untagged task: %v", err)
		}
		lanes, err := st.ListPlanLanes(ctx, a, plan.ID)
		if err != nil || len(lanes) != 2 {
			t.Fatalf("lanes %+v %v", lanes, err)
		}
		if lanes[0].Label != "web-1" || lanes[0].TaskID != t1b.ID || lanes[0].Attempt != 2 || lanes[0].Target != "web-1" {
			t.Fatalf("lane 0 must be the latest attempt: %+v", lanes[0])
		}
		if lanes[1].Label != "web-2" || lanes[1].Status != "pending" || lanes[1].TaskID != "" {
			t.Fatalf("lane 1 must be pending: %+v", lanes[1])
		}
		if ps, err := st.ListPlans(ctx, a, th.ID); err != nil || len(ps) != 1 {
			t.Fatalf("list %+v %v", ps, err)
		}
		if ps, _ := st.ListPlans(ctx, b, th.ID); len(ps) != 0 {
			t.Fatal("plans leaked across users")
		}
		if err := st.SetPlanStatus(ctx, a, plan.ID, contracts.PlanDone); err != nil {
			t.Fatal(err)
		}
		if p, _ := st.GetPlan(ctx, a, plan.ID); p.Status != contracts.PlanDone {
			t.Fatalf("status %q", p.Status)
		}
		if err := st.SetPlanStatus(ctx, b, plan.ID, contracts.PlanDone); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("cross-user status: %v", err)
		}
	})

	t.Run("claims", func(t *testing.T) {
		a, b := user(t), user(t)
		t0 := time.Now().Truncate(time.Second)
		if held, err := st.AcquireClaims(ctx, a, "h1", "one", "n1", []string{"site:x", "db:y"}, t0, t0.Add(10*time.Second)); held != nil || err != nil {
			t.Fatalf("first acquire: %+v %v", held, err)
		}
		held, err := st.AcquireClaims(ctx, a, "h2", "two", "n2", []string{"free", "db:y"}, t0, t0.Add(10*time.Second))
		if err != nil || held == nil || held.Resource != "db:y" || held.Holder != "h1" || held.Label != "one" || held.NodeID != "n1" {
			t.Fatalf("conflict %+v %v", held, err)
		}
		if cl, _ := st.ListClaims(ctx, a, t0); len(cl) != 2 {
			t.Fatalf("all-or-nothing broken: %+v", cl)
		}
		if held, _ := st.AcquireClaims(ctx, a, "h1", "one", "n1", []string{"site:x"}, t0, t0.Add(10*time.Second)); held != nil {
			t.Fatal("own claim refused")
		}
		if held, _ := st.AcquireClaims(ctx, b, "hb", "b", "n", []string{"site:x"}, t0, t0.Add(time.Second)); held != nil {
			t.Fatal("claims leaked across users")
		}
		// expired claims are taken over; heartbeat keeps live ones
		if held, _ := st.AcquireClaims(ctx, a, "h2", "two", "n2", []string{"site:x"}, t0.Add(11*time.Second), t0.Add(20*time.Second)); held != nil {
			t.Fatalf("expired claim blocks: %+v", held)
		}
		if n, _ := st.ExtendClaims(ctx, a, "h2", t0.Add(time.Hour)); n != 1 {
			t.Fatalf("extended %d", n)
		}
		if held, _ := st.AcquireClaims(ctx, a, "h3", "three", "n3", []string{"site:x"}, t0.Add(time.Minute), t0.Add(2*time.Minute)); held == nil {
			t.Fatal("heartbeat ignored")
		}
		if n, err := st.SweepClaims(ctx, t0.Add(30*time.Second)); err != nil || n < 1 {
			t.Fatalf("sweep %d %v", n, err) // db:y (h1, expired at +10s) at least
		}
		if cl, _ := st.ListClaims(ctx, a, t0.Add(30*time.Second)); len(cl) != 1 || cl[0].Resource != "site:x" || cl[0].Holder != "h2" {
			t.Fatalf("after sweep %+v", cl)
		}
		if n, _ := st.ReleaseClaims(ctx, a, "h2"); n != 1 {
			t.Fatalf("released %d", n)
		}
	})

	t.Run("claims are exclusive under concurrency", func(t *testing.T) {
		a := user(t)
		now := time.Now()
		var winners atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				held, err := st.AcquireClaims(ctx, a, fmt.Sprintf("h%d", i), "l", "n", []string{"r2", "r1"}, now, now.Add(time.Minute))
				if err != nil {
					t.Error(err)
					return
				}
				if held == nil {
					winners.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if winners.Load() != 1 {
			t.Fatalf("%d winners", winners.Load())
		}
	})
}
