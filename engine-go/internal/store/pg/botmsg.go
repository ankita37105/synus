package pg

// botmsg.go implements contracts.BotMsgStore on Postgres (migration 029):
// channel rosters and bot-to-bot links.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.BotMsgStore = (*Store)(nil)

const memberCols = `thread_id, user_id, bot_id, is_lead, sort, joined_at`

func scanMember(r pgx.Row) (contracts.ChannelMember, error) {
	var (
		m      contracts.ChannelMember
		joined time.Time
	)
	if err := r.Scan(&m.ThreadID, &m.UserID, &m.BotID, &m.IsLead, &m.Sort, &joined); err != nil {
		return contracts.ChannelMember{}, mapErr("scan channel member", err)
	}
	m.JoinedAt = joined.UTC()
	return m, nil
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listMembers(ctx context.Context, q queryer, userID, threadID string) ([]contracts.ChannelMember, error) {
	rows, err := q.Query(ctx, `SELECT `+memberCols+` FROM channel_members WHERE user_id = $1 AND thread_id = $2
		ORDER BY is_lead DESC, sort ASC, joined_at ASC, ord ASC`, userID, threadID)
	if err != nil {
		return nil, mapErr("list channel members", err)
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
	return out, mapErr("list channel members", rows.Err())
}

func lockChannel(ctx context.Context, tx pgx.Tx, threadID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "synus-channel:"+threadID)
	return err
}

// ListChannelMembers returns the channel's bots, lead first.
func (s *Store) ListChannelMembers(ctx context.Context, userID, threadID string) ([]contracts.ChannelMember, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	return listMembers(ctx, s.pool, userID, threadID)
}

// AddChannelMember adds a bot; the first member becomes lead; ErrChannelFull at 6.
func (s *Store) AddChannelMember(ctx context.Context, m contracts.ChannelMember) (contracts.ChannelMember, error) {
	if err := validateUserID(m.UserID); err != nil {
		return contracts.ChannelMember{}, err
	}
	if m.ThreadID == "" || m.BotID == "" {
		return contracts.ChannelMember{}, fmt.Errorf("store: channel member needs a thread and a bot")
	}
	var out contracts.ChannelMember
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockChannel(ctx, tx, m.ThreadID); err != nil {
			return err
		}
		cur, err := listMembers(ctx, tx, m.UserID, m.ThreadID)
		if err != nil {
			return err
		}
		for _, c := range cur {
			if c.BotID == m.BotID {
				out = c
				return nil // idempotent
			}
		}
		if len(cur) >= contracts.MaxChannelMembers {
			return contracts.ErrChannelFull
		}
		m.IsLead = len(cur) == 0
		if m.JoinedAt.IsZero() {
			m.JoinedAt = time.Now()
		}
		m.JoinedAt = m.JoinedAt.UTC().Truncate(time.Second)
		if m.Sort == 0 {
			m.Sort = len(cur)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO channel_members(`+memberCols+`) VALUES($1,$2,$3,$4,$5,$6)`,
			m.ThreadID, m.UserID, m.BotID, m.IsLead, m.Sort, m.JoinedAt); err != nil {
			return err
		}
		out = m
		return nil
	})
	if errors.Is(err, contracts.ErrChannelFull) {
		return contracts.ChannelMember{}, err
	}
	return out, mapErr("add channel member", err)
}

// RemoveChannelMember removes a bot; a removed lead hands over to the next member.
func (s *Store) RemoveChannelMember(ctx context.Context, userID, threadID, botID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockChannel(ctx, tx, threadID); err != nil {
			return err
		}
		var lead bool
		if err := tx.QueryRow(ctx, `DELETE FROM channel_members WHERE user_id = $1 AND thread_id = $2 AND bot_id = $3 RETURNING is_lead`,
			userID, threadID, botID).Scan(&lead); err != nil {
			return err
		}
		if lead {
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET is_lead = true WHERE (thread_id, bot_id) IN (
				SELECT thread_id, bot_id FROM channel_members WHERE user_id = $1 AND thread_id = $2
				ORDER BY sort ASC, joined_at ASC, ord ASC LIMIT 1)`, userID, threadID); err != nil {
				return err
			}
		}
		return nil
	})
	return mapErr("remove channel member", err)
}

// SetChannelLead makes botID the only lead.
func (s *Store) SetChannelLead(ctx context.Context, userID, threadID, botID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockChannel(ctx, tx, threadID); err != nil {
			return err
		}
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM channel_members WHERE user_id = $1 AND thread_id = $2 AND bot_id = $3`,
			userID, threadID, botID).Scan(&one); err != nil {
			return err
		}
		// Clear first: the partial unique index allows one lead per channel.
		if _, err := tx.Exec(ctx, `UPDATE channel_members SET is_lead = false WHERE user_id = $1 AND thread_id = $2 AND is_lead AND bot_id <> $3`,
			userID, threadID, botID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE channel_members SET is_lead = true WHERE user_id = $1 AND thread_id = $2 AND bot_id = $3`,
			userID, threadID, botID)
		return err
	})
	return mapErr("set channel lead", err)
}

// ListChannelsForBot returns the channel thread ids the bot is in.
func (s *Store) ListChannelsForBot(ctx context.Context, userID, botID string) ([]string, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT thread_id FROM channel_members WHERE user_id = $1 AND bot_id = $2 ORDER BY joined_at ASC, ord ASC`, userID, botID)
	if err != nil {
		return nil, mapErr("list channels for bot", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr("scan channel", err)
		}
		out = append(out, id)
	}
	return out, mapErr("list channels for bot", rows.Err())
}

// SetThreadTitle renames a thread.
func (s *Store) SetThreadTitle(ctx context.Context, userID, threadID, title string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE threads SET title = $3 WHERE user_id = $1 AND id = $2`, userID, threadID, title)
	if err != nil {
		return mapErr("set thread title", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// SetThreadBot sets the thread's bot (a channel's lead).
func (s *Store) SetThreadBot(ctx context.Context, userID, threadID, botID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE threads SET bot_id = $3 WHERE user_id = $1 AND id = $2`, userID, threadID, botID)
	if err != nil {
		return mapErr("set thread bot", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// ---- links ----

const linkCols = `id, user_id, request_key, from_bot_id, to_bot_id, from_task_id, to_task_id, from_thread_id, to_thread_id,
	kind, parent_link_id, hop, expect_reply, status, reason, text, created_at`

func scanLink(r pgx.Row) (contracts.BotLink, error) {
	var (
		l       contracts.BotLink
		created time.Time
	)
	if err := r.Scan(&l.ID, &l.UserID, &l.RequestKey, &l.FromBotID, &l.ToBotID, &l.FromTaskID, &l.ToTaskID,
		&l.FromThreadID, &l.ToThreadID, &l.Kind, &l.ParentLinkID, &l.Hop, &l.ExpectReply, &l.Status, &l.Reason, &l.Text, &created); err != nil {
		return contracts.BotLink{}, mapErr("scan bot link", err)
	}
	l.CreatedAt = created.UTC()
	return l, nil
}

// CreateBotLink inserts a link; a request key already in use returns the existing row (dup).
func (s *Store) CreateBotLink(ctx context.Context, l contracts.BotLink) (contracts.BotLink, bool, error) {
	if err := validateUserID(l.UserID); err != nil {
		return contracts.BotLink{}, false, err
	}
	if l.FromBotID == "" || l.ToBotID == "" {
		return contracts.BotLink{}, false, fmt.Errorf("store: bot link needs both bots")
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
		l.CreatedAt = time.Now()
	}
	l.CreatedAt = l.CreatedAt.UTC().Truncate(time.Second)
	l.Text = contracts.ClipLinkText(l.Text)
	tag, err := s.pool.Exec(ctx, `INSERT INTO bot_links(`+linkCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (user_id, request_key) WHERE request_key <> '' DO NOTHING`,
		l.ID, l.UserID, l.RequestKey, l.FromBotID, l.ToBotID, l.FromTaskID, l.ToTaskID, l.FromThreadID, l.ToThreadID,
		l.Kind, l.ParentLinkID, l.Hop, l.ExpectReply, l.Status, l.Reason, l.Text, l.CreatedAt)
	if err != nil {
		return contracts.BotLink{}, false, mapErr("create bot link", err)
	}
	if tag.RowsAffected() == 0 {
		cur, err := s.FindBotLinkByKey(ctx, l.UserID, l.RequestKey)
		return cur, true, err
	}
	return l, false, nil
}

// FindBotLinkByKey returns the user's link with the request key.
func (s *Store) FindBotLinkByKey(ctx context.Context, userID, requestKey string) (contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BotLink{}, err
	}
	if requestKey == "" {
		return contracts.BotLink{}, contracts.ErrNotFound
	}
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = $1 AND request_key = $2`, userID, requestKey))
}

// GetBotLink returns one of the user's links.
func (s *Store) GetBotLink(ctx context.Context, userID, linkID string) (contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BotLink{}, err
	}
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = $1 AND id = $2`, userID, linkID))
}

// UpdateBotLink applies the non-nil fields of p.
func (s *Store) UpdateBotLink(ctx context.Context, userID, linkID string, p contracts.BotLinkPatch) (contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.BotLink{}, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE bot_links SET
		status = COALESCE($3, status), to_task_id = COALESCE($4, to_task_id), reason = COALESCE($5, reason),
		to_thread_id = COALESCE($6, to_thread_id)
		WHERE user_id = $1 AND id = $2`, userID, linkID, p.Status, p.ToTaskID, p.Reason, p.ToThreadID)
	if err != nil {
		return contracts.BotLink{}, mapErr("update bot link", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.BotLink{}, contracts.ErrNotFound
	}
	return s.GetBotLink(ctx, userID, linkID)
}

// CountBotLinksPair counts the non-blocked links between a and b since the time.
func (s *Store) CountBotLinksPair(ctx context.Context, userID, a, b string, since time.Time) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	var n int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bot_links WHERE user_id = $1 AND status <> 'blocked' AND created_at >= $2
		AND ((from_bot_id = $3 AND to_bot_id = $4) OR (from_bot_id = $4 AND to_bot_id = $3))`,
		userID, since.UTC().Truncate(time.Second), a, b).Scan(&n)
	return n, mapErr("count bot links", err)
}

// CountBotLinksUser counts the user's non-blocked links since the time.
func (s *Store) CountBotLinksUser(ctx context.Context, userID string, since time.Time) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	var n int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bot_links WHERE user_id = $1 AND status <> 'blocked' AND created_at >= $2`,
		userID, since.UTC().Truncate(time.Second)).Scan(&n)
	return n, mapErr("count bot links", err)
}

func (s *Store) queryLinks(ctx context.Context, q string, args ...any) ([]contracts.BotLink, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list bot links", err)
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
	return out, mapErr("list bot links", rows.Err())
}

// ListBotLinksForTask returns the links that start or end at the task, oldest first.
func (s *Store) ListBotLinksForTask(ctx context.Context, userID, taskID string) ([]contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if taskID == "" {
		return []contracts.BotLink{}, nil
	}
	return s.queryLinks(ctx, `SELECT `+linkCols+` FROM bot_links WHERE user_id = $1 AND (from_task_id = $2 OR to_task_id = $2)
		ORDER BY created_at ASC, ord ASC`, userID, taskID)
}

// ListBotLinksBetween returns the newest limit links between a and b (either direction), oldest first.
func (s *Store) ListBotLinksBetween(ctx context.Context, userID, a, b string, limit int) ([]contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 500
	}
	return s.queryLinks(ctx, `SELECT `+linkCols+` FROM (SELECT `+linkCols+`, ord FROM bot_links WHERE user_id = $1
		AND ((from_bot_id = $2 AND to_bot_id = $3) OR (from_bot_id = $3 AND to_bot_id = $2))
		ORDER BY created_at DESC, ord DESC LIMIT $4) x ORDER BY created_at ASC, ord ASC`, userID, a, b, limit)
}

// ListExchange returns the root link and everything below it, oldest first.
func (s *Store) ListExchange(ctx context.Context, userID, rootLinkID string) ([]contracts.BotLink, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if _, err := s.GetBotLink(ctx, userID, rootLinkID); err != nil {
		return nil, err
	}
	return s.queryLinks(ctx, `WITH RECURSIVE tree AS (
			SELECT * FROM bot_links WHERE user_id = $1 AND id = $2
			UNION ALL
			SELECT b.* FROM bot_links b JOIN tree t ON b.user_id = t.user_id AND b.parent_link_id = t.id
		) SELECT `+linkCols+` FROM tree ORDER BY created_at ASC, ord ASC`, userID, rootLinkID)
}
