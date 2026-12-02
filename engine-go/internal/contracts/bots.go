package contracts

import (
	"context"
	"strings"
	"time"
)

// Bots (Phase 1 of the bot-first plan, docs/specs/GROK-BOT-REFERENCE.md).
// A user has many named, long-lived bots. Each bot has one main chat (its DM
// thread) plus optional extra threads. The old single agent profile becomes the
// user's default bot (IsDefault); GetAgentProfile / SaveAgentProfile stay as a
// compatibility view over it.

// Thread kinds (Thread.Kind). "" is read as ThreadKindTopic.
const (
	ThreadKindDM      = "dm"      // the bot's main chat, one per bot
	ThreadKindTopic   = "topic"   // an extra thread under a bot (all pre-bot chats)
	ThreadKindRoutine = "routine" // hidden: a routine's run transcripts (Phase 2)
	ThreadKindChannel = "channel" // a group chat with several bots (Phase 3)
)

// Thread field caps enforced by the stores.
const (
	// MaxThreadPreviewRunes caps Thread.LastPreview.
	MaxThreadPreviewRunes = 140
	// MaxThreadSummaryRunes caps Thread.Summary.
	MaxThreadSummaryRunes = 8000
)

// PreviewLine is the stored form of Thread.LastPreview: whitespace collapsed to
// a single trimmed line of at most MaxThreadPreviewRunes runes (an ellipsis
// marks a cut).
func PreviewLine(s string) string {
	p := strings.Join(strings.Fields(s), " ")
	if r := []rune(p); len(r) > MaxThreadPreviewRunes {
		p = string(r[:MaxThreadPreviewRunes-1]) + "…"
	}
	return p
}

// ClipSummary is the stored form of Thread.Summary (at most
// MaxThreadSummaryRunes runes).
func ClipSummary(s string) string {
	if r := []rune(s); len(r) > MaxThreadSummaryRunes {
		return string(r[:MaxThreadSummaryRunes])
	}
	return s
}

// Message author kinds (Message.AuthorKind). "" is derived from Role.
const (
	AuthorUser   = "user"
	AuthorBot    = "bot"
	AuthorSystem = "system"
)

// Task origins (Task.Origin). "" is read as OriginUser.
const (
	OriginUser     = "user"
	OriginRoutine  = "routine"
	OriginBot      = "bot"
	OriginTrigger  = "trigger"
	OriginDelegate = "delegate"
)

// Memory policies (Bot.MemoryPolicy).
const (
	MemorySharedPrivate = "shared+private"
	MemoryPrivate       = "private"
)

// BotAvatar is the bot's look: a Synus shape and a palette index 1..10
// (web tokens --av-1..--av-10). Legacy profiles stored a hex colour; the store
// keeps it in LegacyColor and the web maps it to the nearest palette entry.
type BotAvatar struct {
	Shape       string `json:"shape"` // orb square blob spark diamond hex petal ring
	Color       int    `json:"color"` // 1..10
	LegacyColor string `json:"legacy_color,omitempty"`
}

// Bot is one named, long-lived bot.
type Bot struct {
	ID           string
	UserID       string
	Handle       string // unique per user, slug of the name ("chief-of-staff")
	Name         string // 1..40 chars
	Label        string // optional role chip, <= 24 chars
	Instructions string // the job description, <= 8000 chars
	Avatar       BotAvatar
	FolderID     string // "" = Unassigned
	ProjectID    string // "" = not in a project; the main bot never belongs to one
	Pinned       bool
	Hidden       bool
	Sort         int
	Model        string // "" = Auto / account default
	ModelSecret  string // optional model key id
	PoolID       string // optional model pool
	NodeID       string // "" = Auto server choice; "cloud" = Synus cloud
	Notify       bool
	IsDefault    bool   // the user's first bot (migrated from agent_profiles)
	DMThreadID   string // "" until the main chat is first opened
	MemoryPolicy string // MemorySharedPrivate (default) | MemoryPrivate
	CreatedAt    time.Time
	UpdatedAt    time.Time
	ArchivedAt   *time.Time
}

// BotPatch updates the non-nil fields.
type BotPatch struct {
	Name         *string
	Label        *string
	Instructions *string
	Avatar       *BotAvatar
	FolderID     *string
	ProjectID    *string
	Pinned       *bool
	Hidden       *bool
	Sort         *int
	Model        *string
	ModelSecret  *string
	PoolID       *string
	NodeID       *string
	Notify       *bool
	MemoryPolicy *string
	DMThreadID   *string
	Archived     *bool // true sets ArchivedAt=now, false clears it
}

// BotFolder groups bots in the sidebar.
type BotFolder struct {
	ID        string
	UserID    string
	Name      string
	Sort      int
	Collapsed bool
}

// DefaultBotSwitcher is OPTIONAL (like BotRuleStore): stores that implement it
// let the user pick which bot is the main (default) one.
type DefaultBotSwitcher interface {
	// SetDefaultBot makes botID the user's default bot and returns it plus the
	// previous default (the same bot when it already was the default). Threads
	// and tasks with an empty bot_id are first stamped with the OLD default's id
	// so they stay with it. ErrNotFound for an unknown bot; ErrConflict for an
	// archived one. Switching to the current default is a no-op.
	SetDefaultBot(ctx context.Context, userID, botID string) (bot, previous Bot, err error)
}

// BotStore persists bots and folders. Implemented by both stores
// (store/pg and store); conformance tests in store/storetest/bots.go.
type BotStore interface {
	// ListBots returns the user's bots ordered by Sort then CreatedAt; archived
	// bots only when includeArchived.
	ListBots(ctx context.Context, userID string, includeArchived bool) ([]Bot, error)
	GetBot(ctx context.Context, userID, botID string) (Bot, error) // ErrNotFound
	// CreateBot fills ID, Handle (unique per user, derived from Name when
	// empty), timestamps and defaults. The first bot of a user becomes default.
	CreateBot(ctx context.Context, b Bot) (Bot, error)
	UpdateBot(ctx context.Context, userID, botID string, p BotPatch) (Bot, error)
	// DefaultBot returns the user's default bot, creating it from the legacy
	// agent profile (or "Synus") when the user has none. Idempotent.
	DefaultBot(ctx context.Context, userID string) (Bot, error)

	ListBotFolders(ctx context.Context, userID string) ([]BotFolder, error)
	SaveBotFolder(ctx context.Context, f BotFolder) (BotFolder, error) // creates when ID == ""
	DeleteBotFolder(ctx context.Context, userID, folderID string) error  // bots in it move to Unassigned
}
