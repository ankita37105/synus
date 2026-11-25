package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var (
	_ contracts.BoardStore = (*Store)(nil)
	_ contracts.BriefStore = (*Store)(nil)
)

// board_items lives in control.db and is created lazily (RESERVED.md rule);
// the brief settings are extra columns on user_settings added with ensureColumn.
const schemaBoard = `
CREATE TABLE IF NOT EXISTS board_items(
  id              TEXT PRIMARY KEY,
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  board_id        TEXT NOT NULL,
  title           TEXT NOT NULL,
  status          TEXT NOT NULL DEFAULT 'todo' CHECK (status IN ('todo','in_progress','blocked','done')),
  assignee_bot_id TEXT NOT NULL DEFAULT '',
  blocked_reason  TEXT NOT NULL DEFAULT '',
  ref             TEXT NOT NULL DEFAULT '',
  sort            INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_board_items_board    ON board_items(user_id, board_id, status, sort);
CREATE INDEX IF NOT EXISTS idx_board_items_status   ON board_items(user_id, status);
CREATE INDEX IF NOT EXISTS idx_board_items_assignee ON board_items(user_id, assignee_bot_id);
CREATE TABLE IF NOT EXISTS inbox_dismissed(
  user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id      TEXT NOT NULL,
  dismissed_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id)
);
`

const boardItemCols = `id, user_id, board_id, title, status, assignee_bot_id, blocked_reason, ref, sort, created_at, updated_at`

var (
	boardSchemaDone sync.Map // *Store -> struct{}
	boardSchemaMu   sync.Mutex
)

// boardDB returns control.db with board_items and the brief columns present.
func (s *Store) boardDB(ctx context.Context) (*sql.DB, error) {
	if _, ok := boardSchemaDone.Load(s); ok {
		return s.control, nil
	}
	boardSchemaMu.Lock()
	defer boardSchemaMu.Unlock()
	if _, ok := boardSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaBoard); err != nil {
		return nil, fmt.Errorf("store: apply board schema: %w", err)
	}
	for _, c := range [][3]string{
		{"user_settings", "brief_enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"user_settings", "brief_time", "TEXT NOT NULL DEFAULT '08:00'"},
		{"user_settings", "brief_tz", "TEXT NOT NULL DEFAULT ''"},
		{"user_settings", "brief_last_at", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := ensureColumn(s.control, c[0], c[1], c[2]); err != nil {
			return nil, fmt.Errorf("store: apply brief columns: %w", err)
		}
	}
	boardSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

func clipBoardRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func scanBoardItem(r rowScanner) (contracts.BoardItem, error) {
	var (
		it      contracts.BoardItem
		cr, upd int64
	)
	if err := r.Scan(&it.ID, &it.UserID, &it.BoardID, &it.Title, &it.Status, &it.AssigneeBotID,
		&it.BlockedReason, &it.Ref, &it.Sort, &cr, &upd); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return contracts.BoardItem{}, contracts.ErrNotFound
		}
		return contracts.BoardItem{}, err
	}
	it.CreatedAt, it.UpdatedAt = time.Unix(cr, 0).UTC(), time.Unix(upd, 0).UTC()
	return it, nil
}

func nextBoardSort(ctx context.Context, tx *sql.Tx, userID, boardID, status string) (int, error) {
	var m int
	err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort), 0) + 1 FROM board_items WHERE user_id=? AND board_id=? AND status=?`,
		userID, boardID, status).Scan(&m)
	return m, err
}

// CreateBoardItem implements contracts.BoardStore.
func (s *Store) CreateBoardItem(ctx context.Context, it contracts.BoardItem) (contracts.BoardItem, error) {
	if err := validateUserID(it.UserID); err != nil {
		return contracts.BoardItem{}, err
	}
	it.Title = clipBoardRunes(strings.TrimSpace(it.Title), contracts.MaxBoardTitleRunes)
	if it.Title == "" || it.BoardID == "" {
		return contracts.BoardItem{}, fmt.Errorf("store: board item needs a title and a board: %w", contracts.ErrInvalidTransition)
	}
	if it.Status == "" {
		it.Status = contracts.BoardTodo
	}
	if !contracts.ValidBoardStatus(it.Status) {
		return contracts.BoardItem{}, fmt.Errorf("store: board status %q: %w", it.Status, contracts.ErrInvalidTransition)
	}
	it.BlockedReason = clipBoardRunes(it.BlockedReason, contracts.MaxBoardReasonRunes)
	it.Ref = clipBoardRunes(it.Ref, contracts.MaxBoardRefRunes)
	db, err := s.boardDB(ctx)
	if err != nil {
		return contracts.BoardItem{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.BoardItem{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM board_items WHERE user_id=?`, it.UserID).Scan(&n); err != nil {
		return contracts.BoardItem{}, err
	}
	if n >= contracts.MaxBoardItemsPerUser {
		return contracts.BoardItem{}, fmt.Errorf("store: board is full: %w", contracts.ErrConflict)
	}
	if it.Sort == 0 {
		if it.Sort, err = nextBoardSort(ctx, tx, it.UserID, it.BoardID, it.Status); err != nil {
			return contracts.BoardItem{}, err
		}
	}
	it.ID = newID()
	now := time.Now().UTC().Truncate(time.Second)
	it.CreatedAt, it.UpdatedAt = now, now
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO board_items(`+boardItemCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		it.ID, it.UserID, it.BoardID, it.Title, it.Status, it.AssigneeBotID, it.BlockedReason, it.Ref,
		it.Sort, now.Unix(), now.Unix()); err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return contracts.BoardItem{}, contracts.ErrNotFound
		}
		return contracts.BoardItem{}, fmt.Errorf("store: create board item: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return contracts.BoardItem{}, err
	}
	return it, nil
}

// GetBoardItem implements contracts.BoardStore.
func (s *Store) GetBoardItem(ctx context.Context, userID, itemID string) (contracts.BoardItem, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BoardItem{}, err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return contracts.BoardItem{}, err
	}
	return scanBoardItem(db.QueryRowContext(ctx,
		`SELECT `+boardItemCols+` FROM board_items WHERE user_id=? AND id=?`, userID, itemID))
}

// ListBoardItems implements contracts.BoardStore.
func (s *Store) ListBoardItems(ctx context.Context, userID string, q contracts.BoardQuery) ([]contracts.BoardItem, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + boardItemCols + ` FROM board_items WHERE user_id=?`
	args := []any{userID}
	if q.BoardID != "" {
		query += ` AND board_id=?`
		args = append(args, q.BoardID)
	}
	if q.Status != "" {
		query += ` AND status=?`
		args = append(args, q.Status)
	}
	if q.AssigneeBotID != "" {
		query += ` AND assignee_bot_id=?`
		args = append(args, q.AssigneeBotID)
	}
	if !q.UpdatedSince.IsZero() {
		query += ` AND updated_at>=?`
		args = append(args, q.UpdatedSince.UTC().Unix())
	}
	limit := q.Limit
	if limit <= 0 || limit > contracts.MaxBoardItemsPerList {
		limit = contracts.MaxBoardItemsPerList
	}
	query += ` ORDER BY CASE status WHEN 'todo' THEN 0 WHEN 'in_progress' THEN 1 WHEN 'blocked' THEN 2 ELSE 3 END,
		sort, created_at, rowid LIMIT ` + strconv.Itoa(limit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.BoardItem{}
	for rows.Next() {
		it, err := scanBoardItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// UpdateBoardItem implements contracts.BoardStore.
func (s *Store) UpdateBoardItem(ctx context.Context, userID, itemID string, p contracts.BoardItemPatch) (contracts.BoardItem, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BoardItem{}, err
	}
	if p.Status != nil && !contracts.ValidBoardStatus(*p.Status) {
		return contracts.BoardItem{}, fmt.Errorf("store: board status %q: %w", *p.Status, contracts.ErrInvalidTransition)
	}
	var title string
	if p.Title != nil {
		title = clipBoardRunes(strings.TrimSpace(*p.Title), contracts.MaxBoardTitleRunes)
		if title == "" {
			return contracts.BoardItem{}, fmt.Errorf("store: board item title is empty: %w", contracts.ErrInvalidTransition)
		}
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return contracts.BoardItem{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.BoardItem{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	cur, err := scanBoardItem(tx.QueryRowContext(ctx,
		`SELECT `+boardItemCols+` FROM board_items WHERE user_id=? AND id=?`, userID, itemID))
	if err != nil {
		return contracts.BoardItem{}, err
	}
	if p.Title != nil {
		cur.Title = title
	}
	if p.AssigneeBotID != nil {
		cur.AssigneeBotID = *p.AssigneeBotID
	}
	if p.Ref != nil {
		cur.Ref = clipBoardRunes(*p.Ref, contracts.MaxBoardRefRunes)
	}
	moved := false
	if p.Status != nil && *p.Status != cur.Status {
		cur.Status = *p.Status
		moved = true
		if cur.Status != contracts.BoardBlocked {
			cur.BlockedReason = ""
		}
	}
	if p.BlockedReason != nil {
		cur.BlockedReason = clipBoardRunes(*p.BlockedReason, contracts.MaxBoardReasonRunes)
	}
	if p.Sort != nil {
		cur.Sort = *p.Sort
	} else if moved {
		if cur.Sort, err = nextBoardSort(ctx, tx, userID, cur.BoardID, cur.Status); err != nil {
			return contracts.BoardItem{}, err
		}
	}
	cur.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	if _, err := tx.ExecContext(ctx,
		`UPDATE board_items SET title=?, status=?, assignee_bot_id=?, blocked_reason=?, ref=?, sort=?, updated_at=?
		 WHERE user_id=? AND id=?`,
		cur.Title, cur.Status, cur.AssigneeBotID, cur.BlockedReason, cur.Ref, cur.Sort, cur.UpdatedAt.Unix(),
		userID, itemID); err != nil {
		return contracts.BoardItem{}, fmt.Errorf("store: update board item: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return contracts.BoardItem{}, err
	}
	return cur, nil
}

// DeleteBoardItem implements contracts.BoardStore.
func (s *Store) DeleteBoardItem(ctx context.Context, userID, itemID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM board_items WHERE user_id=? AND id=?`, userID, itemID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// DeleteBoard implements contracts.BoardStore.
func (s *Store) DeleteBoard(ctx context.Context, userID, boardID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM board_items WHERE user_id=? AND board_id=?`, userID, boardID)
	return err
}

// ---- inbox dismissals ----

// DismissInbox implements contracts.BoardStore.
func (s *Store) DismissInbox(ctx context.Context, userID string, ids []string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO inbox_dismissed(user_id, item_id, dismissed_at) VALUES(?,?,?) ON CONFLICT(user_id, item_id) DO NOTHING`,
			userID, id, now.Unix()); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM inbox_dismissed WHERE user_id=? AND dismissed_at<?`,
		userID, now.Add(-contracts.InboxDismissKeep).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// ListInboxDismissed implements contracts.BoardStore.
func (s *Store) ListInboxDismissed(ctx context.Context, userID string) (map[string]bool, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT item_id FROM inbox_dismissed WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ---- brief settings ----

// GetBriefSettings implements contracts.BriefStore.
func (s *Store) GetBriefSettings(ctx context.Context, userID string) (contracts.BriefSettings, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BriefSettings{}, err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return contracts.BriefSettings{}, err
	}
	var (
		b       contracts.BriefSettings
		en      int
		lastSec int64
	)
	err = db.QueryRowContext(ctx,
		`SELECT brief_enabled, brief_time, brief_tz, brief_last_at FROM user_settings WHERE user_id=?`,
		userID).Scan(&en, &b.Time, &b.TZ, &lastSec)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.DefaultBriefSettings(), nil
	}
	if err != nil {
		return contracts.BriefSettings{}, err
	}
	b.Enabled = en != 0
	if lastSec > 0 {
		b.LastSentAt = time.Unix(lastSec, 0).UTC()
	}
	return b, nil
}

// SaveBriefSettings implements contracts.BriefStore.
func (s *Store) SaveBriefSettings(ctx context.Context, userID string, b contracts.BriefSettings) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return err
	}
	if b.Time == "" {
		b.Time = contracts.DefaultBriefSettings().Time
	}
	en := 0
	if b.Enabled {
		en = 1
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO user_settings(user_id, brief_enabled, brief_time, brief_tz, updated_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(user_id) DO UPDATE SET brief_enabled=excluded.brief_enabled, brief_time=excluded.brief_time,
		   brief_tz=excluded.brief_tz, updated_at=excluded.updated_at`,
		userID, en, b.Time, b.TZ, time.Now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("store: save brief settings: %w", err)
	}
	return nil
}

// MarkBriefSent implements contracts.BriefStore.
func (s *Store) MarkBriefSent(ctx context.Context, userID string, at time.Time) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.boardDB(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO user_settings(user_id, brief_last_at, updated_at) VALUES(?,?,?)
		 ON CONFLICT(user_id) DO UPDATE SET brief_last_at=excluded.brief_last_at, updated_at=excluded.updated_at`,
		userID, at.UTC().Unix(), time.Now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("store: mark brief sent: %w", err)
	}
	return nil
}

// BriefUsers implements contracts.BriefStore.
func (s *Store) BriefUsers(ctx context.Context) ([]string, error) {
	db, err := s.boardDB(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.bdb(ctx); err != nil { // bots table must exist
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		`SELECT u.id FROM users u
		 LEFT JOIN user_settings us ON us.user_id = u.id
		 WHERE COALESCE(us.brief_enabled, 1) <> 0
		   AND EXISTS (SELECT 1 FROM bots b WHERE b.user_id = u.id AND b.archived_at = 0)
		 ORDER BY u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
