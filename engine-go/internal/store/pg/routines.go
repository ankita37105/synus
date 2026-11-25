package pg

// routines.go implements contracts.RoutineStore and contracts.BotUsageStore on
// Postgres (migration 028_routines.sql). Times are unix milliseconds (bigint).
// The SQLite twin is store/routines.go; both pass storetest.RunRoutines.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

var (
	_ contracts.RoutineStore  = (*Store)(nil)
	_ contracts.BotUsageStore = (*Store)(nil)
)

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

func clampPerHour(n int) int {
	if n <= 0 {
		return contracts.DefaultTriggerPerHour
	}
	if n > contracts.MaxTriggerPerHour {
		return contracts.MaxTriggerPerHour
	}
	return n
}

const routineCols = `id, user_id, bot_id, name, instruction, schedules, enabled, created_by, created_task_id,
  thread_id, next_run_at, last_run_at, legacy_node_id, legacy_job_id, created_at, updated_at, always_report`

func scanRoutine(r pgx.Row) (contracts.Routine, error) {
	var (
		x     contracts.Routine
		sched string
	)
	if err := r.Scan(&x.ID, &x.UserID, &x.BotID, &x.Name, &x.Instruction, &sched, &x.Enabled, &x.CreatedBy,
		&x.CreatedTaskID, &x.ThreadID, &x.NextRunAt, &x.LastRunAt, &x.LegacyNodeID, &x.LegacyJobID,
		&x.CreatedAt, &x.UpdatedAt, &x.AlwaysReport); err != nil {
		return contracts.Routine{}, mapErr("scan routine", err)
	}
	x.Schedules = decodeSchedules(sched)
	return x, nil
}

// CreateRoutine implements contracts.RoutineStore.
func (s *Store) CreateRoutine(ctx context.Context, r contracts.Routine) (contracts.Routine, error) {
	if err := validateUserID(r.UserID); err != nil {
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
	_, err := s.pool.Exec(ctx,
		`INSERT INTO routines(`+routineCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		r.ID, r.UserID, r.BotID, r.Name, r.Instruction, encodeSchedules(r.Schedules), r.Enabled,
		r.CreatedBy, r.CreatedTaskID, r.ThreadID, r.NextRunAt, r.LastRunAt, r.LegacyNodeID, r.LegacyJobID,
		r.CreatedAt, r.UpdatedAt, r.AlwaysReport)
	if err != nil {
		return contracts.Routine{}, mapErr("create routine", err)
	}
	return r, nil
}

// GetRoutine implements contracts.RoutineStore.
func (s *Store) GetRoutine(ctx context.Context, userID, routineID string) (contracts.Routine, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Routine{}, err
	}
	return scanRoutine(s.pool.QueryRow(ctx,
		`SELECT `+routineCols+` FROM routines WHERE user_id = $1 AND id = $2`, userID, routineID))
}

func (s *Store) queryRoutines(ctx context.Context, q string, args ...any) ([]contracts.Routine, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list routines", err)
	}
	defer rows.Close()
	out := []contracts.Routine{}
	for rows.Next() {
		r, err := scanRoutine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, mapErr("list routines", rows.Err())
}

// ListRoutines implements contracts.RoutineStore.
func (s *Store) ListRoutines(ctx context.Context, userID, botID string) ([]contracts.Routine, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	q := `SELECT ` + routineCols + ` FROM routines WHERE user_id = $1`
	args := []any{userID}
	if botID != "" {
		q += ` AND bot_id = $2`
		args = append(args, botID)
	}
	return s.queryRoutines(ctx, q+` ORDER BY created_at ASC, id ASC`, args...)
}

// patchSet accumulates "col = $n" assignments for the dynamic UPDATEs.
type patchSet struct {
	sets []string
	args []any
}

func (p *patchSet) add(col string, v any) {
	p.args = append(p.args, v)
	p.sets = append(p.sets, fmt.Sprintf("%s = $%d", col, len(p.args)))
}

// UpdateRoutine implements contracts.RoutineStore.
func (s *Store) UpdateRoutine(ctx context.Context, userID, routineID string, p contracts.RoutinePatch) (contracts.Routine, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Routine{}, err
	}
	var ps patchSet
	ps.add("updated_at", time.Now().UnixMilli())
	if p.Name != nil {
		ps.add("name", clipBytes(*p.Name, contracts.MaxRoutineName))
	}
	if p.Instruction != nil {
		ps.add("instruction", clipBytes(*p.Instruction, contracts.MaxRoutineInstruction))
	}
	if p.Schedules != nil {
		ps.add("schedules", encodeSchedules(*p.Schedules))
	}
	if p.Enabled != nil {
		ps.add("enabled", *p.Enabled)
	}
	if p.AlwaysReport != nil {
		ps.add("always_report", *p.AlwaysReport)
	}
	if p.ThreadID != nil {
		ps.add("thread_id", *p.ThreadID)
	}
	if p.NextRunAt != nil {
		ps.add("next_run_at", *p.NextRunAt)
	}
	if p.LastRunAt != nil {
		ps.add("last_run_at", *p.LastRunAt)
	}
	n := len(ps.args)
	return scanRoutine(s.pool.QueryRow(ctx,
		fmt.Sprintf(`UPDATE routines SET %s WHERE user_id = $%d AND id = $%d RETURNING %s`,
			strings.Join(ps.sets, ", "), n+1, n+2, routineCols),
		append(ps.args, userID, routineID)...))
}

// DeleteRoutine implements contracts.RoutineStore (FK cascades runs, triggers, events).
func (s *Store) DeleteRoutine(ctx context.Context, userID, routineID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM routines WHERE user_id = $1 AND id = $2`, userID, routineID)
	if err != nil {
		return mapErr("delete routine", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// DueRoutines implements contracts.RoutineStore.
func (s *Store) DueRoutines(ctx context.Context, nowMs int64, limit int) ([]contracts.Routine, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.queryRoutines(ctx,
		`SELECT `+routineCols+` FROM routines WHERE enabled AND next_run_at > 0 AND next_run_at <= $1
		 ORDER BY next_run_at ASC, id ASC LIMIT $2`, nowMs, limit)
}

// ClaimRoutine is a compare-and-set on next_run_at of an enabled routine.
func (s *Store) ClaimRoutine(ctx context.Context, userID, routineID string, seenNext, newNext int64) (bool, error) {
	if err := validateUserID(userID); err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE routines SET next_run_at = $4
		 WHERE user_id = $1 AND id = $2 AND enabled AND next_run_at = $3`,
		userID, routineID, seenNext, newNext)
	if err != nil {
		return false, mapErr("claim routine", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ---- runs ----

const runCols = `id, routine_id, user_id, bot_id, kind, trigger_id, event_id, task_id, state, outcome,
  summary, quiet, scheduled_for, started_at, finished_at`

func scanRun(r pgx.Row) (contracts.RoutineRun, error) {
	var x contracts.RoutineRun
	if err := r.Scan(&x.ID, &x.RoutineID, &x.UserID, &x.BotID, &x.Kind, &x.TriggerID, &x.EventID, &x.TaskID,
		&x.State, &x.Outcome, &x.Summary, &x.Quiet, &x.ScheduledFor, &x.StartedAt, &x.FinishedAt); err != nil {
		return contracts.RoutineRun{}, mapErr("scan routine run", err)
	}
	return x, nil
}

// CreateRoutineRun implements contracts.RoutineStore.
func (s *Store) CreateRoutineRun(ctx context.Context, run contracts.RoutineRun) (contracts.RoutineRun, error) {
	if err := validateUserID(run.UserID); err != nil {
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
	_, err := s.pool.Exec(ctx,
		`INSERT INTO routine_runs(`+runCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		run.ID, run.RoutineID, run.UserID, run.BotID, run.Kind, run.TriggerID, run.EventID, run.TaskID,
		run.State, run.Outcome, run.Summary, run.Quiet, run.ScheduledFor, run.StartedAt, run.FinishedAt)
	if err != nil {
		return contracts.RoutineRun{}, mapErr("create routine run", err)
	}
	return run, nil
}

// GetRoutineRun implements contracts.RoutineStore.
func (s *Store) GetRoutineRun(ctx context.Context, userID, runID string) (contracts.RoutineRun, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.RoutineRun{}, err
	}
	return scanRun(s.pool.QueryRow(ctx,
		`SELECT `+runCols+` FROM routine_runs WHERE user_id = $1 AND id = $2`, userID, runID))
}

// RoutineRunByTask implements contracts.RoutineStore.
func (s *Store) RoutineRunByTask(ctx context.Context, userID, taskID string) (contracts.RoutineRun, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.RoutineRun{}, err
	}
	if taskID == "" {
		return contracts.RoutineRun{}, contracts.ErrNotFound
	}
	return scanRun(s.pool.QueryRow(ctx,
		`SELECT `+runCols+` FROM routine_runs WHERE user_id = $1 AND task_id = $2
		 ORDER BY started_at DESC, id DESC LIMIT 1`, userID, taskID))
}

// SetRoutineRunTask implements contracts.RoutineStore.
func (s *Store) SetRoutineRunTask(ctx context.Context, userID, runID, taskID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE routine_runs SET task_id = $3 WHERE user_id = $1 AND id = $2`, userID, runID, taskID)
	if err != nil {
		return mapErr("set routine run task", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// MarkRoutineRunQuiet implements contracts.RoutineStore (no-op once done).
func (s *Store) MarkRoutineRunQuiet(ctx context.Context, userID, runID, reason string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	reason = clipBytes(reason, contracts.MaxRoutineRunSummary)
	tag, err := s.pool.Exec(ctx,
		`UPDATE routine_runs SET quiet = true, summary = CASE WHEN $3 <> '' THEN $3 ELSE summary END
		 WHERE user_id = $1 AND id = $2 AND state = 'running'`, userID, runID, reason)
	if err != nil {
		return mapErr("mark routine run quiet", err)
	}
	if tag.RowsAffected() == 0 {
		// Already done is a no-op; absent is ErrNotFound.
		if _, err := s.GetRoutineRun(ctx, userID, runID); err != nil {
			return err
		}
	}
	return nil
}

// FinishRoutineRun is a compare-and-set on state = 'running'.
func (s *Store) FinishRoutineRun(ctx context.Context, userID, runID, outcome, summary string, atMs int64) (bool, error) {
	if err := validateUserID(userID); err != nil {
		return false, err
	}
	if atMs == 0 {
		atMs = time.Now().UnixMilli()
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE routine_runs SET state = 'done', outcome = $3, summary = $4, finished_at = $5
		 WHERE user_id = $1 AND id = $2 AND state = 'running'`,
		userID, runID, outcome, clipBytes(summary, contracts.MaxRoutineRunSummary), atMs)
	if err != nil {
		return false, mapErr("finish routine run", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) queryRuns(ctx context.Context, q string, args ...any) ([]contracts.RoutineRun, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list routine runs", err)
	}
	defer rows.Close()
	out := []contracts.RoutineRun{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, mapErr("list routine runs", rows.Err())
}

// ListRoutineRuns implements contracts.RoutineStore.
func (s *Store) ListRoutineRuns(ctx context.Context, userID, routineID string, limit int) ([]contracts.RoutineRun, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	return s.queryRuns(ctx,
		`SELECT `+runCols+` FROM routine_runs WHERE user_id = $1 AND routine_id = $2
		 ORDER BY started_at DESC, id DESC LIMIT $3`, userID, routineID, limit)
}

// OpenRoutineRuns implements contracts.RoutineStore.
func (s *Store) OpenRoutineRuns(ctx context.Context, beforeMs int64, limit int) ([]contracts.RoutineRun, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.queryRuns(ctx,
		`SELECT `+runCols+` FROM routine_runs WHERE state = 'running' AND started_at < $1
		 ORDER BY started_at ASC, id ASC LIMIT $2`, beforeMs, limit)
}

// ---- triggers ----

const triggerCols = `id, user_id, routine_id, kind, name, token_hash, token_hint, secret, enabled, per_hour,
  last_fired_at, created_at, updated_at`

func scanTrigger(r pgx.Row) (contracts.Trigger, error) {
	var t contracts.Trigger
	if err := r.Scan(&t.ID, &t.UserID, &t.RoutineID, &t.Kind, &t.Name, &t.TokenHash, &t.TokenHint, &t.Secret,
		&t.Enabled, &t.PerHour, &t.LastFiredAt, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return contracts.Trigger{}, mapErr("scan trigger", err)
	}
	return t, nil
}

// CreateTrigger implements contracts.RoutineStore (duplicate token hash: ErrConflict).
func (s *Store) CreateTrigger(ctx context.Context, t contracts.Trigger) (contracts.Trigger, error) {
	if err := validateUserID(t.UserID); err != nil {
		return contracts.Trigger{}, err
	}
	if t.TokenHash == "" {
		return contracts.Trigger{}, fmt.Errorf("store: create trigger: token hash is required")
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
	_, err := s.pool.Exec(ctx,
		`INSERT INTO triggers(`+triggerCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		t.ID, t.UserID, t.RoutineID, t.Kind, t.Name, t.TokenHash, t.TokenHint, t.Secret,
		t.Enabled, t.PerHour, t.LastFiredAt, t.CreatedAt, t.UpdatedAt)
	if err != nil {
		return contracts.Trigger{}, mapErr("create trigger", err)
	}
	return t, nil
}

// GetTrigger implements contracts.RoutineStore.
func (s *Store) GetTrigger(ctx context.Context, userID, triggerID string) (contracts.Trigger, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Trigger{}, err
	}
	return scanTrigger(s.pool.QueryRow(ctx,
		`SELECT `+triggerCols+` FROM triggers WHERE user_id = $1 AND id = $2`, userID, triggerID))
}

// TriggerByTokenHash implements contracts.RoutineStore (cross-user).
func (s *Store) TriggerByTokenHash(ctx context.Context, tokenHash string) (contracts.Trigger, error) {
	if tokenHash == "" {
		return contracts.Trigger{}, contracts.ErrNotFound
	}
	return scanTrigger(s.pool.QueryRow(ctx,
		`SELECT `+triggerCols+` FROM triggers WHERE token_hash = $1`, tokenHash))
}

// ListTriggers implements contracts.RoutineStore (routineID "" = all of the user's).
func (s *Store) ListTriggers(ctx context.Context, userID, routineID string) ([]contracts.Trigger, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	q := `SELECT ` + triggerCols + ` FROM triggers WHERE user_id = $1`
	args := []any{userID}
	if routineID != "" {
		q += ` AND routine_id = $2`
		args = append(args, routineID)
	}
	rows, err := s.pool.Query(ctx, q+` ORDER BY created_at ASC, id ASC`, args...)
	if err != nil {
		return nil, mapErr("list triggers", err)
	}
	defer rows.Close()
	out := []contracts.Trigger{}
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr("list triggers", rows.Err())
}

// UpdateTrigger implements contracts.RoutineStore.
func (s *Store) UpdateTrigger(ctx context.Context, userID, triggerID string, p contracts.TriggerPatch) (contracts.Trigger, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Trigger{}, err
	}
	var ps patchSet
	ps.add("updated_at", time.Now().UnixMilli())
	if p.Name != nil {
		ps.add("name", clipBytes(*p.Name, contracts.MaxRoutineName))
	}
	if p.Secret != nil {
		ps.add("secret", *p.Secret)
	}
	if p.Enabled != nil {
		ps.add("enabled", *p.Enabled)
	}
	if p.PerHour != nil {
		ps.add("per_hour", clampPerHour(*p.PerHour))
	}
	if p.LastFiredAt != nil {
		ps.add("last_fired_at", *p.LastFiredAt)
	}
	n := len(ps.args)
	return scanTrigger(s.pool.QueryRow(ctx,
		fmt.Sprintf(`UPDATE triggers SET %s WHERE user_id = $%d AND id = $%d RETURNING %s`,
			strings.Join(ps.sets, ", "), n+1, n+2, triggerCols),
		append(ps.args, userID, triggerID)...))
}

// DeleteTrigger implements contracts.RoutineStore (FK cascades its events).
func (s *Store) DeleteTrigger(ctx context.Context, userID, triggerID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM triggers WHERE user_id = $1 AND id = $2`, userID, triggerID)
	if err != nil {
		return mapErr("delete trigger", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

const eventCols = `id, trigger_id, user_id, dedupe_key, status, run_id, payload, received_at`

func scanEvent(r pgx.Row) (contracts.TriggerEvent, error) {
	var e contracts.TriggerEvent
	if err := r.Scan(&e.ID, &e.TriggerID, &e.UserID, &e.DedupeKey, &e.Status, &e.RunID, &e.Payload, &e.ReceivedAt); err != nil {
		return contracts.TriggerEvent{}, mapErr("scan trigger event", err)
	}
	return e, nil
}

// RecordTriggerEvent relies on the partial unique index trigger_events_dedupe_idx:
// a second accepted event with the same (trigger_id, dedupe_key) hits
// ON CONFLICT DO NOTHING and stores nothing. An empty dedupe key never dedupes.
func (s *Store) RecordTriggerEvent(ctx context.Context, e contracts.TriggerEvent) (contracts.TriggerEvent, bool, error) {
	if err := validateUserID(e.UserID); err != nil {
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
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO trigger_events(`+eventCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
		e.ID, e.TriggerID, e.UserID, e.DedupeKey, e.Status, e.RunID, e.Payload, e.ReceivedAt)
	if err != nil {
		return contracts.TriggerEvent{}, false, mapErr("record trigger event", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.TriggerEvent{}, false, nil
	}
	return e, true, nil
}

// SetTriggerEventRun implements contracts.RoutineStore.
func (s *Store) SetTriggerEventRun(ctx context.Context, userID, eventID, runID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE trigger_events SET run_id = $3 WHERE user_id = $1 AND id = $2`, userID, eventID, runID)
	if err != nil {
		return mapErr("set trigger event run", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// CountTriggerEvents implements contracts.RoutineStore.
func (s *Store) CountTriggerEvents(ctx context.Context, triggerID string, sinceMs int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM trigger_events WHERE trigger_id = $1 AND status = 'accepted' AND received_at >= $2`,
		triggerID, sinceMs).Scan(&n)
	return n, mapErr("count trigger events", err)
}

// ListTriggerEvents implements contracts.RoutineStore.
func (s *Store) ListTriggerEvents(ctx context.Context, userID, triggerID string, limit int) ([]contracts.TriggerEvent, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+eventCols+` FROM trigger_events WHERE user_id = $1 AND trigger_id = $2
		 ORDER BY received_at DESC, id DESC LIMIT $3`, userID, triggerID, limit)
	if err != nil {
		return nil, mapErr("list trigger events", err)
	}
	defer rows.Close()
	out := []contracts.TriggerEvent{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, mapErr("list trigger events", rows.Err())
}

// GetTriggerEvent implements contracts.RoutineStore.
func (s *Store) GetTriggerEvent(ctx context.Context, userID, eventID string) (contracts.TriggerEvent, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.TriggerEvent{}, err
	}
	return scanEvent(s.pool.QueryRow(ctx,
		`SELECT `+eventCols+` FROM trigger_events WHERE user_id = $1 AND id = $2`, userID, eventID))
}

// ---- per-bot usage (llm_usage_daily) ----

// AddBotLLMUsage upserts the (user, day, bot) row and returns the user's day
// request total across bots (contracts.BotUsageStore).
func (s *Store) AddBotLLMUsage(ctx context.Context, userID, botID, day string, requests, tokensIn, tokensOut int64) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	var total int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO llm_usage_daily(user_id, day, bot_id, count, tokens_in, tokens_out) VALUES($1,$2,$3,$4,$5,$6)
			 ON CONFLICT (user_id, day, bot_id) DO UPDATE SET count = llm_usage_daily.count + EXCLUDED.count,
			   tokens_in = llm_usage_daily.tokens_in + EXCLUDED.tokens_in,
			   tokens_out = llm_usage_daily.tokens_out + EXCLUDED.tokens_out`,
			userID, day, botID, requests, tokensIn, tokensOut); err != nil {
			return err
		}
		return tx.QueryRow(ctx,
			`SELECT COALESCE(SUM(count), 0)::bigint FROM llm_usage_daily WHERE user_id = $1 AND day = $2`,
			userID, day).Scan(&total)
	})
	if err != nil {
		return 0, mapErr("llm usage", err)
	}
	return total, nil
}

// BotUsage implements contracts.BotUsageStore.
func (s *Store) BotUsage(ctx context.Context, userID, botID, fromDay, toDay string) ([]contracts.BotUsageDay, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT day, count, tokens_in, tokens_out FROM llm_usage_daily
		 WHERE user_id = $1 AND bot_id = $2 AND day >= $3 AND day <= $4 ORDER BY day ASC`,
		userID, botID, fromDay, toDay)
	if err != nil {
		return nil, mapErr("bot usage", err)
	}
	defer rows.Close()
	out := []contracts.BotUsageDay{}
	for rows.Next() {
		var d contracts.BotUsageDay
		if err := rows.Scan(&d.Day, &d.Requests, &d.TokensIn, &d.TokensOut); err != nil {
			return nil, mapErr("bot usage", err)
		}
		out = append(out, d)
	}
	return out, mapErr("bot usage", rows.Err())
}
