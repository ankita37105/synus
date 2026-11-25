package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/review"
)

// POST /api/node/review: the agent's pre_tool_call hook asks the hub whether a
// risky call of a node tool (terminal, file writes...) is fine for the bot the
// node's task runs as. Best effort: the node waits at most ~2 s and fails open.
//
//	body  {tool, args (object), summary?, task_id?}
//	reply {action: "allow"|"block"|"ask", message, review_id}
//
// allow: the hub approves (allow list or reviewer); block: refuse (block list or
// reviewer deny); ask: the hub has no opinion, the agent's normal approval
// flow decides. This endpoint never raises a hub approval card.

// nodeReviewBudget is the reviewer's time here (the node waits 2 s).
const nodeReviewBudget = 1800 * time.Millisecond

const maxNodeReviewBody = 256 << 10

type nodeReviewIn struct {
	Tool    string          `json:"tool"`
	Args    json.RawMessage `json:"args"`
	Summary string          `json:"summary"`
	TaskID  string          `json:"task_id"`
}

type nodeReviewOut struct {
	Action   string `json:"action"`
	Message  string `json:"message"`
	ReviewID string `json:"review_id"`
}

func (s *server) handleNodeReview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tok, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok {
		tok = strings.TrimSpace(r.Header.Get("x-api-key"))
	}
	if tok == "" || len(tok) > maxScopedTokenLen {
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing model token")
		return
	}
	var in nodeReviewIn
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxNodeReviewBody))
	if err != nil {
		writeErrCode(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
		return
	}
	if err := json.Unmarshal(b, &in); err != nil || strings.TrimSpace(in.Tool) == "" || len(in.Tool) > 200 {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "body must be {tool, args, summary?, task_id?}")
		return
	}
	now := time.Now()
	var node contracts.Node
	var task contracts.Task
	haveTask := false
	if strings.HasPrefix(tok, scopedTokenPrefix) {
		cl, ok := s.parseScopedLLMToken(tok, now)
		if !ok {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		t, err := s.deps.Store.GetTask(ctx, cl.User, cl.Task)
		if err != nil || t.NodeID != cl.Node || t.UserID != cl.User {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		n, err := s.deps.Store.GetNode(ctx, cl.User, cl.Node)
		if err != nil {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		node, task, haveTask = n, t, true
	} else {
		if len(tok) > 256 {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		th, ok := s.parseLLMToken(tok)
		if !ok {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		n, err := s.deps.Store.NodeByTokenHash(ctx, th)
		if err != nil {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		node = n
		id := strings.TrimSpace(r.Header.Get("X-Synus-Task-Id"))
		if id == "" {
			id = strings.TrimSpace(in.TaskID)
		}
		if id != "" {
			t, err := s.deps.Store.GetTask(ctx, n.UserID, id)
			if err != nil || t.NodeID != n.ID {
				writeErrCode(w, http.StatusForbidden, "task_not_on_node", "that task does not belong to this server")
				return
			}
			task, haveTask = t, true
		}
	}
	if s.acct != nil {
		flags, err := s.acct.UserFlags(ctx, node.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not verify node owner")
			return
		}
		if flags.Suspended {
			writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
			return
		}
	}
	if lim := s.mcp.nodeLim; lim != nil && !lim.Allow("node:"+node.ID) {
		w.Header().Set("Retry-After", "10")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many review requests from this server")
		return
	}
	if !haveTask {
		ref := s.mcpTask(ctx, node.UserID, node.ID)
		task, haveTask = ref.task, ref.have
	}
	writeJSON(w, http.StatusOK, s.nodeReview(ctx, node, task, haveTask, in))
}

// nodeText is the command line of a node tool call ("command", "cmd" or "text").
func nodeText(args json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, k := range []string{"command", "cmd", "script", "text"} {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// nodeAlwaysAsk reports a node call that sends, publishes, pays, deletes or
// merges (by tool name or by a word of its command). Such calls are never
// approved here: the agent's own approval flow keeps deciding them.
func nodeAlwaysAsk(tool, text string) bool {
	if connectortools.AlwaysAsk(tool) {
		return true
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		switch w {
		case "send", "sendmail", "publish", "pay", "charge", "transfer", "delete", "remove", "rm", "rmdir", "merge", "destroy", "drop":
			return true
		}
	}
	return false
}

func (s *server) nodeReview(ctx context.Context, node contracts.Node, task contracts.Task, haveTask bool, in nodeReviewIn) nodeReviewOut {
	ask := nodeReviewOut{Action: "ask"}
	pol := s.botPolicyFor(ctx, node.UserID, node.ID, task, haveTask)
	if pol == nil {
		return ask
	}
	args := json.RawMessage(`{}`)
	if a := strings.TrimSpace(string(in.Args)); a != "" && a != "null" {
		if c, err := connectortools.CanonicalArgs(in.Args); err == nil {
			args = c
		} else {
			args = in.Args
			if !json.Valid(args) {
				args = json.RawMessage(`{}`)
			}
		}
	}
	text := nodeText(args)
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		summary = "Use " + in.Tool
		if text != "" {
			summary += ": " + text
		}
	}
	digest := review.ArgsDigest(args)
	var rules []contracts.Rule
	if rs, err := s.deps.Store.GetRules(ctx, node.UserID); err == nil {
		rules = rs
	}
	dec := connectortools.DecideFor(connectortools.DecideInput{Tool: in.Tool, Rules: rules, Allow: pol.rules.Allow, Block: pol.rules.Block, Text: text})
	entry := contracts.ReviewEntry{Tool: in.Tool, Summary: summary, ArgsDigest: digest, Where: "node"}
	always := nodeAlwaysAsk(in.Tool, text)
	switch dec.Verdict {
	case connectortools.Blocked:
		entry.Verdict, entry.Source, entry.Reason = contracts.VerdictDeny, contracts.ReviewByBlockList, "on the block list: "+dec.Entry
		id := s.logReview(ctx, pol, entry)
		return nodeReviewOut{Action: "block", Message: "This action is on the bot's block list: do not do it. Tell the user what needs doing and let them do it.", ReviewID: id}
	case connectortools.HandOff:
		return nodeReviewOut{Action: "block", Message: "The user's permission rules say they do this themselves: do not do it, tell the user what needs doing."}
	}
	mode := pol.reviewerMode()
	run := s.mcp.reviewer != nil && (mode == contracts.ReviewerStrict || (mode == contracts.ReviewerReview && dec.Verdict == connectortools.Ask))
	if run {
		rq := pol.reviewRequest(in.Tool, summary, args)
		var v review.Verdict
		if cv, ok := s.mcp.reviewer.Cached(rq); ok {
			v = cv
		} else {
			budget := s.mcp.nodeBudget
			if budget <= 0 {
				budget = nodeReviewBudget
			}
			rctx, cancel := context.WithTimeout(ctx, budget)
			v = s.mcp.reviewer.Review(rctx, rq)
			cancel()
		}
		entry.Verdict, entry.Source, entry.Reason, entry.Model = v.Verdict, reviewSource(v), v.Reason, v.Model
		id := s.logReview(ctx, pol, entry)
		switch v.Verdict {
		case contracts.VerdictDeny:
			return nodeReviewOut{Action: "block", Message: "The bot's reviewer refused this call (" + v.Reason + "): do not do it, tell the user.", ReviewID: id}
		case contracts.VerdictApprove:
			if !always && !(dec.Verdict == connectortools.Ask && dec.Source == connectortools.SourceRule) {
				return nodeReviewOut{Action: "allow", Message: "Approved by the bot's reviewer: " + v.Reason, ReviewID: id}
			}
		}
		return nodeReviewOut{Action: "ask", Message: v.Reason, ReviewID: id}
	}
	if dec.Verdict == connectortools.Auto && !always {
		return nodeReviewOut{Action: "allow", Message: "Allowed by the bot's allow list."}
	}
	return ask
}
