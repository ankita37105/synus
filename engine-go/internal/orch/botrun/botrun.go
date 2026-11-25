// Package botrun is the per-run bot identity and DM rollover logic shared by the
// node run path (orch.buildRun) and the cloud agent (Phase 1, "bots as the core
// object"). It only depends on contracts and wire so both can import it.
//
// Rollover: a bot's chat is not its memory. When the part of a thread's
// transcript since the last rollover grows past ~60K tokens, or the thread was
// idle for more than 6 h, the next top-level run starts a fresh agent session
// (wire.RunData.FreshSession) seeded with a rolling summary, the last 20
// messages and recalled memory, instead of the whole transcript. This
// generalises link/internal/link/cyclesession.go (missions: 59K -> 250K token
// stall).
//
// Rollover points are derived from the transcript itself (a deterministic walk
// over message sizes and gaps), so they survive hub restarts without a stored
// "epoch started at" marker.
package botrun

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Sizes.
const (
	// KeepMessages is how many recent messages a fresh session gets verbatim.
	KeepMessages = 20
	// MaxPreambleInstructions caps the instructions in the old-link preamble.
	MaxPreambleInstructions = 1500
	// MaxSummaryChars caps the rolling thread summary.
	MaxSummaryChars = 4000
	// MaxPreviewChars caps Thread.LastPreview.
	MaxPreviewChars = 140
	// maxInstructions caps run.bot.instructions (Bot.Instructions is <= 8000).
	maxInstructions = 8000

	// KindThreadRollover is the sync event kind of a DM rollover (alias of
	// wire.KindThreadRollover).
	KindThreadRollover = wire.KindThreadRollover

	defaultRolloverTokens = 60000
	defaultRolloverIdle   = 6 * time.Hour
)

// ---- identity ----

// Resolve returns the bot a task speaks as: the task's bot, else the thread's,
// else the user's default bot. ok=false when the store has no bots (old store)
// or nothing could be read; callers then keep the legacy behaviour.
func Resolve(ctx context.Context, st any, userID, taskBotID, threadBotID string) (contracts.Bot, bool) {
	bs, ok := st.(contracts.BotStore)
	if !ok || userID == "" {
		return contracts.Bot{}, false
	}
	for _, id := range []string{taskBotID, threadBotID} {
		if id == "" {
			continue
		}
		if b, err := bs.GetBot(ctx, userID, id); err == nil {
			return b, true
		}
	}
	b, err := bs.DefaultBot(ctx, userID)
	if err != nil {
		return contracts.Bot{}, false
	}
	return b, true
}

// RunBot is run.bot for b (summary filled by the caller on a fresh session).
func RunBot(b contracts.Bot) *wire.RunBot {
	return &wire.RunBot{ID: b.ID, Handle: oneLine(b.Handle, 64), Name: oneLine(b.Name, 40), Label: oneLine(b.Label, 24),
		Instructions: clipRunes(strings.TrimSpace(b.Instructions), maxInstructions)}
}

// NeedsIdentity reports whether a run on an old node (no CapBots) must tell the model who it is.
// Every named bot does, the default one too: live testing showed the name an old node has in
// SOUL.md does not hold (model providers can inject their own identity). Only the stock default
// ("Synus", no instructions) is left alone.
func NeedsIdentity(b contracts.Bot) bool {
	name := strings.TrimSpace(b.Name)
	return !b.IsDefault || strings.TrimSpace(b.Instructions) != "" || (name != "" && name != "Synus")
}

// Preamble is the identity line prepended to the last user message for a node
// that does not understand run.bot (no wire.CapBots). "" when not needed.
func Preamble(b contracts.Bot) string {
	if !NeedsIdentity(b) {
		return ""
	}
	name := oneLine(b.Name, 40)
	if name == "" {
		name = "Synus"
	}
	var sb strings.Builder
	sb.WriteString("[You are ")
	sb.WriteString(name)
	if l := oneLine(b.Label, 24); l != "" {
		sb.WriteString(", ")
		sb.WriteString(l)
	}
	sb.WriteString(". In this chat your name is ")
	sb.WriteString(name)
	sb.WriteString(": use it, not any other agent name from your setup.")
	if ins := clipRunes(strings.TrimSpace(b.Instructions), MaxPreambleInstructions); ins != "" {
		sb.WriteString(" Follow these instructions from the user:\n<<<\n")
		sb.WriteString(ins)
		sb.WriteString("\n>>>")
	}
	sb.WriteString("]")
	return sb.String()
}

// PrependPreamble puts pre in front of the last user message (no-op when pre
// or the messages are empty).
func PrependPreamble(msgs []wire.ChatMessage, pre string) {
	if pre == "" {
		return
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			msgs[i].Content = pre + "\n\n" + msgs[i].Content
			return
		}
	}
}

// ---- rollover ----

// Policy is when a thread rolls to a fresh session. Zero fields disable that rule.
type Policy struct {
	Tokens int           // estimated tokens since the last rollover
	Idle   time.Duration // gap before the new message
}

// DefaultPolicy is ~60K tokens or 6 h idle, overridable with
// SYNUS_DM_ROLLOVER_TOKENS (integer; 0 disables) and SYNUS_DM_ROLLOVER_IDLE
// (Go duration such as "6h", or whole hours; 0 disables).
func DefaultPolicy() Policy {
	p := Policy{Tokens: defaultRolloverTokens, Idle: defaultRolloverIdle}
	if v := strings.TrimSpace(os.Getenv("SYNUS_DM_ROLLOVER_TOKENS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			p.Tokens = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SYNUS_DM_ROLLOVER_IDLE")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			p.Idle = d
		} else if h, err := strconv.Atoi(v); err == nil && h >= 0 {
			p.Idle = time.Duration(h) * time.Hour
		}
	}
	return p
}

// Decision is the rollover verdict for a transcript whose last message is the
// one the run answers.
type Decision struct {
	Fresh  bool   // the run starts a fresh session
	Reason string // "tokens" | "idle" when Fresh
	// EpochStart is the index where the current session's messages begin
	// (len-1 when Fresh: only the new message is in the new session).
	EpochStart int
	// PrevStart is where the session being closed began (when Fresh).
	PrevStart int
}

// EstimateTokens is the rough token count of a message (4 bytes per token).
func EstimateTokens(m contracts.Message) int { return (len(m.Content) + 3) / 4 }

// Decide walks msgs (oldest first) and places rollover points: before a
// message that follows a gap > Idle, or that would push the current session
// past Tokens. Fresh reports whether such a point falls on the last message.
func Decide(msgs []contracts.Message, p Policy) Decision {
	last := len(msgs) - 1
	start, acc := 0, 0
	for i, m := range msgs {
		tok := EstimateTokens(m)
		if i > start {
			reason := ""
			prev := msgs[i-1].CreatedAt
			if p.Idle > 0 && !prev.IsZero() && !m.CreatedAt.IsZero() && m.CreatedAt.Sub(prev) > p.Idle {
				reason = "idle"
			} else if p.Tokens > 0 && acc+tok > p.Tokens {
				reason = "tokens"
			}
			if reason != "" {
				if i == last {
					return Decision{Fresh: true, Reason: reason, EpochStart: i, PrevStart: start}
				}
				start, acc = i, 0
			}
		}
		acc += tok
	}
	if last < 0 {
		return Decision{}
	}
	return Decision{EpochStart: start, PrevStart: start}
}

// Tail returns the messages a session starting at epochStart is seeded with:
// the last KeepMessages up to epochStart plus everything after it.
func Tail[T any](msgs []T, epochStart int) []T {
	from := epochStart + 1 - KeepMessages
	if from < 0 {
		from = 0
	}
	if from > len(msgs) {
		from = len(msgs)
	}
	return msgs[from:]
}

// TaskReader reads tasks (contracts.Store satisfies it).
type TaskReader interface {
	GetTask(ctx context.Context, userID, taskID string) (contracts.Task, error)
}

const (
	maxSummaryTasks    = 6
	maxSummaryRequests = 8
	maxSummaryLookups  = 30 // tasks read at most per summary
)

// Summary is the rolling hand-over for a fresh session: the previous thread
// summary, then the stored summaries of the closing session's most recent
// tasks (node-written task_summary, no model call), then its earlier user
// requests when no task summary exists. old is the closing session's
// messages, oldest first; its last `shown` messages stay in the fresh
// session verbatim (Tail), so they are not repeated as requests.
func Summary(ctx context.Context, st TaskReader, userID, prior string, old []contracts.Message, shown int) string {
	var sb strings.Builder
	if p := strings.TrimSpace(prior); p != "" {
		sb.WriteString("Earlier:\n")
		sb.WriteString(clipRunes(p, MaxSummaryChars/2))
		sb.WriteString("\n")
	}
	var work []string
	seen := map[string]bool{}
	if st != nil {
		for i := len(old) - 1; i >= 0 && len(work) < maxSummaryTasks && len(seen) < maxSummaryLookups; i-- {
			id := old[i].TaskID
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			t, err := st.GetTask(ctx, userID, id)
			if err != nil || strings.TrimSpace(t.Summary) == "" {
				continue
			}
			line := "- "
			if title := oneLine(t.Title, 80); title != "" {
				line += title + ": "
			}
			work = append(work, line+oneLine(t.Summary, 400))
		}
	}
	if len(work) > 0 {
		sb.WriteString("Recent work in this chat (newest first):\n")
		sb.WriteString(strings.Join(work, "\n"))
		sb.WriteString("\n")
	} else {
		var reqs []string
		for i := len(old) - 1 - max(shown, 0); i >= 0 && len(reqs) < maxSummaryRequests; i-- {
			if old[i].Role == "user" {
				if s := oneLine(old[i].Content, 200); s != "" {
					reqs = append(reqs, "- "+s)
				}
			}
		}
		if len(reqs) > 0 {
			sb.WriteString("Earlier requests in this chat (newest first):\n")
			sb.WriteString(strings.Join(reqs, "\n"))
			sb.WriteString("\n")
		}
	}
	return clipRunes(strings.TrimSpace(sb.String()), MaxSummaryChars)
}

// ---- optional store methods ----

// SessionSetter persists a rollover on the thread (Thread.SessionEpoch and
// Thread.Summary). Stores without it keep the thread row unchanged; the run
// still gets the summary. Part of contracts.ThreadStore; kept as an optional
// interface so narrow test fakes need not implement it.
type SessionSetter interface {
	SetThreadSession(ctx context.Context, userID, threadID string, epoch int, summary string) error
}

// PreviewSetter persists Thread.LastPreview (part of contracts.ThreadStore).
type PreviewSetter interface {
	SetThreadPreview(ctx context.Context, userID, threadID, preview string) error
}

// RollThread records a rollover (when the store supports it) and returns the
// new epoch.
func RollThread(ctx context.Context, st any, userID string, th contracts.Thread, summary string) int {
	epoch := th.SessionEpoch + 1
	if ss, ok := st.(SessionSetter); ok {
		_ = ss.SetThreadSession(ctx, userID, th.ID, epoch, summary)
	}
	return epoch
}

// SetPreview stores the sidebar preview of a saved message (when supported).
func SetPreview(ctx context.Context, st any, userID, threadID, content string) {
	ps, ok := st.(PreviewSetter)
	if !ok || threadID == "" {
		return
	}
	if p := Preview(content); p != "" {
		_ = ps.SetThreadPreview(ctx, userID, threadID, p) // best effort
	}
}

// Preview is the one-line, ~140 char preview of a message.
func Preview(content string) string {
	s := strings.Join(strings.Fields(content), " ")
	if utf8.RuneCountInString(s) > MaxPreviewChars {
		s = string([]rune(s)[:MaxPreviewChars-1]) + "…"
	}
	return s
}

// ---- helpers ----

func oneLine(s string, n int) string {
	return clipRunes(strings.Join(strings.Fields(s), " "), n)
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
