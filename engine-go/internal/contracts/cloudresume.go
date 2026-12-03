package contracts

import (
	"context"
	"time"
)

// CloudOrphanStore finds hub-run (cloud) tasks that were still unfinished when the hub process
// stopped (a redeploy or a crash), across all users, so the new process can continue them.
// Optional: a store without it simply resumes nothing.
type CloudOrphanStore interface {
	// ListUnfinishedCloudTasks returns tasks on node "cloud" with status queued, running or
	// waiting that started after since, oldest first (at most limit).
	ListUnfinishedCloudTasks(ctx context.Context, since time.Time, limit int) ([]Task, error)
}
