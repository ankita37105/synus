package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func scanSchedule(r rowScanner) (contracts.Schedule, error) {
	var (
		sc      contracts.Schedule
		en, nxt int64
	)
	err := r.Scan(&sc.ID, &sc.UserID, &sc.NodeID, &sc.Name, &sc.Cron, &en, &nxt, &sc.LastStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Schedule{}, ErrNotFound
	}
	if err != nil {
		return contracts.Schedule{}, err
	}
	sc.Enabled = en != 0
	if nxt > 0 {
		sc.NextRun = time.Unix(nxt, 0).UTC()
	}
	return sc, nil
}

const schedCols = `id, user_id, node_id, name, cron, enabled, next_run, last_status`

// ReplaceSchedules swaps the node's schedule list (node must belong to userID).
func (s *Store) ReplaceSchedules(ctx context.Context, userID, nodeID string, list []contracts.Schedule) error {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM schedules WHERE node_id = ?`, nodeID); err != nil {
		return err
	}
	for _, sc := range list {
		var en, nxt int64
		if sc.Enabled {
			en = 1
		}
		if !sc.NextRun.IsZero() {
			nxt = sc.NextRun.Unix()
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO schedules(`+schedCols+`) VALUES(?,?,?,?,?,?,?,?)`,
			sc.ID, userID, nodeID, sc.Name, sc.Cron, en, nxt, sc.LastStatus); err != nil {
			return fmt.Errorf("store: insert schedule: %w", err)
		}
	}
	return tx.Commit()
}

// ListSchedules returns the user's mirrored schedules.
func (s *Store) ListSchedules(ctx context.Context, userID string) ([]contracts.Schedule, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT `+schedCols+` FROM schedules WHERE user_id = ? ORDER BY node_id, name, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []contracts.Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// GetSchedule returns one schedule by id.
func (s *Store) GetSchedule(ctx context.Context, userID, scheduleID string) (contracts.Schedule, error) {
	return scanSchedule(s.control.QueryRowContext(ctx,
		`SELECT `+schedCols+` FROM schedules WHERE user_id = ? AND id = ? ORDER BY node_id LIMIT 1`, userID, scheduleID))
}

// SetScheduleEnabled flips the mirrored enabled flag.
func (s *Store) SetScheduleEnabled(ctx context.Context, userID, scheduleID string, enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	res, err := s.control.ExecContext(ctx,
		`UPDATE schedules SET enabled = ? WHERE user_id = ? AND id = ?`, v, userID, scheduleID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type ruleJSON struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode"`
}

// GetRules returns the user's rules (empty list when none saved).
func (s *Store) GetRules(ctx context.Context, userID string) ([]contracts.Rule, error) {
	var body string
	err := s.control.QueryRowContext(ctx, `SELECT body FROM rules WHERE user_id = ?`, userID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return []contracts.Rule{}, nil
	}
	if err != nil {
		return nil, err
	}
	var raw []ruleJSON
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return nil, fmt.Errorf("store: decode rules: %w", err)
	}
	out := make([]contracts.Rule, 0, len(raw))
	for _, r := range raw {
		out = append(out, contracts.Rule{ID: r.ID, Action: r.Action, Mode: r.Mode})
	}
	return out, nil
}

// SaveRules replaces the user's rules.
func (s *Store) SaveRules(ctx context.Context, userID string, rules []contracts.Rule) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	raw := make([]ruleJSON, 0, len(rules))
	for _, r := range rules {
		raw = append(raw, ruleJSON{ID: r.ID, Action: r.Action, Mode: r.Mode})
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	_, err = s.control.ExecContext(ctx,
		`INSERT INTO rules(user_id, body, updated_at) VALUES(?,?,?)
		 ON CONFLICT(user_id) DO UPDATE SET body=excluded.body, updated_at=excluded.updated_at`,
		userID, string(b), time.Now().UTC().Unix())
	return err
}
