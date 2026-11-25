package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/review"
	"github.com/synus/hub/internal/wire"
)

// Per-bot policy on the hub (Phase 4): connector access, block / allow lists,
// the reviewer and the review log. See the design note's decision order. The
// MCP endpoint (mcp.go) and POST /api/node/review (botrules_node.go) share it.

// botPolicy is one bot's policy for one call.
type botPolicy struct {
	rs       contracts.BotRuleStore
	userID   string
	botID    string
	botName  string
	rules    contracts.BotRules
	access   map[string]string // connector id -> contracts.Conn*
	bypass   bool
	task     contracts.Task
	haveTask bool
	nodeID   string
}

// connAccess is the bot's access to a connector (write when no row).
func (p *botPolicy) connAccess(connectorID string) string {
	if a, ok := p.access[connectorID]; ok && contracts.ValidConnAccess(a) {
		return a
	}
	return contracts.ConnWrite
}

// reviewerMode is the bot's reviewer mode ("" and unknown read as off).
func (p *botPolicy) reviewerMode() string {
	switch p.rules.Reviewer {
	case contracts.ReviewerReview, contracts.ReviewerStrict:
		return p.rules.Reviewer
	}
	return contracts.ReviewerOff
}

// botIDForTask is the bot a task runs as: the task's, else its thread's, else
// the user's default bot. "" when bots are not available.
func (s *server) botIDForTask(ctx context.Context, userID string, task contracts.Task, haveTask bool) string {
	if haveTask {
		if task.BotID != "" {
			return task.BotID
		}
		if task.ThreadID != "" {
			if t, err := s.deps.Store.GetThread(ctx, userID, task.ThreadID); err == nil {
				return s.threadBotID(ctx, userID, t)
			}
		}
	}
	return s.defaultBotID(ctx, userID)
}

// botPolicyFor loads the policy of the bot a node's current task runs as. nil
// when the store has no BotRuleStore or no bot can be resolved (the old
// behaviour applies then).
func (s *server) botPolicyFor(ctx context.Context, userID, nodeID string, task contracts.Task, haveTask bool) *botPolicy {
	rs, ok := s.deps.Store.(contracts.BotRuleStore)
	if !ok {
		return nil
	}
	botID := s.botIDForTask(ctx, userID, task, haveTask)
	if botID == "" {
		return nil
	}
	rules, err := rs.GetBotRules(ctx, userID, botID)
	if err != nil {
		log.Printf("httpapi: bot rules %s: %v", botID, err)
		return nil
	}
	p := &botPolicy{rs: rs, userID: userID, botID: botID, rules: rules, access: map[string]string{}, task: task, haveTask: haveTask, nodeID: nodeID}
	if cs, err := rs.ListBotConnectors(ctx, userID, botID); err == nil {
		for _, c := range cs {
			p.access[c.ConnectorID] = c.Access
		}
	}
	if bs, ok := s.botStore(); ok {
		if b, err := bs.GetBot(ctx, userID, botID); err == nil {
			p.botName = b.Name
		}
	}
	if haveTask && task.ThreadID != "" && s.orch != nil {
		p.bypass = s.orch.ThreadApprovals(ctx, userID, task.ThreadID) == wire.ApprovalsBypass
	}
	return p
}

// logReview appends to the review log and returns the entry id ("" when it
// could not be written; logging never changes a decision).
func (s *server) logReview(ctx context.Context, p *botPolicy, e contracts.ReviewEntry) string {
	if p == nil || p.rs == nil {
		return ""
	}
	e.UserID, e.BotID, e.NodeID, e.Bypass = p.userID, p.botID, p.nodeID, p.bypass
	if p.haveTask {
		e.TaskID, e.ThreadID = p.task.ID, p.task.ThreadID
	}
	e.Summary = clipRunes(oneLineStr(e.Summary), 300)
	e.Reason = clipRunes(oneLineStr(e.Reason), 500)
	// The log must not depend on the (possibly cancelled) request.
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	id, err := p.rs.AddReview(lctx, e)
	if err != nil {
		log.Printf("httpapi: review log: %v", err)
		return ""
	}
	return id
}

func oneLineStr(s string) string { return strings.Join(strings.Fields(s), " ") }

// ---- reviewer model (Auto router) ----

// hubReviewPicker picks the reviewer's model from the user's hub-stored keys
// with the Auto router in "fast" mode on a short text, so a fast, cheap model
// is preferred. The next best model on another key is the failover.
type hubReviewPicker struct{ s *server }

func (p hubReviewPicker) Pick(ctx context.Context, userID string) (review.Model, error) {
	s := p.s
	if s.deps.HubKeys == nil || s.deps.Store == nil {
		return nil, review.ErrNoModel
	}
	pick, ok := s.autoModel(ctx, userID, cloudMsg{content: "check one tool call against rules", mode: "fast"})
	if !ok {
		return nil, review.ErrNoModel
	}
	chain := append([]cloudagent.Fallback{pick.Fallback}, pick.rest...)
	if len(chain) > 2 {
		chain = chain[:2]
	}
	return &llmReviewModel{chain: chain}, nil
}

// llmReviewModel asks the first model of the chain and fails over once.
type llmReviewModel struct{ chain []cloudagent.Fallback }

func (m *llmReviewModel) Complete(ctx context.Context, system, user string) (string, string, error) {
	var lastErr error
	for _, f := range m.chain {
		if f.Client == nil {
			continue
		}
		text, err := completeOnce(ctx, f.Client, f.Model, system, user)
		if err == nil && strings.TrimSpace(text) != "" {
			return text, f.Model, nil
		}
		if err == nil {
			err = errors.New("empty reply")
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = review.ErrNoModel
	}
	return "", "", lastErr
}

// completeOnce runs one short, deterministic completion.
func completeOnce(ctx context.Context, c llm.Client, model, system, user string) (string, error) {
	zero := 0.0
	req := llm.Request{
		Model: model, MaxTokens: 400, Temperature: &zero,
		Messages: []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: user}},
	}
	discard := func(llm.Delta) error { return nil }
	msg, _, err := c.Stream(ctx, req, discard)
	if err != nil && llm.UnsupportedParam(err) {
		req.Temperature = nil // reasoning models refuse a temperature
		msg, _, err = c.Stream(ctx, req, discard)
	}
	if err != nil {
		return "", err
	}
	return msg.Content, nil
}

// reviewRequest builds the reviewer's input for a call.
func (p *botPolicy) reviewRequest(tool, summary string, args json.RawMessage) review.Request {
	return review.Request{UserID: p.userID, BotID: p.botID, BotName: p.botName, Rules: p.rules.Rules,
		Tool: tool, Summary: summary, Args: args, Mode: p.reviewerMode()}
}

// reviewSource is the review-log source of a reviewer verdict.
func reviewSource(v review.Verdict) string {
	if v.Cached {
		return contracts.ReviewByCache
	}
	return contracts.ReviewByReviewer
}

// connectorRefusal returns why the bot may not use the tool, "" when it may.
func (p *botPolicy) connectorRefusal(tool connectortools.Tool) string {
	switch p.connAccess(tool.ConnectorID) {
	case contracts.ConnOff:
		return "this bot is not allowed to use that connector (turned off in the bot's settings): do not use it, tell the user"
	case contracts.ConnRead:
		if tool.SideEffect {
			return "this bot may only read from that connector (read-only in the bot's settings): do not change anything there, tell the user"
		}
	}
	return ""
}
