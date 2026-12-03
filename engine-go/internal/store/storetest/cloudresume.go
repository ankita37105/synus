package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// CloudResumeTestStore is what the cloud-resume suite needs.
type CloudResumeTestStore interface {
	contracts.Store
	contracts.CloudOrphanStore
}

// RunCloudResume checks ListUnfinishedCloudTasks: only node "cloud", only queued/running/waiting,
// only tasks that started at or after since, across users, oldest first, honouring the limit.
func RunCloudResume(t *testing.T, st CloudResumeTestStore) {
	ctx := context.Background()
	mk := func(tag string) string {
		u, err := st.CreateUser(ctx, fmt.Sprintf("%s-%d@example.com", tag, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	a, b := mk("cr-a"), mk("cr-b")

	// Far in the future so tasks left by other suites sharing one database never mix in.
	base := time.Now().UTC().Add(10 * 365 * 24 * time.Hour).Truncate(time.Second)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	add := func(uid, node, status string, sec int) contracts.Task {
		return mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "th", NodeID: node, Status: status, StartedAt: at(sec), Title: status})
	}

	// Created out of start order on purpose.
	run30 := add(a, "cloud", contracts.TaskRunning, 30)
	que10 := add(b, "cloud", contracts.TaskQueued, 10)
	wait20 := add(a, "cloud", contracts.TaskWaiting, 20)
	old5 := add(a, "cloud", contracts.TaskRunning, 5)
	// Never listed: finished statuses and other nodes.
	add(a, "cloud", contracts.TaskDone, 11)
	add(a, "cloud", contracts.TaskFailed, 12)
	add(a, "cloud", contracts.TaskStopped, 13)
	add(a, "node-1", contracts.TaskRunning, 14)
	add(b, "", contracts.TaskQueued, 15)
	t.Cleanup(func() {
		done := contracts.TaskDone
		for _, tk := range []contracts.Task{run30, que10, wait20, old5} {
			_, _ = st.UpdateTask(ctx, tk.UserID, tk.ID, contracts.TaskPatch{Status: &done})
		}
	})

	ids := func(ts []contracts.Task) []string {
		var out []string
		for _, tk := range ts {
			out = append(out, tk.ID)
		}
		return out
	}
	eq := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	got, err := st.ListUnfinishedCloudTasks(ctx, at(0), 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{old5.ID, que10.ID, wait20.ID, run30.ID}; !eq(ids(got), want) {
		t.Fatalf("list = %v, want %v (cloud only, unfinished only, oldest first, across users)", ids(got), want)
	}
	for _, tk := range got {
		if tk.NodeID != "cloud" || tk.UserID == "" || tk.ThreadID != "th" {
			t.Fatalf("task not fully populated: %+v", tk)
		}
	}

	// since is inclusive.
	got, _ = st.ListUnfinishedCloudTasks(ctx, at(10), 100)
	if want := []string{que10.ID, wait20.ID, run30.ID}; !eq(ids(got), want) {
		t.Fatalf("since=10 list = %v, want %v", ids(got), want)
	}
	got, _ = st.ListUnfinishedCloudTasks(ctx, at(21), 100)
	if want := []string{run30.ID}; !eq(ids(got), want) {
		t.Fatalf("since=21 list = %v, want %v", ids(got), want)
	}
	if got, _ = st.ListUnfinishedCloudTasks(ctx, at(31), 100); len(got) != 0 {
		t.Fatalf("since=31 list = %v, want none", ids(got))
	}

	// limit keeps the oldest.
	got, _ = st.ListUnfinishedCloudTasks(ctx, at(0), 2)
	if want := []string{old5.ID, que10.ID}; !eq(ids(got), want) {
		t.Fatalf("limit=2 list = %v, want %v", ids(got), want)
	}

	// Finishing a task removes it.
	stopped := contracts.TaskStopped
	if _, err := st.UpdateTask(ctx, a, wait20.ID, contracts.TaskPatch{Status: &stopped}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.ListUnfinishedCloudTasks(ctx, at(0), 100)
	if want := []string{old5.ID, que10.ID, run30.ID}; !eq(ids(got), want) {
		t.Fatalf("after stop list = %v, want %v", ids(got), want)
	}
}
