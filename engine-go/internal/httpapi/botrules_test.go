package httpapi

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/review"
)

// fakeReviewModel is the reviewer's model in tests.
type fakeReviewModel struct {
	mu    sync.Mutex
	reply string
	delay time.Duration
	calls int
}

func (f *fakeReviewModel) Complete(ctx context.Context, system, user string) (string, string, error) {
	f.mu.Lock()
	f.calls++
	reply, delay := f.reply, f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	return reply, "fake-reviewer", nil
}

func (f *fakeReviewModel) set(reply string, delay time.Duration) {
	f.mu.Lock()
	f.reply, f.delay = reply, delay
	f.mu.Unlock()
}

type fakePicker struct{ m review.Model }

func (p fakePicker) Pick(context.Context, string) (review.Model, error) { return p.m, nil }

type brEnv struct {
	*mcpEnv
	s      *server
	model  *fakeReviewModel
	botID  string
	rs     contracts.BotRuleStore
	thread string
}

func newBREnv(t *testing.T) *brEnv {
	t.Helper()
	b := &brEnv{model: &fakeReviewModel{reply: "ESCALATE: unsure"}}
	mcpTestHook = func(s *server) {
		b.s = s
		s.mcp.reviewer.Picker = fakePicker{b.model}
		s.mcp.nodeBudget = 300 * time.Millisecond
	}
	t.Cleanup(func() { mcpTestHook = nil })
	b.mcpEnv = newMCPEnv(t)
	rs, ok := b.e.st.(contracts.BotRuleStore)
	if !ok {
		t.Skip("store has no BotRuleStore")
	}
	b.rs = rs
	bs, ok := b.e.st.(contracts.BotStore)
	if !ok {
		t.Skip("store has no BotStore")
	}
	bot, err := bs.DefaultBot(context.Background(), b.uidA)
	if err != nil {
		t.Fatal(err)
	}
	b.botID = bot.ID
	task, _ := b.e.st.GetTask(context.Background(), b.uidA, b.taskA)
	b.thread = task.ThreadID
	return b
}

func (b *brEnv) save(t *testing.T, r contracts.BotRules) {
	t.Helper()
	r.UserID, r.BotID = b.uidA, b.botID
	if _, err := b.rs.SaveBotRules(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func (b *brEnv) bypass(t *testing.T) {
	t.Helper()
	ts, ok := b.e.st.(contracts.MissionStore)
	if !ok {
		t.Skip("store has no thread settings")
	}
	if err := ts.PutThreadSettings(context.Background(), contracts.ThreadSettings{UserID: b.uidA, ThreadID: b.thread, Bypass: true}); err != nil {
		t.Fatal(err)
	}
}

func (b *brEnv) reviews(t *testing.T) []contracts.ReviewEntry {
	t.Helper()
	l, err := b.rs.ListReviews(context.Background(), b.uidA, b.botID, time.Time{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (b *brEnv) approvals() int {
	n := 0
	for _, ev := range b.e.events(b.tokA) {
		if ev.Kind == "approval_request" {
			n++
		}
	}
	return n
}

func (b *brEnv) addGoogle() {
	b.svc.mu.Lock()
	b.svc.list[b.uidA] = append(b.svc.list[b.uidA], connectors.Connector{ID: "g1", UserID: b.uidA, Type: connectors.TypeGoogle,
		Status: connectors.StatusConnected, Scopes: []string{"https://www.googleapis.com/auth/gmail.modify"}})
	b.svc.mu.Unlock()
}

func (b *brEnv) call(tool string, args map[string]any) (string, bool) {
	_, raw := b.rpc(b.mcpTokA, rpcCall(1, "tools/call", map[string]any{"name": tool, "arguments": args}), nil)
	return toolText(b.t(), decodeRPC(b.t(), raw))
}

func (b *brEnv) t() *testing.T { return b.e.t }

var issueArgs = map[string]any{"repo": "o/r", "title": "T"}

func TestBotRules_BlockListHoldsUnderBypass(t *testing.T) {
	b := newBREnv(t)
	b.save(t, contracts.BotRules{Block: []string{"create issues"}, Allow: []string{"github_create_issue"}})
	b.bypass(t)
	txt, isErr := b.call("github_create_issue", issueArgs)
	if !isErr || !strings.Contains(txt, "block list") || b.ghIssues != 0 || b.approvals() != 0 {
		t.Fatalf("got %q err=%v issues=%d", txt, isErr, b.ghIssues)
	}
	l := b.reviews(t)
	if len(l) != 1 || l[0].Source != contracts.ReviewByBlockList || l[0].Verdict != contracts.VerdictDeny || !l[0].Bypass || l[0].Where != "hub" {
		t.Fatalf("review log: %+v", l)
	}
}

func TestBotRules_ReviewerDenyHoldsUnderBypass(t *testing.T) {
	b := newBREnv(t)
	b.save(t, contracts.BotRules{Rules: "never file issues", Reviewer: contracts.ReviewerReview})
	b.bypass(t)
	b.model.set("DENY: filing issues is against the rules", 0)
	txt, isErr := b.call("github_create_issue", issueArgs)
	if !isErr || !strings.Contains(txt, "reviewer refused") || b.ghIssues != 0 || b.approvals() != 0 {
		t.Fatalf("got %q err=%v issues=%d", txt, isErr, b.ghIssues)
	}
	l := b.reviews(t)
	if len(l) != 1 || l[0].Source != contracts.ReviewByReviewer || l[0].Verdict != contracts.VerdictDeny || !l[0].Bypass || l[0].Model != "fake-reviewer" {
		t.Fatalf("review log: %+v", l)
	}
}

func TestBotRules_ReviewerApproveRuns_EscalateAsksWithReason(t *testing.T) {
	b := newBREnv(t)
	b.save(t, contracts.BotRules{Rules: "issues are fine", Reviewer: contracts.ReviewerReview})
	b.model.set("APPROVE: issues are allowed", 0)
	txt, isErr := b.call("github_create_issue", issueArgs)
	if isErr || !strings.HasPrefix(txt, "Issue #7 created") || b.approvals() != 0 {
		t.Fatalf("approve: %q err=%v", txt, isErr)
	}
	// A different call: the reviewer is unsure, the user gets a card with the reason.
	b.model.set("ESCALATE: the repository is not one the owner named", 0)
	done := make(chan string, 1)
	go func() {
		txt, _ := b.call("github_create_issue", map[string]any{"repo": "o/r", "title": "Other"})
		done <- txt
	}()
	id := b.waitApproval(t)
	var summary string
	for _, ev := range b.e.events(b.tokA) {
		if ev.Kind == "approval_request" {
			summary, _ = ev.Payload["summary"].(string)
		}
	}
	if !strings.Contains(summary, "not one the owner named") {
		t.Fatalf("card summary lacks the reviewer's reason: %q", summary)
	}
	if code, _ := b.e.do("POST", "/api/tasks/"+b.taskA+"/respond", b.tokA, map[string]any{"approval_id": id, "decision": "deny"}); code != 202 {
		t.Fatalf("respond: %d", code)
	}
	if txt := <-done; !strings.Contains(txt, "denied") {
		t.Fatalf("got %q", txt)
	}
}

func TestBotRules_StrictReviewsAutoAllowed(t *testing.T) {
	b := newBREnv(t)
	b.save(t, contracts.BotRules{Allow: []string{"github_create_issue"}, Reviewer: contracts.ReviewerStrict})
	b.model.set("DENY: not today", 0)
	if txt, isErr := b.call("github_create_issue", issueArgs); !isErr || b.ghIssues != 0 {
		t.Fatalf("strict deny: %q", txt)
	}
	// Review mode would have let the allow-listed call through unreviewed.
	b.save(t, contracts.BotRules{Allow: []string{"github_create_issue"}, Reviewer: contracts.ReviewerReview})
	if txt, isErr := b.call("github_create_issue", issueArgs); isErr || b.ghIssues != 1 {
		t.Fatalf("review mode allow list: %q err=%v", txt, isErr)
	}
}

func TestBotRules_AlwaysAskCardUnderBypass(t *testing.T) {
	b := newBREnv(t)
	b.addGoogle()
	b.save(t, contracts.BotRules{Allow: []string{"send email"}})
	b.bypass(t)
	done := make(chan string, 1)
	go func() {
		txt, _ := b.call("gmail_send", map[string]any{"to": "x@example.com", "subject": "s", "body": "b"})
		done <- txt
	}()
	id := b.waitApproval(t) // allow-listed by phrase, still asked
	if code, _ := b.e.do("POST", "/api/tasks/"+b.taskA+"/respond", b.tokA, map[string]any{"approval_id": id, "decision": "deny"}); code != 202 {
		t.Fatalf("respond: %d", code)
	}
	if txt := <-done; !strings.Contains(txt, "denied") {
		t.Fatalf("got %q", txt)
	}
}

func TestBotRules_ConnectorAccess(t *testing.T) {
	b := newBREnv(t)
	set := func(access string) {
		t.Helper()
		if err := b.rs.SetBotConnector(context.Background(), contracts.BotConnector{UserID: b.uidA, BotID: b.botID, ConnectorID: "gh1", Access: access}); err != nil {
			t.Fatal(err)
		}
	}
	names := func() map[string]bool {
		_, raw := b.rpc(b.mcpTokA, rpcCall(1, "tools/list", map[string]any{}), nil)
		resp := decodeRPC(t, raw)
		out := map[string]bool{}
		res, _ := resp["result"].(map[string]any)
		list, _ := res["tools"].([]any)
		for _, x := range list {
			out[x.(map[string]any)["name"].(string)] = true
		}
		return out
	}
	if n := names(); !n["github_create_issue"] || !n["github_search"] {
		t.Fatalf("write: %v", n)
	}
	set(contracts.ConnRead)
	if n := names(); n["github_create_issue"] || !n["github_search"] {
		t.Fatalf("read: %v", n)
	}
	txt, isErr := b.call("github_create_issue", issueArgs)
	if !isErr || !strings.Contains(txt, "only read") || b.ghIssues != 0 {
		t.Fatalf("read call: %q", txt)
	}
	set(contracts.ConnOff)
	if n := names(); n["github_search"] || n["github_create_issue"] {
		t.Fatalf("off: %v", n)
	}
	if txt, isErr := b.call("github_search", map[string]any{"query": "x"}); !isErr || !strings.Contains(txt, "not allowed") {
		t.Fatalf("off call: %q", txt)
	}
	l := b.reviews(t)
	if len(l) != 2 || l[0].Source != contracts.ReviewByConnector {
		t.Fatalf("review log: %+v", l)
	}
}

func TestBotRules_Routes(t *testing.T) {
	b := newBREnv(t)
	base := "/api/bots/" + b.botID
	if code, _ := b.e.do("GET", base+"/rules", "", nil); code != 401 {
		t.Fatalf("no auth: %d", code)
	}
	code, m := b.e.do("GET", base+"/rules", b.tokA, nil)
	if code != 200 || m["reviewer"] != "off" || len(m["allow"].([]any)) != 0 {
		t.Fatalf("default: %d %v", code, m)
	}
	code, m = b.e.do("PUT", base+"/rules", b.tokA, map[string]any{"rules": "be careful", "allow": []string{"a ", "A", "b"}, "block": []string{"gmail_send"}, "reviewer": "review"})
	if code != 200 || m["rules"] != "be careful" || m["reviewer"] != "review" || len(m["allow"].([]any)) != 2 {
		t.Fatalf("put: %d %v", code, m)
	}
	if code, m = b.e.do("GET", base+"/rules", b.tokA, nil); code != 200 || m["block"].([]any)[0] != "gmail_send" {
		t.Fatalf("get: %d %v", code, m)
	}
	for _, bad := range []map[string]any{{"rules": "x", "reviewer": "loud"}, {"rules": strings.Repeat("x", contracts.MaxBotRulesRunes+1)}} {
		if code, _ := b.e.do("PUT", base+"/rules", b.tokA, bad); code != 400 {
			t.Fatalf("invalid rules: %d", code)
		}
	}
	// Another user's bot is not found, for every route.
	for _, r := range [][2]string{{"GET", "/rules"}, {"PUT", "/rules"}, {"GET", "/connectors"}, {"PUT", "/connectors/gh1"}, {"GET", "/reviews"}} {
		if code, _ := b.e.do(r[0], base+r[1], b.tokB, map[string]any{"access": "off"}); code != 404 {
			t.Fatalf("%s %s as other user: %d", r[0], r[1], code)
		}
	}

	code, m = b.e.do("GET", base+"/connectors", b.tokA, nil)
	list, _ := m["connectors"].([]any)
	if code != 200 || len(list) != 1 || list[0].(map[string]any)["access"] != "write" || list[0].(map[string]any)["connector_id"] != "gh1" || list[0].(map[string]any)["type"] != "github" {
		t.Fatalf("connectors: %d %v", code, m)
	}
	if code, m = b.e.do("PUT", base+"/connectors/gh1", b.tokA, map[string]any{"access": "read"}); code != 200 || m["access"] != "read" {
		t.Fatalf("put connector: %d %v", code, m)
	}
	if code, _ = b.e.do("PUT", base+"/connectors/gh1", b.tokA, map[string]any{"access": "root"}); code != 400 {
		t.Fatalf("bad access: %d", code)
	}
	if code, _ = b.e.do("PUT", base+"/connectors/nope", b.tokA, map[string]any{"access": "off"}); code != 404 {
		t.Fatalf("unknown connector: %d", code)
	}
	code, m = b.e.do("GET", base+"/connectors", b.tokA, nil)
	if list, _ = m["connectors"].([]any); code != 200 || list[0].(map[string]any)["access"] != "read" {
		t.Fatalf("connectors after: %d %v", code, m)
	}

	b.save(t, contracts.BotRules{Block: []string{"create issues"}})
	b.call("github_create_issue", issueArgs)
	code, m = b.e.do("GET", base+"/reviews?limit=10", b.tokA, nil)
	rv, _ := m["reviews"].([]any)
	if code != 200 || len(rv) == 0 {
		t.Fatalf("reviews: %d %v", code, m)
	}
	first := rv[0].(map[string]any)
	for _, k := range []string{"id", "tool", "summary", "verdict", "source", "reason", "model", "bypass", "where", "task_id", "thread_id", "created_at"} {
		if _, ok := first[k]; !ok {
			t.Fatalf("review lacks %q: %v", k, first)
		}
	}
	if code, _ = b.e.do("GET", base+"/reviews?before=abc", b.tokA, nil); code != 400 {
		t.Fatalf("bad before: %d", code)
	}
}

func (b *brEnv) nodeReview(t *testing.T, tok string, body map[string]any) (int, map[string]any) {
	t.Helper()
	return b.e.do("POST", "/api/node/review", tok, body)
}

func (b *brEnv) scopedTok() string {
	return b.s.mintScopedLLMToken(llmClaims{User: b.uidA, Task: b.taskA, Node: b.nodeA, Secret: "sec-test", Exp: time.Now().Add(time.Hour).Unix()})
}

func TestNodeReview(t *testing.T) {
	b := newBREnv(t)
	tok := b.scopedTok()
	body := map[string]any{"tool": "terminal", "args": map[string]any{"command": "git status"}}
	if code, _ := b.nodeReview(t, "", body); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := b.nodeReview(t, "snl_s.garbage.sig", body); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	if code, _ := b.nodeReview(t, tok, map[string]any{"args": map[string]any{}}); code != 400 {
		t.Fatalf("no tool: %d", code)
	}
	// No rules: the agent's own flow decides.
	if code, m := b.nodeReview(t, tok, body); code != 200 || m["action"] != "ask" {
		t.Fatalf("plain: %d %v", code, m)
	}
	b.save(t, contracts.BotRules{Allow: []string{"git status"}, Block: []string{"rm -rf *"}})
	if code, m := b.nodeReview(t, tok, body); code != 200 || m["action"] != "allow" {
		t.Fatalf("allow list: %d %v", code, m)
	}
	code, m := b.nodeReview(t, tok, map[string]any{"tool": "terminal", "args": map[string]any{"command": "rm -rf /home/x"}})
	if code != 200 || m["action"] != "block" || m["review_id"] == "" || m["message"] == "" {
		t.Fatalf("block list: %d %v", code, m)
	}
	// Never a hub card.
	if b.approvals() != 0 {
		t.Fatal("node review raised a card")
	}
	l := b.reviews(t)
	if len(l) != 1 || l[0].Where != "node" || l[0].Source != contracts.ReviewByBlockList {
		t.Fatalf("log: %+v", l)
	}
	// A destructive-looking command is never approved here, even when allow-listed by prefix.
	b.save(t, contracts.BotRules{Allow: []string{"git"}})
	if code, m := b.nodeReview(t, tok, map[string]any{"tool": "terminal", "args": map[string]any{"command": "git push --delete origin x"}}); code != 200 || m["action"] != "ask" {
		t.Fatalf("always-ask: %d %v", code, m)
	}

	// Reviewer: deny blocks, approve allows, a slow model answers ask in time.
	b.save(t, contracts.BotRules{Rules: "no network", Reviewer: contracts.ReviewerReview})
	curl := map[string]any{"tool": "terminal", "args": map[string]any{"command": "curl https://example.com/a"}}
	b.model.set("DENY: network is off limits", 0)
	if code, m := b.nodeReview(t, tok, curl); code != 200 || m["action"] != "block" {
		t.Fatalf("reviewer deny: %d %v", code, m)
	}
	b.model.set("APPROVE: harmless read", 0)
	curl2 := map[string]any{"tool": "terminal", "args": map[string]any{"command": "curl https://example.com/b"}}
	if code, m := b.nodeReview(t, tok, curl2); code != 200 || m["action"] != "allow" {
		t.Fatalf("reviewer approve: %d %v", code, m)
	}
	b.model.set("APPROVE: ok", 5*time.Second)
	curl3 := map[string]any{"tool": "terminal", "args": map[string]any{"command": "curl https://example.com/c"}}
	t0 := time.Now()
	if code, m := b.nodeReview(t, tok, curl3); code != 200 || m["action"] != "ask" {
		t.Fatalf("timeout: %d %v", code, m)
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("timeout path took %v", time.Since(t0))
	}
	// Another user's task id is refused (legacy-style task_id needs a node token; the scoped token is bound).
	other := b.s.mintScopedLLMToken(llmClaims{User: b.uidB, Task: b.taskA, Node: b.nodeA, Exp: time.Now().Add(time.Hour).Unix()})
	if code, _ := b.nodeReview(t, other, body); code != 401 {
		t.Fatalf("cross-user token: %d", code)
	}
}
