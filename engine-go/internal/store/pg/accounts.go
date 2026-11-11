package pg

// accounts.go implements httpapi/accountstore.Store on Postgres: server-side
// sessions, account management, admin console queries and announcements. It
// mirrors internal/store/admin.go (SQLite) semantics.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
)

var _ accountstore.Store = (*Store)(nil)

// ---- sessions ----

// CreateSession inserts se, then (same transaction) prunes the user's expired
// sessions and any beyond maxPerUser, newest last_seen kept.
func (s *Store) CreateSession(ctx context.Context, se accountstore.Session, maxPerUser int, expiredBefore time.Time) error {
	if err := validateUserID(se.UserID); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO sessions(id, user_id, user_agent, created_at, last_seen) VALUES($1,$2,$3,$4,$5)`,
			se.ID, se.UserID, se.UserAgent, se.CreatedAt.UTC(), se.LastSeen.UTC()); err != nil {
			return mapErr("insert session", err)
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM sessions WHERE user_id = $1 AND created_at < $2`, se.UserID, expiredBefore.UTC()); err != nil {
			return mapErr("prune expired sessions", err)
		}
		if maxPerUser > 0 {
			if _, err := tx.Exec(ctx,
				`DELETE FROM sessions WHERE user_id = $1 AND id NOT IN (
				   SELECT id FROM sessions WHERE user_id = $1 ORDER BY last_seen DESC, created_at DESC LIMIT $2)`,
				se.UserID, maxPerUser); err != nil {
				return mapErr("prune excess sessions", err)
			}
		}
		return nil
	})
}

// LookupSession is the hot path of every authenticated request: one indexed
// query. The user FK (ON DELETE CASCADE) guarantees a live session has a user.
func (s *Store) LookupSession(ctx context.Context, sessionID string) (accountstore.Session, accountstore.Flags, error) {
	var (
		se      accountstore.Session
		fl      accountstore.Flags
		created time.Time
		seen    time.Time
	)
	err := s.pool.QueryRow(ctx,
		`SELECT s.id, s.user_id, s.user_agent, s.created_at, s.last_seen,
		        COALESCE(f.is_admin, false), COALESCE(f.suspended_at IS NOT NULL, false)
		   FROM sessions s LEFT JOIN user_flags f ON f.user_id = s.user_id
		  WHERE s.id = $1`, sessionID,
	).Scan(&se.ID, &se.UserID, &se.UserAgent, &created, &seen, &fl.IsAdmin, &fl.Suspended)
	if err != nil {
		return accountstore.Session{}, accountstore.Flags{}, mapErr("lookup session", err)
	}
	se.CreatedAt, se.LastSeen = created.UTC(), seen.UTC()
	return se, fl, nil
}

// TouchSession sets last_seen.
func (s *Store) TouchSession(ctx context.Context, sessionID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE sessions SET last_seen = $2 WHERE id = $1`, sessionID, at.UTC())
	return mapErr("touch session", err)
}

// ListSessions returns the user's sessions, most recently seen first.
func (s *Store) ListSessions(ctx context.Context, userID string) ([]accountstore.Session, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, user_agent, created_at, last_seen FROM sessions
		  WHERE user_id = $1 ORDER BY last_seen DESC, created_at DESC`, userID)
	if err != nil {
		return nil, mapErr("list sessions", err)
	}
	defer rows.Close()
	var out []accountstore.Session
	for rows.Next() {
		var se accountstore.Session
		var created, seen time.Time
		if err := rows.Scan(&se.ID, &se.UserID, &se.UserAgent, &created, &seen); err != nil {
			return nil, mapErr("scan session", err)
		}
		se.CreatedAt, se.LastSeen = created.UTC(), seen.UTC()
		out = append(out, se)
	}
	return out, mapErr("list sessions", rows.Err())
}

// DeleteSession removes one of the user's sessions (scoped by user_id).
func (s *Store) DeleteSession(ctx context.Context, userID, sessionID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE id = $1 AND user_id = $2`, sessionID, userID)
	if err != nil {
		return mapErr("delete session", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// DeleteUserSessions removes all the user's sessions except exceptID ("" = all).
func (s *Store) DeleteUserSessions(ctx context.Context, userID, exceptID string) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND id <> $2`, userID, exceptID)
	if err != nil {
		return 0, mapErr("delete user sessions", err)
	}
	return int(tag.RowsAffected()), nil
}

// ---- account ----

// PasswordHash returns the user's bcrypt hash; ErrNotFound if no user.
func (s *Store) PasswordHash(ctx context.Context, userID string) (string, error) {
	var h string
	err := s.pool.QueryRow(ctx, `SELECT pw_hash FROM users WHERE id = $1`, userID).Scan(&h)
	if err != nil {
		return "", mapErr("password hash", err)
	}
	return h, nil
}

// SetPasswordHash replaces the user's bcrypt hash; ErrNotFound if no user.
func (s *Store) SetPasswordHash(ctx context.Context, userID, hash string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE users SET pw_hash = $2 WHERE id = $1`, userID, hash)
	if err != nil {
		return mapErr("set password hash", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// DeleteUserData permanently removes the user and everything they own in one
// transaction. Every user-owned table references users(id) ON DELETE CASCADE
// (node/secret children cascade through their composite keys), so deleting the
// users row removes nodes, join/node tokens, secrets with sealed blobs and
// pending deletes, tasks, schedules, rules, agent profile, threads, messages,
// chunks, sync events, counters, sessions and flags. audit_log deliberately has
// no foreign key (it outlives accounts), so the user's rows are removed
// explicitly: a purged account leaves nothing behind.
func (s *Store) DeleteUserData(ctx context.Context, userID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE user_id = $1`, userID); err != nil {
			return mapErr("purge audit rows", err)
		}
		tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
		if err != nil {
			return mapErr("delete user", err)
		}
		if tag.RowsAffected() == 0 {
			return contracts.ErrNotFound
		}
		return nil
	})
}

// ---- flags / admin ----

// UserFlags returns the user's flags (zero value when none recorded).
func (s *Store) UserFlags(ctx context.Context, userID string) (accountstore.Flags, error) {
	var fl accountstore.Flags
	err := s.pool.QueryRow(ctx,
		`SELECT is_admin, suspended_at IS NOT NULL FROM user_flags WHERE user_id = $1`, userID,
	).Scan(&fl.IsAdmin, &fl.Suspended)
	if errors.Is(err, pgx.ErrNoRows) {
		return accountstore.Flags{}, nil
	}
	return fl, mapErr("user flags", err)
}

// BootstrapAdmin promotes the oldest user exactly once per deployment. The
// marker insert is the arbiter: if two replicas race, the loser's
// ON CONFLICT DO NOTHING affects 0 rows and it promotes nobody.
func (s *Store) BootstrapAdmin(ctx context.Context) (bool, error) {
	promoted := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var uid string
		err := tx.QueryRow(ctx, `SELECT id FROM users ORDER BY created_at ASC, id ASC LIMIT 1`).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // no users yet: no marker, try again after the first signup
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			`INSERT INTO admin_meta(k, v) VALUES('admin_bootstrapped', $1) ON CONFLICT (k) DO NOTHING`, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // already bootstrapped
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO user_flags(user_id, is_admin) VALUES($1, true)
			 ON CONFLICT (user_id) DO UPDATE SET is_admin = true`, uid); err != nil {
			return err
		}
		promoted = true
		return nil
	})
	if err != nil {
		return false, mapErr("bootstrap admin", err)
	}
	return promoted, nil
}

// SetSuspended sets or clears the suspended flag; ErrNotFound if no user.
func (s *Store) SetSuspended(ctx context.Context, userID string, suspended bool) error {
	var at any // NULL clears
	if suspended {
		at = time.Now().UTC()
	}
	// The user_flags FK rejects an unknown user (mapped to ErrNotFound).
	_, err := s.pool.Exec(ctx,
		`INSERT INTO user_flags(user_id, suspended_at) VALUES($1, $2)
		 ON CONFLICT (user_id) DO UPDATE SET suspended_at = EXCLUDED.suspended_at`, userID, at)
	return mapErr("set suspended", err)
}

// AdminStats returns platform counters; tasks are counted from since.
func (s *Store) AdminStats(ctx context.Context, since time.Time) (accountstore.Stats, error) {
	var st accountstore.Stats
	err := s.pool.QueryRow(ctx, `SELECT
	    (SELECT COUNT(*) FROM users),
	    (SELECT COUNT(*) FROM user_flags WHERE suspended_at IS NOT NULL),
	    (SELECT COUNT(*) FROM nodes),
	    (SELECT COUNT(*) FROM nodes WHERE status = 'online'),
	    (SELECT COUNT(*) FROM tasks WHERE started_at >= $1)`, since.UTC(),
	).Scan(&st.Users, &st.SuspendedUsers, &st.NodesTotal, &st.NodesOnline, &st.TasksToday)
	return st, mapErr("admin stats", err)
}

const adminUserSelect = `SELECT u.id, u.email, u.name, u.created_at,
        COALESCE(f.is_admin, false), COALESCE(f.suspended_at IS NOT NULL, false),
        (SELECT COUNT(*) FROM nodes n WHERE n.user_id = u.id)
   FROM users u LEFT JOIN user_flags f ON f.user_id = u.id`

func scanAdminUser(sc interface{ Scan(...any) error }) (accountstore.AdminUser, error) {
	var (
		u       accountstore.AdminUser
		created time.Time
	)
	if err := sc.Scan(&u.ID, &u.Email, &u.Name, &created, &u.IsAdmin, &u.Suspended, &u.Nodes); err != nil {
		return accountstore.AdminUser{}, err
	}
	u.CreatedAt = created.UTC()
	return u, nil
}

// likeEscape escapes LIKE wildcards so a search term matches literally.
func likeEscape(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(q)) + "%"
}

// AdminListUsers lists accounts newest first, optionally filtered by a
// case-insensitive substring of email or name, with the total match count.
func (s *Store) AdminListUsers(ctx context.Context, query string, limit, offset int) ([]accountstore.AdminUser, int, error) {
	where, args := "", []any{}
	if q := strings.TrimSpace(query); q != "" {
		where = ` WHERE lower(u.email) LIKE $1 ESCAPE '\' OR lower(u.name) LIKE $1 ESCAPE '\'`
		args = append(args, likeEscape(q))
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM users u`+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr("count users", err)
	}
	if limit < 0 {
		limit = 0
	}
	if offset < 0 {
		offset = 0
	}
	n := len(args)
	rows, err := s.pool.Query(ctx,
		adminUserSelect+where+fmt.Sprintf(` ORDER BY u.created_at DESC, u.id DESC LIMIT $%d OFFSET $%d`, n+1, n+2),
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, mapErr("list users", err)
	}
	defer rows.Close()
	var out []accountstore.AdminUser
	for rows.Next() {
		u, err := scanAdminUser(rows)
		if err != nil {
			return nil, 0, mapErr("scan user", err)
		}
		out = append(out, u)
	}
	return out, total, mapErr("list users", rows.Err())
}

// AdminGetUser returns one account; ErrNotFound if absent.
func (s *Store) AdminGetUser(ctx context.Context, userID string) (accountstore.AdminUser, error) {
	u, err := scanAdminUser(s.pool.QueryRow(ctx, adminUserSelect+` WHERE u.id = $1`, userID))
	if err != nil {
		return accountstore.AdminUser{}, mapErr("admin get user", err)
	}
	return u, nil
}

// ---- announcements ----

const annCols = `id, title, body, level, active, created_at, updated_at`

func scanAnn(sc interface{ Scan(...any) error }) (accountstore.Announcement, error) {
	var a accountstore.Announcement
	var created, updated time.Time
	if err := sc.Scan(&a.ID, &a.Title, &a.Body, &a.Level, &a.Active, &created, &updated); err != nil {
		return accountstore.Announcement{}, err
	}
	a.CreatedAt, a.UpdatedAt = created.UTC(), updated.UTC()
	return a, nil
}

// ListAnnouncements returns announcements newest first.
func (s *Store) ListAnnouncements(ctx context.Context, activeOnly bool) ([]accountstore.Announcement, error) {
	q := `SELECT ` + annCols + ` FROM announcements`
	if activeOnly {
		q += ` WHERE active`
	}
	rows, err := s.pool.Query(ctx, q+` ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, mapErr("list announcements", err)
	}
	defer rows.Close()
	var out []accountstore.Announcement
	for rows.Next() {
		a, err := scanAnn(rows)
		if err != nil {
			return nil, mapErr("scan announcement", err)
		}
		out = append(out, a)
	}
	return out, mapErr("list announcements", rows.Err())
}

// CreateAnnouncement inserts a (an empty ID is generated).
func (s *Store) CreateAnnouncement(ctx context.Context, a accountstore.Announcement) (accountstore.Announcement, error) {
	if a.ID == "" {
		a.ID = newID()
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO announcements(`+annCols+`) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		a.ID, a.Title, a.Body, a.Level, a.Active, a.CreatedAt.UTC(), a.UpdatedAt.UTC()); err != nil {
		return accountstore.Announcement{}, mapErr("insert announcement", err)
	}
	return a, nil
}

// UpdateAnnouncement applies the non-nil fields of p plus updated_at.
func (s *Store) UpdateAnnouncement(ctx context.Context, id string, p accountstore.AnnouncementPatch, at time.Time) (accountstore.Announcement, error) {
	sets, args := []string{"updated_at = $1"}, []any{at.UTC()}
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if p.Title != nil {
		add("title", *p.Title)
	}
	if p.Body != nil {
		add("body", *p.Body)
	}
	if p.Level != nil {
		add("level", *p.Level)
	}
	if p.Active != nil {
		add("active", *p.Active)
	}
	args = append(args, id)
	a, err := scanAnn(s.pool.QueryRow(ctx,
		fmt.Sprintf(`UPDATE announcements SET %s WHERE id = $%d RETURNING `+annCols, strings.Join(sets, ", "), len(args)),
		args...))
	if err != nil {
		return accountstore.Announcement{}, mapErr("update announcement", err)
	}
	return a, nil
}

// DeleteAnnouncement removes it; ErrNotFound if absent.
func (s *Store) DeleteAnnouncement(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM announcements WHERE id = $1`, id)
	if err != nil {
		return mapErr("delete announcement", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}
