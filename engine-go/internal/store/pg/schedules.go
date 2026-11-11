package pg

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

const schedCols = `id, user_id, node_id, name, cron, enabled, next_run, last_status`

func scanSchedule(r pgx.Row) (contracts.Schedule, error) {
	var (
		sc  contracts.Schedule
		nxt *time.Time
	)
	if err := r.Scan(&sc.ID, &sc.UserID, &sc.NodeID, &sc.Name, &sc.Cron, &sc.Enabled, &nxt, &sc.LastStatus); err != nil {
		return contracts.Schedule{}, mapErr("scan schedule", err)
	}
	sc.NextRun = utcOrZero(nxt)
	return sc, nil
}

// ReplaceSchedules swaps the node's whole schedule list (node must belong to
// userID; ErrNotFound otherwise). A repeated id in list keeps the last entry.
func (s *Store) ReplaceSchedules(ctx context.Context, userID, nodeID string, list []contracts.Schedule) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx,
			`SELECT 1 FROM nodes WHERE id = $1 AND user_id = $2 FOR SHARE`, nodeID, userID).Scan(&one); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM schedules WHERE node_id = $1 AND user_id = $2`, nodeID, userID); err != nil {
			return err
		}
		if len(list) == 0 {
			return nil
		}
		b := &pgx.Batch{}
		for _, sc := range list {
			b.Queue(`INSERT INTO schedules(node_id, id, user_id, name, cron, enabled, next_run, last_status)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (node_id, id) DO UPDATE SET
				  name = EXCLUDED.name, cron = EXCLUDED.cron, enabled = EXCLUDED.enabled,
				  next_run = EXCLUDED.next_run, last_status = EXCLUDED.last_status`,
				nodeID, sc.ID, userID, sc.Name, sc.Cron, sc.Enabled, nullTime(sc.NextRun), sc.LastStatus)
		}
		br := tx.SendBatch(ctx, b)
		for range list {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return err
			}
		}
		return br.Close()
	})
	return mapErr("replace schedules", err)
}

// ListSchedules returns the user's mirrored schedules.
func (s *Store) ListSchedules(ctx context.Context, userID string) ([]contracts.Schedule, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+schedCols+` FROM schedules WHERE user_id = $1 ORDER BY node_id, name, id`, userID)
	if err != nil {
		return nil, mapErr("list schedules", err)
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
	return out, mapErr("list schedules", rows.Err())
}

// GetSchedule returns one schedule by id (lowest node_id when ids repeat across nodes).
func (s *Store) GetSchedule(ctx context.Context, userID, scheduleID string) (contracts.Schedule, error) {
	return scanSchedule(s.pool.QueryRow(ctx,
		`SELECT `+schedCols+` FROM schedules WHERE user_id = $1 AND id = $2 ORDER BY node_id LIMIT 1`, userID, scheduleID))
}

// SetScheduleEnabled flips the mirrored enabled flag.
func (s *Store) SetScheduleEnabled(ctx context.Context, userID, scheduleID string, enabled bool) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE schedules SET enabled = $3 WHERE user_id = $1 AND id = $2`, userID, scheduleID, enabled)
	if err != nil {
		return mapErr("set schedule enabled", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// ---- rules ----

type ruleJSON struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode"`
}

// GetRules returns the user's ordered rules (empty, non-nil list when none saved).
func (s *Store) GetRules(ctx context.Context, userID string) ([]contracts.Rule, error) {
	var body []byte
	err := s.pool.QueryRow(ctx, `SELECT body FROM rules WHERE user_id = $1`, userID).Scan(&body)
	if err == pgx.ErrNoRows {
		return []contracts.Rule{}, nil
	}
	if err != nil {
		return nil, mapErr("get rules", err)
	}
	return decodeRules(body)
}

func decodeRules(body []byte) ([]contracts.Rule, error) {
	var raw []ruleJSON
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("store: decode rules: %w", err)
	}
	out := make([]contracts.Rule, 0, len(raw))
	for _, r := range raw {
		out = append(out, contracts.Rule{ID: r.ID, Action: r.Action, Mode: r.Mode})
	}
	return out, nil
}

func encodeRules(rules []contracts.Rule) ([]byte, error) {
	raw := make([]ruleJSON, 0, len(rules))
	for _, r := range rules {
		raw = append(raw, ruleJSON{ID: r.ID, Action: r.Action, Mode: r.Mode})
	}
	return json.Marshal(raw)
}

// SaveRules replaces the user's rules.
func (s *Store) SaveRules(ctx context.Context, userID string, rules []contracts.Rule) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	b, err := encodeRules(rules)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO rules(user_id, body, updated_at) VALUES($1, $2::text::jsonb, $3)
		 ON CONFLICT (user_id) DO UPDATE SET body = EXCLUDED.body, updated_at = EXCLUDED.updated_at`,
		userID, string(b), nowSec())
	return mapErr("save rules", err)
}
