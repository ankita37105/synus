package contracts

import (
	"context"
	"time"
)

// Board (Phase 6 of the bot-first plan, docs/specs/GROK-BOT-REFERENCE.md): a
// built-in task board so bots keep their work on the board instead of in
// their context. A board belongs to a project (projects are workspaces) or to
// a bot: BoardID is that project id or bot id. Items move through four
// columns; moving one to Blocked asks the user for help.

// Board item statuses (columns, in display order).
const (
	BoardTodo       = "todo"
	BoardInProgress = "in_progress"
	BoardBlocked    = "blocked"
	BoardDone       = "done"
)

// BoardStatuses lists the columns in display order.
var BoardStatuses = []string{BoardTodo, BoardInProgress, BoardBlocked, BoardDone}

// ValidBoardStatus reports whether s is one of BoardStatuses.
func ValidBoardStatus(s string) bool {
	switch s {
	case BoardTodo, BoardInProgress, BoardBlocked, BoardDone:
		return true
	}
	return false
}

// Board field caps enforced by the stores (longer input is clipped by runes).
const (
	MaxBoardTitleRunes   = 200
	MaxBoardReasonRunes  = 1000
	MaxBoardRefRunes     = 500
	MaxBoardItemsPerList = 500 // ListBoardItems returns at most this many
	MaxBoardItemsPerUser = 5000
)

// BoardItem is one card on a board.
type BoardItem struct {
	ID            string
	UserID        string
	BoardID       string // a project id or a bot id
	Title         string // 1..MaxBoardTitleRunes
	Status        string // Board*; "" on create = BoardTodo
	AssigneeBotID string // "" = unassigned
	BlockedReason string // what the bot needs from the user; cleared when leaving Blocked
	Ref           string // optional link: a task id, thread id, file path or URL
	Sort          int    // order inside the column, ascending
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// BoardItemPatch updates the non-nil fields. Setting Status to anything but
// BoardBlocked clears BlockedReason unless BlockedReason is set in the same
// patch.
type BoardItemPatch struct {
	Title         *string
	Status        *string
	AssigneeBotID *string
	BlockedReason *string
	Ref           *string
	Sort          *int
}

// BoardQuery filters ListBoardItems. Empty fields do not filter.
type BoardQuery struct {
	BoardID       string
	Status        string
	AssigneeBotID string
	UpdatedSince  time.Time // items updated at or after this time
	Limit         int       // 0 or > MaxBoardItemsPerList = MaxBoardItemsPerList
}

// BoardStore persists board items. Optional Store capability (type-assert);
// implemented by both stores, conformance tests in store/storetest/board.go.
type BoardStore interface {
	// CreateBoardItem fills ID, timestamps, Status (todo) and, when Sort is 0,
	// puts the item last in its column. Title is required (trimmed, clipped).
	// ErrConflict when the user already has MaxBoardItemsPerUser items.
	CreateBoardItem(ctx context.Context, it BoardItem) (BoardItem, error)
	GetBoardItem(ctx context.Context, userID, itemID string) (BoardItem, error) // ErrNotFound
	// ListBoardItems returns matching items ordered by status column order,
	// then Sort, then CreatedAt.
	ListBoardItems(ctx context.Context, userID string, q BoardQuery) ([]BoardItem, error)
	// UpdateBoardItem applies the patch and bumps UpdatedAt. An invalid status
	// is ErrInvalidTransition. Moving to another column without a Sort puts
	// the item last there.
	UpdateBoardItem(ctx context.Context, userID, itemID string, p BoardItemPatch) (BoardItem, error)
	DeleteBoardItem(ctx context.Context, userID, itemID string) error // ErrNotFound
	// DeleteBoard removes every item of one board (project or bot deleted).
	DeleteBoard(ctx context.Context, userID, boardID string) error

	// DismissInbox records that the user dismissed these Inbox items (ids like
	// "failed:<task>"). Idempotent; ids are per user, so a dismissed item never
	// comes back while a new failure (new id) does. Old dismissals are pruned.
	DismissInbox(ctx context.Context, userID string, ids []string) error
	// ListInboxDismissed returns the user's dismissed Inbox item ids.
	ListInboxDismissed(ctx context.Context, userID string) (map[string]bool, error)
}

// ---- Daily brief settings (stored with the user settings, migration 033) ----

// BriefSettings controls the per-user morning brief: one bot message from the
// default bot at Time (local "HH:MM" in TZ), sent only when something is new.
type BriefSettings struct {
	Enabled bool   `json:"enabled"`
	Time    string `json:"time"` // "HH:MM", 24h; default "08:00"
	TZ      string `json:"tz"`   // IANA zone; "" = UTC
	// LastSentAt is when the last brief went out (or was skipped as quiet);
	// the next brief covers what happened since then. Zero = never.
	LastSentAt time.Time `json:"last_sent_at"`
}

// DefaultBriefSettings is what a user who never saved brief settings gets.
func DefaultBriefSettings() BriefSettings {
	return BriefSettings{Enabled: true, Time: "08:00"}
}

// BriefStore is an optional Store capability (type-assert).
type BriefStore interface {
	// GetBriefSettings returns DefaultBriefSettings when nothing was saved.
	GetBriefSettings(ctx context.Context, userID string) (BriefSettings, error)
	// SaveBriefSettings stores Enabled/Time/TZ (LastSentAt is kept).
	SaveBriefSettings(ctx context.Context, userID string, b BriefSettings) error
	// MarkBriefSent sets LastSentAt.
	MarkBriefSent(ctx context.Context, userID string, at time.Time) error
	// BriefUsers lists, for the scheduler, the ids of users who have at least
	// one bot and have not disabled the brief.
	BriefUsers(ctx context.Context) ([]string, error)
}

// InboxDismissKeep is how long a dismissal is remembered. It is longer than
// the Inbox recency window (7 days), so a dismissed run never reappears.
const InboxDismissKeep = 60 * 24 * time.Hour
