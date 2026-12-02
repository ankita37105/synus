package store

// botmsg.go implements contracts.BotMsgStore for SQLite (Phase 3: bot-to-bot
// messaging and channels). channel_members and bot_links live in control.db
// next to bots and tasks; the tables are created lazily here, never in
// schema_control.sql (RESERVED rule). messages.meta lives in the vault (see
// applyVaultSchema).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.BotMsgStore = (*Store)(nil)

const schemaBotMsg = `
CREATE TABLE IF NOT EXISTS channel_members(
  thread_id TEXT NOT NULL,
  user_id   TEXT NOT NULL,
  bot_id    TEXT NOT NULL,
  is_lead   INTEGER NOT NULL DEFAULT 0,
  sort      INTEGER NOT NULL DEFAULT 0,
  joined_at INTEGER NOT NULL,
  PRIMARY KEY (thread_id, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_members_user_bot ON channel_members(user_id, bot_id);

CREATE TABLE IF NOT EXISTS bot_links(
  id             TEXT PRIMARY KEY,
  user_id        TEXT NOT NULL,
  request_key    TEXT NOT NULL DEFAULT '',
  from_bot_id    TEXT NOT NULL,
  to_bot_id      TEXT NOT NULL,
  from_task_id   TEXT NOT NULL DEFAULT '',
  to_task_id     TEXT NOT NULL DEFAULT '',
  from_thread_id TEXT NOT NULL DEFAULT '',
  to_thread_id   TEXT NOT NULL DEFAULT '',
  kind           TEXT NOT NULL DEFAULT 'message',
  parent_link_id TEXT NOT NULL DEFAULT '',
  hop            INTEGER NOT NULL DEFAULT 0,
  expect_reply   INTEGER NOT NULL DEFAULT 1,
  status         TEXT NOT NULL DEFAULT 'sent',
  reason         TEXT NOT NULL DEFAULT '',
  text           TEXT NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_links_key ON bot_links(user_id, request_key) WHERE request_key <> '';
CREATE INDEX IF NOT EXISTS idx_bot_links_user_time ON bot_links(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_bot_links_pair ON bot_links(user_id, from_bot_id, to_bot_id, created_at);
CREATE INDEX IF NOT EXISTS idx_bot_links_from_task ON bot_links(user_id, from_task_id);
CREATE INDEX IF NOT EXISTS idx_bot_links_to_task ON bot_links(user_id, to_task_id);
CREATE INDEX IF NOT EXISTS idx_bot_links_parent ON bot_links(user_id, parent_link_id);
`

var (
	botMsgSchemaDone sync.Map // *Store -> struct{}
	botMsgSchemaMu   sync.Mutex
	// botMsgMu serialises roster changes (cap and lead invariants) and link
	// creation (request_key dedupe); control.db has one writer anyway.
	botMsgMu sync.Mutex
)

func (s *Store) bmdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := botMsgSchemaDone.Load(s); ok {
		return s.control, nil
	}
	botMsgSchemaMu.Lock()
	defer botMsgSchemaMu.Unlock()
	if _, ok := botMsgSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaBotMsg); err != nil {
		return nil, fmt.Errorf("store: apply bot messaging schema: %w", err)
	}
	botMsgSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// ---- channel roster ----

const memberCols = `thread_id, user_id, bot_id, is_lead, sort, joined_at`

func scanMember(r rowScanner) (contracts.ChannelMember, error) {
	var (
		m      contracts.ChannelMember
		lead   int
		joined int64
	)
	if err := r.Scan(&m.ThreadID, &m.UserID, &m.BotID, &lead, &m.Sort, &joined); err != nil {
		return contracts.ChannelMember{}, err
	}
	m.IsLead = lead != 0
	m.JoinedAt = time.Unix(joined, 0).UTC()
	return m, nil
}

func (s *Store) listMembers(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, userID, threadID string) ([]contracts.ChannelMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+memberCols+` FROM channel_members WHERE user_id = ? AND thread_id = ?
		ORDER BY is_lead DESC, sort ASC, joined_at ASC, rowid ASC`, userID, threadID)
	if err != nil {
		return nil, fmt.Errorf("store: list channel members: %w", err)
	}
	defer rows.Close()
	out := []contracts.ChannelMember{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListChannelMembers returns the channel's bots, lead first.
func (s *Store) ListChannelMembers(ctx context.Context, userID, threadID string) ([]contracts.ChannelMember, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return nil, err
	}
	return s.listMembers(ctx, db, userID, threadID)
}

// AddChannelMember adds a bot; the first member becomes lead; ErrChannelFull at 6.
func (s *Store) AddChannelMember(ctx context.Context, m contracts.ChannelMember) (contracts.ChannelMember, error) {
	if err := validateUserID(m.UserID); err != nil {
		return contracts.ChannelMember{}, err
	}
	if m.ThreadID == "" || m.BotID == "" {
		return contracts.ChannelMember{}, fmt.Errorf("store: channel member needs a thread and a bot")
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return contracts.ChannelMember{}, err
	}
	botMsgMu.Lock()
	defer botMsgMu.Unlock()
	cur, err := s.listMembers(ctx, db, m.UserID, m.ThreadID)
	if err != nil {
		return contracts.ChannelMember{}, err
	}
	for _, c := range cur {
		if c.BotID == m.BotID {
			return c, nil // idempotent
		}
	}
	if len(cur) >= contracts.MaxChannelMembers {
		return contracts.ChannelMember{}, contracts.ErrChannelFull
	}
	m.IsLead = len(cur) == 0
	if m.JoinedAt.IsZero() {
		m.JoinedAt = time.Now().UTC()
	}
	m.JoinedAt = m.JoinedAt.Truncate(time.Second)
	if m.Sort == 0 {
		m.Sort = len(cur)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO channel_members(`+memberCols+`) VALUES(?,?,?,?,?,?)`,
		m.ThreadID, m.UserID, m.BotID, b2i(m.IsLead), m.Sort, m.JoinedAt.Unix()); err != nil {
		return contracts.ChannelMember{}, fmt.Errorf("store: add channel member: %w", err)
	}
	return m, nil
}

// RemoveChannelMember removes a bot; a removed lead hands over to the next member.
func (s *Store) RemoveChannelMember(ctx context.Context, userID, threadID, botID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return err
	}
	botMsgMu.Lock()
	defer botMsgMu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var lead int
	err = tx.QueryRowContext(ctx, `SELECT is_lead FROM channel_members WHERE user_id = ? AND thread_id = ? AND bot_id = ?`,
		userID, threadID, botID).Scan(&lead)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_members WHERE user_id = ? AND thread_id = ? AND bot_id = ?`,
		userID, threadID, botID); err != nil {
		return err
	}
	if lead != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE channel_members SET is_lead = 1 WHERE rowid = (
			SELECT rowid FROM channel_members WHERE user_id = ? AND thread_id = ? ORDER BY sort ASC, joined_at ASC, rowid ASC LIMIT 1)`,
			userID, threadID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetChannelLead makes botID the only lead.
func (s *Store) SetChannelLead(ctx context.Context, userID, threadID, botID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return err
	}
	botMsgMu.Lock()
	defer botMsgMu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM channel_members WHERE user_id = ? AND thread_id = ? AND bot_id = ?`,
		userID, threadID, botID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE channel_members SET is_lead = CASE WHEN bot_id = ? THEN 1 ELSE 0 END
		WHERE user_id = ? AND thread_id = ?`, botID, userID, threadID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListChannelsForBot returns the channel thread ids the bot is in.
func (s *Store) ListChannelsForBot(ctx context.Context, userID, botID string) ([]string, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT thread_id FROM channel_members WHERE user_id = ? AND bot_id = ? ORDER BY joined_at ASC, rowid ASC`, userID, botID)
	if err != nil {
		return nil, fmt.Errorf("store: list channels for bot: %w", err)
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

// SetThreadTitle renames a thread.
func (s *Store) SetThreadTitle(ctx context.Context, userID, threadID, title string) error {
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	res, err := v.db.ExecContext(ctx, `UPDATE threads SET title = ? WHERE id = ?`, title, threadID)
	if err != nil {
		return fmt.Errorf("store: set thread title: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetThreadBot sets the thread's bot (a channel's lead).
func (s *Store) SetThreadBot(ctx context.Context, userID, threadID, botID string) error {
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	res, err := v.db.ExecContext(ctx, `UPDATE threads SET bot_id = ? WHERE id = ?`, botID, threadID)
	if err != nil {
		return fmt.Errorf("store: set thread bot: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// dropChannelMembers forgets a deleted thread's roster (best effort).
func (s *Store) dropChannelMembers(ctx context.Context, userID, threadID string) {
	db, err := s.bmdb(ctx)
	if err != nil {
		return
	}
	_, _ = db.ExecContext(ctx, `DELETE FROM channel_members WHERE user_id = ? AND thread_id = ?`, userID, threadID)
}

// ---- links ----

const linkCols = `id, user_id, request_key, from_bot_id, to_bot_id, from_task_id, to_task_id, from_thread_id, to_thread_id,
	kind, parent_link_id, hop, expect_reply, status, reason, text, created_at`

func scanLink(r rowScanner) (contracts.BotLink, error) {
	var (
		l       contracts.BotLink
		expect  int
		created int64
	)
	err := r.Scan(&l.ID, &l.UserID, &l.RequestKey, &l.FromBotID, &l.ToBotID, &l.FromTaskID, &l.ToTaskID,
		&l.FromThreadID, &l.ToThreadID, &l.Kind, &l.ParentLinkID, &l.Hop, &expect, &l.Status, &l.Reason, &l.Text, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.BotLink{}, ErrNotFound
	}
	if err != nil {
		return contracts.BotLink{}, err
	}
	l.ExpectReply = expect != 0
	l.CreatedAt = time.Unix(created, 0).UTC()
	return l, nil
}

func normalizeLink(l *contracts.BotLink) error {
	if err := validateUserID(l.UserID); err != nil {
		return err
	}
	if l.FromBotID == "" || l.ToBotID == "" {
		return fmt.Errorf("store: bot link needs both bots")
	}
	if l.ID == "" {
		l.ID = newID()
	}
	if l.Kind == "" {
		l.Kind = contracts.BotLinkMessage
	}
	if l.Status == "" {
		l.Status = contracts.BotLinkSent
	}
	if l.CreatedAt.IsZero() {
		l.CreatedAt = time.Now().UTC()
	}
	l.CreatedAt = l.CreatedAt.Truncate(time.Second)
	l.Text = contracts.ClipLinkText(l.Text)
	return nil
}

// CreateBotLink inserts a link; a request key already in use returns the existing row (dup).
func (s *Store) CreateBotLink(ctx context.Context, l contracts.BotLink) (contracts.BotLink, bool, error) {
	if err := normalizeLink(&l); err != nil {
		return contracts.BotLink{}, false, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return contracts.BotLink{}, false, err
	}
	botMsgMu.Lock()
	defer botMsgMu.Unlock()
	if l.RequestKey != "" {
		if cur, err := scanLink(db.QueryRowContext(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = ? AND request_key = ?`,
			l.UserID, l.RequestKey)); err == nil {
			return cur, true, nil
		} else if !errors.Is(err, ErrNotFound) {
			return contracts.BotLink{}, false, err
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_links(`+linkCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, l.UserID, l.RequestKey, l.FromBotID, l.ToBotID, l.FromTaskID, l.ToTaskID, l.FromThreadID, l.ToThreadID,
		l.Kind, l.ParentLinkID, l.Hop, b2i(l.ExpectReply), l.Status, l.Reason, l.Text, l.CreatedAt.Unix()); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return contracts.BotLink{}, false, fmt.Errorf("store: create bot link: %w", contracts.ErrConflict)
		}
		return contracts.BotLink{}, false, fmt.Errorf("store: create bot link: %w", err)
	}
	return l, false, nil
}

// FindBotLinkByKey returns the user's link with the request key.
func (s *Store) FindBotLinkByKey(ctx context.Context, userID, requestKey string) (contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BotLink{}, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return contracts.BotLink{}, err
	}
	if requestKey == "" {
		return contracts.BotLink{}, ErrNotFound
	}
	return scanLink(db.QueryRowContext(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = ? AND request_key = ?`, userID, requestKey))
}

// GetBotLink returns one of the user's links.
func (s *Store) GetBotLink(ctx context.Context, userID, linkID string) (contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BotLink{}, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return contracts.BotLink{}, err
	}
	return scanLink(db.QueryRowContext(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = ? AND id = ?`, userID, linkID))
}

// UpdateBotLink applies the non-nil fields of p.
func (s *Store) UpdateBotLink(ctx context.Context, userID, linkID string, p contracts.BotLinkPatch) (contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BotLink{}, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return contracts.BotLink{}, err
	}
	var sets []string
	var args []any
	if p.Status != nil {
		sets, args = append(sets, "status = ?"), append(args, *p.Status)
	}
	if p.ToTaskID != nil {
		sets, args = append(sets, "to_task_id = ?"), append(args, *p.ToTaskID)
	}
	if p.ToThreadID != nil {
		sets, args = append(sets, "to_thread_id = ?"), append(args, *p.ToThreadID)
	}
	if p.Reason != nil {
		sets, args = append(sets, "reason = ?"), append(args, *p.Reason)
	}
	if len(sets) > 0 {
		args = append(args, userID, linkID)
		res, err := db.ExecContext(ctx, `UPDATE bot_links SET `+strings.Join(sets, ", ")+` WHERE user_id = ? AND id = ?`, args...)
		if err != nil {
			return contracts.BotLink{}, fmt.Errorf("store: update bot link: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return contracts.BotLink{}, ErrNotFound
		}
	}
	return s.GetBotLink(ctx, userID, linkID)
}

// CountBotLinksPair counts the non-blocked links between a and b since the time.
func (s *Store) CountBotLinksPair(ctx context.Context, userID, a, b string, since time.Time) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_links WHERE user_id = ? AND status <> 'blocked' AND created_at >= ?
		AND ((from_bot_id = ? AND to_bot_id = ?) OR (from_bot_id = ? AND to_bot_id = ?))`,
		userID, since.Unix(), a, b, b, a).Scan(&n)
	return n, err
}

// CountBotLinksUser counts the user's non-blocked links since the time.
func (s *Store) CountBotLinksUser(ctx context.Context, userID string, since time.Time) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	db, err := s.bmdb(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_links WHERE user_id = ? AND status <> 'blocked' AND created_at >= ?`,
		userID, since.Unix()).Scan(&n)
	return n, err
}

func (s *Store) queryLinks(ctx context.Context, q string, args ...any) ([]contracts.BotLink, error) {
	db, err := s.bmdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list bot links: %w", err)
	}
	defer rows.Close()
	out := []contracts.BotLink{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ListBotLinksForTask returns the links that start or end at the task, oldest first.
func (s *Store) ListBotLinksForTask(ctx context.Context, userID, taskID string) ([]contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if taskID == "" {
		return []contracts.BotLink{}, nil
	}
	return s.queryLinks(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = ? AND (from_task_id = ? OR to_task_id = ?)
		ORDER BY created_at ASC, rowid ASC`, userID, taskID, taskID)
}

// ListBotLinksBetween returns the newest limit links between a and b (either direction), oldest first.
func (s *Store) ListBotLinksBetween(ctx context.Context, userID, a, b string, limit int) ([]contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 500
	}
	ls, err := s.queryLinks(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = ?
		AND ((from_bot_id = ? AND to_bot_id = ?) OR (from_bot_id = ? AND to_bot_id = ?))
		ORDER BY created_at DESC, rowid DESC LIMIT ?`, userID, a, b, b, a, limit)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(ls)-1; i < j; i, j = i+1, j-1 {
		ls[i], ls[j] = ls[j], ls[i]
	}
	return ls, nil
}

// ListExchange returns the root link and everything below it, oldest first.
func (s *Store) ListExchange(ctx context.Context, userID, rootLinkID string) ([]contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	root, err := s.GetBotLink(ctx, userID, rootLinkID)
	if err != nil {
		return nil, err
	}
	// Walk down the parent chain (bounded: hop limit keeps exchanges short).
	out := []contracts.BotLink{root}
	frontier := []string{root.ID}
	for depth := 0; depth < 32 && len(frontier) > 0; depth++ {
		var next []string
		for _, id := range frontier {
			kids, err := s.queryLinks(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = ? AND parent_link_id = ?
				ORDER BY created_at ASC, rowid ASC`, userID, id)
			if err != nil {
				return nil, err
			}
			for _, k := range kids {
				out = append(out, k)
				next = append(next, k.ID)
			}
		}
		frontier = next
	}
	sortLinks(out)
	return out, nil
}

// sortLinks orders by creation time (stable, so equal seconds keep walk order).
func sortLinks(ls []contracts.BotLink) {
	for i := 1; i < len(ls); i++ {
		for j := i; j > 0 && ls[j].CreatedAt.Before(ls[j-1].CreatedAt); j-- {
			ls[j], ls[j-1] = ls[j-1], ls[j]
		}
	}
}
