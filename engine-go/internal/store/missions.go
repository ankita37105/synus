package store

// missions.go implements contracts.MissionStore for SQLite (docs/autonomy-contract.md
// 4.1): thread missions, per-thread settings (Bypass) and per-thread seen marks.
// The tables live in control.db (DueMissions scans across users) and are
// created lazily (pattern: admin.go). The Postgres twin is migration
// pg/migrations/021_missions.sql.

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

const schemaMissions = `
CREATE TABLE IF NOT EXISTS thread_missions(
  user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  thread_id    TEXT NOT NULL,
  node_id      TEXT NOT NULL DEFAULT '',
  goal         TEXT NOT NULL DEFAULT '',
  state        TEXT NOT NULL DEFAULT 'active',
  cycle        INTEGER NOT NULL DEFAULT 0,
  cycles_today INTEGER NOT NULL DEFAULT 0,
  day          TEXT NOT NULL DEFAULT '',
  daily_cap    INTEGER NOT NULL DEFAULT 200,
  next_wake_at INTEGER NOT NULL DEFAULT 0,
  idle         INTEGER NOT NULL DEFAULT 0,
  last_report  TEXT NOT NULL DEFAULT '',
  needs        TEXT NOT NULL DEFAULT '[]',
  auto         INTEGER NOT NULL DEFAULT 0,
  plan         TEXT NOT NULL DEFAULT '[]',
  created_at   INTEGER NOT NULL DEFAULT 0,
  updated_at   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, thread_id)
);
CREATE INDEX IF NOT EXISTS idx_thread_missions_due ON thread_missions(state, next_wake_at);

CREATE TABLE IF NOT EXISTS thread_settings(
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  thread_id  TEXT NOT NULL,
  bypass     INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, thread_id)
);

CREATE TABLE IF NOT EXISTS thread_seen(
  user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  thread_id TEXT NOT NULL,
  seq       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, thread_id)
);
`

var (
	missionSchemaDone sync.Map // *Store -> struct{}
	missionSchemaMu   sync.Mutex
)

// mdb returns control.db with the mission tables guaranteed to exist.
func (s *Store) mdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := missionSchemaDone.Load(s); ok {
		return s.control, nil
	}
	missionSchemaMu.Lock()
	defer missionSchemaMu.Unlock()
	if _, ok := missionSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaMissions); err != nil {
		return nil, fmt.Errorf("store: apply missions schema: %w", err)
	}
	// Tables made before the auto column existed (dev databases).
	if _, err := s.control.ExecContext(ctx, `ALTER TABLE thread_missions ADD COLUMN auto INTEGER NOT NULL DEFAULT 0`); err != nil &&
		!strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return nil, fmt.Errorf("store: apply missions schema: %w", err)
	}
	if _, err := s.control.ExecContext(ctx, `ALTER TABLE thread_missions ADD COLUMN plan TEXT NOT NULL DEFAULT '[]'`); err != nil &&
		!strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return nil, fmt.Errorf("store: apply missions schema: %w", err)
	}
	missionSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// encodeNeeds stores needs as a JSON array ("[]" when empty).
func encodeNeeds(n []string) string {
	if len(n) == 0 {
		return "[]"
	}
	b, err := json.Marshal(n)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeNeeds(s string) []string {
	out := []string{}
	if strings.TrimSpace(s) != "" {
		_ = json.Unmarshal([]byte(s), &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// encodePlan stores a plan as a JSON array ("[]" when empty).
func encodePlan(p []contracts.PlanStep) string {
	if len(p) == 0 {
		return "[]"
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodePlan(s string) []contracts.PlanStep {
	out := []contracts.PlanStep{}
	if strings.TrimSpace(s) != "" {
		_ = json.Unmarshal([]byte(s), &out)
	}
	if out == nil {
		out = []contracts.PlanStep{}
	}
	return out
}

const missionCols = `user_id, thread_id, node_id, goal, state, cycle, cycles_today, day,
  daily_cap, next_wake_at, idle, last_report, needs, auto, plan, created_at, updated_at`

func scanMission(r rowScanner) (contracts.Mission, error) {
	var m contracts.Mission
	var needs, plan string
	var auto int
	err := r.Scan(&m.UserID, &m.ThreadID, &m.NodeID, &m.Goal, &m.State, &m.Cycle,
		&m.CyclesToday, &m.Day, &m.DailyCap, &m.NextWakeAt, &m.Idle, &m.LastReport,
		&needs, &auto, &plan, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return m, err
	}
	m.Needs = decodeNeeds(needs)
	m.Auto = auto != 0
	m.Plan = decodePlan(plan)
	return m, nil
}

// GetMission returns ErrNotFound when the thread has no mission.
func (s *Store) GetMission(ctx context.Context, userID, threadID string) (contracts.Mission, error) {
	db, err := s.mdb(ctx)
	if err != nil {
		return contracts.Mission{}, err
	}
	m, err := scanMission(db.QueryRowContext(ctx,
		`SELECT `+missionCols+` FROM thread_missions WHERE user_id = ? AND thread_id = ?`,
		userID, threadID))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Mission{}, contracts.ErrNotFound
	}
	if err != nil {
		return contracts.Mission{}, fmt.Errorf("store: get mission: %w", err)
	}
	return m, nil
}

// PutMission upserts a mission (CreatedAt kept from the first insert).
func (s *Store) PutMission(ctx context.Context, m contracts.Mission) error {
	_, err := s.putMission(ctx, m, false, 0)
	return err
}

// PutMissionIf upserts a mission unless another writer changed it since it
// was read with updated_at seenUpdatedAt (ok=false then).
func (s *Store) PutMissionIf(ctx context.Context, m contracts.Mission, seenUpdatedAt int64) (bool, error) {
	return s.putMission(ctx, m, true, seenUpdatedAt)
}

func (s *Store) putMission(ctx context.Context, m contracts.Mission, cond bool, seen int64) (bool, error) {
	if err := validateUserID(m.UserID); err != nil {
		return false, err
	}
	if m.ThreadID == "" {
		return false, fmt.Errorf("store: put mission: thread id is required")
	}
	db, err := s.mdb(ctx)
	if err != nil {
		return false, err
	}
	now := time.Now().UnixMilli()
	if m.UpdatedAt == 0 {
		m.UpdatedAt = now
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
	auto := 0
	if m.Auto {
		auto = 1
	}
	where := ""
	args := []any{m.UserID, m.ThreadID, m.NodeID, m.Goal, m.State, m.Cycle, m.CyclesToday, m.Day,
		m.DailyCap, m.NextWakeAt, m.Idle, m.LastReport, encodeNeeds(m.Needs), auto,
		encodePlan(m.Plan), m.CreatedAt, m.UpdatedAt}
	if cond {
		where = ` WHERE thread_missions.updated_at = ?`
		args = append(args, seen)
	}
	res, err := db.ExecContext(ctx,
		`INSERT INTO thread_missions(`+missionCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(user_id, thread_id) DO UPDATE SET
		   node_id=excluded.node_id, goal=excluded.goal, state=excluded.state,
		   cycle=excluded.cycle, cycles_today=excluded.cycles_today, day=excluded.day,
		   daily_cap=excluded.daily_cap, next_wake_at=excluded.next_wake_at,
		   idle=excluded.idle, last_report=excluded.last_report, needs=excluded.needs,
		   auto=excluded.auto, plan=excluded.plan, updated_at=excluded.updated_at`+where, args...)
	if err != nil {
		return false, fmt.Errorf("store: put mission: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: put mission: %w", err)
	}
	return n == 1, nil
}

// ClaimMission is a compare-and-set on next_wake_at of an active mission.
func (s *Store) ClaimMission(ctx context.Context, userID, threadID string, seenWake, newWake int64) (bool, error) {
	db, err := s.mdb(ctx)
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx,
		`UPDATE thread_missions SET next_wake_at = ?
		 WHERE user_id = ? AND thread_id = ? AND state = 'active' AND next_wake_at = ?`,
		newWake, userID, threadID, seenWake)
	if err != nil {
		return false, fmt.Errorf("store: claim mission: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: claim mission: %w", err)
	}
	return n == 1, nil
}

// defaultEventLimit bounds ThreadEvents when the caller gives no limit.
const defaultEventLimit = 1000

// ThreadEvents returns at most q.Limit matching events (the newest), in seq order.
func (s *Store) ThreadEvents(ctx context.Context, userID string, q contracts.EventQuery) ([]contracts.SyncEvent, error) {
	v, err := s.vault(userID)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultEventLimit
	}
	where := []string{"seq_id > ?"}
	args := []any{q.SinceSeq}
	if q.ThreadID != "" {
		where = append(where, "thread_id = ?")
		args = append(args, q.ThreadID)
	}
	if len(q.Kinds) > 0 {
		where = append(where, "kind IN (?"+strings.Repeat(",?", len(q.Kinds)-1)+")")
		for _, k := range q.Kinds {
			args = append(args, k)
		}
	}
	args = append(args, limit)
	rows, err := v.ro.QueryContext(ctx,
		`SELECT seq_id, thread_id, kind, payload, created_at FROM sync_events
		 WHERE `+strings.Join(where, " AND ")+` ORDER BY seq_id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: thread events: %w", err)
	}
	defer rows.Close()
	out := []contracts.SyncEvent{}
	for rows.Next() {
		var (
			e       contracts.SyncEvent
			payload string
			created int64
		)
		if err := rows.Scan(&e.SeqID, &e.ThreadID, &e.Kind, &payload, &created); err != nil {
			return nil, fmt.Errorf("store: thread events: %w", err)
		}
		e.Payload = []byte(payload)
		e.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: thread events: %w", err)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// DueMissions lists active missions whose wake time has come, oldest first.
func (s *Store) DueMissions(ctx context.Context, nowMs int64, limit int) ([]contracts.Mission, error) {
	db, err := s.mdb(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.QueryContext(ctx,
		`SELECT `+missionCols+` FROM thread_missions
		 WHERE state = 'active' AND next_wake_at > 0 AND next_wake_at <= ?
		 ORDER BY next_wake_at, user_id, thread_id LIMIT ?`, nowMs, limit)
	if err != nil {
		return nil, fmt.Errorf("store: due missions: %w", err)
	}
	defer rows.Close()
	out := []contracts.Mission{}
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, fmt.Errorf("store: due missions: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// BlockedMissions lists blocked missions (the optional orch self-heal reads it).
func (s *Store) BlockedMissions(ctx context.Context, limit int) ([]contracts.Mission, error) {
	db, err := s.mdb(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.QueryContext(ctx,
		`SELECT `+missionCols+` FROM thread_missions WHERE state = 'blocked' ORDER BY updated_at LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: blocked missions: %w", err)
	}
	defer rows.Close()
	out := []contracts.Mission{}
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, fmt.Errorf("store: blocked missions: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetThreadSettings returns the zero value (ids filled) when none saved.
func (s *Store) GetThreadSettings(ctx context.Context, userID, threadID string) (contracts.ThreadSettings, error) {
	ts := contracts.ThreadSettings{ThreadID: threadID, UserID: userID}
	db, err := s.mdb(ctx)
	if err != nil {
		return ts, err
	}
	var bypass int
	err = db.QueryRowContext(ctx,
		`SELECT bypass, updated_at FROM thread_settings WHERE user_id = ? AND thread_id = ?`,
		userID, threadID).Scan(&bypass, &ts.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ts, nil
	}
	if err != nil {
		return ts, fmt.Errorf("store: get thread settings: %w", err)
	}
	ts.Bypass = bypass != 0
	return ts, nil
}

// PutThreadSettings upserts a thread's settings.
func (s *Store) PutThreadSettings(ctx context.Context, ts contracts.ThreadSettings) error {
	if err := validateUserID(ts.UserID); err != nil {
		return err
	}
	if ts.ThreadID == "" {
		return fmt.Errorf("store: put thread settings: thread id is required")
	}
	db, err := s.mdb(ctx)
	if err != nil {
		return err
	}
	if ts.UpdatedAt == 0 {
		ts.UpdatedAt = time.Now().UnixMilli()
	}
	bypass := 0
	if ts.Bypass {
		bypass = 1
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO thread_settings(user_id, thread_id, bypass, updated_at) VALUES(?,?,?,?)
		 ON CONFLICT(user_id, thread_id) DO UPDATE SET bypass=excluded.bypass, updated_at=excluded.updated_at`,
		ts.UserID, ts.ThreadID, bypass, ts.UpdatedAt)
	if err != nil {
		return fmt.Errorf("store: put thread settings: %w", err)
	}
	return nil
}

// SetThreadSeen records the last seen seq; it never moves backward.
func (s *Store) SetThreadSeen(ctx context.Context, userID, threadID string, seq int64) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if threadID == "" {
		return fmt.Errorf("store: set thread seen: thread id is required")
	}
	db, err := s.mdb(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO thread_seen(user_id, thread_id, seq) VALUES(?,?,?)
		 ON CONFLICT(user_id, thread_id) DO UPDATE SET seq = MAX(thread_seen.seq, excluded.seq)`,
		userID, threadID, seq)
	if err != nil {
		return fmt.Errorf("store: set thread seen: %w", err)
	}
	return nil
}

// ThreadSeen returns thread id -> last seen seq for the user.
func (s *Store) ThreadSeen(ctx context.Context, userID string) (map[string]int64, error) {
	db, err := s.mdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT thread_id, seq FROM thread_seen WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: thread seen: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var seq int64
		if err := rows.Scan(&id, &seq); err != nil {
			return nil, fmt.Errorf("store: thread seen: %w", err)
		}
		out[id] = seq
	}
	return out, rows.Err()
}

// deleteThreadAutonomy drops a deleted thread's mission, settings and seen mark.
// They live in control.db, so the vault delete cannot cascade to them.
func (s *Store) deleteThreadAutonomy(ctx context.Context, userID, threadID string) error {
	db, err := s.mdb(ctx)
	if err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM thread_missions WHERE user_id = ? AND thread_id = ?`,
		`DELETE FROM thread_settings WHERE user_id = ? AND thread_id = ?`,
		`DELETE FROM thread_seen WHERE user_id = ? AND thread_id = ?`,
	} {
		if _, err := db.ExecContext(ctx, q, userID, threadID); err != nil {
			return fmt.Errorf("store: delete thread missions: %w", err)
		}
	}
	return nil
}
