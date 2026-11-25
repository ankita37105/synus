package store

// botrules.go implements contracts.BotRuleStore for SQLite (Phase 4): per-bot
// rules + reviewer mode, per-bot connector access and the review log. Tables
// live in control.db next to bots and are created lazily (pattern: bots.go),
// never in schema_control.sql. The Postgres twin is pg/botrules.go +
// pg/migrations/030_bot_rules.sql.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.BotRuleStore = (*Store)(nil)

const schemaBotRules = `
CREATE TABLE IF NOT EXISTS bot_rules(
  user_id    TEXT NOT NULL,
  bot_id     TEXT NOT NULL,
  rules      TEXT NOT NULL DEFAULT '',
  allow      TEXT NOT NULL DEFAULT '[]',
  block      TEXT NOT NULL DEFAULT '[]',
  reviewer   TEXT NOT NULL DEFAULT 'off',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, bot_id)
);
CREATE TABLE IF NOT EXISTS bot_connectors(
  user_id      TEXT NOT NULL,
  bot_id       TEXT NOT NULL,
  connector_id TEXT NOT NULL,
  access       TEXT NOT NULL DEFAULT 'write',
  updated_at   INTEGER NOT NULL,
  PRIMARY KEY (user_id, bot_id, connector_id)
);
CREATE TABLE IF NOT EXISTS review_log(
  rid         INTEGER PRIMARY KEY AUTOINCREMENT,
  id          TEXT NOT NULL UNIQUE,
  user_id     TEXT NOT NULL,
  bot_id      TEXT NOT NULL,
  task_id     TEXT NOT NULL DEFAULT '',
  thread_id   TEXT NOT NULL DEFAULT '',
  node_id     TEXT NOT NULL DEFAULT '',
  tool        TEXT NOT NULL DEFAULT '',
  summary     TEXT NOT NULL DEFAULT '',
  args_digest TEXT NOT NULL DEFAULT '',
  verdict     TEXT NOT NULL,
  source      TEXT NOT NULL DEFAULT '',
  reason      TEXT NOT NULL DEFAULT '',
  model       TEXT NOT NULL DEFAULT '',
  bypass      INTEGER NOT NULL DEFAULT 0,
  where_      TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_review_log_bot ON review_log(user_id, bot_id, created_at DESC, rid DESC);
CREATE INDEX IF NOT EXISTS idx_review_log_created ON review_log(created_at);
`

var (
	botRulesSchemaDone sync.Map // *Store -> struct{}
	botRulesSchemaMu   sync.Mutex
)

// botRulesDB returns control.db with the bot rule tables guaranteed to exist.
func (s *Store) botRulesDB(ctx context.Context) (*sql.DB, error) {
	if _, ok := botRulesSchemaDone.Load(s); ok {
		return s.control, nil
	}
	botRulesSchemaMu.Lock()
	defer botRulesSchemaMu.Unlock()
	if _, ok := botRulesSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaBotRules); err != nil {
		return nil, fmt.Errorf("store: apply bot rules schema: %w", err)
	}
	botRulesSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// ownBot returns the control db after checking the bot is the user's.
func (s *Store) ownBot(ctx context.Context, userID, botID string) (*sql.DB, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if botID == "" {
		return nil, contracts.ErrNotFound
	}
	if _, err := s.GetBot(ctx, userID, botID); err != nil {
		return nil, err
	}
	return s.botRulesDB(ctx)
}

func invalidRules(format string, a ...any) error {
	return fmt.Errorf("%w: %s", contracts.ErrBotRulesInvalid, fmt.Sprintf(format, a...))
}

// normBotRules validates and normalises r for saving.
func normBotRules(r contracts.BotRules) (contracts.BotRules, error) {
	if !contracts.ValidReviewer(r.Reviewer) {
		return r, invalidRules("unknown reviewer mode %q", r.Reviewer)
	}
	if r.Reviewer == "" {
		r.Reviewer = contracts.ReviewerOff
	}
	if utf8.RuneCountInString(r.Rules) > contracts.MaxBotRulesRunes {
		return r, invalidRules("rules longer than %d characters", contracts.MaxBotRulesRunes)
	}
	r.Allow, r.Block = contracts.NormList(r.Allow), contracts.NormList(r.Block)
	for name, l := range map[string][]string{"allow": r.Allow, "block": r.Block} {
		if len(l) > contracts.MaxBotListEntries {
			return r, invalidRules("%s list has more than %d entries", name, contracts.MaxBotListEntries)
		}
		for _, e := range l {
			if utf8.RuneCountInString(e) > contracts.MaxBotListRunes {
				return r, invalidRules("a %s entry is longer than %d characters", name, contracts.MaxBotListRunes)
			}
		}
	}
	return r, nil
}

func decodeList(s string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(s), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func encodeList(l []string) string {
	if len(l) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// GetBotRules returns the bot's rules (zero value filled when none saved).
func (s *Store) GetBotRules(ctx context.Context, userID, botID string) (contracts.BotRules, error) {
	db, err := s.ownBot(ctx, userID, botID)
	if err != nil {
		return contracts.BotRules{}, err
	}
	r := contracts.BotRules{UserID: userID, BotID: botID, Allow: []string{}, Block: []string{}, Reviewer: contracts.ReviewerOff}
	var allow, block string
	var upd int64
	err = db.QueryRowContext(ctx, `SELECT rules, allow, block, reviewer, updated_at FROM bot_rules WHERE user_id = ? AND bot_id = ?`,
		userID, botID).Scan(&r.Rules, &allow, &block, &r.Reviewer, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return contracts.BotRules{}, fmt.Errorf("store: get bot rules: %w", err)
	}
	r.Allow, r.Block = decodeList(allow), decodeList(block)
	r.UpdatedAt = time.UnixMicro(upd).UTC()
	return r, nil
}

// SaveBotRules replaces the bot's rules.
func (s *Store) SaveBotRules(ctx context.Context, r contracts.BotRules) (contracts.BotRules, error) {
	db, err := s.ownBot(ctx, r.UserID, r.BotID)
	if err != nil {
		return contracts.BotRules{}, err
	}
	r, err = normBotRules(r)
	if err != nil {
		return contracts.BotRules{}, err
	}
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_rules(user_id, bot_id, rules, allow, block, reviewer, updated_at)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(user_id, bot_id) DO UPDATE SET rules = excluded.rules,
		allow = excluded.allow, block = excluded.block, reviewer = excluded.reviewer, updated_at = excluded.updated_at`,
		r.UserID, r.BotID, r.Rules, encodeList(r.Allow), encodeList(r.Block), r.Reviewer, now.UnixMicro()); err != nil {
		return contracts.BotRules{}, fmt.Errorf("store: save bot rules: %w", err)
	}
	r.UpdatedAt = now
	return r, nil
}

// ListBotConnectors returns the bot's explicit connector rows.
func (s *Store) ListBotConnectors(ctx context.Context, userID, botID string) ([]contracts.BotConnector, error) {
	db, err := s.ownBot(ctx, userID, botID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT connector_id, access, updated_at FROM bot_connectors
		WHERE user_id = ? AND bot_id = ? ORDER BY connector_id`, userID, botID)
	if err != nil {
		return nil, fmt.Errorf("store: list bot connectors: %w", err)
	}
	defer rows.Close()
	out := []contracts.BotConnector{}
	for rows.Next() {
		c := contracts.BotConnector{UserID: userID, BotID: botID}
		var upd int64
		if err := rows.Scan(&c.ConnectorID, &c.Access, &upd); err != nil {
			return nil, err
		}
		c.UpdatedAt = time.UnixMicro(upd).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetBotConnector upserts one row; ConnWrite deletes it.
func (s *Store) SetBotConnector(ctx context.Context, c contracts.BotConnector) error {
	db, err := s.ownBot(ctx, c.UserID, c.BotID)
	if err != nil {
		return err
	}
	if !contracts.ValidConnAccess(c.Access) {
		return invalidRules("unknown connector access %q", c.Access)
	}
	if c.ConnectorID == "" {
		return invalidRules("connector id is empty")
	}
	if c.Access == contracts.ConnWrite {
		_, err = db.ExecContext(ctx, `DELETE FROM bot_connectors WHERE user_id = ? AND bot_id = ? AND connector_id = ?`,
			c.UserID, c.BotID, c.ConnectorID)
	} else {
		_, err = db.ExecContext(ctx, `INSERT INTO bot_connectors(user_id, bot_id, connector_id, access, updated_at)
			VALUES(?,?,?,?,?) ON CONFLICT(user_id, bot_id, connector_id) DO UPDATE SET access = excluded.access,
			updated_at = excluded.updated_at`, c.UserID, c.BotID, c.ConnectorID, c.Access, time.Now().UnixMicro())
	}
	if err != nil {
		return fmt.Errorf("store: set bot connector: %w", err)
	}
	return nil
}

func truncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func validVerdict(v string) bool {
	switch v {
	case contracts.VerdictApprove, contracts.VerdictDeny, contracts.VerdictEscalate:
		return true
	}
	return false
}

// AddReview appends to the review log.
func (s *Store) AddReview(ctx context.Context, e contracts.ReviewEntry) (string, error) {
	db, err := s.ownBot(ctx, e.UserID, e.BotID)
	if err != nil {
		return "", err
	}
	if !validVerdict(e.Verdict) {
		return "", invalidRules("unknown verdict %q", e.Verdict)
	}
	id := newID()
	at := e.CreatedAt
	if at.IsZero() {
		at = time.Now()
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO review_log(id, user_id, bot_id, task_id, thread_id, node_id, tool,
		summary, args_digest, verdict, source, reason, model, bypass, where_, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, e.UserID, e.BotID, e.TaskID, e.ThreadID, e.NodeID, e.Tool, truncRunes(e.Summary, 300), e.ArgsDigest,
		e.Verdict, e.Source, truncRunes(e.Reason, 500), e.Model, e.Bypass, e.Where, at.UnixMicro()); err != nil {
		return "", fmt.Errorf("store: add review: %w", err)
	}
	return id, nil
}

// ListReviews returns the bot's newest entries first.
func (s *Store) ListReviews(ctx context.Context, userID, botID string, before time.Time, limit int) ([]contracts.ReviewEntry, error) {
	db, err := s.ownBot(ctx, userID, botID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	q := `SELECT id, task_id, thread_id, node_id, tool, summary, args_digest, verdict, source, reason, model, bypass, where_, created_at
		FROM review_log WHERE user_id = ? AND bot_id = ?`
	args := []any{userID, botID}
	if !before.IsZero() {
		q += ` AND created_at < ?`
		args = append(args, before.UnixMicro())
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY created_at DESC, rid DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: list reviews: %w", err)
	}
	defer rows.Close()
	out := []contracts.ReviewEntry{}
	for rows.Next() {
		e := contracts.ReviewEntry{UserID: userID, BotID: botID}
		var at int64
		if err := rows.Scan(&e.ID, &e.TaskID, &e.ThreadID, &e.NodeID, &e.Tool, &e.Summary, &e.ArgsDigest,
			&e.Verdict, &e.Source, &e.Reason, &e.Model, &e.Bypass, &e.Where, &at); err != nil {
			return nil, err
		}
		e.CreatedAt = time.UnixMicro(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// PruneReviews deletes entries older than cutoff.
func (s *Store) PruneReviews(ctx context.Context, cutoff time.Time) (int, error) {
	db, err := s.botRulesDB(ctx)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM review_log WHERE created_at < ?`, cutoff.UnixMicro())
	if err != nil {
		return 0, fmt.Errorf("store: prune reviews: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
