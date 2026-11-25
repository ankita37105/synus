package orch

import (
	"strconv"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// The bot-to-bot loop guard (docs/specs/PHASE3-BOT-MESSAGING.md section 3) as
// pure functions, so every rule is table-tested without a store.

// GuardLimits are the loop guard thresholds.
type GuardLimits struct {
	// MaxHop is the highest hop a bot-started task may have (sender hop + 1 <= MaxHop).
	MaxHop int
	// PairMax links between one pair of bots (either direction) per PairWindow.
	PairMax    int
	PairWindow time.Duration
	// UserMax links per user per UserWindow.
	UserMax    int
	UserWindow time.Duration
}

// DefaultGuardLimits is hop 4, 6 per pair per 10 min, SYNUS_BOTMSG_HOURLY
// (default 60) per user per hour.
func DefaultGuardLimits() GuardLimits {
	return GuardLimits{
		MaxHop: 4, PairMax: 6, PairWindow: 10 * time.Minute,
		UserMax: envLimit("SYNUS_BOTMSG_HOURLY", 60, 1, 100000), UserWindow: time.Hour,
	}
}

// GuardIn is what the guard needs to know about one attempted message or reply.
type GuardIn struct {
	// SenderHop is the hop of the task that sends (a reply: the replying task).
	SenderHop int
	// PairCount and UserCount are the non-blocked links already recorded in the
	// pair / user windows (the attempted link is not included).
	PairCount int
	UserCount int
}

// GuardVerdict is the guard's answer.
type GuardVerdict struct {
	Allowed bool
	// Code is the contracts.Guard* code when refused.
	Code string
	// NewHop is the hop of the task the link would create.
	NewHop int
}

// Guard applies the hop, pair-rate and user-budget rules in that order.
func Guard(in GuardIn, lim GuardLimits) GuardVerdict {
	v := GuardVerdict{NewHop: in.SenderHop + 1}
	switch {
	case v.NewHop > lim.MaxHop:
		v.Code = contracts.GuardHopLimit
	case in.PairCount >= lim.PairMax:
		v.Code = contracts.GuardPairRate
	case in.UserCount >= lim.UserMax:
		v.Code = contracts.GuardHourlyBudget
	default:
		v.Allowed = true
	}
	return v
}

// GuardSentence is the human sentence of a guard line (also the line's content).
func GuardSentence(code string, lim GuardLimits) string {
	switch code {
	case contracts.GuardHopLimit:
		return "Stopped: bots handed this work to each other too many times in a row"
	case contracts.GuardPairRate:
		return "Stopped: these bots messaged each other " + itoa(lim.PairMax) + " times in " + minutes(lim.PairWindow)
	case contracts.GuardHourlyBudget:
		return "Stopped: your bots sent " + itoa(lim.UserMax) + " messages to each other in the last hour"
	case contracts.GuardReplyOfReply:
		return "A bot's answer to an answer does not wake anyone; the loop stops here"
	}
	return "Stopped by the bot loop guard"
}

func itoa(n int) string { return strconv.Itoa(n) }

func minutes(d time.Duration) string {
	m := int(d / time.Minute)
	if m == 1 {
		return "1 minute"
	}
	return itoa(m) + " minutes"
}

// AnswerPlan says what the end of a bot-started task does.
type AnswerPlan struct {
	// Wake: deliver the answer to the sender (steer its running task, else a new task).
	Wake bool
	// GuardCode, when set, is recorded as a guard line (reply_of_reply).
	GuardCode string
}

// PlanAnswer decides from the link that started the finished task:
//   - expect_reply=false: the answer is recorded (status answered) but wakes nobody;
//   - a reply link never wakes anyone (its answer is only shown); the
//     reply_of_reply guard line appears only when a wake was requested;
//   - a message link with expect_reply wakes the sender.
func PlanAnswer(l contracts.BotLink) AnswerPlan {
	switch {
	case l.Kind == contracts.BotLinkReply:
		if l.ExpectReply {
			return AnswerPlan{GuardCode: contracts.GuardReplyOfReply}
		}
		return AnswerPlan{}
	case !l.ExpectReply:
		return AnswerPlan{}
	}
	return AnswerPlan{Wake: true}
}
