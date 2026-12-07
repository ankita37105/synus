package pg

// missions.go implements contracts.MissionStore (docs/autonomy-contract.md 4.1).
// Tables: migrations/021_missions.sql. Rows cascade with their thread.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

const missionCols = `user_id, thread_id, node_id, goal, state, cycle, cycles_today, day,
  daily_cap, next_wake_at, idle, last_report, needs, auto, plan, created_at, updated_at`

func missionNeedsJSON(n []string) string {
	if len(n) == 0 {
		return "[]"
	}
	b, err := json.Marshal(n)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func missionPlanJSON(p []contracts.PlanStep) string {
	if len(p) == 0 {
		return "[]"
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func scanMission(r pgx.Row) (contracts.Mission, error) {
	var m contracts.Mission
	var needs, plan []byte
	err := r.Scan(&m.UserID, &m.ThreadID, &m.NodeID, &m.Goal, &m.State, &m.Cycle,
		&m.CyclesToday, &m.Day, &m.DailyCap, &m.NextWakeAt, &m.Idle, &m.LastReport,
		&needs, &m.Auto, &plan, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return m, err
	}
	m.Needs = []string{}
	if len(needs) > 0 {
		_ = json.Unmarshal(needs, &m.Needs)
		if m.Needs == nil {
			m.Needs = []string{}
		}
	}
	m.Plan = []contracts.PlanStep{}
	if len(plan) > 0 {
		_ = json.Unmarshal(plan, &m.Plan)
		if m.Plan == nil {
			m.Plan = []contracts.PlanStep{}
		}
	}
	return m, nil
}

// GetMission returns ErrNotFound when the thread has no mission.
func (s *Store) GetMission(ctx context.Context, userID, threadID string) (contracts.Mission, error) {
	m, err := scanMission(s.pool.QueryRow(ctx,
		`SELECT `+missionCols+` FROM thread_missions WHERE user_id = $1 AND thread_id = $2`,
		userID, threadID))
	if err != nil {
		return contracts.Mission{}, mapErr("get mission", err)
	}
	return m, nil
}

// PutMission upserts a mission (CreatedAt kept from the first insert).
// ErrNotFound when the thread does not exist.
func (s *Store) PutMission(ctx context.Context, m contracts.Mission) error {
	_, err := s.putMission(ctx, m, false, 0)
	return err
}

// PutMissionIf upserts a mission unless another writer changed it since it
// was read with updated_at seenUpdatedAt (ok=false then), so hub replicas do
// not overwrite each other's mission changes.
func (s *Store) PutMissionIf(ctx context.Context, m contracts.Mission, seenUpdatedAt int64) (bool, error) {
	return s.putMission(ctx, m, true, seenUpdatedAt)
}

func (s *Store) putMission(ctx context.Context, m contracts.Mission, cond bool, seen int64) (bool, error) {
	if err := validateUserID(m.UserID); err != nil {
		return false, err
	}
	if m.ThreadID == "" {
		return false, errors.New("store: put mission: thread id is required")
	}
	if m.UpdatedAt == 0 {
		m.UpdatedAt = time.Now().UnixMilli()
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = m.UpdatedAt
	}
	if m.DailyCap <= 0 {
		m.DailyCap = contracts.DefaultMissionDailyCap
	}
	if m.State == "" {
		m.State = contracts.MissionActive
	}
	where := ""
	args := []any{m.UserID, m.ThreadID, m.NodeID, m.Goal, m.State, m.Cycle, m.CyclesToday, m.Day,
		m.DailyCap, m.NextWakeAt, m.Idle, m.LastReport, missionNeedsJSON(m.Needs), m.Auto,
		missionPlanJSON(m.Plan), m.CreatedAt, m.UpdatedAt}
	if cond {
		where = ` WHERE thread_missions.updated_at = $18`
		args = append(args, seen)
	}
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO thread_missions(`+missionCols+`)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14,$15::jsonb,$16,$17)
		 ON CONFLICT (user_id, thread_id) DO UPDATE SET
		   node_id = EXCLUDED.node_id, goal = EXCLUDED.goal, state = EXCLUDED.state,
		   cycle = EXCLUDED.cycle, cycles_today = EXCLUDED.cycles_today, day = EXCLUDED.day,
		   daily_cap = EXCLUDED.daily_cap, next_wake_at = EXCLUDED.next_wake_at,
		   idle = EXCLUDED.idle, last_report = EXCLUDED.last_report, needs = EXCLUDED.needs,
		   auto = EXCLUDED.auto, plan = EXCLUDED.plan, updated_at = EXCLUDED.updated_at`+where, args...)
	if err != nil {
		return false, mapErr("put mission", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ClaimMission is a compare-and-set on next_wake_at of an active mission, so
// two hub processes never both act on one due mission.
func (s *Store) ClaimMission(ctx context.Context, userID, threadID string, seenWake, newWake int64) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE thread_missions SET next_wake_at = $1
		 WHERE user_id = $2 AND thread_id = $3 AND state = 'active' AND next_wake_at = $4`,
		newWake, userID, threadID, seenWake)
	if err != nil {
		return false, mapErr("claim mission", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ThreadEvents returns at most q.Limit matching events (the newest), in seq order.
func (s *Store) ThreadEvents(ctx context.Context, userID string, q contracts.EventQuery) ([]contracts.SyncEvent, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 1000
	}
	kinds := q.Kinds
	if kinds == nil {
		kinds = []string{}
	}
	rows, err := s.pool.Query(ctx,
		`SELECT seq_id, thread_id, kind, payload, created_at FROM (
		   SELECT seq_id, thread_id, kind, payload, created_at FROM sync_events
		   WHERE user_id = $1 AND seq_id > $2
		     AND ($3::text = '' OR thread_id = $3::text)
		     AND (cardinality($4::text[]) = 0 OR kind = ANY($4::text[]))
		   ORDER BY seq_id DESC LIMIT $5
		 ) newest ORDER BY seq_id ASC`,
		userID, q.SinceSeq, q.ThreadID, kinds, limit)
	if err != nil {
		return nil, mapErr("thread events", err)
	}
	defer rows.Close()
	out := []contracts.SyncEvent{}
	for rows.Next() {
		var (
			e       contracts.SyncEvent
			payload string
			cr      time.Time
		)
		if err := rows.Scan(&e.SeqID, &e.ThreadID, &e.Kind, &payload, &cr); err != nil {
			return nil, mapErr("scan event", err)
		}
		e.Payload = []byte(payload)
		e.CreatedAt = cr.UTC()
		out = append(out, e)
	}
	return out, mapErr("thread events", rows.Err())
}

// DueMissions lists active missions whose wake time has come, oldest first.
func (s *Store) DueMissions(ctx context.Context, nowMs int64, limit int) ([]contracts.Mission, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+missionCols+` FROM thread_missions
		 WHERE state = 'active' AND next_wake_at > 0 AND next_wake_at <= $1
		 ORDER BY next_wake_at, user_id, thread_id LIMIT $2`, nowMs, limit)
	if err != nil {
		return nil, mapErr("due missions", err)
	}
	defer rows.Close()
	out := []contracts.Mission{}
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, mapErr("due missions", err)
		}
		out = append(out, m)
	}
	return out, mapErr("due missions", rows.Err())
}

// BlockedMissions lists blocked missions (the optional orch self-heal reads it).
func (s *Store) BlockedMissions(ctx context.Context, limit int) ([]contracts.Mission, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+missionCols+` FROM thread_missions WHERE state = 'blocked' ORDER BY updated_at LIMIT $1`, limit)
	if err != nil {
		return nil, mapErr("blocked missions", err)
	}
	defer rows.Close()
	out := []contracts.Mission{}
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, mapErr("blocked missions", err)
		}
		out = append(out, m)
	}
	return out, mapErr("blocked missions", rows.Err())
}

// GetThreadSettings returns the zero value (ids filled) when none saved.
func (s *Store) GetThreadSettings(ctx context.Context, userID, threadID string) (contracts.ThreadSettings, error) {
	ts := contracts.ThreadSettings{ThreadID: threadID, UserID: userID}
	err := s.pool.QueryRow(ctx,
		`SELECT bypass, updated_at FROM thread_settings WHERE user_id = $1 AND thread_id = $2`,
		userID, threadID).Scan(&ts.Bypass, &ts.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ts, nil
	}
	return ts, mapErr("get thread settings", err)
}

// PutThreadSettings upserts a thread's settings. ErrNotFound when the thread does not exist.
func (s *Store) PutThreadSettings(ctx context.Context, ts contracts.ThreadSettings) error {
	if err := validateUserID(ts.UserID); err != nil {
		return err
	}
	if ts.ThreadID == "" {
		return errors.New("store: put thread settings: thread id is required")
	}
	if ts.UpdatedAt == 0 {
		ts.UpdatedAt = time.Now().UnixMilli()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO thread_settings(user_id, thread_id, bypass, updated_at) VALUES($1,$2,$3,$4)
		 ON CONFLICT (user_id, thread_id) DO UPDATE SET bypass = EXCLUDED.bypass, updated_at = EXCLUDED.updated_at`,
		ts.UserID, ts.ThreadID, ts.Bypass, ts.UpdatedAt)
	return mapErr("put thread settings", err)
}

// SetThreadSeen records the last seen seq; it never moves backward.
// ErrNotFound when the thread does not exist.
func (s *Store) SetThreadSeen(ctx context.Context, userID, threadID string, seq int64) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if threadID == "" {
		return fmt.Errorf("store: set thread seen: thread id is required")
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO thread_seen(user_id, thread_id, seq) VALUES($1,$2,$3)
		 ON CONFLICT (user_id, thread_id) DO UPDATE SET seq = GREATEST(thread_seen.seq, EXCLUDED.seq)`,
		userID, threadID, seq)
	return mapErr("set thread seen", err)
}

// ThreadSeen returns thread id -> last seen seq for the user.
func (s *Store) ThreadSeen(ctx context.Context, userID string) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT thread_id, seq FROM thread_seen WHERE user_id = $1`, userID)
	if err != nil {
		return nil, mapErr("thread seen", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var seq int64
		if err := rows.Scan(&id, &seq); err != nil {
			return nil, mapErr("thread seen", err)
		}
		out[id] = seq
	}
	return out, mapErr("thread seen", rows.Err())
}
