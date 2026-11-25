package pg

// botrules.go implements contracts.BotRuleStore for Postgres (Phase 4).
// Tables: migrations/030_bot_rules.sql. Twin of store/botrules.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.BotRuleStore = (*Store)(nil)

func invalidRules(format string, a ...any) error {
	return fmt.Errorf("%w: %s", contracts.ErrBotRulesInvalid, fmt.Sprintf(format, a...))
}

// ownBot checks the bot is the user's (ErrNotFound otherwise).
func (s *Store) ownBot(ctx context.Context, userID, botID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if botID == "" {
		return contracts.ErrNotFound
	}
	_, err := s.GetBot(ctx, userID, botID)
	return err
}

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

func listJSON(l []string) string {
	if len(l) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func listFromJSON(b []byte) []string {
	out := []string{}
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = []string{}
	}
	return out
}

// GetBotRules returns the bot's rules (zero value filled when none saved).
func (s *Store) GetBotRules(ctx context.Context, userID, botID string) (contracts.BotRules, error) {
	if err := s.ownBot(ctx, userID, botID); err != nil {
		return contracts.BotRules{}, err
	}
	r := contracts.BotRules{UserID: userID, BotID: botID, Allow: []string{}, Block: []string{}, Reviewer: contracts.ReviewerOff}
	var allow, block []byte
	var upd time.Time
	err := s.pool.QueryRow(ctx, `SELECT rules, allow, block, reviewer, updated_at FROM bot_rules WHERE user_id = $1 AND bot_id = $2`,
		userID, botID).Scan(&r.Rules, &allow, &block, &r.Reviewer, &upd)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return contracts.BotRules{}, mapErr("get bot rules", err)
	}
	r.Allow, r.Block = listFromJSON(allow), listFromJSON(block)
	r.UpdatedAt = upd.UTC()
	return r, nil
}

// SaveBotRules replaces the bot's rules.
func (s *Store) SaveBotRules(ctx context.Context, r contracts.BotRules) (contracts.BotRules, error) {
	if err := s.ownBot(ctx, r.UserID, r.BotID); err != nil {
		return contracts.BotRules{}, err
	}
	r, err := normBotRules(r)
	if err != nil {
		return contracts.BotRules{}, err
	}
	var upd time.Time
	err = s.pool.QueryRow(ctx, `INSERT INTO bot_rules(user_id, bot_id, rules, allow, block, reviewer, updated_at)
		VALUES($1,$2,$3,$4::jsonb,$5::jsonb,$6,now()) ON CONFLICT (user_id, bot_id) DO UPDATE SET rules = excluded.rules,
		allow = excluded.allow, block = excluded.block, reviewer = excluded.reviewer, updated_at = excluded.updated_at
		RETURNING updated_at`,
		r.UserID, r.BotID, r.Rules, listJSON(r.Allow), listJSON(r.Block), r.Reviewer).Scan(&upd)
	if err != nil {
		return contracts.BotRules{}, mapErr("save bot rules", err)
	}
	r.UpdatedAt = upd.UTC()
	return r, nil
}

// ListBotConnectors returns the bot's explicit connector rows.
func (s *Store) ListBotConnectors(ctx context.Context, userID, botID string) ([]contracts.BotConnector, error) {
	if err := s.ownBot(ctx, userID, botID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT connector_id, access, updated_at FROM bot_connectors
		WHERE user_id = $1 AND bot_id = $2 ORDER BY connector_id`, userID, botID)
	if err != nil {
		return nil, mapErr("list bot connectors", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.BotConnector, error) {
		c := contracts.BotConnector{UserID: userID, BotID: botID}
		var upd time.Time
		err := r.Scan(&c.ConnectorID, &c.Access, &upd)
		c.UpdatedAt = upd.UTC()
		return c, err
	})
	if err != nil {
		return nil, mapErr("list bot connectors", err)
	}
	if out == nil {
		out = []contracts.BotConnector{}
	}
	return out, nil
}

// SetBotConnector upserts one row; ConnWrite deletes it.
func (s *Store) SetBotConnector(ctx context.Context, c contracts.BotConnector) error {
	if err := s.ownBot(ctx, c.UserID, c.BotID); err != nil {
		return err
	}
	if !contracts.ValidConnAccess(c.Access) {
		return invalidRules("unknown connector access %q", c.Access)
	}
	if c.ConnectorID == "" {
		return invalidRules("connector id is empty")
	}
	var err error
	if c.Access == contracts.ConnWrite {
		_, err = s.pool.Exec(ctx, `DELETE FROM bot_connectors WHERE user_id = $1 AND bot_id = $2 AND connector_id = $3`,
			c.UserID, c.BotID, c.ConnectorID)
	} else {
		_, err = s.pool.Exec(ctx, `INSERT INTO bot_connectors(user_id, bot_id, connector_id, access, updated_at)
			VALUES($1,$2,$3,$4,now()) ON CONFLICT (user_id, bot_id, connector_id) DO UPDATE SET access = excluded.access,
			updated_at = excluded.updated_at`, c.UserID, c.BotID, c.ConnectorID, c.Access)
	}
	return mapErr("set bot connector", err)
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
	if err := s.ownBot(ctx, e.UserID, e.BotID); err != nil {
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
	_, err := s.pool.Exec(ctx, `INSERT INTO review_log(id, user_id, bot_id, task_id, thread_id, node_id, tool,
		summary, args_digest, verdict, source, reason, model, bypass, where_, created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		id, e.UserID, e.BotID, e.TaskID, e.ThreadID, e.NodeID, e.Tool, truncRunes(e.Summary, 300), e.ArgsDigest,
		e.Verdict, e.Source, truncRunes(e.Reason, 500), e.Model, e.Bypass, e.Where, at.UTC())
	if err != nil {
		return "", mapErr("add review", err)
	}
	return id, nil
}

// ListReviews returns the bot's newest entries first.
func (s *Store) ListReviews(ctx context.Context, userID, botID string, before time.Time, limit int) ([]contracts.ReviewEntry, error) {
	if err := s.ownBot(ctx, userID, botID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	var p pargs
	q := `SELECT id, task_id, thread_id, node_id, tool, summary, args_digest, verdict, source, reason, model, bypass, where_, created_at
		FROM review_log WHERE user_id = ` + p.add(userID) + ` AND bot_id = ` + p.add(botID)
	if !before.IsZero() {
		q += ` AND created_at < ` + p.add(before.UTC())
	}
	rows, err := s.pool.Query(ctx, q+` ORDER BY created_at DESC, ord DESC LIMIT `+p.add(limit), p.a...)
	if err != nil {
		return nil, mapErr("list reviews", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.ReviewEntry, error) {
		e := contracts.ReviewEntry{UserID: userID, BotID: botID}
		var at time.Time
		err := r.Scan(&e.ID, &e.TaskID, &e.ThreadID, &e.NodeID, &e.Tool, &e.Summary, &e.ArgsDigest,
			&e.Verdict, &e.Source, &e.Reason, &e.Model, &e.Bypass, &e.Where, &at)
		e.CreatedAt = at.UTC()
		return e, err
	})
	if err != nil {
		return nil, mapErr("list reviews", err)
	}
	if out == nil {
		out = []contracts.ReviewEntry{}
	}
	return out, nil
}

// PruneReviews deletes entries older than cutoff.
func (s *Store) PruneReviews(ctx context.Context, cutoff time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM review_log WHERE created_at < $1`, cutoff.UTC())
	if err != nil {
		return 0, mapErr("prune reviews", err)
	}
	return int(tag.RowsAffected()), nil
}
