package store

// template_shares.go: the "Team" allow-list for saved templates
// (contracts.TemplateShareStore). Shares are keyed by normalized email, so
// sharing never reveals whether an account exists; a recipient is whoever
// holds an account with exactly that email when they read.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.TemplateShareStore = (*Store)(nil)

func ownsTemplate(ctx context.Context, db *sql.DB, ownerID, templateID string) error {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM templates WHERE id = ? AND user_id = ?`, templateID, ownerID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// AddTemplateShare shares the owner's template with an email (idempotent). The
// email need not belong to an account yet.
func (s *Store) AddTemplateShare(ctx context.Context, ownerID, templateID, email string) error {
	if err := validateUserID(ownerID); err != nil {
		return err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return err
	}
	if err := ownsTemplate(ctx, db, ownerID, templateID); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO template_shares(template_id, email, created_at) VALUES(?,?,?)`,
		templateID, email, time.Now().UTC().Unix()); err != nil {
		return fmt.Errorf("store: add template share: %w", err)
	}
	return nil
}

// SetTemplateShares replaces the allow-list with exactly emails, atomically.
// Entries that stay keep their created_at.
func (s *Store) SetTemplateShares(ctx context.Context, ownerID, templateID string, emails []string) error {
	if err := validateUserID(ownerID); err != nil {
		return err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return err
	}
	if err := ownsTemplate(ctx, db, ownerID, templateID); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: set template shares: %w", err)
	}
	defer tx.Rollback()
	// Drop entries not in the new list, then add the missing ones.
	keep := map[string]bool{}
	for _, e := range emails {
		keep[e] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT email FROM template_shares WHERE template_id = ?`, templateID)
	if err != nil {
		return fmt.Errorf("store: set template shares: %w", err)
	}
	var drop []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return err
		}
		if !keep[e] {
			drop = append(drop, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range drop {
		if _, err := tx.ExecContext(ctx, `DELETE FROM template_shares WHERE template_id = ? AND email = ?`, templateID, e); err != nil {
			return fmt.Errorf("store: set template shares: %w", err)
		}
	}
	now := time.Now().UTC().Unix()
	for _, e := range emails {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO template_shares(template_id, email, created_at) VALUES(?,?,?)`, templateID, e, now); err != nil {
			return fmt.Errorf("store: set template shares: %w", err)
		}
	}
	return tx.Commit()
}

// RemoveTemplateShare revokes one email's access.
func (s *Store) RemoveTemplateShare(ctx context.Context, ownerID, templateID, email string) error {
	if err := validateUserID(ownerID); err != nil {
		return err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return err
	}
	if err := ownsTemplate(ctx, db, ownerID, templateID); err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM template_shares WHERE template_id = ? AND email = ?`, templateID, email)
	if err != nil {
		return fmt.Errorf("store: remove template share: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListTemplateShares lists the emails the owner's template is shared with.
func (s *Store) ListTemplateShares(ctx context.Context, ownerID, templateID string) ([]contracts.TemplateShare, error) {
	if err := validateUserID(ownerID); err != nil {
		return nil, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return nil, err
	}
	if err := ownsTemplate(ctx, db, ownerID, templateID); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT template_id, email, created_at FROM template_shares WHERE template_id = ? ORDER BY created_at, rowid`, templateID)
	if err != nil {
		return nil, fmt.Errorf("store: list template shares: %w", err)
	}
	defer rows.Close()
	out := []contracts.TemplateShare{}
	for rows.Next() {
		var (
			sh contracts.TemplateShare
			cr int64
		)
		if err := rows.Scan(&sh.TemplateID, &sh.Email, &cr); err != nil {
			return nil, err
		}
		sh.CreatedAt = time.Unix(cr, 0).UTC()
		out = append(out, sh)
	}
	return out, rows.Err()
}

// sharedExists is true when template t is shared (by email) with a VERIFIED
// email of the account bound as the last "?". EXISTS (not a join) so a
// recipient never gets one row per matching share/email.
const sharedExists = `EXISTS (SELECT 1 FROM template_shares x JOIN account_email ae ON lower(ae.email) = x.email AND ae.verified_at > 0
		WHERE x.template_id = t.id AND ae.user_id = ?)`

const sharedTplCols = `t.id, t.user_id, t.bot_id, t.name, t.manifest, t.link_id, t.link_created_at, t.created_at, t.updated_at`

// ListTemplatesSharedWith returns the templates others shared with userID
// (matched on the account's VERIFIED security email, never users.email; a template is never "shared" back
// to its own owner). Each template appears once..
func (s *Store) ListTemplatesSharedWith(ctx context.Context, userID string) ([]contracts.SharedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.pvx(ctx); err != nil { // creates account_email lazily
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+sharedTplCols+` FROM templates t
		WHERE t.user_id <> ? AND `+sharedExists+`
		ORDER BY (SELECT MAX(x.created_at) FROM template_shares x WHERE x.template_id = t.id) DESC,
		         (SELECT MAX(x.rowid) FROM template_shares x WHERE x.template_id = t.id) DESC`, userID, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list shared templates: %w", err)
	}
	defer rows.Close()
	out := []contracts.SharedTemplate{}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, contracts.SharedTemplate{Template: t, OwnerID: t.UserID})
	}
	return out, rows.Err()
}

// SharedTemplateFor is the access check: ErrNotFound unless shared with userID.
func (s *Store) SharedTemplateFor(ctx context.Context, userID, templateID string) (contracts.SharedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SharedTemplate{}, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.SharedTemplate{}, err
	}
	if _, err := s.pvx(ctx); err != nil { // creates account_email lazily
		return contracts.SharedTemplate{}, err
	}
	t, err := scanTemplate(db.QueryRowContext(ctx, `SELECT `+sharedTplCols+` FROM templates t
		WHERE t.id = ? AND t.user_id <> ? AND `+sharedExists, templateID, userID, userID))
	if err != nil {
		return contracts.SharedTemplate{}, err
	}
	return contracts.SharedTemplate{Template: t, OwnerID: t.UserID}, nil
}
