package store

// templates.go implements contracts.TemplateStore for SQLite (Phase 5, bot
// templates). The tables live in control.db and are created lazily (never in
// schema_control.sql), like bots.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.TemplateStore = (*Store)(nil)

const schemaTemplates = `
CREATE TABLE IF NOT EXISTS templates(
  id              TEXT PRIMARY KEY,
  user_id         TEXT NOT NULL,
  bot_id          TEXT NOT NULL DEFAULT '',
  name            TEXT NOT NULL DEFAULT '',
  manifest        TEXT NOT NULL DEFAULT '',
  link_id         TEXT NOT NULL DEFAULT '',
  link_created_at INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_templates_user ON templates(user_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_templates_link ON templates(link_id) WHERE link_id <> '';

CREATE TABLE IF NOT EXISTS template_shares(
  template_id TEXT NOT NULL,
  email       TEXT NOT NULL,
  created_at  INTEGER NOT NULL,
  PRIMARY KEY(template_id, email)
);
CREATE INDEX IF NOT EXISTS idx_template_shares_email ON template_shares(email);

CREATE TABLE IF NOT EXISTS template_installs(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL,
  bot_id     TEXT NOT NULL DEFAULT '',
  source     TEXT NOT NULL DEFAULT '',
  ref        TEXT NOT NULL DEFAULT '',
  name       TEXT NOT NULL DEFAULT '',
  skills     TEXT NOT NULL DEFAULT '[]',
  connectors TEXT NOT NULL DEFAULT '[]',
  routines   TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_template_installs_user ON template_installs(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_template_installs_bot ON template_installs(user_id, bot_id);
`

const templateCols = `id, user_id, bot_id, name, manifest, link_id, link_created_at, created_at, updated_at`
const installCols = `id, user_id, bot_id, source, ref, name, skills, connectors, routines, created_at`

var (
	templatesSchemaDone sync.Map // *Store -> struct{}
	templatesSchemaMu   sync.Mutex
)

func (s *Store) tdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := templatesSchemaDone.Load(s); ok {
		return s.control, nil
	}
	templatesSchemaMu.Lock()
	defer templatesSchemaMu.Unlock()
	if _, ok := templatesSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaTemplates); err != nil {
		return nil, fmt.Errorf("store: apply templates schema: %w", err)
	}
	templatesSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

func scanTemplate(r rowScanner) (contracts.SavedTemplate, error) {
	var (
		t                 contracts.SavedTemplate
		manifest          string
		linkAt, cr, updAt int64
	)
	err := r.Scan(&t.ID, &t.UserID, &t.BotID, &t.Name, &manifest, &t.LinkID, &linkAt, &cr, &updAt)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.SavedTemplate{}, ErrNotFound
	}
	if err != nil {
		return contracts.SavedTemplate{}, err
	}
	t.Manifest = []byte(manifest)
	if t.LinkID != "" && linkAt > 0 {
		l := time.Unix(linkAt, 0).UTC()
		t.LinkCreatedAt = &l
	}
	t.CreatedAt = time.Unix(cr, 0).UTC()
	t.UpdatedAt = time.Unix(updAt, 0).UTC()
	return t, nil
}

// CreateTemplate inserts a saved template (never shared yet).
func (s *Store) CreateTemplate(ctx context.Context, t contracts.SavedTemplate) (contracts.SavedTemplate, error) {
	if err := validateUserID(t.UserID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.SavedTemplate{}, err
	}
	t.ID = newID()
	t.LinkID, t.LinkCreatedAt = "", nil
	t.CreatedAt = time.Now().UTC().Truncate(time.Second)
	t.UpdatedAt = t.CreatedAt
	if _, err := db.ExecContext(ctx, `INSERT INTO templates(`+templateCols+`) VALUES(?,?,?,?,?,?,?,?,?)`,
		t.ID, t.UserID, t.BotID, t.Name, string(t.Manifest), "", 0, t.CreatedAt.Unix(), t.UpdatedAt.Unix()); err != nil {
		return contracts.SavedTemplate{}, fmt.Errorf("store: create template: %w", err)
	}
	return t, nil
}

// GetTemplate returns one of the user's templates.
func (s *Store) GetTemplate(ctx context.Context, userID, id string) (contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.SavedTemplate{}, err
	}
	return scanTemplate(db.QueryRowContext(ctx, `SELECT `+templateCols+` FROM templates WHERE id = ? AND user_id = ?`, id, userID))
}

// ListTemplates returns the user's templates, newest first.
func (s *Store) ListTemplates(ctx context.Context, userID string) ([]contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+templateCols+` FROM templates WHERE user_id = ? ORDER BY created_at DESC, rowid DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list templates: %w", err)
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
	return out, rows.Err()
}

// UpdateTemplateManifest replaces the name and manifest.
func (s *Store) UpdateTemplateManifest(ctx context.Context, userID, id, name string, manifest []byte) (contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.SavedTemplate{}, err
	}
	res, err := db.ExecContext(ctx, `UPDATE templates SET name = ?, manifest = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
		name, string(manifest), time.Now().UTC().Unix(), id, userID)
	if err != nil {
		return contracts.SavedTemplate{}, fmt.Errorf("store: update template: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.SavedTemplate{}, ErrNotFound
	}
	return s.GetTemplate(ctx, userID, id)
}

// DeleteTemplate removes a template (and with it its share link).
func (s *Store) DeleteTemplate(ctx context.Context, userID, id string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM templates WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return fmt.Errorf("store: delete template: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = db.ExecContext(ctx, `DELETE FROM template_shares WHERE template_id = ?`, id)
	return nil
}

// SetTemplateLink sets or (with "") revokes the share link id.
func (s *Store) SetTemplateLink(ctx context.Context, userID, id, linkID string) (contracts.SavedTemplate, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.SavedTemplate{}, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.SavedTemplate{}, err
	}
	var at int64
	if linkID != "" {
		at = time.Now().UTC().Unix()
	}
	res, err := db.ExecContext(ctx, `UPDATE templates SET link_id = ?, link_created_at = ? WHERE id = ? AND user_id = ?`,
		linkID, at, id, userID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return contracts.SavedTemplate{}, fmt.Errorf("store: set template link: %w", contracts.ErrConflict)
		}
		return contracts.SavedTemplate{}, fmt.Errorf("store: set template link: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.SavedTemplate{}, ErrNotFound
	}
	return s.GetTemplate(ctx, userID, id)
}

// TemplateByLink is the public lookup behind /t/{link}.
func (s *Store) TemplateByLink(ctx context.Context, linkID string) (contracts.SavedTemplate, error) {
	if linkID == "" {
		return contracts.SavedTemplate{}, ErrNotFound
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.SavedTemplate{}, err
	}
	return scanTemplate(db.QueryRowContext(ctx, `SELECT `+templateCols+` FROM templates WHERE link_id = ?`, linkID))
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
	db, err := s.tdb(ctx)
	if err != nil {
		return contracts.TemplateInstall{}, err
	}
	in.ID = newID()
	in.CreatedAt = time.Now().UTC().Truncate(time.Second)
	if in.Skills == nil {
		in.Skills = []string{}
	}
	if in.Connectors == nil {
		in.Connectors = []string{}
	}
	if len(in.Routines) == 0 {
		in.Routines = []byte("[]")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO template_installs(`+installCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		in.ID, in.UserID, in.BotID, in.Source, in.Ref, in.Name,
		jsonList(in.Skills), jsonList(in.Connectors), string(in.Routines), in.CreatedAt.Unix()); err != nil {
		return contracts.TemplateInstall{}, fmt.Errorf("store: add template install: %w", err)
	}
	return in, nil
}

// ListTemplateInstalls returns the user's installs, newest first.
func (s *Store) ListTemplateInstalls(ctx context.Context, userID, botID string) ([]contracts.TemplateInstall, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.tdb(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + installCols + ` FROM template_installs WHERE user_id = ?`
	args := []any{userID}
	if botID != "" {
		q += ` AND bot_id = ?`
		args = append(args, botID)
	}
	q += ` ORDER BY created_at DESC, rowid DESC`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list template installs: %w", err)
	}
	defer rows.Close()
	out := []contracts.TemplateInstall{}
	for rows.Next() {
		var (
			in                     contracts.TemplateInstall
			skills, conns, routine string
			cr                     int64
		)
		if err := rows.Scan(&in.ID, &in.UserID, &in.BotID, &in.Source, &in.Ref, &in.Name, &skills, &conns, &routine, &cr); err != nil {
			return nil, err
		}
		in.Skills, in.Connectors = parseJSONList(skills), parseJSONList(conns)
		in.Routines = []byte(routine)
		in.CreatedAt = time.Unix(cr, 0).UTC()
		out = append(out, in)
	}
	return out, rows.Err()
}
