package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
)

type mcpFakeSvc struct {
	mu     sync.Mutex
	list   map[string][]connectors.Connector
	audits []string
}

func (f *mcpFakeSvc) List(_ context.Context, u string) ([]connectors.Connector, error) {
	return f.list[u], nil
}
func (f *mcpFakeSvc) AccessToken(_ context.Context, u, id string) (connectors.Token, error) {
	return connectors.Token{AccessToken: "tok-" + u}, nil
}
func (f *mcpFakeSvc) MCPSecret(context.Context, string, string) (string, error) { return "", nil }
func (f *mcpFakeSvc) ByType(context.Context, string, string) ([]connectors.Connector, error) {
	return nil, nil
}
func (f *mcpFakeSvc) Audit(_ context.Context, u, c, tool, task string) {
	f.mu.Lock()
	f.audits = append(f.audits, u+"|"+c+"|"+tool+"|"+task)
	f.mu.Unlock()
}

type mcpEnv struct {
	e        *e2e
	svc      *mcpFakeSvc
	tokens   *connectortools.Tokens
	gh       *httptest.Server
	tokA     string
	tokB     string
	uidA     string
	uidB     string
	nodeA    string
	taskA    string
	mcpTokA  string
	mcpTokB  string
	ghIssues int
}

func newMCPEnv(t *testing.T) *mcpEnv {
	t.Helper()
	m := &mcpEnv{svc: &mcpFakeSvc{list: map[string][]connectors.Connector{}}, tokens: connectortools.NewTokens()}
	mux := http.NewServeMux()
	mux.HandleFunc("/search/repositories", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"total_count":1,"items":[{"full_name":"o/r","description":"d","stargazers_count":1,"html_url":"https://github.com/o/r"}]}`)
	})
	mux.HandleFunc("/repos/o/r/contents/big.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"type":"file","encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 100000))))
	})
	mux.HandleFunc("/repos/o/r/issues", func(w http.ResponseWriter, r *http.Request) {
		m.ghIssues++
		fmt.Fprint(w, `{"number":7,"html_url":"https://github.com/o/r/issues/7"}`)
	})
	m.gh = httptest.NewServer(mux)
	t.Cleanup(m.gh.Close)

	m.e = newE2E(t, e2eOpts{tweak: func(d *Deps) {
		d.Connectors = m.svc
		d.NodeTokens = m.tokens
		d.ConnectorToolOpts = connectortools.Options{GitHubBase: m.gh.URL}
	}})
	m.tokA = m.e.user("a@example.com")
	m.tokB = m.e.user("b@example.com")
	m.uidA, m.uidB = userIDOf(t, m.e, m.tokA), userIDOf(t, m.e, m.tokB)
	m.svc.list[m.uidA] = []connectors.Connector{{ID: "gh1", UserID: m.uidA, Type: connectors.TypeGitHub, Status: connectors.StatusConnected}}
	// B has no connectors.

	ctx := context.Background()
	nodeA, err := m.e.st.CreateNode(ctx, contracts.Node{UserID: m.uidA, Name: "a-vps", Status: contracts.NodeStatusOnline})
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := m.e.st.CreateNode(ctx, contracts.Node{UserID: m.uidB, Name: "b-vps", Status: contracts.NodeStatusOnline})
	if err != nil {
		t.Fatal(err)
	}
	m.nodeA = nodeA.ID
	m.mcpTokA, _ = m.tokens.IssueNodeToken(ctx, m.uidA, nodeA.ID)
	m.mcpTokB, _ = m.tokens.IssueNodeToken(ctx, m.uidB, nodeB.ID)

	code, th := m.e.do("POST", "/api/threads", m.tokA, map[string]any{"title": "t"})
	if code != 201 {
		t.Fatalf("thread: %d %v", code, th)
	}
	threadID, _ := th["id"].(string)
	if threadID == "" {
		threadID, _ = th["thread"].(map[string]any)["id"].(string)
	}
	task, err := m.e.st.CreateTask(ctx, contracts.Task{UserID: m.uidA, ThreadID: threadID, NodeID: nodeA.ID, Status: contracts.TaskRunning, Title: "work"})
	if err != nil {
		t.Fatal(err)
	}
	m.taskA = task.ID
	return m
}

func (m *mcpEnv) rpc(tok string, body any, hdr map[string]string) (int, []byte) {
	m.e.t.Helper()
	var rd []byte
	switch b := body.(type) {
	case string:
		rd = []byte(b)
	default:
		rd, _ = json.Marshal(b)
	}
	req, _ := http.NewRequest("POST", m.e.ts.URL+"/api/mcp", bytes.NewReader(rd))
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		m.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func rpcCall(id int, method string, params any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
}

func decodeRPC(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not json: %s", b)
	}
	return m
}

func toolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	c := res["content"].([]any)[0].(map[string]any)
	isErr, _ := res["isError"].(bool)
	return c["text"].(string), isErr
}

func TestMCP_AuthAndTransport(t *testing.T) {
	m := newMCPEnv(t)
	init := rpcCall(1, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if code, _ := m.rpc("", init, nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := m.rpc("synmcp_bogus", init, nil); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	// A browser session token is not a connector token.
	if code, _ := m.rpc(m.tokA, init, nil); code != 401 {
		t.Fatalf("session token accepted: %d", code)
	}
	if code, _ := m.rpc(m.mcpTokA, init, map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("origin: %d", code)
	}
	req, _ := http.NewRequest("GET", m.e.ts.URL+"/api/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+m.mcpTokA)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 405 || resp.Header.Get("Allow") != "POST" {
		t.Fatalf("GET: %d", resp.StatusCode)
	}
	// Rotation revokes the old token.
	newTok, _ := m.tokens.IssueNodeToken(context.Background(), m.uidA, m.nodeA)
	if code, _ := m.rpc(m.mcpTokA, init, nil); code != 401 {
		t.Fatalf("rotated token still valid: %d", code)
	}
	if code, _ := m.rpc(newTok, init, nil); code != 200 {
		t.Fatalf("new token: %d", code)
	}
}

func TestMCP_Conformance(t *testing.T) {
	m := newMCPEnv(t)
	tok := m.mcpTokA

	code, b := m.rpc(tok, rpcCall(1, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}}), nil)
	r := decodeRPC(t, b)
	res := r["result"].(map[string]any)
	if code != 200 || r["jsonrpc"] != "2.0" || r["id"].(float64) != 1 || res["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize: %d %s", code, b)
	}
	if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok || res["serverInfo"].(map[string]any)["name"] != "synus-hub" {
		t.Fatalf("capabilities: %s", b)
	}
	// Unknown protocol versions get the latest supported.
	_, b = m.rpc(tok, rpcCall(2, "initialize", map[string]any{"protocolVersion": "1999-01-01"}), nil)
	if decodeRPC(t, b)["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("negotiation: %s", b)
	}
	// Notifications get 202 and no body.
	if code, b = m.rpc(tok, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, nil); code != 202 || len(b) != 0 {
		t.Fatalf("notification: %d %s", code, b)
	}
	if _, b = m.rpc(tok, rpcCall(3, "ping", nil), nil); decodeRPC(t, b)["error"] != nil {
		t.Fatalf("ping: %s", b)
	}

	// tools/list
	_, b = m.rpc(tok, rpcCall(4, "tools/list", nil), nil)
	tools := decodeRPC(t, b)["result"].(map[string]any)["tools"].([]any)
	names := map[string]map[string]any{}
	for _, x := range tools {
		tm := x.(map[string]any)
		names[tm["name"].(string)] = tm
		if tm["inputSchema"].(map[string]any)["type"] != "object" {
			t.Fatalf("schema: %v", tm)
		}
	}
	if len(names) != 4 || names["github_search"] == nil || names["github_create_issue"] == nil {
		t.Fatalf("tools: %v", names)
	}
	if names["github_search"]["annotations"].(map[string]any)["readOnlyHint"] != true ||
		names["github_comment"]["annotations"].(map[string]any)["readOnlyHint"] != false {
		t.Fatal("readOnlyHint")
	}

	// tools/call (read-only), audited with the node's task.
	_, b = m.rpc(tok, rpcCall(5, "tools/call", map[string]any{"name": "github_search", "arguments": map[string]any{"query": "x"}}), nil)
	txt, isErr := toolText(t, decodeRPC(t, b))
	if isErr || !strings.Contains(txt, "o/r | stars 1") {
		t.Fatalf("call: %s", b)
	}
	m.svc.mu.Lock()
	got := strings.Join(m.svc.audits, ",")
	m.svc.mu.Unlock()
	if want := m.uidA + "|gh1|github_search|" + m.taskA; !strings.Contains(got, want) {
		t.Fatalf("audit %q lacks %q", got, want)
	}
	// Tool-level failure is a result with isError, not a protocol error.
	_, b = m.rpc(tok, rpcCall(6, "tools/call", map[string]any{"name": "github_search", "arguments": map[string]any{}}), nil)
	if txt, isErr = toolText(t, decodeRPC(t, b)); !isErr || !strings.Contains(txt, "query is required") {
		t.Fatalf("tool error: %s", b)
	}
	// Protocol errors.
	for _, c := range []struct {
		body any
		code float64
		http int
	}{
		{rpcCall(7, "tools/call", map[string]any{"name": "nope"}), -32602, 200},
		{rpcCall(8, "tools/call", map[string]any{}), -32602, 200},
		{rpcCall(9, "tools/call", map[string]any{"name": "github_search", "arguments": []int{1}}), -32602, 200},
		{rpcCall(10, "resources/list", nil), -32601, 200},
		{`{not json`, -32700, 400},
		{map[string]any{"id": 11, "method": "ping"}, -32600, 400},
	} {
		code, b := m.rpc(tok, c.body, nil)
		e, _ := decodeRPC(t, b)["error"].(map[string]any)
		if code != c.http || e == nil || e["code"].(float64) != c.code {
			t.Errorf("%v: http %d %s", c.body, code, b)
		}
	}
	// Batch.
	code, b = m.rpc(tok, []any{rpcCall(20, "ping", nil), map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, rpcCall(21, "tools/list", nil)}, nil)
	var batch []map[string]any
	if json.Unmarshal(b, &batch); code != 200 || len(batch) != 2 {
		t.Fatalf("batch: %d %s", code, b)
	}
}

func TestMCP_TenantIsolation(t *testing.T) {
	m := newMCPEnv(t)
	// B's token sees none of A's tools and cannot call them.
	_, b := m.rpc(m.mcpTokB, rpcCall(1, "tools/list", nil), nil)
	if l := decodeRPC(t, b)["result"].(map[string]any)["tools"].([]any); len(l) != 0 {
		t.Fatalf("B sees %d tools", len(l))
	}
	_, b = m.rpc(m.mcpTokB, rpcCall(2, "tools/call", map[string]any{"name": "github_search", "arguments": map[string]any{"query": "x"}}), nil)
	if decodeRPC(t, b)["error"] == nil {
		t.Fatalf("B called A's tool: %s", b)
	}
	// B cannot answer A's approval either (covered in TestMCP_Approval).
}

func TestMCP_SizeCaps(t *testing.T) {
	m := newMCPEnv(t)
	// Oversized request body.
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", 2<<20) + `"}}`
	if code, _ := m.rpc(m.mcpTokA, big, nil); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized request: %d", code)
	}
	// Oversized tool result is capped at 20 KB.
	_, b := m.rpc(m.mcpTokA, rpcCall(2, "tools/call", map[string]any{"name": "github_read", "arguments": map[string]any{"repo": "o/r", "kind": "file", "path": "big.txt"}}), nil)
	txt, isErr := toolText(t, decodeRPC(t, b))
	if isErr || len(txt) > connectortools.MaxResult || !strings.HasSuffix(txt, "[truncated]") {
		t.Fatalf("result cap: len=%d err=%v", len(txt), isErr)
	}
	// Batch size limit.
	var many []any
	for i := 0; i < 25; i++ {
		many = append(many, rpcCall(i, "ping", nil))
	}
	if code, _ := m.rpc(m.mcpTokA, many, nil); code != 400 {
		t.Fatalf("batch limit: %d", code)
	}
}

func (m *mcpEnv) waitApproval(t *testing.T) string {
	t.Helper()
	var id string
	eventually(t, "approval_request event", func() bool {
		for _, ev := range m.e.events(m.tokA) {
			if ev.Kind == "approval_request" && ev.Payload["task_id"] == m.taskA {
				id, _ = ev.Payload["approval_id"].(string)
				return true
			}
		}
		return false
	})
	return id
}

func TestMCP_Approval(t *testing.T) {
	m := newMCPEnv(t)
	call := func() chan string {
		ch := make(chan string, 1)
		go func() {
			_, b := m.rpc(m.mcpTokA, rpcCall(1, "tools/call", map[string]any{"name": "github_create_issue", "arguments": map[string]any{"repo": "o/r", "title": "T"}}), nil)
			txt, isErr := toolText(t, decodeRPC(t, b))
			ch <- fmt.Sprintf("%v|%s", isErr, txt)
		}()
		return ch
	}

	// Approve.
	ch := call()
	id := m.waitApproval(t)
	// Another user (B) cannot approve A's task; the call keeps waiting.
	if code, _ := m.e.do("POST", "/api/tasks/"+m.taskA+"/respond", m.tokB, map[string]any{"approval_id": id, "decision": "approve"}); code == 202 {
		t.Fatal("foreign user resolved the approval")
	}
	select {
	case r := <-ch:
		t.Fatalf("ran without approval: %s", r)
	case <-time.After(100 * time.Millisecond):
	}
	if m.ghIssues != 0 {
		t.Fatal("side effect before approval")
	}
	if code, b := m.e.do("POST", "/api/tasks/"+m.taskA+"/respond", m.tokA, map[string]any{"approval_id": id, "decision": "approve"}); code != 202 {
		t.Fatalf("respond: %d %v", code, b)
	}
	if r := <-ch; !strings.HasPrefix(r, "false|Issue #7 created") {
		t.Fatalf("approved call: %s", r)
	}
	// The same approval id is single-use.
	if code, _ := m.e.do("POST", "/api/tasks/"+m.taskA+"/respond", m.tokA, map[string]any{"approval_id": id, "decision": "approve"}); code == 202 {
		t.Fatal("approval replay accepted")
	}

	// Deny.
	before := len(m.e.events(m.tokA))
	ch = call()
	var id2 string
	eventually(t, "second approval", func() bool {
		for _, ev := range m.e.events(m.tokA)[before:] {
			if ev.Kind == "approval_request" {
				id2, _ = ev.Payload["approval_id"].(string)
				return true
			}
		}
		return false
	})
	if id2 == id {
		t.Fatal("approval ids must be unique")
	}
	m.e.do("POST", "/api/tasks/"+m.taskA+"/respond", m.tokA, map[string]any{"approval_id": id2, "decision": "deny"})
	if r := <-ch; !strings.HasPrefix(r, "true|approval denied") {
		t.Fatalf("denied call: %s", r)
	}
	if m.ghIssues != 1 {
		t.Fatalf("issues created: %d", m.ghIssues)
	}
}

func TestMCP_ApprovalNeedsRunningTask(t *testing.T) {
	m := newMCPEnv(t)
	stopped := contracts.TaskStopped
	now := time.Now().UTC()
	if _, err := m.e.st.UpdateTask(context.Background(), m.uidA, m.taskA, contracts.TaskPatch{Status: &stopped, FinishedAt: &now}); err != nil {
		t.Fatal(err)
	}
	_, b := m.rpc(m.mcpTokA, rpcCall(1, "tools/call", map[string]any{"name": "github_create_issue", "arguments": map[string]any{"repo": "o/r", "title": "T"}}), nil)
	txt, isErr := toolText(t, decodeRPC(t, b))
	if !isErr || !strings.Contains(txt, "approval required") || m.ghIssues != 0 {
		t.Fatalf("got %q err=%v issues=%d", txt, isErr, m.ghIssues)
	}
}

func TestMCP_ApprovalTimeout(t *testing.T) {
	m := newMCPEnv(t)
	s := &server{deps: Deps{Link: m.e.link, Store: m.e.st}, mcp: &mcpState{approvalWait: 50 * time.Millisecond, pend: map[string]*mcpPending{}}}
	task, _ := m.e.st.GetTask(context.Background(), m.uidA, m.taskA)
	err := s.mcpApprove(context.Background(), connectortools.NodeIdentity{UserID: m.uidA, NodeID: m.nodeA}, task, true,
		connectortools.Tool{Name: "gmail_send"}, json.RawMessage(`{"to":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "approval required") {
		t.Fatalf("got %v", err)
	}
	if len(s.mcp.pend) != 0 {
		t.Fatal("pending approval leaked")
	}
}

func TestMCP_Disabled(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/mcp", strings.NewReader(`{}`))
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("got %d", resp.StatusCode)
	}
}

// A second running task on the node makes an unmarked side-effect call ambiguous;
// read-only tools still run, and a valid run token names the asking task.
func TestMCP_AttributionWithSeveralRunningTasks(t *testing.T) {
	m := newMCPEnv(t)
	ctx := context.Background()
	second, err := m.e.st.CreateTask(ctx, contracts.Task{UserID: m.uidA, ThreadID: "other-thread", NodeID: m.nodeA, Status: contracts.TaskRunning, Title: "second"})
	if err != nil {
		t.Fatal(err)
	}
	issue := rpcCall(1, "tools/call", map[string]any{"name": "github_create_issue", "arguments": map[string]any{"repo": "o/r", "title": "T"}})

	// No token, two running tasks: the legacy attribution (newest running task)
	// is kept for links that do not send a run token yet; see mcpTask.
	if ref := (&server{deps: Deps{Store: m.e.st}}).mcpTask(ctx, m.uidA, m.nodeA); !ref.have || ref.ambiguous || !ref.guessed {
		t.Fatalf("no-token attribution: %+v", ref)
	}
	// A read-only tool runs.
	_, b := m.rpc(m.mcpTokA, rpcCall(2, "tools/call", map[string]any{"name": "github_search", "arguments": map[string]any{"query": "x"}}), nil)
	if txt, isErr := toolText(t, decodeRPC(t, b)); isErr {
		t.Fatalf("read-only tool refused: %q", txt)
	}

	// The run token wins: the approval is raised on the token's task.
	mint := func(user, node, task string) string {
		return (&server{signer: newTokenSigner(testSecret)}).mintScopedLLMToken(llmClaims{
			User: user, Node: node, Task: task, Secret: "k1", Exp: time.Now().Add(time.Hour).Unix()})
	}
	before := len(m.e.events(m.tokA))
	ch := make(chan string, 1)
	go func() {
		_, b := m.rpc(m.mcpTokA, issue, map[string]string{runTokenHeader: mint(m.uidA, m.nodeA, second.ID)})
		txt, isErr := toolText(t, decodeRPC(t, b))
		ch <- fmt.Sprintf("%v|%s", isErr, txt)
	}()
	var id, onTask string
	eventually(t, "approval for the token's task", func() bool {
		for _, ev := range m.e.events(m.tokA)[before:] {
			if ev.Kind == "approval_request" {
				id, _ = ev.Payload["approval_id"].(string)
				onTask, _ = ev.Payload["task_id"].(string)
				return true
			}
		}
		return false
	})
	if onTask != second.ID {
		t.Fatalf("approval raised on %q, want the token's task %q", onTask, second.ID)
	}
	if code, b := m.e.do("POST", "/api/tasks/"+second.ID+"/respond", m.tokA, map[string]any{"approval_id": id, "decision": "approve"}); code != 202 {
		t.Fatalf("respond: %d %v", code, b)
	}
	if r := <-ch; !strings.HasPrefix(r, "false|Issue #7 created") {
		t.Fatalf("token call: %s", r)
	}

	// Tokens that do not verify never fall back to a guess.
	for name, tok := range map[string]string{
		"garbage":      "snl_s.garbage.sig",
		"another node": mint(m.uidA, "some-other-node", second.ID),
		"another user": mint(m.uidB, m.nodeA, second.ID),
		"unknown task": mint(m.uidA, m.nodeA, "no-such-task"),
	} {
		_, b := m.rpc(m.mcpTokA, issue, map[string]string{runTokenHeader: tok})
		if txt, isErr := toolText(t, decodeRPC(t, b)); !isErr || !strings.Contains(txt, "can't tell which task asked") {
			t.Fatalf("%s: err=%v %q", name, isErr, txt)
		}
	}
	// A token of a task that is no longer running is refused too.
	stopped := contracts.TaskStopped
	now := time.Now().UTC()
	if _, err := m.e.st.UpdateTask(ctx, m.uidA, second.ID, contracts.TaskPatch{Status: &stopped, FinishedAt: &now}); err != nil {
		t.Fatal(err)
	}
	_, b = m.rpc(m.mcpTokA, issue, map[string]string{runTokenHeader: mint(m.uidA, m.nodeA, second.ID)})
	if txt, isErr := toolText(t, decodeRPC(t, b)); !isErr || !strings.Contains(txt, "can't tell which task asked") {
		t.Fatalf("stopped task token: err=%v %q", isErr, txt)
	}
	if m.ghIssues != 1 {
		t.Fatalf("issues created = %d, want 1", m.ghIssues)
	}
}
