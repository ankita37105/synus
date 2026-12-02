package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// ErrProjectBusy is contracts.ErrProjectBusy.
var (
	ErrProjectBusy = contracts.ErrProjectBusy
	ErrConflict    = contracts.ErrConflict
)

// migrateProjects upgrades control.db in place: the v2.1 task columns and the
// project indexes (created here, after the columns exist, so old databases work).
func migrateProjects(db *sql.DB) error {
	for _, c := range [][3]string{
		{"tasks", "project_id", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "parent_task_id", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "model_secret_id", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "prompt", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "summary", "TEXT NOT NULL DEFAULT ''"},
		{"projects", "max_parallel", "INTEGER NOT NULL DEFAULT 4"},
	} {
		if err := ensureColumn(db, c[0], c[1], c[2]); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_slug ON projects(user_id, slug)`,
		`CREATE INDEX IF NOT EXISTS idx_projects_user ON projects(user_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(user_id, project_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_parent ON tasks(user_id, parent_task_id)`,
	} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return migrateLLMUsage(db)
}

// migrateLLMUsage creates llm_usage_daily with the per-bot shape (migration 028:
// PK (user_id, day, bot_id), bot_id '' = not attributed) or rebuilds a dev
// table that still has the old (user_id, day) primary key.
func migrateLLMUsage(db *sql.DB) error {
	const ddl = `(
		   user_id    TEXT NOT NULL,
		   day        TEXT NOT NULL,
		   bot_id     TEXT NOT NULL DEFAULT '',
		   count      INTEGER NOT NULL DEFAULT 0,
		   tokens_in  INTEGER NOT NULL DEFAULT 0,
		   tokens_out INTEGER NOT NULL DEFAULT 0,
		   PRIMARY KEY(user_id, day, bot_id))`
	var cols, hasBot int
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(name = 'bot_id'), 0) FROM pragma_table_info('llm_usage_daily')`).Scan(&cols, &hasBot); err != nil {
		return err
	}
	if cols == 0 {
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS llm_usage_daily` + ddl)
		return err
	}
	if hasBot > 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`DROP TABLE IF EXISTS llm_usage_daily_v2`,
		`CREATE TABLE llm_usage_daily_v2` + ddl,
		`INSERT INTO llm_usage_daily_v2(user_id, day, bot_id, count) SELECT user_id, day, '', count FROM llm_usage_daily`,
		`DROP TABLE llm_usage_daily`,
		`ALTER TABLE llm_usage_daily_v2 RENAME TO llm_usage_daily`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("migrate llm_usage_daily: %w", err)
		}
	}
	return tx.Commit()
}

const projectCols = `id, user_id, name, slug, node_id, status, max_parallel, created_at, updated_at`

func scanProject(r rowScanner) (contracts.Project, error) {
	var (
		p      contracts.Project
		cr, up int64
	)
	err := r.Scan(&p.ID, &p.UserID, &p.Name, &p.Slug, &p.NodeID, &p.Status, &p.MaxParallel, &cr, &up)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Project{}, ErrNotFound
	}
	if err != nil {
		return contracts.Project{}, err
	}
	p.MaxParallel = contracts.ClampProjectMaxParallel(p.MaxParallel)
	p.CreatedAt, p.UpdatedAt = time.Unix(cr, 0).UTC(), time.Unix(up, 0).UTC()
	return p, nil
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
		p.CreatedAt = time.Now().UTC()
	}
	p.MaxParallel = contracts.ClampProjectMaxParallel(p.MaxParallel)
	p.CreatedAt = p.CreatedAt.Truncate(time.Second)
	p.UpdatedAt = p.CreatedAt
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO projects(`+projectCols+`) VALUES(?,?,?,?,?,?,?,?,?)`,
		p.ID, p.UserID, p.Name, p.Slug, p.NodeID, p.Status, p.MaxParallel, p.CreatedAt.Unix(), p.UpdatedAt.Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return contracts.Project{}, fmt.Errorf("%w: project slug %q taken", ErrConflict, p.Slug)
		}
		return contracts.Project{}, fmt.Errorf("store: insert project: %w", err)
	}
	return p, nil
}

// GetProject returns the user's project.
func (s *Store) GetProject(ctx context.Context, userID, projectID string) (contracts.Project, error) {
	return scanProject(s.control.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE id = ? AND user_id = ?`, projectID, userID))
}

// GetProjectBySlug returns the user's project with that slug.
func (s *Store) GetProjectBySlug(ctx context.Context, userID, slug string) (contracts.Project, error) {
	return scanProject(s.control.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE slug = ? AND user_id = ?`, slug, userID))
}

// ListProjects returns the user's projects, newest first.
func (s *Store) ListProjects(ctx context.Context, userID string) ([]contracts.Project, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE user_id = ? ORDER BY created_at DESC, rowid DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list projects: %w", err)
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
	return out, rows.Err()
}

// UpdateProject applies the patch; moving the pinned node needs an idle project.
func (s *Store) UpdateProject(ctx context.Context, userID, projectID string, p contracts.ProjectPatch) (contracts.Project, error) {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Project{}, err
	}
	defer tx.Rollback()
	cur, err := scanProject(tx.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE id = ? AND user_id = ?`, projectID, userID))
	if err != nil {
		return contracts.Project{}, err
	}
	var sets []string
	var args []any
	add := func(col string, v any) {
		sets = append(sets, col+" = ?")
		args = append(args, v)
	}
	if p.Name != nil {
		add("name", *p.Name)
	}
	if p.Status != nil {
		add("status", *p.Status)
	}
	if p.MaxParallel != nil {
		if n := contracts.ClampProjectMaxParallel(*p.MaxParallel); n != cur.MaxParallel {
			add("max_parallel", n)
		}
	}
	if p.NodeID != nil && *p.NodeID != cur.NodeID {
		var busy int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM tasks WHERE user_id = ? AND project_id = ? AND status IN ('running','waiting','queued')`,
			userID, projectID).Scan(&busy); err != nil {
			return contracts.Project{}, err
		}
		if busy > 0 {
			return contracts.Project{}, ErrProjectBusy
		}
		add("node_id", *p.NodeID)
	}
	if len(sets) == 0 {
		return cur, nil
	}
	add("updated_at", time.Now().UTC().Unix())
	args = append(args, projectID, userID)
	if _, err := tx.ExecContext(ctx, `UPDATE projects SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...); err != nil {
		return contracts.Project{}, fmt.Errorf("store: update project: %w", err)
	}
	out, err := scanProject(tx.QueryRowContext(ctx, `SELECT `+projectCols+` FROM projects WHERE id = ?`, projectID))
	if err != nil {
		return contracts.Project{}, err
	}
	return out, tx.Commit()
}

// PinProjectNode pins an unpinned project to nodeID and returns the current row.
func (s *Store) PinProjectNode(ctx context.Context, userID, projectID, nodeID string) (contracts.Project, error) {
	if _, err := s.control.ExecContext(ctx,
		`UPDATE projects SET node_id = ?, updated_at = ? WHERE id = ? AND user_id = ? AND node_id = ''`,
		nodeID, time.Now().UTC().Unix(), projectID, userID); err != nil {
		return contracts.Project{}, fmt.Errorf("store: pin project: %w", err)
	}
	return s.GetProject(ctx, userID, projectID)
}

// DeleteProject removes the project; its threads and tasks keep their history
// but lose the project link.
func (s *Store) DeleteProject(ctx context.Context, userID, projectID string) error {
	// One control.db transaction: delete the project, stop the tasks still
	// waiting for its lock (they could never start), detach the rest.
	// the bots schema is applied before the transaction (control.db may allow one connection)
	_, berr := s.bdb(ctx)
	botsReady := berr == nil
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id = ? AND user_id = ?`, projectID, userID)
	if err != nil {
		return fmt.Errorf("store: delete project: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE tasks SET status = 'stopped', finished_at = ?, error = 'the project was deleted'
		 WHERE user_id = ? AND project_id = ? AND status = 'queued'`,
		time.Now().UTC().Unix(), userID, projectID); err != nil {
		return fmt.Errorf("store: stop queued tasks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET project_id = '' WHERE user_id = ? AND project_id = ?`, userID, projectID); err != nil {
		return fmt.Errorf("store: detach tasks: %w", err)
	}
	// bots made inside the project become plain bots
	if botsReady {
		if _, err := tx.ExecContext(ctx, `UPDATE bots SET project_id = '' WHERE user_id = ? AND project_id = ?`, userID, projectID); err != nil {
			return fmt.Errorf("store: detach bots: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	if _, err := v.db.ExecContext(ctx, `UPDATE threads SET project_id = '' WHERE project_id = ?`, projectID); err != nil {
		return fmt.Errorf("store: detach threads: %w", err)
	}
	return nil
}

// IncrLLMUsage adds n to the user's LLM proxy count for day ("2006-01-02",
// UTC) and returns the new total (contracts.LLMUsageStore).
func (s *Store) IncrLLMUsage(ctx context.Context, userID, day string, n int64) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	return s.AddBotLLMUsage(ctx, userID, "", day, n, 0, 0)
}
