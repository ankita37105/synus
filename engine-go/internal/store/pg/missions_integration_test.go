package pg

import (
	"context"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// Skipped unless SYNUS_TEST_DATABASE_URL is set (see newTestStore).
func TestPG_Missions(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "m@example.com")
	for _, id := range []string{"th1", "th2", "th3", "th4"} {
		if _, err := s.CreateThread(ctx, u.ID, contracts.Thread{ID: id, Title: id}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := s.GetMission(ctx, u.ID, "th1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("missing mission err = %v", err)
	}
	if err := s.PutMission(ctx, contracts.Mission{ThreadID: "nope", UserID: u.ID}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("mission on unknown thread err = %v", err)
	}
	m := contracts.Mission{ThreadID: "th1", UserID: u.ID, NodeID: "n1", Goal: "ship it",
		State: contracts.MissionActive, Cycle: 1, NextWakeAt: 1000, Needs: []string{"GitHub token"}}
	if err := s.PutMission(ctx, m); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMission(ctx, u.ID, "th1")
	if err != nil || got.Goal != "ship it" || got.DailyCap != contracts.DefaultMissionDailyCap ||
		len(got.Needs) != 1 || got.CreatedAt == 0 {
		t.Fatalf("got %+v %v", got, err)
	}
	created := got.CreatedAt
	got.Cycle, got.Needs, got.CreatedAt, got.UpdatedAt = 2, nil, 0, 0
	if err := s.PutMission(ctx, got); err != nil {
		t.Fatal(err)
	}
	got2, _ := s.GetMission(ctx, u.ID, "th1")
	if got2.Cycle != 2 || got2.CreatedAt != created || got2.Needs == nil || len(got2.Needs) != 0 {
		t.Fatalf("after upsert %+v", got2)
	}

	_ = s.PutMission(ctx, contracts.Mission{ThreadID: "th2", UserID: u.ID, State: contracts.MissionActive, NextWakeAt: 500})
	_ = s.PutMission(ctx, contracts.Mission{ThreadID: "th3", UserID: u.ID, State: contracts.MissionPaused, NextWakeAt: 10})
	_ = s.PutMission(ctx, contracts.Mission{ThreadID: "th4", UserID: u.ID, State: contracts.MissionActive, NextWakeAt: 0})
	due, err := s.DueMissions(ctx, 1000, 10)
	if err != nil || len(due) != 2 || due[0].ThreadID != "th2" || due[1].ThreadID != "th1" {
		t.Fatalf("due = %+v %v", due, err)
	}

	ts, err := s.GetThreadSettings(ctx, u.ID, "th1")
	if err != nil || ts.Bypass {
		t.Fatalf("default settings %+v %v", ts, err)
	}
	if err := s.PutThreadSettings(ctx, contracts.ThreadSettings{ThreadID: "th1", UserID: u.ID, Bypass: true}); err != nil {
		t.Fatal(err)
	}
	if ts, _ = s.GetThreadSettings(ctx, u.ID, "th1"); !ts.Bypass {
		t.Fatal("expected bypass on")
	}

	for _, q := range []int64{5, 3, 9} {
		if err := s.SetThreadSeen(ctx, u.ID, "th1", q); err != nil {
			t.Fatal(err)
		}
	}
	seen, err := s.ThreadSeen(ctx, u.ID)
	if err != nil || seen["th1"] != 9 || len(seen) != 1 {
		t.Fatalf("seen = %v %v", seen, err)
	}

	// Rows go away with the thread.
	if err := s.DeleteThread(ctx, u.ID, "th1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMission(ctx, u.ID, "th1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("mission after thread delete err = %v", err)
	}
	if seen, _ = s.ThreadSeen(ctx, u.ID); len(seen) != 0 {
		t.Fatalf("seen after delete = %v", seen)
	}
}

// Skipped unless SYNUS_TEST_DATABASE_URL is set (see newTestStore).
func TestPG_MissionClaimAndThreadEvents(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "mc@example.com")
	if _, err := s.CreateThread(ctx, u.ID, contracts.Thread{ID: "a", Title: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutMission(ctx, contracts.Mission{ThreadID: "a", UserID: u.ID, Goal: "g", State: contracts.MissionActive, NextWakeAt: 100, Auto: true}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimMission(ctx, u.ID, "a", 100, 900); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, _ := s.ClaimMission(ctx, u.ID, "a", 100, 950); ok {
		t.Fatal("stale claim won")
	}
	if got, _ := s.GetMission(ctx, u.ID, "a"); got.NextWakeAt != 900 || !got.Auto {
		t.Fatalf("after claim %+v", got)
	}
	for _, k := range []string{"task_update", "agent_step", "file", "task_update"} {
		if _, err := s.AppendEvent(ctx, u.ID, contracts.SyncEvent{ThreadID: "a", Kind: k, Payload: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.ThreadEvents(ctx, u.ID, contracts.EventQuery{ThreadID: "a", Kinds: []string{"task_update", "file"}, Limit: 2})
	if err != nil || len(evs) != 2 || evs[0].Kind != "file" || evs[1].Kind != "task_update" || evs[0].SeqID >= evs[1].SeqID {
		t.Fatalf("events = %+v %v", evs, err)
	}
}
