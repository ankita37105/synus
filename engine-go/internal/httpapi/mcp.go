package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/review"
	"github.com/synus/hub/internal/wire"
)

// Hub MCP server: servers' agents reach the user's connector tools through
// POST /api/mcp (MCP Streamable HTTP, JSON responses, no server-initiated
// stream), authenticated with a per-node connector token. The user is derived
// from the token only, never from the request.

const (
	maxMCPRequest   = 1 << 20
	mcpApprovalWait = 5 * time.Minute
	mcpToolsTTL     = 30 * time.Second
	mcpToolsMaxKeys = 256
)

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// mcpTestHook, set only by tests, runs at the end of registerMCP so a test can
// swap the reviewer's model picker and budgets.
var mcpTestHook func(*server)

// mcpState is the per-server state of the MCP endpoint.
type mcpState struct {
	tokens *connectortools.Tokens

	approvalWait time.Duration // tests shorten it

	// reviewer is the bot reviewer (nil: reviewer off everywhere); nodeBudget
	// is how long POST /api/node/review may wait for it.
	reviewer   *review.Reviewer
	nodeBudget time.Duration
	nodeLim    Limiter

	mu    sync.Mutex
	cache map[string]mcpCacheEntry
	pend  map[string]*mcpPending // approval id -> waiter
}

type mcpCacheEntry struct {
	tools []connectortools.Tool
	exp   time.Time
}

type mcpPending struct {
	userID, taskID string
	ch             chan string // "approve" | "deny"
}

func (s *server) registerMCP(mux *http.ServeMux) {
	st := &mcpState{
		tokens:       s.deps.NodeTokens,
		approvalWait: mcpApprovalWait,
		cache:        map[string]mcpCacheEntry{},
		pend:         map[string]*mcpPending{},
		nodeBudget:   nodeReviewBudget,
		nodeLim:      newRateLimiter(240, time.Minute, nodeLLMRateKeys),
	}
	st.reviewer = review.New(hubReviewPicker{s})
	if st.tokens == nil {
		st.tokens = connectortools.NewTokens()
	}
	s.mcp = st
	if mcpTestHook != nil {
		mcpTestHook(s)
	}
	mux.HandleFunc("POST /api/mcp", s.handleMCP)
	mux.HandleFunc("GET /api/mcp", mcpNoStream)
	mux.HandleFunc("DELETE /api/mcp", mcpNoStream)
}

func mcpNoStream(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", "POST")
	writeErrCode(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST (no server-initiated stream)")
}

// resolveMCPApproval completes a pending approval raised by a connector tool
// call. It reports whether approvalID was such a pending approval of the user's
// task; the respond handler then must not forward it to the node.
func (s *server) resolveMCPApproval(userID, taskID, approvalID, decision string) bool {
	if s.cloud != nil && s.cloud.Respond(userID, taskID, approvalID, decision) {
		return true
	}
	st := s.mcp
	if st == nil {
		return false
	}
	st.mu.Lock()
	p, ok := st.pend[approvalID]
	if ok && p.userID == userID && p.taskID == taskID {
		delete(st.pend, approvalID)
	} else {
		ok = false
	}
	st.mu.Unlock()
	if ok {
		p.ch <- decision // buffered
	}
	return ok
}

// ---- JSON-RPC ----

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcErr         `json:"error,omitempty"`
}

func (r rpcReq) isNotification() bool { return len(r.ID) == 0 }

func rpcFail(id json.RawMessage, code int, msg string) *rpcResp {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResp{JSONRPC: "2.0", ID: id, Error: &rpcErr{Code: code, Message: msg}}
}

func (s *server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if s.deps.Connectors == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "connectors are not enabled on this hub")
		return
	}
	// DNS-rebinding guard from the MCP spec: servers' agents send no Origin.
	if r.Header.Get("Origin") != "" {
		writeErrCode(w, http.StatusForbidden, "forbidden", "browser origins are not allowed")
		return
	}
	tok, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok || tok == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="synus-mcp"`)
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing connector token")
		return
	}
	id, ok := s.mcp.tokens.Lookup(tok)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="synus-mcp", error="invalid_token"`)
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid connector token")
		return
	}
	if s.acct != nil {
		flags, err := s.acct.UserFlags(r.Context(), id.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not verify node owner")
			return
		}
		if flags.Suspended {
			writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
			return
		}
	}
	// The run's scoped token (the one the link writes per run) says which task
	// is asking; see mcpTask.
	ctx := context.WithValue(r.Context(), runTokenKey{}, strings.TrimSpace(r.Header.Get(runTokenHeader)))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMCPRequest))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, rpcFail(nil, -32600, "request too large"))
		return
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		writeJSON(w, http.StatusBadRequest, rpcFail(nil, -32700, "empty body"))
		return
	}
	if body[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(body, &batch); err != nil || len(batch) == 0 || len(batch) > 20 {
			writeJSON(w, http.StatusBadRequest, rpcFail(nil, -32600, "invalid batch"))
			return
		}
		out := make([]*rpcResp, 0, len(batch))
		for _, raw := range batch {
			if resp := s.mcpOne(ctx, id, raw); resp != nil {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	resp := s.mcpOne(ctx, id, body)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	status := http.StatusOK
	if resp.Error != nil && (resp.Error.Code == -32700 || resp.Error.Code == -32600) {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, resp)
}

// mcpOne handles one JSON-RPC message; nil means "no response" (notification
// or a client response we ignore).
func (s *server) mcpOne(ctx context.Context, id connectortools.NodeIdentity, raw json.RawMessage) *rpcResp {
	var req rpcReq
	if err := json.Unmarshal(raw, &req); err != nil {
		return rpcFail(nil, -32700, "parse error")
	}
	if req.JSONRPC != "2.0" {
		return rpcFail(req.ID, -32600, "invalid request: jsonrpc must be \"2.0\"")
	}
	if req.Method == "" {
		return nil // a response from the client: nothing to do
	}
	if req.isNotification() {
		return nil
	}
	ok := func(v any) *rpcResp { return &rpcResp{JSONRPC: "2.0", ID: req.ID, Result: v} }
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := mcpVersions[0]
		for _, v := range mcpVersions {
			if v == p.ProtocolVersion {
				ver = v
			}
		}
		return ok(map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": "synus-hub", "version": Version},
			"instructions":    "Tools for the user's connected accounts (Gmail, Calendar, Drive, GitHub, MCP servers). Tools that change something require the user's approval.",
		})
	case "ping":
		return ok(map[string]any{})
	case "tools/list":
		ts, err := s.mcpTools(connectors.WithUse(ctx, connectors.Use{NodeID: id.NodeID, Tool: "list_tools", Purpose: connectors.UseMCPCall}), id.UserID, false)
		if err != nil {
			return rpcFail(req.ID, -32603, "could not load connector tools")
		}
		ref := s.mcpTask(ctx, id.UserID, id.NodeID)
		task, have := ref.task, ref.have
		pol := s.botPolicyFor(ctx, id.UserID, id.NodeID, task, have)
		list := make([]map[string]any, 0, len(ts))
		for _, t := range ts {
			if pol != nil && pol.connAccess(t.ConnectorID) != contracts.ConnWrite && (pol.connAccess(t.ConnectorID) == contracts.ConnOff || t.SideEffect) {
				continue // off hides the connector, read hides its side-effect tools
			}
			list = append(list, map[string]any{
				"name": t.Name, "description": t.Description, "inputSchema": t.Params,
				"annotations": map[string]any{"readOnlyHint": !t.SideEffect},
			})
		}
		return ok(map[string]any{"tools": list})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			return rpcFail(req.ID, -32602, "invalid params: name is required")
		}
		if len(bytes.TrimSpace(p.Arguments)) > 0 && bytes.TrimSpace(p.Arguments)[0] != '{' && string(bytes.TrimSpace(p.Arguments)) != "null" {
			return rpcFail(req.ID, -32602, "invalid params: arguments must be an object")
		}
		ts, err := s.mcpTools(connectors.WithUse(ctx, connectors.Use{NodeID: id.NodeID, Tool: "list_tools", Purpose: connectors.UseMCPCall}), id.UserID, false)
		if err != nil {
			return rpcFail(req.ID, -32603, "could not load connector tools")
		}
		var tool *connectortools.Tool
		for i := range ts {
			if ts[i].Name == p.Name {
				tool = &ts[i]
				break
			}
		}
		if tool == nil {
			return rpcFail(req.ID, -32602, "unknown tool: "+clipStr(p.Name, 80))
		}
		return ok(s.mcpCall(ctx, id, *tool, p.Arguments))
	}
	return rpcFail(req.ID, -32601, "method not found")
}

func toolResult(text string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": isErr}
}

func clipStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// mcpTools returns the user's tools, cached briefly (building them lists every
// remote MCP server).
func (s *server) mcpTools(ctx context.Context, userID string, fresh bool) ([]connectortools.Tool, error) {
	st := s.mcp
	now := time.Now()
	st.mu.Lock()
	if e, ok := st.cache[userID]; ok && !fresh && now.Before(e.exp) {
		st.mu.Unlock()
		return e.tools, nil
	}
	st.mu.Unlock()
	ts, err := connectortools.ForUserWith(ctx, s.deps.Connectors, userID, s.deps.ConnectorToolOpts)
	if err != nil {
		return nil, err
	}
	st.mu.Lock()
	if len(st.cache) >= mcpToolsMaxKeys {
		st.cache = map[string]mcpCacheEntry{}
	}
	st.cache[userID] = mcpCacheEntry{tools: ts, exp: now.Add(mcpToolsTTL)}
	st.mu.Unlock()
	return ts, nil
}

// runTokenHeader carries the run's scoped token ("snl_s...", the per-run LLM
// token) so the hub knows WHICH task of the node is calling a tool.
const runTokenHeader = "X-Synus-Run-Token"

type runTokenKey struct{}

// mcpTaskRef is who a tool call is attributed to.
type mcpTaskRef struct {
	task contracts.Task
	have bool
	// ambiguous: the call cannot be tied to one task (several are running on the
	// node and no valid run token came with it, or the token was invalid).
	ambiguous bool
	// guessed: no token and several tasks run; the newest running one was used.
	guessed bool
}

// mcpTask attributes a tool call. A valid run token wins: its task (checked to
// be this node's and still running or waiting) is the caller. Without a token
// the node's newest running task is used (legacy; guessed when several run).
func (s *server) mcpTask(ctx context.Context, userID, nodeID string) mcpTaskRef {
	if tok, _ := ctx.Value(runTokenKey{}).(string); tok != "" {
		if c, ok := s.parseScopedLLMToken(tok, time.Now()); ok && c.User == userID && c.Node == nodeID {
			if t, err := s.deps.Store.GetTask(ctx, userID, c.Task); err == nil && t.NodeID == nodeID && t.UserID == userID &&
				(t.Status == contracts.TaskRunning || t.Status == contracts.TaskWaiting) {
				return mcpTaskRef{task: t, have: true}
			}
		}
		// A token that does not verify never falls back to a guess.
		return mcpTaskRef{ambiguous: true}
	}
	var live []contracts.Task
	for _, status := range []string{contracts.TaskRunning, contracts.TaskWaiting} {
		list, err := s.deps.Store.ListTasks(ctx, userID, status)
		if err != nil {
			continue
		}
		for _, t := range list {
			if t.NodeID == nodeID {
				live = append(live, t)
			}
		}
	}
	if len(live) == 0 {
		return mcpTaskRef{}
	}
	// No token (links that do not send one yet): keep the legacy attribution,
	// the node's newest running task, so busy servers keep working. Only a token
	// that fails to verify is refused.
	return mcpTaskRef{task: live[0], have: true, guessed: len(live) > 1}
}

// mcpCall runs a tool for a node's agent, asking the user first for
// side-effect tools.
func (s *server) mcpCall(ctx context.Context, id connectortools.NodeIdentity, tool connectortools.Tool, args json.RawMessage) map[string]any {
	// What runs is exactly what the user is shown: duplicate keys are refused
	// and the canonical re-encoding is both displayed and executed.
	canon, err := connectortools.CanonicalArgs(args)
	if err != nil {
		return toolResult(clipStr(err.Error(), 300), true)
	}
	args = canon
	ref := s.mcpTask(ctx, id.UserID, id.NodeID)
	task, haveTask := ref.task, ref.have
	if ref.ambiguous && tool.SideEffect {
		return toolResult("can't tell which task asked: several tasks are running on this server and no valid run token came with the call; try again from a single task", true)
	}
	// Purpose binding: keyd mints credentials only for (user, connector, this
	// server, this tool) and logs each use.
	ctx = connectors.WithUse(ctx, connectors.Use{NodeID: id.NodeID, Tool: tool.Name, TaskID: task.ID, Purpose: connectors.UseMCPCall})
	if pol := s.botPolicyFor(ctx, id.UserID, id.NodeID, task, haveTask); pol != nil {
		if why := pol.connectorRefusal(tool); why != "" {
			s.logReview(ctx, pol, contracts.ReviewEntry{Tool: tool.Name, Summary: "Use " + tool.Name, ArgsDigest: review.ArgsDigest(args),
				Verdict: contracts.VerdictDeny, Source: contracts.ReviewByConnector, Reason: why, Where: "hub"})
			return toolResult(why, true)
		}
	}
	if tool.SideEffect {
		if err := s.mcpApprove(ctx, id, task, haveTask, tool, args); err != nil {
			return toolResult(err.Error(), true)
		}
	}
	out, err := tool.Run(ctx, id.UserID, task.ID, args)
	if err != nil {
		return toolResult(clipStr(err.Error(), 2000), true)
	}
	return toolResult(out, false)
}

// mcpApprove first applies the user's permission rules (auto / hand_off), then
// emits an approval_request for the node's running task and blocks
// until the user decides via POST /api/tasks/{id}/respond (resolveMCPApproval),
// the wait expires, or the request is cancelled.
// connectorGate runs the hub decision for one side-effect connector call
// (user rules, the bot's block/allow lists, the reviewer, always-ask) for a
// node run (mcpApprove) or a cloud run (cloud.go). It returns ask=false and
// err=nil when the call may run now, err when it is refused, or ask=true with
// the card's summary and command when the user must decide.
func (s *server) connectorGate(ctx context.Context, id connectortools.NodeIdentity, task contracts.Task, haveTask bool, tool connectortools.Tool, args json.RawMessage) (ask bool, summary, command string, err error) {
	var rules []contracts.Rule
	if rs, err := s.deps.Store.GetRules(ctx, id.UserID); err == nil {
		rules = rs
	}
	pol := s.botPolicyFor(ctx, id.UserID, id.NodeID, task, haveTask)
	in := connectortools.DecideInput{Tool: tool.Name, Rules: rules}
	if pol != nil {
		in.Allow, in.Block = pol.rules.Allow, pol.rules.Block
	}
	dec := connectortools.DecideFor(in)
	digest := review.ArgsDigest(args)
	switch dec.Verdict {
	case connectortools.Blocked:
		s.logReview(ctx, pol, contracts.ReviewEntry{Tool: tool.Name, Summary: "Use " + tool.Name, ArgsDigest: digest, Verdict: contracts.VerdictDeny,
			Source: contracts.ReviewByBlockList, Reason: "on the block list: " + dec.Entry, Where: "hub"})
		return false, "", "", errors.New("this action is on the bot's block list: do not do it, tell the user what needs doing and let them do it")
	case connectortools.HandOff:
		return false, "", "", errors.New("the user's permission rules say they do this themselves: do not do it, tell the user what needs doing and let them do it")
	}
	// The reviewer (never loosened by Bypass): review mode checks calls that
	// would otherwise ask, strict mode also the ones already allowed.
	note := ""
	always := connectortools.AlwaysAsk(tool.Name)
	explicitAsk := dec.Verdict == connectortools.Ask && dec.Source == connectortools.SourceRule && !dec.AlwaysAsk
	mode := contracts.ReviewerOff
	if pol != nil {
		mode = pol.reviewerMode()
	}
	run := false
	if s.mcp.reviewer != nil && pol != nil {
		run = mode == contracts.ReviewerStrict || (mode == contracts.ReviewerReview && dec.Verdict == connectortools.Ask)
	}
	var promptErr error
	if run || dec.Verdict != connectortools.Auto {
		summary, command, _, promptErr = connectortools.ApprovalPrompt(ctx, tool, id.UserID, args)
	}
	if run {
		line := summary
		if promptErr != nil {
			line = "Use " + tool.Name
		}
		v := s.mcp.reviewer.Review(ctx, pol.reviewRequest(tool.Name, line, args))
		entry := contracts.ReviewEntry{Tool: tool.Name, Summary: line, ArgsDigest: digest, Verdict: v.Verdict, Source: reviewSource(v),
			Reason: v.Reason, Model: v.Model, Where: "hub"}
		switch v.Verdict {
		case contracts.VerdictDeny:
			s.logReview(ctx, pol, entry)
			return false, "", "", errors.New("the bot's reviewer refused this call (" + v.Reason + "): do not do it, tell the user")
		case contracts.VerdictApprove:
			s.logReview(ctx, pol, entry)
			if dec.Verdict == connectortools.Auto {
				return false, "", "", nil
			}
			if !always && !explicitAsk {
				return false, "", "", nil
			}
		default:
			s.logReview(ctx, pol, entry)
			note = " Reviewer: " + v.Reason
		}
	} else if dec.Verdict == connectortools.Auto {
		return false, "", "", nil
	}
	if always && note == "" {
		note = " Asked every time: it sends, publishes, pays or deletes."
	}
	if promptErr != nil {
		return false, "", "", promptErr // too large to show in full: denied
	}
	if note != "" {
		summary = clipRunes(strings.TrimSuffix(summary, "?"), 200) + "?" + clipRunes(note, 250)
	}
	return true, summary, command, nil
}

func (s *server) mcpApprove(ctx context.Context, id connectortools.NodeIdentity, task contracts.Task, haveTask bool, tool connectortools.Tool, args json.RawMessage) error {
	ask, summary, command, err := s.connectorGate(ctx, id, task, haveTask, tool, args)
	if err != nil || !ask {
		return err
	}
	if !haveTask || s.deps.Link == nil {
		return errors.New("approval required: this action needs the user's approval but no running task on this server can ask for it")
	}
	st := s.mcp
	apID := randomID("mcp")
	p := &mcpPending{userID: id.UserID, taskID: task.ID, ch: make(chan string, 1)}
	st.mu.Lock()
	st.pend[apID] = p
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.pend, apID)
		st.mu.Unlock()
	}()
	s.deps.Link.Emit(ctx, id.UserID, task.ThreadID, wire.KindApproval, map[string]any{
		"task_id":     task.ID,
		"approval_id": apID,
		"summary":     summary,
		"command":     command,
	})
	timer := time.NewTimer(st.approvalWait)
	defer timer.Stop()
	select {
	case d := <-p.ch:
		if d == "approve" {
			return nil
		}
		return errors.New("approval denied by the user")
	case <-timer.C:
		return errors.New("approval required: the user did not respond in time")
	case <-ctx.Done():
		return errors.New("approval required: request cancelled")
	}
}
