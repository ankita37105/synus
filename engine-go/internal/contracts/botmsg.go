package contracts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Bot-to-bot messaging and channels (Phase 3, docs/specs/PHASE3-BOT-MESSAGING.md).
// Hub-mediated: a bot's message to another bot is a bot_links row plus a task
// for the target; the answer travels back as a second (kind=reply) link.

// ErrChannelFull is returned by AddChannelMember at MaxChannelMembers.
var ErrChannelFull = errors.New("store: channel is full")

// Limits.
const (
	// MaxChannelMembers is the bot cap of one channel.
	MaxChannelMembers = 6
	// MaxBotLinkText caps BotLink.Text (runes).
	MaxBotLinkText = 8000
)

// BotLink kinds.
const (
	BotLinkMessage = "message" // a bot asked another bot something
	BotLinkReply   = "reply"   // the target's answer going back
)

// BotLink statuses.
const (
	BotLinkSent      = "sent"      // recorded, the target task is being started
	BotLinkDelivered = "delivered" // the target task exists / the steer was acked
	BotLinkAnswered  = "answered"  // the target finished; its answer was recorded
	BotLinkBlocked   = "blocked"   // refused by the loop guard (Reason = the code)
)

// Loop guard codes (BotLink.Reason of a blocked link, SystemLine.Code).
const (
	GuardHopLimit     = "hop_limit"
	GuardPairRate     = "pair_rate"
	GuardHourlyBudget = "hourly_budget"
	GuardReplyOfReply = "reply_of_reply"
	GuardUnreachable  = "bot_unreachable" // the target bot's server is offline / no server is ready
	GuardSelfMessage  = "self_message"
	GuardBotNotFound  = "bot_not_found"
	GuardInvalidReq   = "invalid_request"
	GuardNotAvailable = "not_available"
)

// ChannelMember is one bot in a channel (a thread with kind "channel").
type ChannelMember struct {
	ThreadID string
	UserID   string
	BotID    string
	IsLead   bool
	Sort     int
	JoinedAt time.Time
}

// BotLink is one bot-to-bot message or reply.
type BotLink struct {
	ID           string
	UserID       string
	RequestKey   string // "" = none; unique per user otherwise
	FromBotID    string
	ToBotID      string
	FromTaskID   string
	ToTaskID     string
	FromThreadID string
	ToThreadID   string
	Kind         string // BotLinkMessage | BotLinkReply
	ParentLinkID string // the link a reply answers
	Hop          int    // hop of the task this link created
	ExpectReply  bool
	Status       string // BotLinkSent ...
	Reason       string
	Text         string // clipped to MaxBotLinkText runes
	CreatedAt    time.Time
}

// BotLinkPatch updates the non-nil fields of a link.
type BotLinkPatch struct {
	Status     *string
	ToTaskID   *string
	ToThreadID *string
	Reason     *string
}

// BotMsgStore persists channel rosters and bot links. Implemented by both
// stores; conformance tests in store/storetest/botmsg.go.
type BotMsgStore interface {
	// ListChannelMembers returns the channel's bots, lead first, then by sort and join order.
	ListChannelMembers(ctx context.Context, userID, threadID string) ([]ChannelMember, error)
	// AddChannelMember adds a bot (idempotent for an existing member). The first
	// member becomes lead. ErrChannelFull at MaxChannelMembers.
	AddChannelMember(ctx context.Context, m ChannelMember) (ChannelMember, error)
	// RemoveChannelMember removes a bot; when it was the lead the next member becomes lead.
	// ErrNotFound when it is not a member.
	RemoveChannelMember(ctx context.Context, userID, threadID, botID string) error
	// SetChannelLead makes botID the only lead. ErrNotFound when it is not a member.
	SetChannelLead(ctx context.Context, userID, threadID, botID string) error
	// ListChannelsForBot returns the ids of the channel threads the bot is in.
	ListChannelsForBot(ctx context.Context, userID, botID string) ([]string, error)
	// SetThreadTitle renames a thread (channels). ErrNotFound when absent.
	SetThreadTitle(ctx context.Context, userID, threadID, title string) error
	// SetThreadBot sets the thread's bot (a channel's lead). ErrNotFound when absent.
	SetThreadBot(ctx context.Context, userID, threadID, botID string) error

	// CreateBotLink inserts l (ID, CreatedAt and Text clipping are filled). A
	// non-empty RequestKey already used by the user returns that existing row with dup=true.
	CreateBotLink(ctx context.Context, l BotLink) (link BotLink, dup bool, err error)
	// FindBotLinkByKey returns the user's link with this request key; ErrNotFound.
	FindBotLinkByKey(ctx context.Context, userID, requestKey string) (BotLink, error)
	GetBotLink(ctx context.Context, userID, linkID string) (BotLink, error) // ErrNotFound
	UpdateBotLink(ctx context.Context, userID, linkID string, p BotLinkPatch) (BotLink, error)
	// CountBotLinksPair counts the non-blocked links between a and b (either
	// direction) created at or after since.
	CountBotLinksPair(ctx context.Context, userID, a, b string, since time.Time) (int, error)
	// CountBotLinksUser counts the user's non-blocked links created at or after since.
	CountBotLinksUser(ctx context.Context, userID string, since time.Time) (int, error)
	// ListBotLinksForTask returns the links whose from_task_id or to_task_id is taskID, oldest first.
	ListBotLinksForTask(ctx context.Context, userID, taskID string) ([]BotLink, error)
	// ListExchange returns the root link and every link below it (parent chain), oldest first.
	ListExchange(ctx context.Context, userID, rootLinkID string) ([]BotLink, error)
	// ListBotLinksBetween returns the links between bots a and b in either direction
	// (blocked ones included), oldest first, at most the newest limit (<= 0: 500).
	ListBotLinksBetween(ctx context.Context, userID, a, b string, limit int) ([]BotLink, error)
}

// ClipLinkText is the stored form of BotLink.Text.
func ClipLinkText(s string) string {
	if r := []rune(s); len(r) > MaxBotLinkText {
		return string(r[:MaxBotLinkText])
	}
	return s
}

// ---- system lines (messages.meta) ----

// System line kinds (SystemLine.Line).
const (
	LineMessaged    = "messaged"
	LineMessageFrom = "message_from"
	LineExchange    = "exchange"
	LineGuard       = "guard"
	LineJoined      = "joined"
	LineLeft        = "left"
	LineLead        = "lead"
	LinePicked      = "picked"
)

// SystemLine is the JSON in Message.Meta of a timeline line.
type SystemLine struct {
	Line   string   `json:"line"`
	Bots   []string `json:"bots,omitempty"`
	LinkID string   `json:"link_id,omitempty"`
	Text   string   `json:"text,omitempty"`
	Code   string   `json:"code,omitempty"`
	Count  int      `json:"count,omitempty"`
}

// Meta renders l as Message.Meta.
func (l SystemLine) Meta() string {
	b, err := json.Marshal(l)
	if err != nil {
		return ""
	}
	return string(b)
}

// ParseSystemLine reads Message.Meta; ok is false when it is not a system line.
func ParseSystemLine(meta string) (SystemLine, bool) {
	if strings.TrimSpace(meta) == "" {
		return SystemLine{}, false
	}
	var l SystemLine
	if json.Unmarshal([]byte(meta), &l) != nil || l.Line == "" || l.Line == LineRoutineCreated || l.Line == LineRoutineRan {
		return SystemLine{}, false
	}
	return l, true
}

// ---- what the cloud agent and the node API call (orch.Orch implements it) ----

// BotMessageIn is one bot-to-bot message.
type BotMessageIn struct {
	UserID string
	// Sender is the task whose bot is speaking; its BotID and Hop apply.
	Sender      Task
	To          string // handle or id
	Text        string
	ExpectReply bool
	RequestID   string
}

// BotMessageOut is the result of a sent message.
type BotMessageOut struct {
	Status string // "sent" | "duplicate"
	LinkID string
	TaskID string // the target's task
}

// BotInfo is one row of list_bots.
type BotInfo struct {
	ID        string `json:"id"`
	Handle    string `json:"handle"`
	Name      string `json:"name"`
	Label     string `json:"label"`
	Self      bool   `json:"self"`
	InChannel bool   `json:"in_channel"`
	Lead      bool   `json:"lead"`
}

// Codes of create_bot refusals (BotMsgError.Code); field errors use the
// BotFieldError codes (invalid_name, invalid_label, invalid_instructions).
const (
	GuardBotLimit  = "too_many_bots" // the user's 200-bot cap
	GuardRunBotCap = "run_bot_cap"   // MaxBotCreatesPerRun in one run
)

// MaxBotCreatesPerRun caps the bots one agent run may create.
const MaxBotCreatesPerRun = 8

// BotCreateIn is one create_bot call.
type BotCreateIn struct {
	UserID string
	// SenderTask is the run asking for the bot: its node places the new bot, its
	// chat's Bypass setting is inherited, and its id scopes idempotency and the cap.
	SenderTask   Task
	Name         string
	Label        string // role chip
	Instructions string
	Task         string // optional first task, sent with message_bot semantics (reply expected)
	RequestID    string
	// Template is an optional gallery template slug: the bot starts from that
	// template (its instructions, skills, role and look); Name, Label and
	// Instructions, when given, override or extend it.
	Template string
}

// BotCreateOut is the result of create_bot.
type BotCreateOut struct {
	Bot       Bot
	Duplicate bool   // the same request_id already created this bot
	Delivered bool   // the first task was sent
	TaskID    string // the new bot's task, when delivered
	// TaskErr is why the first task could not be sent (the bot exists anyway).
	TaskErr string
}

// BotMessenger is what the cloud agent's message_bot / list_bots / create_bot
// tools call. Errors are *BotMsgError for refusals.
type BotMessenger interface {
	MessageBot(ctx context.Context, in BotMessageIn) (BotMessageOut, error)
	ListBotsFor(ctx context.Context, userID string, sender Task) ([]BotInfo, error)
	CreateBotFor(ctx context.Context, in BotCreateIn) (BotCreateOut, error)
}

// BotMsgError is a refusal of MessageBot with a stable code (see the Guard* constants).
type BotMsgError struct {
	Status  int
	Code    string
	Message string
}

func (e *BotMsgError) Error() string { return e.Code + ": " + e.Message }
