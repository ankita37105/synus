package httpapi

import (
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestTaskAllowsLLM_GraceWindow(t *testing.T) {
	s := &server{}
	now := time.Now()
	mk := func(id, status string, fin time.Time) contracts.Task {
		return contracts.Task{ID: id, Status: status, FinishedAt: fin}
	}
	for _, st := range []string{contracts.TaskRunning, contracts.TaskWaiting} {
		for i := 0; i < 10; i++ {
			if !s.taskAllowsLLM(mk("a", st, time.Time{}), now) {
				t.Fatalf("%s must be allowed", st)
			}
		}
	}
	d := mk("d1", contracts.TaskDone, now.Add(-30*time.Second))
	for i := 0; i < postFinishMaxCalls; i++ {
		if !s.taskAllowsLLM(d, now) {
			t.Fatalf("done call %d should be allowed", i+1)
		}
	}
	if s.taskAllowsLLM(d, now) {
		t.Fatal("done task past its call budget must be refused")
	}
	if s.taskAllowsLLM(mk("d2", contracts.TaskDone, now.Add(-3*time.Minute)), now) {
		t.Fatal("done 3 min ago must be refused")
	}
	for _, st := range []string{contracts.TaskFailed, contracts.TaskStopped, contracts.TaskQueued} {
		if s.taskAllowsLLM(mk("f-"+st, st, now), now) {
			t.Fatalf("%s must be refused", st)
		}
	}
	// Expired entries are swept.
	if !s.taskAllowsLLM(mk("d3", contracts.TaskDone, now.Add(-10*time.Second)), now.Add(5*time.Minute)) == false {
		t.Fatal("expired task must be refused")
	}
	// d1's window ends at now+90s; at now+100s its entry is swept while d4 (finished now) is still allowed.
	if !s.taskAllowsLLM(mk("d4", contracts.TaskDone, now), now.Add(100*time.Second)) {
		t.Fatal("d4 inside its window must be allowed")
	}
	s.postFinish.mu.Lock()
	n := len(s.postFinish.m)
	s.postFinish.mu.Unlock()
	if n != 1 {
		t.Fatalf("postFinish entries = %d, want 1 after sweep", n)
	}
}
