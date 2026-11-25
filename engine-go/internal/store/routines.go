package store

// routines.go implements contracts.RoutineStore and contracts.BotUsageStore for
// SQLite (Phase 2: routines, runs, webhook triggers, per-bot usage). The tables
// live in control.db (DueRoutines and the webhook token lookup scan across
// users) and are created lazily (pattern: missions.go). The Postgres twin is
// migration pg/migrations/028_routines.sql.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

var (
	_ contracts.RoutineStore  = (*Store)(nil)
	_ contracts.BotUsageStore = (*Store)(nil)
)

const schemaRoutines = `
CREATE TABLE IF NOT EXISTS routines(
  id              TEXT PRIMARY KEY,
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id          TEXT NOT NULL DEFAULT '',
  name            TEXT NOT NULL DEFAULT '',
  instruction     TEXT NOT NULL DEFAULT '',
  schedules       TEXT NOT NULL DEFAULT '[]',
  enabled         INTEGER NOT NULL DEFAULT 0,
  created_by      TEXT NOT NULL DEFAULT 'user',
  created_task_id TEXT NOT NULL DEFAULT '',
  thread_id       TEXT NOT NULL DEFAULT '',
  next_run_at     INTEGER NOT NULL DEFAULT 0,
  last_run_at     INTEGER NOT NULL DEFAULT 0,
  legacy_node_id  TEXT NOT NULL DEFAULT '',
  legacy_job_id   TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL DEFAULT 0,
  updated_at      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS routines_due_idx ON routines(enabled, next_run_at);
CREATE INDEX IF NOT EXISTS routines_bot_idx ON routines(user_id, bot_id);

CREATE TABLE IF NOT EXISTS routine_runs(
  id            TEXT PRIMARY KEY,
  routine_id    TEXT NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  user_id       TEXT NOT NULL,
  bot_id        TEXT NOT NULL DEFAULT '',
  kind          TEXT NOT NULL DEFAULT 'scheduled',
  trigger_id    TEXT NOT NULL DEFAULT '',
  event_id      TEXT NOT NULL DEFAULT '',
  task_id       TEXT NOT NULL DEFAULT '',
  state         TEXT NOT NULL DEFAULT 'running',
  outcome       TEXT NOT NULL DEFAULT '',
  summary       TEXT NOT NULL DEFAULT '',
  quiet         INTEGER NOT NULL DEFAULT 0,
  scheduled_for INTEGER NOT NULL DEFAULT 0,
  started_at    INTEGER NOT NULL DEFAULT 0,
  finished_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS routine_runs_routine_idx ON routine_runs(user_id, routine_id, started_at);
CREATE INDEX IF NOT EXISTS routine_runs_state_idx ON routine_runs(state, started_at);
CREATE INDEX IF NOT EXISTS routine_runs_task_idx ON routine_runs(user_id, task_id);

CREATE TABLE IF NOT EXISTS triggers(
  id            TEXT PRIMARY KEY,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  routine_id    TEXT NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  kind          TEXT NOT NULL DEFAULT 'webhook',
  name          TEXT NOT NULL DEFAULT '',
  token_hash    TEXT NOT NULL UNIQUE,
  token_hint    TEXT NOT NULL DEFAULT '',
  secret        TEXT NOT NULL DEFAULT '',
  enabled       INTEGER NOT NULL DEFAULT 1,
  per_hour      INTEGER NOT NULL DEFAULT 30,
  last_fired_at INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL DEFAULT 0,
  updated_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS triggers_routine_idx ON triggers(user_id, routine_id);

CREATE TABLE IF NOT EXISTS trigger_events(
  id          TEXT PRIMARY KEY,
  trigger_id  TEXT NOT NULL REFERENCES triggers(id) ON DELETE CASCADE,
  user_id     TEXT NOT NULL,
  dedupe_key  TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'accepted',
  run_id      TEXT NOT NULL DEFAULT '',
  payload     TEXT NOT NULL DEFAULT '',
  received_at INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS trigger_events_dedupe_idx ON trigger_events(trigger_id, dedupe_key)
  WHERE status = 'accepted' AND dedupe_key <> '';
CREATE INDEX IF NOT EXISTS trigger_events_recv_idx ON trigger_events(trigger_id, received_at);
`

var (
	routineSchemaDone sync.Map // *Store -> struct{}
	routineSchemaMu   sync.Mutex
)

// rdb returns control.db with the routine tables guaranteed to exist.
func (s *Store) rdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := routineSchemaDone.Load(s); ok {
		return s.control, nil
	}
	routineSchemaMu.Lock()
	defer routineSchemaMu.Unlock()
	if _, ok := routineSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaRoutines); err != nil {
		return nil, fmt.Errorf("store: apply routines schema: %w", err)
	}
	if err := ensureColumn(s.control, "routines", "always_report", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return nil, fmt.Errorf("store: apply routines schema: %w", err)
	}
	routineSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// clipBytes cuts s to at most max bytes without splitting a UTF-8 character.
func clipBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func encodeSchedules(in []contracts.RoutineSchedule) string {
	if len(in) > contracts.MaxRoutineSchedules {
		in = in[:contracts.MaxRoutineSchedules]
	}
	if len(in) == 0 {
		return "[]"
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeSchedules(s string) []contracts.RoutineSchedule {
	out := []contracts.RoutineSchedule{}
	if strings.TrimSpace(s) != "" {
		_ = json.Unmarshal([]byte(s), &out)
	}
	if out == nil {
		out = []contracts.RoutineSchedule{}
	}
	return out
}

const routineCols = `id, user_id, bot_id, name, instruction, schedules, enabled, created_by, created_task_id,
  thread_id, next_run_at, last_run_at, legacy_node_id, legacy_job_id, created_at, updated_at, always_report`

func scanRoutine(r rowScanner) (contracts.Routine, error) {
	var (
		x      contracts.Routine
		sched  string
		enable int
		always int
	)
	err := r.Scan(&x.ID, &x.UserID, &x.BotID, &x.Name, &x.Instruction, &sched, &enable, &x.CreatedBy,
		&x.CreatedTaskID, &x.ThreadID, &x.NextRunAt, &x.LastRunAt, &x.LegacyNodeID, &x.LegacyJobID,
		&x.CreatedAt, &x.UpdatedAt, &always)
	if err != nil {
		return x, err
	}
	x.AlwaysReport = always != 0
	x.Schedules = decodeSchedules(sched)
	x.Enabled = enable != 0
	return x, nil
}

// CreateRoutine implements contracts.RoutineStore.
func (s *Store) CreateRoutine(ctx context.Context, r contracts.Routine) (contracts.Routine, error) {
	if err := validateUserID(r.UserID); err != nil {
		return contracts.Routine{}, err
	}
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.Routine{}, err
	}
	if r.ID == "" {
		r.ID = newID()
	}
	if r.CreatedBy == "" {
		r.CreatedBy = contracts.RoutineByUser
	}
	now := time.Now().UnixMilli()
	r.CreatedAt, r.UpdatedAt = now, now
	r.Name = clipBytes(r.Name, contracts.MaxRoutineName)
	r.Instruction = clipBytes(r.Instruction, contracts.MaxRoutineInstruction)
	if len(r.Schedules) > contracts.MaxRoutineSchedules {
		r.Schedules = r.Schedules[:contracts.MaxRoutineSchedules]
	}
	if r.Schedules == nil {
		r.Schedules = []contracts.RoutineSchedule{}
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO routines(`+routineCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.UserID, r.BotID, r.Name, r.Instruction, encodeSchedules(r.Schedules), boolInt(r.Enabled),
		r.CreatedBy, r.CreatedTaskID, r.ThreadID, r.NextRunAt, r.LastRunAt, r.LegacyNodeID, r.LegacyJobID,
		r.CreatedAt, r.UpdatedAt, boolInt(r.AlwaysReport))
	if err != nil {
		return contracts.Routine{}, fmt.Errorf("store: create routine: %w", err)
	}
	return r, nil
}

// GetRoutine implements contracts.RoutineStore.
func (s *Store) GetRoutine(ctx context.Context, userID, routineID string) (contracts.Routine, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.Routine{}, err
	}
	r, err := scanRoutine(db.QueryRowContext(ctx,
		`SELECT `+routineCols+` FROM routines WHERE user_id = ? AND id = ?`, userID, routineID))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Routine{}, contracts.ErrNotFound
	}
	if err != nil {
		return contracts.Routine{}, fmt.Errorf("store: get routine: %w", err)
	}
	return r, nil
}

func (s *Store) queryRoutines(ctx context.Context, q string, args ...any) ([]contracts.Routine, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list routines: %w", err)
	}
	defer rows.Close()
	out := []contracts.Routine{}
	for rows.Next() {
		r, err := scanRoutine(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list routines: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRoutines implements contracts.RoutineStore.
func (s *Store) ListRoutines(ctx context.Context, userID, botID string) ([]contracts.Routine, error) {
	q := `SELECT ` + routineCols + ` FROM routines WHERE user_id = ?`
	args := []any{userID}
	if botID != "" {
		q += ` AND bot_id = ?`
		args = append(args, botID)
	}
	return s.queryRoutines(ctx, q+` ORDER BY created_at ASC, rowid ASC`, args...)
}

// UpdateRoutine implements contracts.RoutineStore.
func (s *Store) UpdateRoutine(ctx context.Context, userID, routineID string, p contracts.RoutinePatch) (contracts.Routine, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.Routine{}, err
	}
	sets := []string{"updated_at = ?"}
	args := []any{time.Now().UnixMilli()}
	if p.Name != nil {
		sets, args = append(sets, "name = ?"), append(args, clipBytes(*p.Name, contracts.MaxRoutineName))
	}
	if p.Instruction != nil {
		sets, args = append(sets, "instruction = ?"), append(args, clipBytes(*p.Instruction, contracts.MaxRoutineInstruction))
	}
	if p.Schedules != nil {
		sets, args = append(sets, "schedules = ?"), append(args, encodeSchedules(*p.Schedules))
	}
	if p.Enabled != nil {
		sets, args = append(sets, "enabled = ?"), append(args, boolInt(*p.Enabled))
	}
	if p.AlwaysReport != nil {
		sets, args = append(sets, "always_report = ?"), append(args, boolInt(*p.AlwaysReport))
	}
	if p.ThreadID != nil {
		sets, args = append(sets, "thread_id = ?"), append(args, *p.ThreadID)
	}
	if p.NextRunAt != nil {
		sets, args = append(sets, "next_run_at = ?"), append(args, *p.NextRunAt)
	}
	if p.LastRunAt != nil {
		sets, args = append(sets, "last_run_at = ?"), append(args, *p.LastRunAt)
	}
	args = append(args, userID, routineID)
	res, err := db.ExecContext(ctx,
		`UPDATE routines SET `+strings.Join(sets, ", ")+` WHERE user_id = ? AND id = ?`, args...)
	if err != nil {
		return contracts.Routine{}, fmt.Errorf("store: update routine: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Routine{}, contracts.ErrNotFound
	}
	return s.GetRoutine(ctx, userID, routineID)
}

// DeleteRoutine implements contracts.RoutineStore (cascades runs, triggers, events).
func (s *Store) DeleteRoutine(ctx context.Context, userID, routineID string) error {
	db, err := s.rdb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: delete routine: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM routines WHERE user_id = ? AND id = ?`, userID, routineID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return contracts.ErrNotFound
		}
		return fmt.Errorf("store: delete routine: %w", err)
	}
	for _, q := range []string{
		`DELETE FROM trigger_events WHERE trigger_id IN (SELECT id FROM triggers WHERE routine_id = ?)`,
		`DELETE FROM triggers WHERE routine_id = ?`,
		`DELETE FROM routine_runs WHERE routine_id = ?`,
		`DELETE FROM routines WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, routineID); err != nil {
			return fmt.Errorf("store: delete routine: %w", err)
		}
	}
	return tx.Commit()
}

// DueRoutines implements contracts.RoutineStore.
func (s *Store) DueRoutines(ctx context.Context, nowMs int64, limit int) ([]contracts.Routine, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.queryRoutines(ctx,
		`SELECT `+routineCols+` FROM routines WHERE enabled = 1 AND next_run_at > 0 AND next_run_at <= ?
		 ORDER BY next_run_at ASC, id ASC LIMIT ?`, nowMs, limit)
}

// ClaimRoutine is a compare-and-set on next_run_at of an enabled routine.
func (s *Store) ClaimRoutine(ctx context.Context, userID, routineID string, seenNext, newNext int64) (bool, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx,
		`UPDATE routines SET next_run_at = ?
		 WHERE user_id = ? AND id = ? AND enabled = 1 AND next_run_at = ?`,
		newNext, userID, routineID, seenNext)
	if err != nil {
		return false, fmt.Errorf("store: claim routine: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: claim routine: %w", err)
	}
	return n == 1, nil
}

// ---- runs ----

const runCols = `id, routine_id, user_id, bot_id, kind, trigger_id, event_id, task_id, state, outcome,
  summary, quiet, scheduled_for, started_at, finished_at`

func scanRun(r rowScanner) (contracts.RoutineRun, error) {
	var (
		x contracts.RoutineRun
		q int
	)
	err := r.Scan(&x.ID, &x.RoutineID, &x.UserID, &x.BotID, &x.Kind, &x.TriggerID, &x.EventID, &x.TaskID,
		&x.State, &x.Outcome, &x.Summary, &q, &x.ScheduledFor, &x.StartedAt, &x.FinishedAt)
	x.Quiet = q != 0
	return x, err
}

// CreateRoutineRun implements contracts.RoutineStore.
func (s *Store) CreateRoutineRun(ctx context.Context, run contracts.RoutineRun) (contracts.RoutineRun, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.RoutineRun{}, err
	}
	if run.ID == "" {
		run.ID = newID()
	}
	if run.StartedAt == 0 {
		run.StartedAt = time.Now().UnixMilli()
	}
	if run.Kind == "" {
		run.Kind = contracts.RunKindScheduled
	}
	if run.State == "" {
		run.State = contracts.RunStateRunning
		if run.Outcome != "" {
			run.State = contracts.RunStateDone
		}
	}
	if run.State == contracts.RunStateDone && run.FinishedAt == 0 {
		run.FinishedAt = run.StartedAt
	}
	run.Summary = clipBytes(run.Summary, contracts.MaxRoutineRunSummary)
	_, err = db.ExecContext(ctx,
		`INSERT INTO routine_runs(`+runCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		run.ID, run.RoutineID, run.UserID, run.BotID, run.Kind, run.TriggerID, run.EventID, run.TaskID,
		run.State, run.Outcome, run.Summary, boolInt(run.Quiet), run.ScheduledFor, run.StartedAt, run.FinishedAt)
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return contracts.RoutineRun{}, fmt.Errorf("store: create routine run: %w: %w", contracts.ErrNotFound, err)
		}
		return contracts.RoutineRun{}, fmt.Errorf("store: create routine run: %w", err)
	}
	return run, nil
}

func (s *Store) getRun(ctx context.Context, where string, args ...any) (contracts.RoutineRun, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.RoutineRun{}, err
	}
	r, err := scanRun(db.QueryRowContext(ctx, `SELECT `+runCols+` FROM routine_runs WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.RoutineRun{}, contracts.ErrNotFound
	}
	if err != nil {
		return contracts.RoutineRun{}, fmt.Errorf("store: get routine run: %w", err)
	}
	return r, nil
}

// GetRoutineRun implements contracts.RoutineStore.
func (s *Store) GetRoutineRun(ctx context.Context, userID, runID string) (contracts.RoutineRun, error) {
	return s.getRun(ctx, `user_id = ? AND id = ?`, userID, runID)
}

// RoutineRunByTask implements contracts.RoutineStore.
func (s *Store) RoutineRunByTask(ctx context.Context, userID, taskID string) (contracts.RoutineRun, error) {
	if taskID == "" {
		return contracts.RoutineRun{}, contracts.ErrNotFound
	}
	return s.getRun(ctx, `user_id = ? AND task_id = ? ORDER BY started_at DESC, rowid DESC LIMIT 1`, userID, taskID)
}

// SetRoutineRunTask implements contracts.RoutineStore.
func (s *Store) SetRoutineRunTask(ctx context.Context, userID, runID, taskID string) error {
	db, err := s.rdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE routine_runs SET task_id = ? WHERE user_id = ? AND id = ?`, taskID, userID, runID)
	if err != nil {
		return fmt.Errorf("store: set routine run task: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// MarkRoutineRunQuiet implements contracts.RoutineStore (no-op once done).
func (s *Store) MarkRoutineRunQuiet(ctx context.Context, userID, runID, reason string) error {
	db, err := s.rdb(ctx)
	if err != nil {
		return err
	}
	reason = clipBytes(reason, contracts.MaxRoutineRunSummary)
	res, err := db.ExecContext(ctx,
		`UPDATE routine_runs SET quiet = 1, summary = CASE WHEN ? <> '' THEN ? ELSE summary END
		 WHERE user_id = ? AND id = ? AND state = 'running'`, reason, reason, userID, runID)
	if err != nil {
		return fmt.Errorf("store: mark routine run quiet: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Already done is a no-op; absent is ErrNotFound.
		if _, err := s.GetRoutineRun(ctx, userID, runID); err != nil {
			return err
		}
	}
	return nil
}

// FinishRoutineRun is a compare-and-set on state = 'running'.
func (s *Store) FinishRoutineRun(ctx context.Context, userID, runID, outcome, summary string, atMs int64) (bool, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return false, err
	}
	if atMs == 0 {
		atMs = time.Now().UnixMilli()
	}
	res, err := db.ExecContext(ctx,
		`UPDATE routine_runs SET state = 'done', outcome = ?, summary = ?, finished_at = ?
		 WHERE user_id = ? AND id = ? AND state = 'running'`,
		outcome, clipBytes(summary, contracts.MaxRoutineRunSummary), atMs, userID, runID)
	if err != nil {
		return false, fmt.Errorf("store: finish routine run: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: finish routine run: %w", err)
	}
	return n == 1, nil
}

func (s *Store) queryRuns(ctx context.Context, q string, args ...any) ([]contracts.RoutineRun, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list routine runs: %w", err)
	}
	defer rows.Close()
	out := []contracts.RoutineRun{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list routine runs: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRoutineRuns implements contracts.RoutineStore.
func (s *Store) ListRoutineRuns(ctx context.Context, userID, routineID string, limit int) ([]contracts.RoutineRun, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.queryRuns(ctx,
		`SELECT `+runCols+` FROM routine_runs WHERE user_id = ? AND routine_id = ?
		 ORDER BY started_at DESC, rowid DESC LIMIT ?`, userID, routineID, limit)
}

// OpenRoutineRuns implements contracts.RoutineStore.
func (s *Store) OpenRoutineRuns(ctx context.Context, beforeMs int64, limit int) ([]contracts.RoutineRun, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.queryRuns(ctx,
		`SELECT `+runCols+` FROM routine_runs WHERE state = 'running' AND started_at < ?
		 ORDER BY started_at ASC, rowid ASC LIMIT ?`, beforeMs, limit)
}

// ---- triggers ----

const triggerCols = `id, user_id, routine_id, kind, name, token_hash, token_hint, secret, enabled, per_hour,
  last_fired_at, created_at, updated_at`

func scanTrigger(r rowScanner) (contracts.Trigger, error) {
	var (
		t contracts.Trigger
		e int
	)
	err := r.Scan(&t.ID, &t.UserID, &t.RoutineID, &t.Kind, &t.Name, &t.TokenHash, &t.TokenHint, &t.Secret,
		&e, &t.PerHour, &t.LastFiredAt, &t.CreatedAt, &t.UpdatedAt)
	t.Enabled = e != 0
	return t, err
}

func clampPerHour(n int) int {
	if n <= 0 {
		return contracts.DefaultTriggerPerHour
	}
	if n > contracts.MaxTriggerPerHour {
		return contracts.MaxTriggerPerHour
	}
	return n
}

// CreateTrigger implements contracts.RoutineStore (duplicate token hash: ErrConflict).
func (s *Store) CreateTrigger(ctx context.Context, t contracts.Trigger) (contracts.Trigger, error) {
	if err := validateUserID(t.UserID); err != nil {
		return contracts.Trigger{}, err
	}
	if t.TokenHash == "" {
		return contracts.Trigger{}, fmt.Errorf("store: create trigger: token hash is required")
	}
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.Trigger{}, err
	}
	if t.ID == "" {
		t.ID = newID()
	}
	if t.Kind == "" {
		t.Kind = contracts.TriggerWebhook
	}
	t.Name = clipBytes(t.Name, contracts.MaxRoutineName)
	t.PerHour = clampPerHour(t.PerHour)
	now := time.Now().UnixMilli()
	t.CreatedAt, t.UpdatedAt = now, now
	_, err = db.ExecContext(ctx,
		`INSERT INTO triggers(`+triggerCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.UserID, t.RoutineID, t.Kind, t.Name, t.TokenHash, t.TokenHint, t.Secret,
		boolInt(t.Enabled), t.PerHour, t.LastFiredAt, t.CreatedAt, t.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return contracts.Trigger{}, fmt.Errorf("store: create trigger: %w: %w", contracts.ErrConflict, err)
		}
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return contracts.Trigger{}, fmt.Errorf("store: create trigger: %w: %w", contracts.ErrNotFound, err)
		}
		return contracts.Trigger{}, fmt.Errorf("store: create trigger: %w", err)
	}
	return t, nil
}

func (s *Store) getTrigger(ctx context.Context, where string, args ...any) (contracts.Trigger, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.Trigger{}, err
	}
	t, err := scanTrigger(db.QueryRowContext(ctx, `SELECT `+triggerCols+` FROM triggers WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Trigger{}, contracts.ErrNotFound
	}
	if err != nil {
		return contracts.Trigger{}, fmt.Errorf("store: get trigger: %w", err)
	}
	return t, nil
}

// GetTrigger implements contracts.RoutineStore.
func (s *Store) GetTrigger(ctx context.Context, userID, triggerID string) (contracts.Trigger, error) {
	return s.getTrigger(ctx, `user_id = ? AND id = ?`, userID, triggerID)
}

// TriggerByTokenHash implements contracts.RoutineStore (cross-user).
func (s *Store) TriggerByTokenHash(ctx context.Context, tokenHash string) (contracts.Trigger, error) {
	if tokenHash == "" {
		return contracts.Trigger{}, contracts.ErrNotFound
	}
	return s.getTrigger(ctx, `token_hash = ?`, tokenHash)
}

// ListTriggers implements contracts.RoutineStore (routineID "" = all of the user's).
func (s *Store) ListTriggers(ctx context.Context, userID, routineID string) ([]contracts.Trigger, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + triggerCols + ` FROM triggers WHERE user_id = ?`
	args := []any{userID}
	if routineID != "" {
		q += ` AND routine_id = ?`
		args = append(args, routineID)
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY created_at ASC, rowid ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list triggers: %w", err)
	}
	defer rows.Close()
	out := []contracts.Trigger{}
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list triggers: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTrigger implements contracts.RoutineStore.
func (s *Store) UpdateTrigger(ctx context.Context, userID, triggerID string, p contracts.TriggerPatch) (contracts.Trigger, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.Trigger{}, err
	}
	sets := []string{"updated_at = ?"}
	args := []any{time.Now().UnixMilli()}
	if p.Name != nil {
		sets, args = append(sets, "name = ?"), append(args, clipBytes(*p.Name, contracts.MaxRoutineName))
	}
	if p.Secret != nil {
		sets, args = append(sets, "secret = ?"), append(args, *p.Secret)
	}
	if p.Enabled != nil {
		sets, args = append(sets, "enabled = ?"), append(args, boolInt(*p.Enabled))
	}
	if p.PerHour != nil {
		sets, args = append(sets, "per_hour = ?"), append(args, clampPerHour(*p.PerHour))
	}
	if p.LastFiredAt != nil {
		sets, args = append(sets, "last_fired_at = ?"), append(args, *p.LastFiredAt)
	}
	args = append(args, userID, triggerID)
	res, err := db.ExecContext(ctx,
		`UPDATE triggers SET `+strings.Join(sets, ", ")+` WHERE user_id = ? AND id = ?`, args...)
	if err != nil {
		return contracts.Trigger{}, fmt.Errorf("store: update trigger: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Trigger{}, contracts.ErrNotFound
	}
	return s.GetTrigger(ctx, userID, triggerID)
}

// DeleteTrigger implements contracts.RoutineStore (also its events).
func (s *Store) DeleteTrigger(ctx context.Context, userID, triggerID string) error {
	db, err := s.rdb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: delete trigger: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM triggers WHERE user_id = ? AND id = ?`, userID, triggerID)
	if err != nil {
		return fmt.Errorf("store: delete trigger: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM trigger_events WHERE trigger_id = ?`, triggerID); err != nil {
		return fmt.Errorf("store: delete trigger: %w", err)
	}
	return tx.Commit()
}

const eventCols = `id, trigger_id, user_id, dedupe_key, status, run_id, payload, received_at`

func scanEvent(r rowScanner) (contracts.TriggerEvent, error) {
	var e contracts.TriggerEvent
	err := r.Scan(&e.ID, &e.TriggerID, &e.UserID, &e.DedupeKey, &e.Status, &e.RunID, &e.Payload, &e.ReceivedAt)
	return e, err
}

// RecordTriggerEvent relies on the partial unique index trigger_events_dedupe_idx:
// a second accepted event with the same (trigger_id, dedupe_key) hits
// ON CONFLICT DO NOTHING and stores nothing. An empty dedupe key never dedupes.
func (s *Store) RecordTriggerEvent(ctx context.Context, e contracts.TriggerEvent) (contracts.TriggerEvent, bool, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.TriggerEvent{}, false, err
	}
	if e.ID == "" {
		e.ID = newID()
	}
	if e.Status == "" {
		e.Status = contracts.TriggerAccepted
	}
	if e.ReceivedAt == 0 {
		e.ReceivedAt = time.Now().UnixMilli()
	}
	e.Payload = clipBytes(e.Payload, contracts.MaxTriggerPayload)
	res, err := db.ExecContext(ctx,
		`INSERT INTO trigger_events(`+eventCols+`) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
		e.ID, e.TriggerID, e.UserID, e.DedupeKey, e.Status, e.RunID, e.Payload, e.ReceivedAt)
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return contracts.TriggerEvent{}, false, fmt.Errorf("store: record trigger event: %w: %w", contracts.ErrNotFound, err)
		}
		return contracts.TriggerEvent{}, false, fmt.Errorf("store: record trigger event: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return contracts.TriggerEvent{}, false, fmt.Errorf("store: record trigger event: %w", err)
	}
	if n == 0 {
		return contracts.TriggerEvent{}, false, nil
	}
	return e, true, nil
}

// SetTriggerEventRun implements contracts.RoutineStore.
func (s *Store) SetTriggerEventRun(ctx context.Context, userID, eventID, runID string) error {
	db, err := s.rdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE trigger_events SET run_id = ? WHERE user_id = ? AND id = ?`, runID, userID, eventID)
	if err != nil {
		return fmt.Errorf("store: set trigger event run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// CountTriggerEvents implements contracts.RoutineStore.
func (s *Store) CountTriggerEvents(ctx context.Context, triggerID string, sinceMs int64) (int, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM trigger_events WHERE trigger_id = ? AND status = 'accepted' AND received_at >= ?`,
		triggerID, sinceMs).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count trigger events: %w", err)
	}
	return n, nil
}

// ListTriggerEvents implements contracts.RoutineStore.
func (s *Store) ListTriggerEvents(ctx context.Context, userID, triggerID string, limit int) ([]contracts.TriggerEvent, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.QueryContext(ctx,
		`SELECT `+eventCols+` FROM trigger_events WHERE user_id = ? AND trigger_id = ?
		 ORDER BY received_at DESC, rowid DESC LIMIT ?`, userID, triggerID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list trigger events: %w", err)
	}
	defer rows.Close()
	out := []contracts.TriggerEvent{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list trigger events: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetTriggerEvent implements contracts.RoutineStore.
func (s *Store) GetTriggerEvent(ctx context.Context, userID, eventID string) (contracts.TriggerEvent, error) {
	db, err := s.rdb(ctx)
	if err != nil {
		return contracts.TriggerEvent{}, err
	}
	e, err := scanEvent(db.QueryRowContext(ctx,
		`SELECT `+eventCols+` FROM trigger_events WHERE user_id = ? AND id = ?`, userID, eventID))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.TriggerEvent{}, contracts.ErrNotFound
	}
	if err != nil {
		return contracts.TriggerEvent{}, fmt.Errorf("store: get trigger event: %w", err)
	}
	return e, nil
}

// ---- per-bot usage (llm_usage_daily, created by migrateLLMUsage) ----

// AddBotLLMUsage upserts the (user, day, bot) row and returns the user's day
// request total across bots (contracts.BotUsageStore).
func (s *Store) AddBotLLMUsage(ctx context.Context, userID, botID, day string, requests, tokensIn, tokensOut int64) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: llm usage: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO llm_usage_daily(user_id, day, bot_id, count, tokens_in, tokens_out) VALUES(?,?,?,?,?,?)
		 ON CONFLICT(user_id, day, bot_id) DO UPDATE SET count = count + excluded.count,
		   tokens_in = tokens_in + excluded.tokens_in, tokens_out = tokens_out + excluded.tokens_out`,
		userID, day, botID, requests, tokensIn, tokensOut); err != nil {
		return 0, fmt.Errorf("store: llm usage: %w", err)
	}
	var total int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(count), 0) FROM llm_usage_daily WHERE user_id = ? AND day = ?`,
		userID, day).Scan(&total); err != nil {
		return 0, fmt.Errorf("store: llm usage: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: llm usage: %w", err)
	}
	return total, nil
}

// BotUsage implements contracts.BotUsageStore.
func (s *Store) BotUsage(ctx context.Context, userID, botID, fromDay, toDay string) ([]contracts.BotUsageDay, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT day, count, tokens_in, tokens_out FROM llm_usage_daily
		 WHERE user_id = ? AND bot_id = ? AND day >= ? AND day <= ? ORDER BY day ASC`,
		userID, botID, fromDay, toDay)
	if err != nil {
		return nil, fmt.Errorf("store: bot usage: %w", err)
	}
	defer rows.Close()
	out := []contracts.BotUsageDay{}
	for rows.Next() {
		var d contracts.BotUsageDay
		if err := rows.Scan(&d.Day, &d.Requests, &d.TokensIn, &d.TokensOut); err != nil {
			return nil, fmt.Errorf("store: bot usage: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
