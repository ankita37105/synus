package contracts

import "context"

// TaskDismissStore is an optional Store capability (type-assert): the user
// clears finished helper tasks from the sidebar agents tree. A dismissed task
// keeps its history (messages, run blocks); it is only left out of
// GET /api/tasks. Implemented by both stores, suite in store/storetest/taskdismiss.go.
type TaskDismissStore interface {
	// DismissTasks marks the user's tasks dismissed. Idempotent; unknown ids
	// are ignored. It returns how many were newly dismissed.
	DismissTasks(ctx context.Context, userID string, taskIDs []string) (int, error)
	// ListDismissedTasks returns the user's dismissed task ids.
	ListDismissedTasks(ctx context.Context, userID string) (map[string]bool, error)
}
