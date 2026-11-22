package store

import (
	"context"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func newMissionStore(t *testing.T) (contracts.Store, string) {
	t.Helper()
	st, err := New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, err := st.CreateUser(context.Background(), "m@example.com", "M", "hash")
	if err != nil {
		t.Fatal(err)
	}
	return st, u.ID
}

func TestMissionRoundTripAndDue(t *testing.T) {
	st, uid := newMissionStore(t)
	ctx := context.Background()

	if _, err := st.GetMission(ctx, uid, "th1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("missing mission err = %v", err)
	}
	m := contracts.Mission{ThreadID: "th1", UserID: uid, NodeID: "n1", Goal: "ship it",
		State: contracts.MissionActive, Cycle: 1, Day: "2026-11-21", NextWakeAt: 1000,
		Needs: []string{"Connect Gmail"}}
	if err := st.PutMission(ctx, m); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetMission(ctx, uid, "th1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Goal != "ship it" || got.NodeID != "n1" || got.DailyCap != contracts.DefaultMissionDailyCap ||
		got.CreatedAt == 0 || got.UpdatedAt == 0 || len(got.Needs) != 1 || got.Needs[0] != "Connect Gmail" {
		t.Fatalf("got %+v", got)
	}
	created := got.CreatedAt

	// Upsert keeps created_at, clears needs to an empty (non-nil) slice.
	got.Cycle, got.Idle, got.Needs, got.UpdatedAt, got.CreatedAt = 2, 3, nil, 0, 0
	got.LastReport = "did a batch"
	if err := st.PutMission(ctx, got); err != nil {
		t.Fatal(err)
	}
	got2, _ := st.GetMission(ctx, uid, "th1")
	if got2.Cycle != 2 || got2.Idle != 3 || got2.LastReport != "did a batch" || got2.CreatedAt != created ||
		got2.Needs == nil || len(got2.Needs) != 0 {
		t.Fatalf("after upsert %+v", got2)
	}

	// Due: only active with 0 < next_wake_at <= now.
	for _, x := range []contracts.Mission{
		{ThreadID: "th2", UserID: uid, State: contracts.MissionActive, NextWakeAt: 500},
		{ThreadID: "th3", UserID: uid, State: contracts.MissionActive, NextWakeAt: 0},
		{ThreadID: "th4", UserID: uid, State: contracts.MissionPaused, NextWakeAt: 10},
		{ThreadID: "th5", UserID: uid, State: contracts.MissionActive, NextWakeAt: 5000},
		{ThreadID: "th6", UserID: uid, State: contracts.MissionBlocked, NextWakeAt: 10},
	} {
		if err := st.PutMission(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	due, err := st.DueMissions(ctx, 1000, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 2 || due[0].ThreadID != "th2" || due[1].ThreadID != "th1" {
		t.Fatalf("due = %+v", due)
	}
	if due, _ = st.DueMissions(ctx, 1000, 1); len(due) != 1 || due[0].ThreadID != "th2" {
		t.Fatalf("limited due = %+v", due)
	}
	if err := st.PutMission(ctx, contracts.Mission{ThreadID: "x", UserID: ""}); err == nil {
		t.Fatal("expected error for empty user id")
	}
}

func TestThreadSettingsAndSeen(t *testing.T) {
	st, uid := newMissionStore(t)
	ctx := context.Background()

	ts, err := st.GetThreadSettings(ctx, uid, "th1")
	if err != nil || ts.Bypass {
		t.Fatalf("default settings %+v %v", ts, err)
	}
	if err := st.PutThreadSettings(ctx, contracts.ThreadSettings{ThreadID: "th1", UserID: uid, Bypass: true}); err != nil {
		t.Fatal(err)
	}
	if ts, _ = st.GetThreadSettings(ctx, uid, "th1"); !ts.Bypass || ts.UpdatedAt == 0 {
		t.Fatalf("settings %+v", ts)
	}
	if err := st.PutThreadSettings(ctx, contracts.ThreadSettings{ThreadID: "th1", UserID: uid}); err != nil {
		t.Fatal(err)
	}
	if ts, _ = st.GetThreadSettings(ctx, uid, "th1"); ts.Bypass {
		t.Fatal("expected bypass off")
	}

	seen, err := st.ThreadSeen(ctx, uid)
	if err != nil || len(seen) != 0 {
		t.Fatalf("seen %v %v", seen, err)
	}
	for _, s := range []int64{5, 3, 9} {
		if err := st.SetThreadSeen(ctx, uid, "th1", s); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetThreadSeen(ctx, uid, "th2", 1); err != nil {
		t.Fatal(err)
	}
	seen, _ = st.ThreadSeen(ctx, uid)
	if seen["th1"] != 9 || seen["th2"] != 1 || len(seen) != 2 {
		t.Fatalf("seen = %v", seen)
	}
}

// Deleting a thread also drops its mission, settings and seen mark (they live in
// control.db, so nothing cascades from the vault).
func TestMissionGoneWithThread(t *testing.T) {
	st, uid := newMissionStore(t)
	ctx := context.Background()
	th, err := st.CreateThread(ctx, uid, contracts.Thread{ID: "thdel", UserID: uid, Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutMission(ctx, contracts.Mission{ThreadID: th.ID, UserID: uid, Goal: "g", State: contracts.MissionActive, NextWakeAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutThreadSettings(ctx, contracts.ThreadSettings{ThreadID: th.ID, UserID: uid, Bypass: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetThreadSeen(ctx, uid, th.ID, 7); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteThread(ctx, uid, th.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetMission(ctx, uid, th.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("mission after delete: %v", err)
	}
	if s, err := st.GetThreadSettings(ctx, uid, th.ID); err != nil || s.Bypass {
		t.Fatalf("settings after delete: %+v %v", s, err)
	}
	if seen, err := st.ThreadSeen(ctx, uid); err != nil || seen[th.ID] != 0 {
		t.Fatalf("seen after delete: %v %v", seen, err)
	}
	if due, err := st.DueMissions(ctx, 1<<62, 10); err != nil || len(due) != 0 {
		t.Fatalf("due after delete: %v %v", due, err)
	}
}

func TestMissionClaimAndAuto(t *testing.T) {
	st, uid := newMissionStore(t)
	ctx := context.Background()
	m := contracts.Mission{ThreadID: "th1", UserID: uid, Goal: "g", State: contracts.MissionActive, NextWakeAt: 100, Auto: true, Cycle: 4}
	if err := st.PutMission(ctx, m); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetMission(ctx, uid, "th1"); !got.Auto {
		t.Fatalf("auto not kept: %+v", got)
	}
	if ok, err := st.ClaimMission(ctx, uid, "th1", 100, 900); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, err := st.ClaimMission(ctx, uid, "th1", 100, 950); err != nil || ok {
		t.Fatalf("second claim with a stale wake won: %v %v", ok, err)
	}
	got, _ := st.GetMission(ctx, uid, "th1")
	if got.NextWakeAt != 900 || got.Cycle != 4 || got.Goal != "g" {
		t.Fatalf("after claim: %+v", got)
	}
	got.State = contracts.MissionPaused
	if err := st.PutMission(ctx, got); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.ClaimMission(ctx, uid, "th1", 900, 1000); ok {
		t.Fatal("claimed a paused mission")
	}
}

func TestThreadEventsFilterAndLimit(t *testing.T) {
	st, uid := newMissionStore(t)
	ctx := context.Background()
	add := func(thread, kind string) int64 {
		seq, err := st.AppendEvent(ctx, uid, contracts.SyncEvent{ThreadID: thread, Kind: kind, Payload: []byte(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	first := add("a", "task_update")
	add("b", "task_update")
	add("a", "agent_step")
	add("a", "file")
	last := add("a", "task_update")

	evs, err := st.ThreadEvents(ctx, uid, contracts.EventQuery{ThreadID: "a", Kinds: []string{"task_update", "file"}})
	if err != nil || len(evs) != 3 || evs[0].SeqID != first || evs[2].SeqID != last {
		t.Fatalf("filtered = %+v %v", evs, err)
	}
	// The limit keeps the newest, still in seq order.
	evs, _ = st.ThreadEvents(ctx, uid, contracts.EventQuery{ThreadID: "a", Kinds: []string{"task_update", "file"}, Limit: 2})
	if len(evs) != 2 || evs[0].Kind != "file" || evs[1].SeqID != last {
		t.Fatalf("limited = %+v", evs)
	}
	evs, _ = st.ThreadEvents(ctx, uid, contracts.EventQuery{SinceSeq: first, Kinds: []string{"task_update"}})
	if len(evs) != 2 || evs[0].ThreadID != "b" {
		t.Fatalf("all threads since = %+v", evs)
	}
}

func TestMissionPutIfOptimistic(t *testing.T) {
	st, uid := newMissionStore(t)
	ctx := context.Background()
	m := contracts.Mission{ThreadID: "th1", UserID: uid, Goal: "g", State: contracts.MissionActive, UpdatedAt: 100}
	if ok, err := st.PutMissionIf(ctx, m, 0); err != nil || !ok {
		t.Fatalf("insert: %v %v", ok, err)
	}
	// A second "new mission" writer loses.
	if ok, err := st.PutMissionIf(ctx, m, 0); err != nil || ok {
		t.Fatalf("second insert: %v %v", ok, err)
	}
	m.Goal, m.UpdatedAt = "g2", 101
	if ok, err := st.PutMissionIf(ctx, m, 100); err != nil || !ok {
		t.Fatalf("update: %v %v", ok, err)
	}
	m.Goal, m.UpdatedAt = "stale", 102
	if ok, err := st.PutMissionIf(ctx, m, 100); err != nil || ok {
		t.Fatalf("stale update: %v %v", ok, err)
	}
	if got, _ := st.GetMission(ctx, uid, "th1"); got.Goal != "g2" || got.UpdatedAt != 101 {
		t.Fatalf("got %+v", got)
	}
}
