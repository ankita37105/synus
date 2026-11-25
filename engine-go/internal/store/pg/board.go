package pg

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

var (
	_ contracts.BoardStore = (*Store)(nil)
	_ contracts.BriefStore = (*Store)(nil)
)

const boardCols = `id, user_id, board_id, title, status, assignee_bot_id, blocked_reason, ref, sort, created_at, updated_at`

// boardStatusOrder sorts the columns todo, in_progress, blocked, done.
const boardStatusOrder = `CASE status WHEN 'todo' THEN 0 WHEN 'in_progress' THEN 1 WHEN 'blocked' THEN 2 ELSE 3 END`

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func scanBoardItem(r pgx.Row) (contracts.BoardItem, error) {
	var (
		it      contracts.BoardItem
		cr, upd time.Time
	)
	if err := r.Scan(&it.ID, &it.UserID, &it.BoardID, &it.Title, &it.Status, &it.AssigneeBotID,
		&it.BlockedReason, &it.Ref, &it.Sort, &cr, &upd); err != nil {
		return contracts.BoardItem{}, mapErr("scan board item", err)
	}
	it.CreatedAt, it.UpdatedAt = cr.UTC(), upd.UTC()
	return it, nil
}

// nextBoardSort is the sort value that puts an item last in a column.
func nextBoardSort(ctx context.Context, tx pgx.Tx, userID, boardID, status string) (int, error) {
	var m int
	err := tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(sort), 0) + 1 FROM board_items WHERE user_id=$1 AND board_id=$2 AND status=$3`,
		userID, boardID, status).Scan(&m)
	return m, err
}

// CreateBoardItem implements contracts.BoardStore.
func (s *Store) CreateBoardItem(ctx context.Context, it contracts.BoardItem) (contracts.BoardItem, error) {
	if err := validateUserID(it.UserID); err != nil {
		return contracts.BoardItem{}, err
	}
	it.Title = clipRunes(strings.TrimSpace(it.Title), contracts.MaxBoardTitleRunes)
	if it.Title == "" || it.BoardID == "" {
		return contracts.BoardItem{}, fmt.Errorf("store: board item needs a title and a board: %w", contracts.ErrInvalidTransition)
	}
	if it.Status == "" {
		it.Status = contracts.BoardTodo
	}
	if !contracts.ValidBoardStatus(it.Status) {
		return contracts.BoardItem{}, fmt.Errorf("store: board status %q: %w", it.Status, contracts.ErrInvalidTransition)
	}
	it.BlockedReason = clipRunes(it.BlockedReason, contracts.MaxBoardReasonRunes)
	it.Ref = clipRunes(it.Ref, contracts.MaxBoardRefRunes)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return contracts.BoardItem{}, mapErr("create board item", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Serialize per user so the cap and the sort position are race free.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "board:"+it.UserID); err != nil {
		return contracts.BoardItem{}, mapErr("create board item", err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM board_items WHERE user_id=$1`, it.UserID).Scan(&n); err != nil {
		return contracts.BoardItem{}, mapErr("create board item", err)
	}
	if n >= contracts.MaxBoardItemsPerUser {
		return contracts.BoardItem{}, fmt.Errorf("store: board is full: %w", contracts.ErrConflict)
	}
	if it.Sort == 0 {
		if it.Sort, err = nextBoardSort(ctx, tx, it.UserID, it.BoardID, it.Status); err != nil {
			return contracts.BoardItem{}, mapErr("create board item", err)
		}
	}
	it.ID = newID()
	it.CreatedAt = nowSec()
	it.UpdatedAt = it.CreatedAt
	if _, err := tx.Exec(ctx,
		`INSERT INTO board_items(id, user_id, board_id, title, status, assignee_bot_id, blocked_reason, ref, sort, created_at, updated_at)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10)`,
		it.ID, it.UserID, it.BoardID, it.Title, it.Status, it.AssigneeBotID, it.BlockedReason, it.Ref, it.Sort, it.CreatedAt); err != nil {
		return contracts.BoardItem{}, mapErr("create board item", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return contracts.BoardItem{}, mapErr("create board item", err)
	}
	return it, nil
}

// GetBoardItem implements contracts.BoardStore.
func (s *Store) GetBoardItem(ctx context.Context, userID, itemID string) (contracts.BoardItem, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BoardItem{}, err
	}
	return scanBoardItem(s.pool.QueryRow(ctx,
		`SELECT `+boardCols+` FROM board_items WHERE user_id=$1 AND id=$2`, userID, itemID))
}

// ListBoardItems implements contracts.BoardStore.
func (s *Store) ListBoardItems(ctx context.Context, userID string, q contracts.BoardQuery) ([]contracts.BoardItem, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	sql := `SELECT ` + boardCols + ` FROM board_items WHERE user_id=$1`
	args := []any{userID}
	add := func(cond string, v any) {
		args = append(args, v)
		sql += " AND " + cond + "$" + strconv.Itoa(len(args))
	}
	if q.BoardID != "" {
		add("board_id=", q.BoardID)
	}
	if q.Status != "" {
		add("status=", q.Status)
	}
	if q.AssigneeBotID != "" {
		add("assignee_bot_id=", q.AssigneeBotID)
	}
	if !q.UpdatedSince.IsZero() {
		add("updated_at>=", q.UpdatedSince.UTC())
	}
	limit := q.Limit
	if limit <= 0 || limit > contracts.MaxBoardItemsPerList {
		limit = contracts.MaxBoardItemsPerList
	}
	sql += ` ORDER BY ` + boardStatusOrder + `, sort, created_at, ord LIMIT ` + strconv.Itoa(limit)
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr("list board items", err)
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
	return out, mapErr("list board items", rows.Err())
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
		title = clipRunes(strings.TrimSpace(*p.Title), contracts.MaxBoardTitleRunes)
		if title == "" {
			return contracts.BoardItem{}, fmt.Errorf("store: board item title is empty: %w", contracts.ErrInvalidTransition)
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return contracts.BoardItem{}, mapErr("update board item", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	cur, err := scanBoardItem(tx.QueryRow(ctx,
		`SELECT `+boardCols+` FROM board_items WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, itemID))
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
		cur.Ref = clipRunes(*p.Ref, contracts.MaxBoardRefRunes)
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
		cur.BlockedReason = clipRunes(*p.BlockedReason, contracts.MaxBoardReasonRunes)
	}
	if p.Sort != nil {
		cur.Sort = *p.Sort
	} else if moved {
		if cur.Sort, err = nextBoardSort(ctx, tx, userID, cur.BoardID, cur.Status); err != nil {
			return contracts.BoardItem{}, mapErr("update board item", err)
		}
	}
	cur.UpdatedAt = nowSec()
	if _, err := tx.Exec(ctx,
		`UPDATE board_items SET title=$3, status=$4, assignee_bot_id=$5, blocked_reason=$6, ref=$7, sort=$8, updated_at=$9
		 WHERE user_id=$1 AND id=$2`,
		userID, itemID, cur.Title, cur.Status, cur.AssigneeBotID, cur.BlockedReason, cur.Ref, cur.Sort, cur.UpdatedAt); err != nil {
		return contracts.BoardItem{}, mapErr("update board item", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return contracts.BoardItem{}, mapErr("update board item", err)
	}
	return cur, nil
}

// DeleteBoardItem implements contracts.BoardStore.
func (s *Store) DeleteBoardItem(ctx context.Context, userID, itemID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM board_items WHERE user_id=$1 AND id=$2`, userID, itemID)
	if err != nil {
		return mapErr("delete board item", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// DeleteBoard implements contracts.BoardStore.
func (s *Store) DeleteBoard(ctx context.Context, userID, boardID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM board_items WHERE user_id=$1 AND board_id=$2`, userID, boardID)
	return mapErr("delete board", err)
}

// ---- inbox dismissals ----

// DismissInbox implements contracts.BoardStore.
func (s *Store) DismissInbox(ctx context.Context, userID string, ids []string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	var keep []string
	for _, id := range ids {
		if id != "" {
			keep = append(keep, id)
		}
	}
	if len(keep) > 0 {
		if _, err := s.pool.Exec(ctx,
			`INSERT INTO inbox_dismissed(user_id, item_id) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`,
			userID, keep); err != nil {
			return mapErr("dismiss inbox", err)
		}
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM inbox_dismissed WHERE user_id=$1 AND dismissed_at < now() - make_interval(secs => $2)`,
		userID, contracts.InboxDismissKeep.Seconds())
	return mapErr("prune inbox dismissals", err)
}

// ListInboxDismissed implements contracts.BoardStore.
func (s *Store) ListInboxDismissed(ctx context.Context, userID string) (map[string]bool, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT item_id FROM inbox_dismissed WHERE user_id=$1`, userID)
	if err != nil {
		return nil, mapErr("list inbox dismissals", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr("scan inbox dismissal", err)
		}
		out[id] = true
	}
	return out, mapErr("list inbox dismissals", rows.Err())
}

// ---- brief settings (columns on user_settings) ----

// GetBriefSettings implements contracts.BriefStore.
func (s *Store) GetBriefSettings(ctx context.Context, userID string) (contracts.BriefSettings, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BriefSettings{}, err
	}
	var (
		b    contracts.BriefSettings
		last *time.Time
	)
	err := s.pool.QueryRow(ctx,
		`SELECT brief_enabled, brief_time, brief_tz, brief_last_at FROM user_settings WHERE user_id=$1`,
		userID).Scan(&b.Enabled, &b.Time, &b.TZ, &last)
	if err == pgx.ErrNoRows {
		return contracts.DefaultBriefSettings(), nil
	}
	if err != nil {
		return contracts.BriefSettings{}, mapErr("get brief settings", err)
	}
	b.LastSentAt = utcOrZero(last)
	return b, nil
}

// SaveBriefSettings implements contracts.BriefStore.
func (s *Store) SaveBriefSettings(ctx context.Context, userID string, b contracts.BriefSettings) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if b.Time == "" {
		b.Time = contracts.DefaultBriefSettings().Time
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO user_settings(user_id, brief_enabled, brief_time, brief_tz, updated_at) VALUES($1,$2,$3,$4,now())
		 ON CONFLICT (user_id) DO UPDATE SET brief_enabled=EXCLUDED.brief_enabled, brief_time=EXCLUDED.brief_time,
		   brief_tz=EXCLUDED.brief_tz, updated_at=now()`,
		userID, b.Enabled, b.Time, b.TZ)
	return mapErr("save brief settings", err)
}

// MarkBriefSent implements contracts.BriefStore.
func (s *Store) MarkBriefSent(ctx context.Context, userID string, at time.Time) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO user_settings(user_id, brief_last_at, updated_at) VALUES($1,$2,now())
		 ON CONFLICT (user_id) DO UPDATE SET brief_last_at=EXCLUDED.brief_last_at, updated_at=now()`,
		userID, at.UTC())
	return mapErr("mark brief sent", err)
}

// BriefUsers implements contracts.BriefStore.
func (s *Store) BriefUsers(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT u.id FROM users u
		 LEFT JOIN user_settings us ON us.user_id = u.id
		 WHERE COALESCE(us.brief_enabled, true)
		   AND EXISTS (SELECT 1 FROM bots b WHERE b.user_id = u.id AND b.archived_at IS NULL)
		 ORDER BY u.id`)
	if err != nil {
		return nil, mapErr("brief users", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr("brief users", err)
		}
		out = append(out, id)
	}
	return out, mapErr("brief users", rows.Err())
}
