package store

// admin.go implements httpapi/accountstore.Store for the SQLite control.db:
// server-side sessions, per-user admin/suspension flags, announcements and the
// full-account purge. It owns its tables (created lazily, idempotently, on the
// first call) so it does not need to touch schema_control.sql. The Postgres
// equivalent is described in admin_pg_todo.md.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/httpapi/accountstore"
)

var _ accountstore.Store = (*Store)(nil)

const schemaAdmin = `
CREATE TABLE IF NOT EXISTS sessions(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_agent TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  last_seen  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id, last_seen);

CREATE TABLE IF NOT EXISTS user_flags(
  user_id      TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  is_admin     INTEGER NOT NULL DEFAULT 0,
  suspended_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS admin_meta(
  k TEXT PRIMARY KEY,
  v TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS announcements(
  id         TEXT PRIMARY KEY,
  title      TEXT NOT NULL,
  body       TEXT NOT NULL,
  level      TEXT NOT NULL,
  active     INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
`

// adminSchemaDone records, per open *Store, that schemaAdmin was applied.
var adminSchemaDone sync.Map // *Store -> struct{}

var adminSchemaMu sync.Mutex

// adb returns control.db with the admin tables guaranteed to exist.
func (s *Store) adb(ctx context.Context) (*sql.DB, error) {
	if _, ok := adminSchemaDone.Load(s); ok {
		return s.control, nil
	}
	adminSchemaMu.Lock()
	defer adminSchemaMu.Unlock()
	if _, ok := adminSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaAdmin); err != nil {
		return nil, fmt.Errorf("store: apply admin schema: %w", err)
	}
	adminSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// ---- sessions ----

func (s *Store) CreateSession(ctx context.Context, se accountstore.Session, maxPerUser int, expiredBefore time.Time) error {
	if err := validateUserID(se.UserID); err != nil {
		return err
	}
	db, err := s.adb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sessions(id, user_id, user_agent, created_at, last_seen) VALUES(?,?,?,?,?)`,
		se.ID, se.UserID, se.UserAgent, se.CreatedAt.Unix(), se.LastSeen.Unix()); err != nil {
		return fmt.Errorf("store: insert session: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM sessions WHERE user_id = ? AND created_at < ?`, se.UserID, expiredBefore.Unix()); err != nil {
		return err
	}
	if maxPerUser > 0 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sessions WHERE user_id = ? AND id NOT IN (
			   SELECT id FROM sessions WHERE user_id = ? ORDER BY last_seen DESC, created_at DESC LIMIT ?)`,
			se.UserID, se.UserID, maxPerUser); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) LookupSession(ctx context.Context, sessionID string) (accountstore.Session, accountstore.Flags, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return accountstore.Session{}, accountstore.Flags{}, err
	}
	var (
		se              accountstore.Session
		created, seen   int64
		isAdmin, suspAt int64
	)
	err = db.QueryRowContext(ctx,
		`SELECT s.id, s.user_id, s.user_agent, s.created_at, s.last_seen,
		        COALESCE(f.is_admin, 0), COALESCE(f.suspended_at, 0)
		   FROM sessions s
		   JOIN users u ON u.id = s.user_id
		   LEFT JOIN user_flags f ON f.user_id = s.user_id
		  WHERE s.id = ?`, sessionID,
	).Scan(&se.ID, &se.UserID, &se.UserAgent, &created, &seen, &isAdmin, &suspAt)
	if errors.Is(err, sql.ErrNoRows) {
		return accountstore.Session{}, accountstore.Flags{}, ErrNotFound
	}
	if err != nil {
		return accountstore.Session{}, accountstore.Flags{}, err
	}
	se.CreatedAt, se.LastSeen = fromUnix(created), fromUnix(seen)
	return se, accountstore.Flags{IsAdmin: isAdmin != 0, Suspended: suspAt != 0}, nil
}

func (s *Store) TouchSession(ctx context.Context, sessionID string, at time.Time) error {
	db, err := s.adb(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE sessions SET last_seen = ? WHERE id = ?`, at.Unix(), sessionID)
	return err
}

func (s *Store) ListSessions(ctx context.Context, userID string) ([]accountstore.Session, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.adb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		`SELECT id, user_id, user_agent, created_at, last_seen FROM sessions
		  WHERE user_id = ? ORDER BY last_seen DESC, created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []accountstore.Session
	for rows.Next() {
		var (
			se            accountstore.Session
			created, seen int64
		)
		if err := rows.Scan(&se.ID, &se.UserID, &se.UserAgent, &created, &seen); err != nil {
			return nil, err
		}
		se.CreatedAt, se.LastSeen = fromUnix(created), fromUnix(seen)
		out = append(out, se)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSession(ctx context.Context, userID, sessionID string) error {
	db, err := s.adb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ? AND user_id = ?`, sessionID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID, exceptID string) (int, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, userID, exceptID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ---- account ----

func (s *Store) PasswordHash(ctx context.Context, userID string) (string, error) {
	if err := validateUserID(userID); err != nil {
		return "", err
	}
	var h string
	err := s.control.QueryRowContext(ctx, `SELECT pw_hash FROM users WHERE id = ?`, userID).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return h, err
}

func (s *Store) SetPasswordHash(ctx context.Context, userID, hash string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	res, err := s.control.ExecContext(ctx, `UPDATE users SET pw_hash = ? WHERE id = ?`, hash, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUserData purges the account. Known tables are cleared in foreign-key
// order; afterwards every other control.db table that has a user_id column is
// swept too, so tables added later are not silently left behind. Finally the
// per-user vault file (threads, messages, chunks, sync events) is closed and
// removed.
func (s *Store) DeleteUserData(ctx context.Context, userID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.adb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, userID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}

	ordered := []string{
		// Private Vault and account security tables (lazily created; absent is fine).
		`DELETE FROM pv_node_grants WHERE user_id = ?1`,
		`DELETE FROM pv_sites WHERE user_id = ?1`,
		`DELETE FROM pv_items WHERE user_id = ?1`,
		`DELETE FROM pv_node_keys WHERE user_id = ?1`,
		`DELETE FROM pv_inbox WHERE user_id = ?1`,
		`DELETE FROM pv_peer WHERE user_id = ?1`,
		`DELETE FROM pv_session_open WHERE user_id = ?1`,
		`DELETE FROM pv_handshakes WHERE user_id = ?1`,
		`DELETE FROM pv_recoveries WHERE user_id = ?1`,
		`DELETE FROM pv_devices WHERE user_id = ?1`,
		`DELETE FROM pv_keywraps WHERE user_id = ?1`,
		`DELETE FROM pv_state WHERE user_id = ?1`,
		`DELETE FROM account_challenges WHERE user_id = ?1`,
		`DELETE FROM account_passkeys WHERE user_id = ?1`,
		`DELETE FROM account_backup_codes WHERE user_id = ?1`,
		`DELETE FROM account_totp WHERE user_id = ?1`,
		`DELETE FROM account_otps WHERE user_id = ?1`,
		`DELETE FROM account_email WHERE user_id = ?1`,
		`DELETE FROM secret_nodes WHERE secret_id IN (SELECT id FROM secrets WHERE user_id = ?1)
		    OR node_id IN (SELECT id FROM nodes WHERE user_id = ?1)`,
		`DELETE FROM secret_deletes WHERE node_id IN (SELECT id FROM nodes WHERE user_id = ?1)`,
		`DELETE FROM join_tokens WHERE user_id = ?1 OR node_id IN (SELECT id FROM nodes WHERE user_id = ?1)`,
		`DELETE FROM schedules WHERE user_id = ?1 OR node_id IN (SELECT id FROM nodes WHERE user_id = ?1)`,
		`DELETE FROM secrets WHERE user_id = ?1`,
		`DELETE FROM tasks WHERE user_id = ?1`,
		`DELETE FROM rules WHERE user_id = ?1`,
		`DELETE FROM agent_profiles WHERE user_id = ?1`,
		`DELETE FROM sessions WHERE user_id = ?1`,
		`DELETE FROM user_flags WHERE user_id = ?1`,
		`DELETE FROM nodes WHERE user_id = ?1`,
	}
	for _, q := range ordered {
		if _, err := tx.ExecContext(ctx, q, userID); err != nil {
			// A table may not exist in an older/newer schema; anything else is fatal.
			if strings.Contains(err.Error(), "no such table") {
				continue
			}
			return fmt.Errorf("store: purge user: %w", err)
		}
	}

	// Generic sweep of any other table carrying a user_id column. A few passes
	// let tables that reference each other drain in dependency order.
	rest, err := userIDTables(ctx, tx)
	if err != nil {
		return err
	}
	for pass := 0; pass < 5 && len(rest) > 0; pass++ {
		var failed []string
		var lastErr error
		for _, t := range rest {
			if _, err := tx.ExecContext(ctx, `DELETE FROM "`+t+`" WHERE user_id = ?`, userID); err != nil {
				failed, lastErr = append(failed, t), err
			}
		}
		if len(failed) == len(rest) {
			return fmt.Errorf("store: purge user (%v): %w", failed, lastErr)
		}
		rest = failed
	}
	if len(rest) > 0 {
		return fmt.Errorf("store: purge user: could not clear %v", rest)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID); err != nil {
		return fmt.Errorf("store: delete user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.checkpointControl(ctx)
	return s.removeVault(userID)
}

// userIDTables lists control.db tables (other than users) with a user_id column.
func userIDTables(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT m.name FROM sqlite_master m
		   JOIN pragma_table_info(m.name) p
		  WHERE m.type = 'table' AND p.name = 'user_id' AND m.name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if strings.ContainsAny(n, `"`) {
			continue
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// removeVault closes the cached vault handle (if open) and deletes the vault
// database with its WAL/SHM side files.
func (s *Store) removeVault(userID string) error {
	s.mu.Lock()
	if v, ok := s.vaults[userID]; ok {
		_ = v.close()
		delete(s.vaults, userID)
	}
	s.mu.Unlock()
	base := filepath.Join(s.dataDir, "vaults", userID+".db")
	var firstErr error
	for _, p := range []string{base, base + "-wal", base + "-shm", base + "-journal"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = fmt.Errorf("store: remove vault: %w", err)
		}
	}
	return firstErr
}

// ---- flags / admin ----

func (s *Store) UserFlags(ctx context.Context, userID string) (accountstore.Flags, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return accountstore.Flags{}, err
	}
	var isAdmin, suspAt int64
	err = db.QueryRowContext(ctx,
		`SELECT is_admin, suspended_at FROM user_flags WHERE user_id = ?`, userID).Scan(&isAdmin, &suspAt)
	if errors.Is(err, sql.ErrNoRows) {
		return accountstore.Flags{}, nil
	}
	if err != nil {
		return accountstore.Flags{}, err
	}
	return accountstore.Flags{IsAdmin: isAdmin != 0, Suspended: suspAt != 0}, nil
}

func (s *Store) BootstrapAdmin(ctx context.Context) (bool, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var marker int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_meta WHERE k = 'admin_bootstrapped'`).Scan(&marker); err != nil {
		return false, err
	}
	if marker > 0 {
		return false, nil
	}
	var uid string
	err = tx.QueryRowContext(ctx, `SELECT id FROM users ORDER BY created_at ASC, rowid ASC LIMIT 1`).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_flags(user_id, is_admin) VALUES(?, 1)
		 ON CONFLICT(user_id) DO UPDATE SET is_admin = 1`, uid); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO admin_meta(k, v) VALUES('admin_bootstrapped', ?)`, uid); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) SetSuspended(ctx context.Context, userID string, suspended bool) error {
	db, err := s.adb(ctx)
	if err != nil {
		return err
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, userID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	at := int64(0)
	if suspended {
		at = time.Now().Unix()
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO user_flags(user_id, suspended_at) VALUES(?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET suspended_at = excluded.suspended_at`, userID, at)
	return err
}

func (s *Store) AdminStats(ctx context.Context, since time.Time) (accountstore.Stats, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return accountstore.Stats{}, err
	}
	var st accountstore.Stats
	err = db.QueryRowContext(ctx, `SELECT
	    (SELECT COUNT(*) FROM users),
	    (SELECT COUNT(*) FROM user_flags f JOIN users u ON u.id = f.user_id WHERE f.suspended_at <> 0),
	    (SELECT COUNT(*) FROM nodes),
	    (SELECT COUNT(*) FROM nodes WHERE status = 'online'),
	    (SELECT COUNT(*) FROM tasks WHERE started_at >= ?)`, since.Unix(),
	).Scan(&st.Users, &st.SuspendedUsers, &st.NodesTotal, &st.NodesOnline, &st.TasksToday)
	return st, err
}

const adminUserSelect = `SELECT u.id, u.email, u.name, u.created_at,
        COALESCE(f.is_admin, 0), COALESCE(f.suspended_at, 0),
        (SELECT COUNT(*) FROM nodes n WHERE n.user_id = u.id)
   FROM users u LEFT JOIN user_flags f ON f.user_id = u.id`

func scanAdminUser(sc interface{ Scan(...any) error }) (accountstore.AdminUser, error) {
	var (
		u               accountstore.AdminUser
		created         int64
		isAdmin, suspAt int64
	)
	if err := sc.Scan(&u.ID, &u.Email, &u.Name, &created, &isAdmin, &suspAt, &u.Nodes); err != nil {
		return accountstore.AdminUser{}, err
	}
	u.CreatedAt = fromUnix(created)
	u.IsAdmin, u.Suspended = isAdmin != 0, suspAt != 0
	return u, nil
}

// likeEscape escapes LIKE wildcards so a search term matches literally.
func likeEscape(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(q)) + "%"
}

func (s *Store) AdminListUsers(ctx context.Context, query string, limit, offset int) ([]accountstore.AdminUser, int, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return nil, 0, err
	}
	where, args := "", []any{}
	if q := strings.TrimSpace(query); q != "" {
		where = ` WHERE lower(u.email) LIKE ? ESCAPE '\' OR lower(u.name) LIKE ? ESCAPE '\'`
		p := likeEscape(q)
		args = append(args, p, p)
	}
	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users u`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.QueryContext(ctx, adminUserSelect+where+` ORDER BY u.created_at DESC, u.rowid DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []accountstore.AdminUser
	for rows.Next() {
		u, err := scanAdminUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

func (s *Store) AdminGetUser(ctx context.Context, userID string) (accountstore.AdminUser, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return accountstore.AdminUser{}, err
	}
	u, err := scanAdminUser(db.QueryRowContext(ctx, adminUserSelect+` WHERE u.id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return accountstore.AdminUser{}, ErrNotFound
	}
	return u, err
}

// ---- announcements ----

const annCols = `id, title, body, level, active, created_at, updated_at`

func scanAnn(sc interface{ Scan(...any) error }) (accountstore.Announcement, error) {
	var (
		a                accountstore.Announcement
		active           int64
		created, updated int64
	)
	if err := sc.Scan(&a.ID, &a.Title, &a.Body, &a.Level, &active, &created, &updated); err != nil {
		return accountstore.Announcement{}, err
	}
	a.Active = active != 0
	a.CreatedAt, a.UpdatedAt = fromUnix(created), fromUnix(updated)
	return a, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) ListAnnouncements(ctx context.Context, activeOnly bool) ([]accountstore.Announcement, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + annCols + ` FROM announcements`
	if activeOnly {
		q += ` WHERE active = 1`
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []accountstore.Announcement
	for rows.Next() {
		a, err := scanAnn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) CreateAnnouncement(ctx context.Context, a accountstore.Announcement) (accountstore.Announcement, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return accountstore.Announcement{}, err
	}
	if a.ID == "" {
		a.ID = newID()
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO announcements(`+annCols+`) VALUES(?,?,?,?,?,?,?)`,
		a.ID, a.Title, a.Body, a.Level, boolInt(a.Active), unixOrZero(a.CreatedAt), unixOrZero(a.UpdatedAt)); err != nil {
		return accountstore.Announcement{}, fmt.Errorf("store: insert announcement: %w", err)
	}
	return a, nil
}

func (s *Store) UpdateAnnouncement(ctx context.Context, id string, p accountstore.AnnouncementPatch, at time.Time) (accountstore.Announcement, error) {
	db, err := s.adb(ctx)
	if err != nil {
		return accountstore.Announcement{}, err
	}
	sets, args := []string{"updated_at = ?"}, []any{at.Unix()}
	if p.Title != nil {
		sets, args = append(sets, "title = ?"), append(args, *p.Title)
	}
	if p.Body != nil {
		sets, args = append(sets, "body = ?"), append(args, *p.Body)
	}
	if p.Level != nil {
		sets, args = append(sets, "level = ?"), append(args, *p.Level)
	}
	if p.Active != nil {
		sets, args = append(sets, "active = ?"), append(args, boolInt(*p.Active))
	}
	res, err := db.ExecContext(ctx, `UPDATE announcements SET `+strings.Join(sets, ", ")+` WHERE id = ?`, append(args, id)...)
	if err != nil {
		return accountstore.Announcement{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return accountstore.Announcement{}, ErrNotFound
	}
	a, err := scanAnn(db.QueryRowContext(ctx, `SELECT `+annCols+` FROM announcements WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return accountstore.Announcement{}, ErrNotFound
	}
	return a, err
}

func (s *Store) DeleteAnnouncement(ctx context.Context, id string) error {
	db, err := s.adb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM announcements WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
