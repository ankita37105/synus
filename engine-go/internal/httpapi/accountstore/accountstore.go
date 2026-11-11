// Package accountstore declares the persistence contract the HTTP layer needs
// for server-side sessions, account management and the admin console. It lives
// under httpapi (no dependency on httpapi itself) so both the SQLite store
// (internal/store/admin.go) and the Postgres store can implement it without an
// import cycle.
//
// Nothing here exposes secret material: admins see account metadata, counts
// and announcements only.
package accountstore

import (
	"context"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// ErrNotFound is returned when a session, user or announcement is absent.
var ErrNotFound = contracts.ErrNotFound

// Session is one server-side browser/script login. The bearer/cookie token
// embeds Session.ID inside its HMAC-signed payload; deleting the row revokes
// the token immediately.
type Session struct {
	ID        string
	UserID    string
	UserAgent string
	CreatedAt time.Time
	LastSeen  time.Time
}

// Flags are per-user administrative flags.
type Flags struct {
	IsAdmin   bool
	Suspended bool
}

// AdminUser is the admin console's view of an account (no secrets).
type AdminUser struct {
	contracts.User
	Flags
	Nodes int
}

// Stats are platform-wide counters for the admin dashboard.
type Stats struct {
	Users          int
	SuspendedUsers int
	NodesTotal     int
	NodesOnline    int // nodes whose stored status is "online"
	TasksToday     int // tasks started at or after the `since` argument
}

// Announcement levels.
const (
	LevelInfo = "info"
	LevelWarn = "warn"
)

// Announcement is a platform-wide notice shown to logged-in users.
type Announcement struct {
	ID        string
	Title     string
	Body      string
	Level     string // LevelInfo | LevelWarn
	Active    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AnnouncementPatch updates the non-nil fields.
type AnnouncementPatch struct {
	Title  *string
	Body   *string
	Level  *string
	Active *bool
}

// Store is implemented by the concrete persistence layer.
type Store interface {
	// ---- sessions ----

	// CreateSession inserts s (ID, UserID, timestamps set by the caller) and
	// prunes the user's expired sessions plus any beyond maxPerUser (oldest
	// last_seen first).
	CreateSession(ctx context.Context, s Session, maxPerUser int, expiredBefore time.Time) error
	// LookupSession returns the session and its owner's flags; ErrNotFound if
	// the session (or its user) no longer exists.
	LookupSession(ctx context.Context, sessionID string) (Session, Flags, error)
	// TouchSession sets last_seen.
	TouchSession(ctx context.Context, sessionID string, at time.Time) error
	// ListSessions returns the user's sessions, most recently seen first.
	ListSessions(ctx context.Context, userID string) ([]Session, error)
	// DeleteSession removes one of the user's sessions; ErrNotFound if absent
	// or owned by another user.
	DeleteSession(ctx context.Context, userID, sessionID string) error
	// DeleteUserSessions removes all the user's sessions except exceptID ("" =
	// all) and returns how many were removed.
	DeleteUserSessions(ctx context.Context, userID, exceptID string) (int, error)

	// ---- account ----

	// PasswordHash returns the user's bcrypt hash; ErrNotFound if no user.
	PasswordHash(ctx context.Context, userID string) (string, error)
	// SetPasswordHash replaces the user's bcrypt hash; ErrNotFound if no user.
	SetPasswordHash(ctx context.Context, userID, hash string) error
	// DeleteUserData permanently removes the user and everything they own
	// (control-plane rows: nodes, join tokens, secret metadata/sealed blobs,
	// tasks, schedules, rules, agent profile, sessions, flags; plus the
	// per-user vault: threads, messages, chunks, events).
	DeleteUserData(ctx context.Context, userID string) error

	// ---- flags / admin ----

	// UserFlags returns the user's flags (zero value when none recorded).
	UserFlags(ctx context.Context, userID string) (Flags, error)
	// BootstrapAdmin promotes the oldest user to admin exactly once per
	// deployment (a persisted marker prevents re-promotion if that admin later
	// deletes their account). It reports whether a promotion happened.
	BootstrapAdmin(ctx context.Context) (bool, error)
	// SetSuspended sets or clears the suspended flag; ErrNotFound if no user.
	SetSuspended(ctx context.Context, userID string, suspended bool) error
	// AdminStats returns platform counters; tasks are counted from since.
	AdminStats(ctx context.Context, since time.Time) (Stats, error)
	// AdminListUsers lists accounts newest first, filtered by a case-insensitive
	// substring of email or name (query "" = all), with the total match count.
	AdminListUsers(ctx context.Context, query string, limit, offset int) ([]AdminUser, int, error)
	// AdminGetUser returns one account; ErrNotFound if absent.
	AdminGetUser(ctx context.Context, userID string) (AdminUser, error)

	// ---- announcements ----

	ListAnnouncements(ctx context.Context, activeOnly bool) ([]Announcement, error)
	CreateAnnouncement(ctx context.Context, a Announcement) (Announcement, error)
	// UpdateAnnouncement applies p; ErrNotFound if absent.
	UpdateAnnouncement(ctx context.Context, id string, p AnnouncementPatch, at time.Time) (Announcement, error)
	// DeleteAnnouncement removes it; ErrNotFound if absent.
	DeleteAnnouncement(ctx context.Context, id string) error
}
