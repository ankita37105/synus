package contracts

import (
	"context"
	"time"
)

// ---- Projects ----

// Project statuses.
const (
	ProjectActive   = "active"
	ProjectArchived = "archived"
)

// Project parallelism (docs/autonomy-contract.md 6.2): tasks in DIFFERENT
// threads of one project may run together up to MaxParallel; the same thread
// stays one-at-a-time.
const (
	ProjectMaxParallelDefault = 4
	ProjectMaxParallelMin     = 1
	ProjectMaxParallelMax     = 32
)

// ClampProjectMaxParallel maps 0 (unset) to the default and clamps to 1..32.
func ClampProjectMaxParallel(n int) int {
	switch {
	case n == 0:
		return ProjectMaxParallelDefault
	case n < ProjectMaxParallelMin:
		return ProjectMaxParallelMin
	case n > ProjectMaxParallelMax:
		return ProjectMaxParallelMax
	}
	return n
}

// Project groups chats and tasks that live on one server at a time. NodeID ""
// means "Auto": the hub pins a server when the first task starts. Slug is
// immutable (the files live in ~/synus/projects/<slug>/ on the server).
type Project struct {
	ID          string
	UserID      string
	Name        string
	Slug        string
	NodeID      string
	Status      string
	MaxParallel int // 1..32; 0 on create = ProjectMaxParallelDefault
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ProjectPatch updates the non-nil fields. NodeID "" unpins (back to Auto).
type ProjectPatch struct {
	Name        *string
	NodeID      *string
	Status      *string
	MaxParallel *int // clamped to 1..32 by the store
}

// ProjectStore persists projects.
type ProjectStore interface {
	// CreateProject inserts p; ErrConflict when the user already has that slug.
	CreateProject(ctx context.Context, p Project) (Project, error)
	GetProject(ctx context.Context, userID, projectID string) (Project, error)
	GetProjectBySlug(ctx context.Context, userID, slug string) (Project, error)
	// ListProjects returns the user's projects, newest first.
	ListProjects(ctx context.Context, userID string) ([]Project, error)
	// UpdateProject applies the patch. Changing the pinned node while a task of
	// the project is running or waiting returns ErrProjectBusy.
	UpdateProject(ctx context.Context, userID, projectID string, p ProjectPatch) (Project, error)
	// PinProjectNode sets the node only if the project is still unpinned and
	// returns the current row either way (the loser of a race sees the winner).
	PinProjectNode(ctx context.Context, userID, projectID, nodeID string) (Project, error)
	// DeleteProject removes the project and detaches its threads and tasks.
	DeleteProject(ctx context.Context, userID, projectID string) error
}

// LLMUsageStore persists the hub LLM proxy's per-user daily request counter
// (table llm_usage_daily) so restarts and replicas agree. Both stores
// implement it; callers type-assert (it is not part of Store).
type LLMUsageStore interface {
	// IncrLLMUsage adds n to the user's count for day ("2006-01-02", UTC) and
	// returns the new total.
	IncrLLMUsage(ctx context.Context, userID, day string, n int64) (int64, error)
}
