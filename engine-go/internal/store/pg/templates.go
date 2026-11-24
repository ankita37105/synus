package pg

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.TemplateStore = (*Store)(nil)

const templateCols = `id, user_id, bot_id, name, manifest, link_id, link_created_at, created_at, updated_at`
const installCols = `id, user_id, bot_id, source, ref, name, skills, connectors, routines, created_at`

func scanTemplate(r pgx.Row) (contracts.SavedTemplate, error) {
	var (
		t        contracts.SavedTemplate
		manifest string
		linkAt   *time.Time
		cr, upd  time.Time
	)
	if err := r.Scan(&t.ID, &t.UserID, &t.BotID, &t.Name, &manifest, &t.LinkID, &linkAt, &cr, &upd); err != nil {
		return contracts.SavedTemplate{}, mapErr("scan template", err)
	}
	t.Manifest = []byte(manifest)
	if linkAt != nil && t.LinkID != "" {
		l := linkAt.UTC()
		t.LinkCreatedAt = &l
	}
	t.CreatedAt, t.UpdatedAt = cr.UTC(), upd.UTC()
	return t, nil
}

// CreateTemplate inserts a saved template (never shared yet).
func (s *Store) CreateTemplate(ctx context.Context, t contracts.SavedTemplate) (contracts.SavedTemplate, error) {
	if err := validateUserID(t.UserID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	t.ID = newID()
	return scanTemplate(s.pool.QueryRow(ctx,
		`INSERT INTO templates(id, user_id, bot_id, name, manifest, created_at, updated_at)
		 VALUES($1,$2,$3,$4,$5,$6,$6) RETURNING `+templateCols,
		t.ID, t.UserID, t.BotID, t.Name, string(t.Manifest), nowSec()))
}

// GetTemplate returns one of the user's templates.
func (s *Store) GetTemplate(ctx context.Context, userID, id string) (contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	return scanTemplate(s.pool.QueryRow(ctx,
		`SELECT `+templateCols+` FROM templates WHERE user_id = $1 AND id = $2`, userID, id))
}

// ListTemplates returns the user's templates, newest first.
func (s *Store) ListTemplates(ctx context.Context, userID string) ([]contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+templateCols+` FROM templates WHERE user_id = $1 ORDER BY created_at DESC, ord DESC`, userID)
	if err != nil {
		return nil, mapErr("list templates", err)
	}
	defer rows.Close()
	out := []contracts.SavedTemplate{}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr("list templates", rows.Err())
}

// UpdateTemplateManifest replaces the name and manifest.
func (s *Store) UpdateTemplateManifest(ctx context.Context, userID, id, name string, manifest []byte) (contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	return scanTemplate(s.pool.QueryRow(ctx,
		`UPDATE templates SET name = $3, manifest = $4, updated_at = $5 WHERE user_id = $1 AND id = $2
		 RETURNING `+templateCols, userID, id, name, string(manifest), nowSec()))
}

// DeleteTemplate removes a template (and with it its share link).
func (s *Store) DeleteTemplate(ctx context.Context, userID, id string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM templates WHERE user_id = $1 AND id = $2`, userID, id)
	if err != nil {
		return mapErr("delete template", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// SetTemplateLink sets or (with "") revokes the share link id.
func (s *Store) SetTemplateLink(ctx context.Context, userID, id, linkID string) (contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	var at any
	if linkID != "" {
		at = nowSec()
	}
	return scanTemplate(s.pool.QueryRow(ctx,
		`UPDATE templates SET link_id = $3, link_created_at = $4 WHERE user_id = $1 AND id = $2
		 RETURNING `+templateCols, userID, id, linkID, at))
}

// TemplateByLink is the public lookup behind /t/{link}.
func (s *Store) TemplateByLink(ctx context.Context, linkID string) (contracts.SavedTemplate, error) {
	if linkID == "" {
		return contracts.SavedTemplate{}, contracts.ErrNotFound
	}
	return scanTemplate(s.pool.QueryRow(ctx,
		`SELECT `+templateCols+` FROM templates WHERE link_id = $1`, linkID))
}

func jsonList(l []string) string {
	if len(l) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func parseJSONList(s string) []string {
	out := []string{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// AddTemplateInstall records an install.
func (s *Store) AddTemplateInstall(ctx context.Context, in contracts.TemplateInstall) (contracts.TemplateInstall, error) {
	if err := validateUserID(in.UserID); err != nil {
		return contracts.TemplateInstall{}, err
	}
	in.ID = newID()
	in.CreatedAt = nowSec()
	if in.Skills == nil {
		in.Skills = []string{}
	}
	if in.Connectors == nil {
		in.Connectors = []string{}
	}
	if len(in.Routines) == 0 {
		in.Routines = []byte("[]")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO template_installs(`+installCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		in.ID, in.UserID, in.BotID, in.Source, in.Ref, in.Name,
		jsonList(in.Skills), jsonList(in.Connectors), string(in.Routines), in.CreatedAt)
	if err != nil {
		return contracts.TemplateInstall{}, mapErr("add template install", err)
	}
	return in, nil
}

// ListTemplateInstalls returns the user's installs, newest first.
func (s *Store) ListTemplateInstalls(ctx context.Context, userID, botID string) ([]contracts.TemplateInstall, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	q := `SELECT ` + installCols + ` FROM template_installs WHERE user_id = $1`
	args := []any{userID}
	if botID != "" {
		q += ` AND bot_id = $2`
		args = append(args, botID)
	}
	q += ` ORDER BY created_at DESC, ord DESC`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list template installs", err)
	}
	defer rows.Close()
	out := []contracts.TemplateInstall{}
	for rows.Next() {
		var (
			in                     contracts.TemplateInstall
			skills, conns, routine string
			cr                     time.Time
		)
		if err := rows.Scan(&in.ID, &in.UserID, &in.BotID, &in.Source, &in.Ref, &in.Name, &skills, &conns, &routine, &cr); err != nil {
			return nil, mapErr("scan template install", err)
		}
		in.Skills, in.Connectors = parseJSONList(skills), parseJSONList(conns)
		in.Routines = []byte(routine)
		in.CreatedAt = cr.UTC()
		out = append(out, in)
	}
	return out, mapErr("list template installs", rows.Err())
}
