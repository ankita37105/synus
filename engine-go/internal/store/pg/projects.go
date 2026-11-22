package pg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

const projectCols = `id, user_id, name, slug, node_id, status, max_parallel, created_at, updated_at`

func scanProject(r pgx.Row) (contracts.Project, error) {
	var (
		p      contracts.Project
		cr, up time.Time
	)
	if err := r.Scan(&p.ID, &p.UserID, &p.Name, &p.Slug, &p.NodeID, &p.Status, &p.MaxParallel, &cr, &up); err != nil {
		return contracts.Project{}, mapErr("scan project", err)
	}
	p.MaxParallel = contracts.ClampProjectMaxParallel(p.MaxParallel)
	p.CreatedAt, p.UpdatedAt = cr.UTC(), up.UTC()
	return p, nil
}

// lockProject serialises the lock-sensitive operations of one project (claiming
// the next queued task, moving the pinned node) inside tx. The advisory lock is
// transaction-scoped, so it is released on commit or rollback.
func lockProject(ctx context.Context, tx pgx.Tx, userID, projectID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "synus-project:"+userID+":"+projectID)
	return err
}

// CreateProject inserts a project; ErrConflict if the user already has the slug.
func (s *Store) CreateProject(ctx context.Context, p contracts.Project) (contracts.Project, error) {
	if err := validateUserID(p.UserID); err != nil {
		return contracts.Project{}, err
	}
	if p.ID == "" {
		p.ID = newID()
	}
	if p.Status == "" {
		p.Status = contracts.ProjectActive
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now()
	}
	p.MaxParallel = contracts.ClampProjectMaxParallel(p.MaxParallel)
	p.CreatedAt = p.CreatedAt.UTC().Truncate(time.Second)
	p.UpdatedAt = p.CreatedAt
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO projects(`+projectCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		p.ID, p.UserID, p.Name, p.Slug, p.NodeID, p.Status, p.MaxParallel, p.CreatedAt, p.UpdatedAt); err != nil {
		return contracts.Project{}, mapErr("insert project", err)
	}
	return p, nil
}

// GetProject returns the user's project.
func (s *Store) GetProject(ctx context.Context, userID, projectID string) (contracts.Project, error) {
	return scanProject(s.pool.QueryRow(ctx,
		`SELECT `+projectCols+` FROM projects WHERE id = $1 AND user_id = $2`, projectID, userID))
}

// GetProjectBySlug returns the user's project with that slug.
func (s *Store) GetProjectBySlug(ctx context.Context, userID, slug string) (contracts.Project, error) {
	return scanProject(s.pool.QueryRow(ctx,
		`SELECT `+projectCols+` FROM projects WHERE slug = $1 AND user_id = $2`, slug, userID))
}

// ListProjects returns the user's projects, newest first.
func (s *Store) ListProjects(ctx context.Context, userID string) ([]contracts.Project, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+projectCols+` FROM projects WHERE user_id = $1 ORDER BY created_at DESC, ord DESC`, userID)
	if err != nil {
		return nil, mapErr("list projects", err)
	}
	defer rows.Close()
	var out []contracts.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, mapErr("list projects", rows.Err())
}

// UpdateProject applies the patch; moving the pinned node needs an idle project.
func (s *Store) UpdateProject(ctx context.Context, userID, projectID string, p contracts.ProjectPatch) (contracts.Project, error) {
	var out contracts.Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, userID, projectID); err != nil {
			return err
		}
		cur, err := scanProject(tx.QueryRow(ctx,
			`SELECT `+projectCols+` FROM projects WHERE id = $1 AND user_id = $2 FOR UPDATE`, projectID, userID))
		if err != nil {
			return err
		}
		var sl setList
		if p.Name != nil {
			sl.add("name", *p.Name)
		}
		if p.Status != nil {
			sl.add("status", *p.Status)
		}
		if p.MaxParallel != nil {
			if n := contracts.ClampProjectMaxParallel(*p.MaxParallel); n != cur.MaxParallel {
				sl.add("max_parallel", n)
			}
		}
		if p.NodeID != nil && *p.NodeID != cur.NodeID {
			var busy int
			if err := tx.QueryRow(ctx,
				`SELECT count(*) FROM tasks WHERE user_id = $1 AND project_id = $2 AND status IN ('running','waiting','queued')`,
				userID, projectID).Scan(&busy); err != nil {
				return err
			}
			if busy > 0 {
				return contracts.ErrProjectBusy
			}
			sl.add("node_id", *p.NodeID)
		}
		if sl.empty() {
			out = cur
			return nil
		}
		sl.add("updated_at", time.Now().UTC())
		q, args := sl.update("projects", []string{"id", "user_id"}, []any{projectID, userID}, projectCols)
		out, err = scanProject(tx.QueryRow(ctx, q, args...))
		return err
	})
	if err != nil {
		return contracts.Project{}, mapErr("update project", err)
	}
	return out, nil
}

// PinProjectNode pins an unpinned project to nodeID and returns the current row.
func (s *Store) PinProjectNode(ctx context.Context, userID, projectID, nodeID string) (contracts.Project, error) {
	if _, err := s.pool.Exec(ctx,
		`UPDATE projects SET node_id = $3, updated_at = $4 WHERE id = $1 AND user_id = $2 AND node_id = ''`,
		projectID, userID, nodeID, time.Now().UTC()); err != nil {
		return contracts.Project{}, mapErr("pin project", err)
	}
	return s.GetProject(ctx, userID, projectID)
}

// DeleteProject removes the project; its threads and tasks keep their history
// but lose the project link.
func (s *Store) DeleteProject(ctx context.Context, userID, projectID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Serialise with ClaimNextProjectTask, then stop what is still waiting
		// for the lock so no task is left queued without a project.
		if err := lockProject(ctx, tx, userID, projectID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM projects WHERE id = $1 AND user_id = $2`, projectID, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return contracts.ErrNotFound
		}
		if _, err := tx.Exec(ctx,
			`UPDATE tasks SET status = 'stopped', finished_at = $3, error = 'the project was deleted'
			 WHERE user_id = $1 AND project_id = $2 AND status = 'queued'`, userID, projectID, time.Now().UTC()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE threads SET project_id = '' WHERE user_id = $1 AND project_id = $2`, userID, projectID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE tasks SET project_id = '' WHERE user_id = $1 AND project_id = $2`, userID, projectID)
		return err
	})
	return mapErr("delete project", err)
}

// ---- project / delegation task queries ----

// SetTaskSummary stores the node-reported summary (also on finished tasks).
func (s *Store) SetTaskSummary(ctx context.Context, userID, taskID, summary string) (contracts.Task, error) {
	return scanTask(s.pool.QueryRow(ctx,
		`UPDATE tasks SET summary = $3 WHERE id = $1 AND user_id = $2 RETURNING `+taskCols, taskID, userID, summary))
}

// ClaimNextProjectTask starts the oldest queued task of the project whose
// thread has no running/waiting task, while fewer than the project's
// max_parallel tasks are running or waiting (docs/autonomy-contract.md 6.2).
// Tasks with an empty thread id never block each other.
func (s *Store) ClaimNextProjectTask(ctx context.Context, userID, projectID string) (contracts.Task, bool, error) {
	if projectID == "" {
		return contracts.Task{}, false, nil
	}
	var (
		out contracts.Task
		ok  bool
	)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, userID, projectID); err != nil {
			return err
		}
		maxPar := contracts.ProjectMaxParallelDefault
		switch err := tx.QueryRow(ctx,
			`SELECT max_parallel FROM projects WHERE id = $1 AND user_id = $2`, projectID, userID).Scan(&maxPar); {
		case errors.Is(err, pgx.ErrNoRows):
			maxPar = 1 // detached / deleted project: historic one-at-a-time lock
		case err != nil:
			return err
		}
		maxPar = contracts.ClampProjectMaxParallel(maxPar)
		var active int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM tasks WHERE user_id = $1 AND project_id = $2 AND status IN ('running','waiting')`,
			userID, projectID).Scan(&active); err != nil {
			return err
		}
		if active >= maxPar {
			return nil
		}
		t, err := scanTask(tx.QueryRow(ctx,
			`UPDATE tasks SET status = 'running' WHERE id = (
			   SELECT q.id FROM tasks q WHERE q.user_id = $1 AND q.project_id = $2 AND q.status = 'queued'
			     AND (q.thread_id = '' OR NOT EXISTS (
			       SELECT 1 FROM tasks a WHERE a.user_id = q.user_id AND a.project_id = q.project_id
			         AND a.thread_id = q.thread_id AND a.status IN ('running','waiting')))
			   ORDER BY q.ord ASC LIMIT 1 FOR UPDATE OF q)
			 RETURNING `+taskCols, userID, projectID))
		if err == contracts.ErrNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		out, ok = t, true
		return nil
	})
	if err != nil {
		return contracts.Task{}, false, mapErr("claim task", err)
	}
	return out, ok, nil
}

// ActiveProjectTask returns the running/waiting task holding the project lock.
func (s *Store) ActiveProjectTask(ctx context.Context, userID, projectID string) (contracts.Task, bool, error) {
	if projectID == "" {
		return contracts.Task{}, false, nil
	}
	t, err := scanTask(s.pool.QueryRow(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE user_id = $1 AND project_id = $2 AND status IN ('running','waiting')
		 ORDER BY ord ASC LIMIT 1`, userID, projectID))
	if err == contracts.ErrNotFound {
		return contracts.Task{}, false, nil
	}
	return t, err == nil, err
}

func (s *Store) queryTasks(ctx context.Context, q string, args ...any) ([]contracts.Task, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list tasks", err)
	}
	defer rows.Close()
	var out []contracts.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr("list tasks", rows.Err())
}

// ListProjectTasks returns the project's tasks oldest first.
func (s *Store) ListProjectTasks(ctx context.Context, userID, projectID, status string) ([]contracts.Task, error) {
	if status != "" {
		return s.queryTasks(ctx, `SELECT `+taskCols+` FROM tasks WHERE user_id = $1 AND project_id = $2 AND status = $3
			ORDER BY ord ASC LIMIT 500`, userID, projectID, status)
	}
	return s.queryTasks(ctx, `SELECT `+taskCols+` FROM tasks WHERE user_id = $1 AND project_id = $2
		ORDER BY ord ASC LIMIT 500`, userID, projectID)
}

// ListChildTasks returns the tasks delegated by parentID, oldest first.
func (s *Store) ListChildTasks(ctx context.Context, userID, parentID string) ([]contracts.Task, error) {
	if parentID == "" {
		return nil, nil
	}
	return s.queryTasks(ctx, `SELECT `+taskCols+` FROM tasks WHERE user_id = $1 AND parent_task_id = $2
		ORDER BY ord ASC LIMIT 500`, userID, parentID)
}

// ListActiveChildTasks returns the parent's non-terminal children, oldest first.
func (s *Store) ListActiveChildTasks(ctx context.Context, userID, parentID string) ([]contracts.Task, error) {
	if parentID == "" {
		return nil, nil
	}
	return s.queryTasks(ctx, `SELECT `+taskCols+` FROM tasks WHERE user_id = $1 AND parent_task_id = $2
		AND status NOT IN ('done','failed','stopped') ORDER BY ord ASC`, userID, parentID)
}

// RunningTasksByNode counts the tasks currently loading each node.
func (s *Store) RunningTasksByNode(ctx context.Context, userID string) (map[string]int, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT node_id, count(*) FROM tasks WHERE user_id = $1
		 AND (status IN ('running','waiting') OR (status = 'queued' AND project_id = ''))
		 GROUP BY node_id`, userID)
	if err != nil {
		return nil, mapErr("running tasks", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var n string
		var c int
		if err := rows.Scan(&n, &c); err != nil {
			return nil, mapErr("scan running tasks", err)
		}
		out[n] = c
	}
	return out, mapErr("running tasks", rows.Err())
}

// ClearTaskProject detaches the project from its tasks.
func (s *Store) ClearTaskProject(ctx context.Context, userID, projectID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE tasks SET project_id = '' WHERE user_id = $1 AND project_id = $2`, userID, projectID)
	return mapErr("detach tasks", err)
}

// IncrLLMUsage adds n to the user's LLM proxy count for day ("2006-01-02",
// UTC) and returns the new total (contracts.LLMUsageStore).
func (s *Store) IncrLLMUsage(ctx context.Context, userID, day string, n int64) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	var total int64
	if err := s.pool.QueryRow(ctx,
		`INSERT INTO llm_usage_daily(user_id, day, count) VALUES($1,$2,$3)
		 ON CONFLICT (user_id, day) DO UPDATE SET count = llm_usage_daily.count + EXCLUDED.count
		 RETURNING count`, userID, day, n).Scan(&total); err != nil {
		return 0, mapErr("llm usage", err)
	}
	return total, nil
}
