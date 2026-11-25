package contracts

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Per-bot rules, reviewer, connector access and the review log (Phase 4 of
// the bot-first plan). Implemented by both stores (store/pg and store);
// conformance tests in store/storetest/botrules.go.
//
// BotRuleStore is OPTIONAL like MemoryStore: callers type-assert
//
//	rs, ok := st.(contracts.BotRuleStore)
//
// and behave as before (no rules, reviewer off, every connector usable) when
// the store does not implement it.
//
// Enforcement is hard only on the hub: connector calls (httpapi/mcp.go via
// connectortools.Decide) and the approvals.deny floor compiled into the
// agent config. The node's pre_tool_call hook (/api/node/review) is
// best-effort: it fails open when the hub is slow or unreachable.

// Reviewer modes (BotRules.Reviewer). "" is read as ReviewerOff.
const (
	ReviewerOff    = "off"    // no second check (default)
	ReviewerReview = "review" // risky calls not already decided are reviewed
	ReviewerStrict = "strict" // every risky call is reviewed, even auto-allowed ones
)

// ValidReviewer reports whether m is a reviewer mode ("" counts as off).
func ValidReviewer(m string) bool {
	switch m {
	case "", ReviewerOff, ReviewerReview, ReviewerStrict:
		return true
	}
	return false
}

// Connector access for one bot (BotConnector.Access). A connector with no row
// for a bot is ConnWrite (the pre-Phase-4 behaviour: every bot may use it).
const (
	ConnOff   = "off"   // the bot does not see the connector's tools at all
	ConnRead  = "read"  // read-only tools only; side-effect tools are refused
	ConnWrite = "write" // every tool (side effects still go through approvals)
)

// ValidConnAccess reports whether a is a connector access level.
func ValidConnAccess(a string) bool {
	switch a {
	case ConnOff, ConnRead, ConnWrite:
		return true
	}
	return false
}

// Limits enforced by the stores (ErrBotRulesInvalid beyond them).
const (
	MaxBotRulesRunes  = 4000 // BotRules.Rules
	MaxBotListEntries = 50   // len(Allow), len(Block)
	MaxBotListRunes   = 200  // one Allow/Block entry
)

// BotRules is a bot's standing rules. The zero value (no row) means: no
// rules, empty lists, reviewer off.
type BotRules struct {
	UserID string
	BotID  string
	// Rules is free text ("never email anyone outside example.com"). It is
	// given to the bot as part of its brief and, when the reviewer is on, to
	// the reviewer as the policy to check calls against.
	Rules string
	// Allow / Block are tool or action names ("gmail_send", "send email",
	// "github__create_pull_request", "rm -rf *"). Matching follows
	// connectortools.Decide (tool name or a known action phrase). Block always
	// wins, also under Bypass. Entries are trimmed, de-duplicated, order kept.
	Allow     []string
	Block     []string
	Reviewer  string // Reviewer*
	UpdatedAt time.Time
}

// NormList trims, drops empties, de-duplicates (case-insensitive) and keeps
// order. Stores apply it on save.
func NormList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		k := strings.ToLower(s)
		if s == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	return out
}

// BotConnector is one bot's access to one of the user's connectors
// (ConnectorID = connectors.Connector.ID).
type BotConnector struct {
	UserID      string
	BotID       string
	ConnectorID string
	Access      string // Conn*
	UpdatedAt   time.Time
}

// Review verdicts (ReviewEntry.Verdict).
const (
	VerdictApprove  = "approve"  // the call may run (subject to always-ask classes)
	VerdictDeny     = "deny"     // the call is refused
	VerdictEscalate = "escalate" // the user decides (an approval card)
)

// Review sources (ReviewEntry.Source): what produced the verdict.
const (
	ReviewByBlockList = "block_list"
	ReviewByAllowList = "allow_list"
	ReviewByConnector = "connector_access"
	ReviewByReviewer  = "reviewer"
	ReviewByCache     = "cache"
	ReviewByUser      = "user"
)

// ReviewEntry is one row of the review log: a decision about one risky call
// of a bot. Times are UTC.
type ReviewEntry struct {
	ID         string
	UserID     string
	BotID      string
	TaskID     string
	ThreadID   string
	NodeID     string
	Tool       string // tool name ("gmail_send", "terminal")
	Summary    string // one-line human summary of the call (<= 300 runes)
	ArgsDigest string // sha256 hex of the canonical args (cache key)
	Verdict    string // Verdict*
	Source     string // ReviewBy*
	Reason     string // short reason shown in the "Reviewed" list (<= 500 runes)
	Model      string // reviewer model ("" when no model was asked)
	Bypass     bool   // the chat had Bypass on
	Where      string // "hub" (connector call) | "node" (pre_tool_call hook)
	CreatedAt  time.Time
}

// BotRuleStore persists rules, connector access and the review log. Every
// method is owner scoped: a bot that is not the user's is ErrNotFound.
type BotRuleStore interface {
	// GetBotRules returns the bot's rules; the zero BotRules (with UserID,
	// BotID and Reviewer = ReviewerOff filled) when none were saved.
	GetBotRules(ctx context.Context, userID, botID string) (BotRules, error)
	// SaveBotRules replaces the bot's rules (lists normalised with NormList,
	// "" reviewer stored as off). ErrBotRulesInvalid beyond the limits or for an
	// unknown reviewer mode.
	SaveBotRules(ctx context.Context, r BotRules) (BotRules, error)

	// ListBotConnectors returns the bot's explicit rows (connectors without a
	// row are ConnWrite).
	ListBotConnectors(ctx context.Context, userID, botID string) ([]BotConnector, error)
	// SetBotConnector upserts one row; Access ConnWrite deletes the row (back
	// to the default). ErrBotRulesInvalid for an unknown access level.
	SetBotConnector(ctx context.Context, c BotConnector) error

	// AddReview appends to the review log and returns the new id.
	AddReview(ctx context.Context, e ReviewEntry) (string, error)
	// ListReviews returns the bot's newest entries first, before the cursor
	// (exclusive; zero = from the newest). limit <= 0 means 50, capped at 200.
	ListReviews(ctx context.Context, userID, botID string, before time.Time, limit int) ([]ReviewEntry, error)
	// PruneReviews deletes entries older than cutoff (all users); returns count.
	PruneReviews(ctx context.Context, cutoff time.Time) (int, error)
}

// ErrBotRulesInvalid: rules, a list, a reviewer mode or a connector access
// level is out of bounds (HTTP 400).
var ErrBotRulesInvalid = errors.New("store: invalid bot rules")
