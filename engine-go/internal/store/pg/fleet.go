package pg

// fleet.go implements contracts.FleetStore on Postgres (migration 016).

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/synus/hub/internal/contracts"
)

var _ contracts.FleetStore = (*Store)(nil)

func decodeTags(raw string) []string {
	var t []string
	_ = json.Unmarshal([]byte(raw), &t)
	if t == nil {
		t = []string{}
	}
	return t
}

func (s *Store) GetNodeFleet(ctx context.Context, userID, nodeID string) (contracts.NodeFleet, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.NodeFleet{}, err
	}
	var tags, role string
	if err := s.pool.QueryRow(ctx, `SELECT tags, role FROM nodes WHERE id = $1 AND user_id = $2`, nodeID, userID).Scan(&tags, &role); err != nil {
		return contracts.NodeFleet{}, mapErr("get node fleet", err)
	}
	return contracts.NodeFleet{Tags: decodeTags(tags), Role: role}, nil
}

func (s *Store) ListNodeFleet(ctx context.Context, userID string) (map[string]contracts.NodeFleet, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, tags, role FROM nodes WHERE user_id = $1`, userID)
	if err != nil {
		return nil, mapErr("list node fleet", err)
	}
	defer rows.Close()
	out := map[string]contracts.NodeFleet{}
	for rows.Next() {
		var id, tags, role string
		if err := rows.Scan(&id, &tags, &role); err != nil {
			return nil, mapErr("list node fleet", err)
		}
		if t := decodeTags(tags); len(t) > 0 || role != "" {
			out[id] = contracts.NodeFleet{Tags: t, Role: role}
		}
	}
	return out, mapErr("list node fleet", rows.Err())
}

func (s *Store) SetNodeFleet(ctx context.Context, userID, nodeID string, f contracts.NodeFleet) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if f.Tags == nil {
		f.Tags = []string{}
	}
	raw, _ := json.Marshal(f.Tags)
	tag, err := s.pool.Exec(ctx, `UPDATE nodes SET tags = $3, role = $4 WHERE id = $1 AND user_id = $2`, nodeID, userID, string(raw), f.Role)
	if err != nil {
		return mapErr("set node fleet", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

func (s *Store) CreatePlan(ctx context.Context, p contracts.Plan) (contracts.Plan, error) {
	if err := validateUserID(p.UserID); err != nil {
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
	_, err := s.pool.Exec(ctx, `INSERT INTO task_plans(id, user_id, thread_id, parent_task_id, status, max_parallel, lanes, created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, p.ID, p.UserID, p.ThreadID, p.ParentTaskID, p.Status, p.MaxParallel, string(lanes), p.CreatedAt)
	if err != nil {
		return contracts.Plan{}, mapErr("create plan", err)
	}
	return p, nil
}

const planCols = `id, user_id, thread_id, parent_task_id, status, max_parallel, lanes, created_at`

func scanPlan(row pgx.Row) (contracts.Plan, error) {
	var p contracts.Plan
	var lanes string
	var at time.Time
	if err := row.Scan(&p.ID, &p.UserID, &p.ThreadID, &p.ParentTaskID, &p.Status, &p.MaxParallel, &lanes, &at); err != nil {
		return contracts.Plan{}, err
	}
	_ = json.Unmarshal([]byte(lanes), &p.Lanes)
	p.CreatedAt = at.UTC()
	return p, nil
}

func (s *Store) GetPlan(ctx context.Context, userID, planID string) (contracts.Plan, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Plan{}, err
	}
	p, err := scanPlan(s.pool.QueryRow(ctx, `SELECT `+planCols+` FROM task_plans WHERE id = $1 AND user_id = $2`, planID, userID))
	if err != nil {
		return contracts.Plan{}, mapErr("get plan", err)
	}
	return p, nil
}

func (s *Store) ListPlans(ctx context.Context, userID, threadID string) ([]contracts.Plan, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+planCols+` FROM task_plans WHERE user_id = $1 AND thread_id = $2 ORDER BY created_at DESC, id DESC LIMIT 20`, userID, threadID)
	if err != nil {
		return nil, mapErr("list plans", err)
	}
	defer rows.Close()
	out := []contracts.Plan{}
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, mapErr("list plans", err)
		}
		out = append(out, p)
	}
	return out, mapErr("list plans", rows.Err())
}

func (s *Store) SetPlanStatus(ctx context.Context, userID, planID, status string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE task_plans SET status = $3 WHERE id = $1 AND user_id = $2`, planID, userID, status)
	if err != nil {
		return mapErr("set plan status", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

func (s *Store) TagTask(ctx context.Context, userID, taskID, planID, label string, attempt int) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE tasks SET plan_id = $3, lane_label = $4, attempt = $5 WHERE id = $1 AND user_id = $2`, taskID, userID, planID, label, attempt)
	if err != nil {
		return mapErr("tag task", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

func (s *Store) ListPlanLanes(ctx context.Context, userID, planID string) ([]contracts.PlanLane, error) {
	p, err := s.GetPlan(ctx, userID, planID)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, lane_label, attempt, node_id, status, steps_done, error, summary
		FROM tasks WHERE user_id = $1 AND plan_id = $2 ORDER BY attempt ASC, ord ASC`, userID, planID)
	if err != nil {
		return nil, mapErr("list plan lanes", err)
	}
	defer rows.Close()
	var tasks []contracts.PlanLane
	for rows.Next() {
		l := contracts.PlanLane{PlanID: planID}
		if err := rows.Scan(&l.TaskID, &l.Label, &l.Attempt, &l.NodeID, &l.Status, &l.StepsDone, &l.Error, &l.Summary); err != nil {
			return nil, mapErr("list plan lanes", err)
		}
		tasks = append(tasks, l)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr("list plan lanes", err)
	}
	return contracts.MergeLanes(p, tasks), nil
}

// ---- claims ----

func (s *Store) AcquireClaims(ctx context.Context, userID, holder, label, nodeID string, resources []string, now, expires time.Time) (*contracts.Claim, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rs := append([]string(nil), resources...)
	sort.Strings(rs) // fixed lock order: two acquirers cannot deadlock each other
	var conflict *contracts.Claim
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		for _, r := range rs {
			// Insert, or take over a claim that is expired or already ours.
			tag, err := tx.Exec(ctx, `INSERT INTO node_claims(user_id, resource, holder, label, node_id, created_at, expires_at)
				VALUES($1,$2,$3,$4,$5,$6,$7)
				ON CONFLICT (user_id, resource) DO UPDATE SET holder = excluded.holder, label = excluded.label,
				  node_id = excluded.node_id, created_at = excluded.created_at, expires_at = excluded.expires_at
				WHERE node_claims.expires_at <= $6 OR node_claims.holder = excluded.holder`,
				userID, r, holder, label, nodeID, now, expires)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				continue
			}
			var c contracts.Claim
			var created, exp time.Time
			if err := tx.QueryRow(ctx, `SELECT holder, label, node_id, created_at, expires_at FROM node_claims WHERE user_id = $1 AND resource = $2`, userID, r).
				Scan(&c.Holder, &c.Label, &c.NodeID, &created, &exp); err != nil {
				return err
			}
			c.UserID, c.Resource, c.CreatedAt, c.ExpiresAt = userID, r, created.UTC(), exp.UTC()
			conflict = &c
			return errClaimConflict // roll back everything taken so far
		}
		return nil
	})
	if conflict != nil {
		return conflict, nil
	}
	if err != nil {
		return nil, mapErr("acquire claims", err)
	}
	return nil, nil
}

type claimConflict struct{}

func (claimConflict) Error() string { return "claim conflict" }

var errClaimConflict error = claimConflict{}

func (s *Store) ExtendClaims(ctx context.Context, userID, holder string, expires time.Time) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE node_claims SET expires_at = $3 WHERE user_id = $1 AND holder = $2`, userID, holder, expires)
	if err != nil {
		return 0, mapErr("extend claims", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *Store) ReleaseClaims(ctx context.Context, userID, holder string) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM node_claims WHERE user_id = $1 AND holder = $2`, userID, holder)
	if err != nil {
		return 0, mapErr("release claims", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *Store) SweepClaims(ctx context.Context, now time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM node_claims WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, mapErr("sweep claims", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *Store) ListClaims(ctx context.Context, userID string, now time.Time) ([]contracts.Claim, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT resource, holder, label, node_id, created_at, expires_at FROM node_claims
		WHERE user_id = $1 AND expires_at > $2 ORDER BY resource`, userID, now)
	if err != nil {
		return nil, mapErr("list claims", err)
	}
	defer rows.Close()
	out := []contracts.Claim{}
	for rows.Next() {
		c := contracts.Claim{UserID: userID}
		var created, exp time.Time
		if err := rows.Scan(&c.Resource, &c.Holder, &c.Label, &c.NodeID, &created, &exp); err != nil {
			return nil, mapErr("list claims", err)
		}
		c.CreatedAt, c.ExpiresAt = created.UTC(), exp.UTC()
		out = append(out, c)
	}
	return out, mapErr("list claims", rows.Err())
}

func (s *Store) GetTaskLane(ctx context.Context, userID, taskID string) (string, string, int, error) {
	if err := validateUserID(userID); err != nil {
		return "", "", 0, err
	}
	var plan, label string
	var attempt int
	err := s.pool.QueryRow(ctx, `SELECT plan_id, lane_label, attempt FROM tasks WHERE id = $1 AND user_id = $2`, taskID, userID).Scan(&plan, &label, &attempt)
	if err == nil && plan == "" {
		return "", "", 0, contracts.ErrNotFound
	}
	return plan, label, attempt, mapErr("get task lane", err)
}
