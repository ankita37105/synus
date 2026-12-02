package pg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/synus/hub/internal/contracts"
)

var _ contracts.TemplateShareStore = (*Store)(nil)

func (s *Store) ownsTemplate(ctx context.Context, ownerID, templateID string) error {
	var one int
	return mapErr("template owner", s.pool.QueryRow(ctx, `SELECT 1 FROM templates WHERE id = $1 AND user_id = $2`, templateID, ownerID).Scan(&one))
}

// AddTemplateShare shares the owner's template with an email (idempotent). The
// email need not belong to an account yet.
func (s *Store) AddTemplateShare(ctx context.Context, ownerID, templateID, email string) error {
	if err := validateUserID(ownerID); err != nil {
		return err
	}
	if err := s.ownsTemplate(ctx, ownerID, templateID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO template_shares(template_id, email) VALUES($1,$2) ON CONFLICT DO NOTHING`, templateID, email)
	return mapErr("add template share", err)
}

// SetTemplateShares replaces the allow-list with exactly emails, atomically.
// Entries that stay keep their created_at.
func (s *Store) SetTemplateShares(ctx context.Context, ownerID, templateID string, emails []string) error {
	if err := validateUserID(ownerID); err != nil {
		return err
	}
	if err := s.ownsTemplate(ctx, ownerID, templateID); err != nil {
		return err
	}
	if emails == nil {
		emails = []string{}
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM template_shares WHERE template_id = $1 AND NOT (email = ANY($2))`, templateID, emails); err != nil {
			return mapErr("set template shares", err)
		}
		for _, e := range emails {
			if _, err := tx.Exec(ctx, `INSERT INTO template_shares(template_id, email) VALUES($1,$2) ON CONFLICT DO NOTHING`, templateID, e); err != nil {
				return mapErr("set template shares", err)
			}
		}
		return nil
	})
}

// RemoveTemplateShare revokes one email's access.
func (s *Store) RemoveTemplateShare(ctx context.Context, ownerID, templateID, email string) error {
	if err := validateUserID(ownerID); err != nil {
		return err
	}
	if err := s.ownsTemplate(ctx, ownerID, templateID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM template_shares WHERE template_id = $1 AND email = $2`, templateID, email)
	if err != nil {
		return mapErr("remove template share", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// ListTemplateShares lists the emails the owner's template is shared with.
func (s *Store) ListTemplateShares(ctx context.Context, ownerID, templateID string) ([]contracts.TemplateShare, error) {
	if err := validateUserID(ownerID); err != nil {
		return nil, err
	}
	if err := s.ownsTemplate(ctx, ownerID, templateID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT template_id, email, created_at FROM template_shares WHERE template_id = $1 ORDER BY created_at, ord`, templateID)
	if err != nil {
		return nil, mapErr("list template shares", err)
	}
	defer rows.Close()
	out := []contracts.TemplateShare{}
	for rows.Next() {
		var (
			sh contracts.TemplateShare
			cr time.Time
		)
		if err := rows.Scan(&sh.TemplateID, &sh.Email, &cr); err != nil {
			return nil, mapErr("scan template share", err)
		}
		sh.CreatedAt = cr.UTC()
		out = append(out, sh)
	}
	return out, mapErr("list template shares", rows.Err())
}

// sharedExists is true when template t is shared (by email) with a VERIFIED
// email of account $1. EXISTS (not a join) so a recipient never gets one row
// per matching share/email.
const sharedExists = `EXISTS (SELECT 1 FROM template_shares x JOIN account_email ae ON lower(ae.email) = x.email AND ae.verified_at IS NOT NULL
		WHERE x.template_id = t.id AND ae.user_id = $1)`

const sharedTplCols = `t.id, t.user_id, t.bot_id, t.name, t.manifest, t.link_id, t.link_created_at, t.created_at, t.updated_at`

// ListTemplatesSharedWith returns the templates others shared with userID, once each.
func (s *Store) ListTemplatesSharedWith(ctx context.Context, userID string) ([]contracts.SharedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+sharedTplCols+` FROM templates t
		WHERE t.user_id <> $1 AND `+sharedExists+`
		ORDER BY (SELECT MAX(x.created_at) FROM template_shares x WHERE x.template_id = t.id) DESC,
		         (SELECT MAX(x.ord) FROM template_shares x WHERE x.template_id = t.id) DESC`, userID)
	if err != nil {
		return nil, mapErr("list shared templates", err)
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
	return out, mapErr("list shared templates", rows.Err())
}

// SharedTemplateFor is the access check: ErrNotFound unless shared with userID.
func (s *Store) SharedTemplateFor(ctx context.Context, userID, templateID string) (contracts.SharedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SharedTemplate{}, err
	}
	t, err := scanTemplate(s.pool.QueryRow(ctx, `SELECT `+sharedTplCols+` FROM templates t
		WHERE t.id = $2 AND t.user_id <> $1 AND `+sharedExists, userID, templateID))
	if err != nil {
		return contracts.SharedTemplate{}, err
	}
	return contracts.SharedTemplate{Template: t, OwnerID: t.UserID}, nil
}
