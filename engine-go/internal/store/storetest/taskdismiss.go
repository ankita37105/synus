package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// TaskDismissTestStore is what the task-dismiss suite needs.
type TaskDismissTestStore interface {
	contracts.Store
	contracts.TaskDismissStore
}

// RunTaskDismiss checks that dismissing is per user, idempotent, ignores
// unknown ids and leaves the task itself untouched.
func RunTaskDismiss(t *testing.T, st TaskDismissTestStore) {
	ctx := context.Background()
	mk := func(email string) string {
		u, err := st.CreateUser(ctx, fmt.Sprintf("%s-%d@example.com", email, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	a, b := mk("dis-a"), mk("dis-b")
	t1 := mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", Status: contracts.TaskFailed, ParentTaskID: "p"})
	t2 := mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", Status: contracts.TaskDone, ParentTaskID: "p"})
	tb := mustTask(t, st, contracts.Task{UserID: b, ThreadID: "th", Status: contracts.TaskFailed, ParentTaskID: "p"})

	if got, err := st.ListDismissedTasks(ctx, a); err != nil || len(got) != 0 {
		t.Fatalf("fresh list = %v, %v", got, err)
	}
	if n, err := st.DismissTasks(ctx, a, []string{t1.ID, "nope", "", tb.ID}); err != nil || n != 1 {
		t.Fatalf("dismiss = %d, %v (own task only, unknown and foreign ignored)", n, err)
	}
	if n, err := st.DismissTasks(ctx, a, []string{t1.ID}); err != nil || n != 0 {
		t.Fatalf("dismiss again = %d, %v", n, err)
	}
	if n, err := st.DismissTasks(ctx, a, nil); err != nil || n != 0 {
		t.Fatalf("dismiss none = %d, %v", n, err)
	}
	got, _ := st.ListDismissedTasks(ctx, a)
	if len(got) != 1 || !got[t1.ID] || got[t2.ID] {
		t.Fatalf("dismissed = %v", got)
	}
	if got, _ := st.ListDismissedTasks(ctx, b); len(got) != 0 {
		t.Fatalf("other user sees %v", got)
	}
	if tk, err := st.GetTask(ctx, a, t1.ID); err != nil || tk.Status != contracts.TaskFailed {
		t.Fatalf("task changed: %+v %v", tk, err)
	}
}
