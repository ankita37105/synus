package store

// fleet.go implements contracts.FleetStore on the SQLite control.db. Like
// pools.go its schema is applied lazily so schema_control.sql stays untouched;
// the Postgres twin is store/pg/fleet.go (migration 016).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.FleetStore = (*Store)(nil)

const schemaFleet = `
CREATE TABLE IF NOT EXISTS task_plans(
  id             TEXT PRIMARY KEY,
  user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  thread_id      TEXT NOT NULL DEFAULT '',
  parent_task_id TEXT NOT NULL DEFAULT '',
  status         TEXT NOT NULL DEFAULT 'running',
  max_parallel   INTEGER NOT NULL DEFAULT 4,
  lanes          TEXT NOT NULL DEFAULT '[]',
  created_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_plans_thread ON task_plans(user_id, thread_id, created_at);
CREATE TABLE IF NOT EXISTS node_claims(
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  resource   TEXT NOT NULL,
  holder     TEXT NOT NULL,
  label      TEXT NOT NULL DEFAULT '',
  node_id    TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY(user_id, resource)
);
CREATE INDEX IF NOT EXISTS idx_node_claims_holder ON node_claims(user_id, holder);
CREATE INDEX IF NOT EXISTS idx_node_claims_expiry ON node_claims(expires_at);
`

var (
	fleetSchemaDone sync.Map // *Store -> struct{}
	fleetSchemaMu   sync.Mutex
)

func (s *Store) fdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := fleetSchemaDone.Load(s); ok {
		return s.control, nil
	}
	fleetSchemaMu.Lock()
	defer fleetSchemaMu.Unlock()
	if _, ok := fleetSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaFleet); err != nil {
		return nil, fmt.Errorf("store: apply fleet schema: %w", err)
	}
	for _, c := range [][3]string{
		{"nodes", "tags", "TEXT NOT NULL DEFAULT '[]'"},
		{"nodes", "role", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "plan_id", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "lane_label", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "attempt", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := ensureColumn(s.control, c[0], c[1], c[2]); err != nil {
			return nil, fmt.Errorf("store: fleet column %s.%s: %w", c[0], c[1], err)
		}
	}
	if _, err := s.control.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_tasks_plan ON tasks(user_id, plan_id)`); err != nil {
		return nil, fmt.Errorf("store: fleet index: %w", err)
	}
	fleetSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

func decodeTags(raw string) []string {
	var t []string
	_ = json.Unmarshal([]byte(raw), &t)
	if t == nil {
		t = []string{}
	}
	return t
}

func (s *Store) GetNodeFleet(ctx context.Context, userID, nodeID string) (contracts.NodeFleet, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return contracts.NodeFleet{}, err
	}
	var tags, role string
	err = db.QueryRowContext(ctx, `SELECT tags, role FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID).Scan(&tags, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.NodeFleet{}, ErrNotFound
	}
	if err != nil {
		return contracts.NodeFleet{}, fmt.Errorf("store: get node fleet: %w", err)
	}
	return contracts.NodeFleet{Tags: decodeTags(tags), Role: role}, nil
}

func (s *Store) ListNodeFleet(ctx context.Context, userID string) (map[string]contracts.NodeFleet, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id, tags, role FROM nodes WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list node fleet: %w", err)
	}
	defer rows.Close()
	out := map[string]contracts.NodeFleet{}
	for rows.Next() {
		var id, tags, role string
		if err := rows.Scan(&id, &tags, &role); err != nil {
			return nil, err
		}
		if t := decodeTags(tags); len(t) > 0 || role != "" {
			out[id] = contracts.NodeFleet{Tags: t, Role: role}
		}
	}
	return out, rows.Err()
}

func (s *Store) SetNodeFleet(ctx context.Context, userID, nodeID string, f contracts.NodeFleet) error {
	db, err := s.fdb(ctx)
	if err != nil {
		return err
	}
	if f.Tags == nil {
		f.Tags = []string{}
	}
	raw, _ := json.Marshal(f.Tags)
	res, err := db.ExecContext(ctx, `UPDATE nodes SET tags = ?, role = ? WHERE id = ? AND user_id = ?`, string(raw), f.Role, nodeID, userID)
	if err != nil {
		return fmt.Errorf("store: set node fleet: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreatePlan(ctx context.Context, p contracts.Plan) (contracts.Plan, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return contracts.Plan{}, err
	}
	if p.Status == "" {
		p.Status = contracts.PlanRunning
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	if p.Lanes == nil {
		p.Lanes = []contracts.LaneSpec{}
	}
	lanes, _ := json.Marshal(p.Lanes)
	_, err = db.ExecContext(ctx, `INSERT INTO task_plans(id, user_id, thread_id, parent_task_id, status, max_parallel, lanes, created_at)
		VALUES(?,?,?,?,?,?,?,?)`, p.ID, p.UserID, p.ThreadID, p.ParentTaskID, p.Status, p.MaxParallel, string(lanes), p.CreatedAt.Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return contracts.Plan{}, ErrConflict
		}
		return contracts.Plan{}, fmt.Errorf("store: create plan: %w", err)
	}
	return p, nil
}

func scanPlan(r rowScanner) (contracts.Plan, error) {
	var p contracts.Plan
	var lanes string
	var at int64
	err := r.Scan(&p.ID, &p.UserID, &p.ThreadID, &p.ParentTaskID, &p.Status, &p.MaxParallel, &lanes, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Plan{}, ErrNotFound
	}
	if err != nil {
		return contracts.Plan{}, err
	}
	_ = json.Unmarshal([]byte(lanes), &p.Lanes)
	p.CreatedAt = time.Unix(at, 0).UTC()
	return p, nil
}

const planCols = `id, user_id, thread_id, parent_task_id, status, max_parallel, lanes, created_at`

func (s *Store) GetPlan(ctx context.Context, userID, planID string) (contracts.Plan, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return contracts.Plan{}, err
	}
	return scanPlan(db.QueryRowContext(ctx, `SELECT `+planCols+` FROM task_plans WHERE id = ? AND user_id = ?`, planID, userID))
}

func (s *Store) ListPlans(ctx context.Context, userID, threadID string) ([]contracts.Plan, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+planCols+` FROM task_plans WHERE user_id = ? AND thread_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 20`, userID, threadID)
	if err != nil {
		return nil, fmt.Errorf("store: list plans: %w", err)
	}
	defer rows.Close()
	out := []contracts.Plan{}
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SetPlanStatus(ctx context.Context, userID, planID, status string) error {
	db, err := s.fdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE task_plans SET status = ? WHERE id = ? AND user_id = ?`, status, planID, userID)
	if err != nil {
		return fmt.Errorf("store: set plan status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) TagTask(ctx context.Context, userID, taskID, planID, label string, attempt int) error {
	db, err := s.fdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE tasks SET plan_id = ?, lane_label = ?, attempt = ? WHERE id = ? AND user_id = ?`, planID, label, attempt, taskID, userID)
	if err != nil {
		return fmt.Errorf("store: tag task: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListPlanLanes(ctx context.Context, userID, planID string) ([]contracts.PlanLane, error) {
	p, err := s.GetPlan(ctx, userID, planID)
	if err != nil {
		return nil, err
	}
	rows, err := s.control.QueryContext(ctx, `SELECT id, lane_label, attempt, node_id, status, steps_done, error, summary
		FROM tasks WHERE user_id = ? AND plan_id = ? ORDER BY attempt ASC, rowid ASC`, userID, planID)
	if err != nil {
		return nil, fmt.Errorf("store: list plan lanes: %w", err)
	}
	defer rows.Close()
	var tasks []contracts.PlanLane
	for rows.Next() {
		l := contracts.PlanLane{PlanID: planID}
		if err := rows.Scan(&l.TaskID, &l.Label, &l.Attempt, &l.NodeID, &l.Status, &l.StepsDone, &l.Error, &l.Summary); err != nil {
			return nil, err
		}
		tasks = append(tasks, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return contracts.MergeLanes(p, tasks), nil
}

// ---- claims ----

func (s *Store) AcquireClaims(ctx context.Context, userID, holder, label, nodeID string, resources []string, now, expires time.Time) (*contracts.Claim, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return nil, err
	}
	// The control database has one connection, so transactions run one at a
	// time: the check-then-write below cannot interleave with another acquirer.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: acquire claims: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	for _, r := range resources {
		var c contracts.Claim
		var created, exp int64
		err := tx.QueryRowContext(ctx, `SELECT holder, label, node_id, created_at, expires_at FROM node_claims WHERE user_id = ? AND resource = ?`, userID, r).
			Scan(&c.Holder, &c.Label, &c.NodeID, &created, &exp)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, fmt.Errorf("store: acquire claims: %w", err)
		case c.Holder != holder && exp > now.Unix():
			c.Resource, c.UserID = r, userID
			c.CreatedAt, c.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(exp, 0).UTC()
			return &c, nil // someone else holds it: take nothing (deferred rollback)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_claims(user_id, resource, holder, label, node_id, created_at, expires_at)
			VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(user_id, resource) DO UPDATE SET holder = excluded.holder, label = excluded.label,
			  node_id = excluded.node_id, created_at = excluded.created_at, expires_at = excluded.expires_at`,
			userID, r, holder, label, nodeID, now.Unix(), expires.Unix()); err != nil {
			return nil, fmt.Errorf("store: acquire claims: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: acquire claims: %w", err)
	}
	return nil, nil
}

func (s *Store) ExtendClaims(ctx context.Context, userID, holder string, expires time.Time) (int, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `UPDATE node_claims SET expires_at = ? WHERE user_id = ? AND holder = ?`, expires.Unix(), userID, holder)
	if err != nil {
		return 0, fmt.Errorf("store: extend claims: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) ReleaseClaims(ctx context.Context, userID, holder string) (int, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM node_claims WHERE user_id = ? AND holder = ?`, userID, holder)
	if err != nil {
		return 0, fmt.Errorf("store: release claims: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) SweepClaims(ctx context.Context, now time.Time) (int, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM node_claims WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, fmt.Errorf("store: sweep claims: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) ListClaims(ctx context.Context, userID string, now time.Time) ([]contracts.Claim, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT resource, holder, label, node_id, created_at, expires_at FROM node_claims
		WHERE user_id = ? AND expires_at > ? ORDER BY resource`, userID, now.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: list claims: %w", err)
	}
	defer rows.Close()
	out := []contracts.Claim{}
	for rows.Next() {
		c := contracts.Claim{UserID: userID}
		var created, exp int64
		if err := rows.Scan(&c.Resource, &c.Holder, &c.Label, &c.NodeID, &created, &exp); err != nil {
			return nil, err
		}
		c.CreatedAt, c.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(exp, 0).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetTaskLane(ctx context.Context, userID, taskID string) (string, string, int, error) {
	db, err := s.fdb(ctx)
	if err != nil {
		return "", "", 0, err
	}
	var plan, label string
	var attempt int
	err = db.QueryRowContext(ctx, `SELECT plan_id, lane_label, attempt FROM tasks WHERE id = ? AND user_id = ?`, taskID, userID).Scan(&plan, &label, &attempt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && plan == "") {
		return "", "", 0, ErrNotFound
	}
	return plan, label, attempt, err
}
