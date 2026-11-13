package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/keyd"
)

// testKeyd is the KeydService of the harness: a real keyd Server over the
// harness's SQLite store, reached through the in-process caller.
type testKeyd struct {
	*keyd.Custody
	iso string
}

func (k testKeyd) Isolation() (string, string) { return k.iso, "test" }

type keydHarness struct {
	e       *e2e
	srv     *keyd.Server
	hub     *connectors.Manager
	tokens  *connectortools.Tokens
	gh      *httptest.Server
	tokA    string
	tokB    string
	tokAdm  string
	uidA    string
	nodeA   string
	mcpTokA string
	taskA   string
}

func newKeydHarness(t *testing.T, withKeyd bool) *keydHarness {
	t.Helper()
	h := &keydHarness{tokens: connectortools.NewTokens()}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"gho_hub_test_token","scope":"repo"}`)
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"login":"alice-gh"}`) })
	mux.HandleFunc("/gh-revoke/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/search/repositories", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer gho_") {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"total_count":1,"items":[{"full_name":"o/r","description":"d","stargazers_count":1,"html_url":"https://github.com/o/r"}]}`)
	})
	h.gh = httptest.NewServer(mux)
	t.Cleanup(h.gh.Close)

	h.e = newE2E(t, e2eOpts{tweak: func(d *Deps) {
		db := d.Store.(keyd.DB)
		cfg := connectors.Config{
			PublicURL: "https://hub.example.com", GitHubClientID: "cid", GitHubClientSecret: "csecret", AllowPrivate: true,
			GitHub: &connectors.Endpoints{Auth: h.gh.URL + "/auth", Token: h.gh.URL + "/token", Revoke: h.gh.URL + "/gh-revoke/{client_id}", UserInfo: h.gh.URL + "/user"},
		}
		ikm := make([]byte, 32)
		_, _ = rand.Read(ikm)
		srv, err := keyd.NewServer(keyd.Options{Master: keyd.Master{IKM: ikm, Mode: "file"}, DB: db, Isolation: "same_uid", Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		cust, err := connectors.NewCustodian(keyd.NarrowStore(db), srv.Sealer(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		srv.SetCustodian(cust)
		h.srv = srv
		t.Cleanup(srv.Close)
		kd := keyd.NewCustody(keyd.LocalCaller{S: srv})
		h.hub, err = connectors.NewWithCustody(d.Store.(connectors.Store), kd, cfg)
		if err != nil {
			t.Fatal(err)
		}
		d.Connectors, d.ConnectorManager, d.NodeTokens = h.hub, h.hub, h.tokens
		d.ConnectorToolOpts = connectortools.Options{GitHubBase: h.gh.URL}
		d.AdminEmails = []string{"admin@example.com"}
		if withKeyd {
			d.Keyd = testKeyd{Custody: kd, iso: "same_uid"}
		}
	}})
	h.tokAdm = h.e.user("admin@example.com")
	h.tokA = h.e.user("a@example.com")
	h.tokB = h.e.user("b@example.com")
	h.uidA = userIDOf(t, h.e, h.tokA)
	ctx := context.Background()
	node, err := h.e.st.CreateNode(ctx, contracts.Node{UserID: h.uidA, Name: "vps-3", Status: contracts.NodeStatusOnline})
	if err != nil {
		t.Fatal(err)
	}
	h.nodeA = node.ID
	h.mcpTokA, _ = h.tokens.IssueNodeToken(ctx, h.uidA, node.ID)
	_, th := h.e.do("POST", "/api/threads", h.tokA, map[string]any{"title": "t"})
	threadID, _ := th["id"].(string)
	if threadID == "" {
		threadID, _ = th["thread"].(map[string]any)["id"].(string)
	}
	task, err := h.e.st.CreateTask(ctx, contracts.Task{UserID: h.uidA, ThreadID: threadID, NodeID: node.ID, Status: contracts.TaskRunning, Title: "work"})
	if err != nil {
		t.Fatal(err)
	}
	h.taskA = task.ID
	return h
}

// connectGitHub runs the OAuth flow through the manager and returns the connector id.
func (h *keydHarness) connectGitHub(t *testing.T) string {
	t.Helper()
	bind := strings.Repeat("b", 43)
	authURL, err := h.hub.Start(context.Background(), h.uidA, connectors.StartInput{Binding: bind, Type: connectors.TypeGitHub, Scopes: []string{"repo"}, Label: "GH"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	if _, err := h.hub.Callback(context.Background(), connectors.CallbackInput{State: u.Query().Get("state"), Code: "x", Binding: bind}); err != nil {
		t.Fatal(err)
	}
	list, _ := h.hub.List(context.Background(), h.uidA)
	return list[0].ID
}

func (h *keydHarness) mcpSearch(t *testing.T) (string, bool) {
	t.Helper()
	body, _ := json.Marshal(rpcCall(1, "tools/call", map[string]any{"name": "github_search", "arguments": map[string]any{"query": "x"}}))
	req, _ := http.NewRequest("POST", h.e.ts.URL+"/api/mcp", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+h.mcpTokA)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return toolText(t, decodeRPC(t, b))
}

func entriesOf(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, x := range m["entries"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func b64key(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

// The MCP endpoint binds each credential request to (user, connector, server,
// tool, task), keyd logs it, and the connector's owner can read the log.
func TestKeyd_MCPPurposeBindingAndActivityLog(t *testing.T) {
	h := newKeydHarness(t, true)
	id := h.connectGitHub(t)

	txt, isErr := h.mcpSearch(t)
	if isErr || !strings.Contains(txt, "o/r") {
		t.Fatalf("tool call through keyd: %v %q", isErr, txt)
	}
	h.srv.Flush()

	code, m := h.e.do("GET", "/api/connectors/audit", h.tokA, nil)
	if code != 200 {
		t.Fatalf("audit: %d %v", code, m)
	}
	var found map[string]any
	for _, e := range entriesOf(m) {
		if e["tool"] == "github_search" {
			found = e
		}
	}
	if found == nil {
		t.Fatalf("no row for github_search: %v", m)
	}
	if found["node_id"] != h.nodeA || found["node_name"] != "vps-3" || found["connector_id"] != id || found["purpose"] != "mcp_call" || found["ok"] != true {
		t.Fatalf("row: %v", found)
	}
	// Per-connector view (the spec'd /usage route) shows the same row.
	code, m = h.e.do("GET", "/api/connectors/"+id+"/usage?limit=5", h.tokA, nil)
	if code != 200 || len(entriesOf(m)) == 0 {
		t.Fatalf("usage: %d %v", code, m)
	}
	// Another user sees nothing of it, and cannot ask for it by id.
	code, m = h.e.do("GET", "/api/connectors/audit", h.tokB, nil)
	if code != 200 || len(entriesOf(m)) != 0 {
		t.Fatalf("user B audit: %d %v", code, m)
	}
	if code, _ := h.e.do("GET", "/api/connectors/"+id+"/usage", h.tokB, nil); code != 404 {
		t.Fatalf("user B usage of A's connector: %d", code)
	}
	if code, _ := h.e.do("GET", "/api/connectors/audit", "", nil); code != 401 {
		t.Fatalf("unauthenticated audit: %d", code)
	}
	// The wire never carries tokens or secrets.
	_, raw := h.e.doRaw("GET", "/api/connectors/audit", h.tokA, nil, nil)
	if strings.Contains(string(raw), "gho_") {
		t.Fatalf("token in the activity log: %s", raw)
	}
}

func TestKeyd_AdminIsolationReport(t *testing.T) {
	h := newKeydHarness(t, true)
	code, m := h.e.do("GET", "/api/admin/keyd", h.tokAdm, nil)
	if code != 200 || m["isolation"] != "same_uid" || m["degraded"] != true {
		t.Fatalf("admin keyd: %d %v", code, m)
	}
	if _, ok := m["v1_remaining"]; !ok {
		t.Fatalf("missing v1_remaining: %v", m)
	}
	if code, _ := h.e.do("GET", "/api/admin/keyd", h.tokA, nil); code != 403 {
		t.Fatalf("non-admin: %d", code)
	}
	// No key service wired: reported as in_process, still 200.
	h2 := newKeydHarness(t, false)
	code, m = h2.e.do("GET", "/api/admin/keyd", h2.tokAdm, nil)
	if code != 200 || m["isolation"] != "in_process" || m["degraded"] != true {
		t.Fatalf("no keyd: %d %v", code, m)
	}
}

func TestKeyd_PrivateModeEndpoints(t *testing.T) {
	h := newKeydHarness(t, true)
	id := h.connectGitHub(t)
	key := b64key(5)

	if code, m := h.e.do("POST", "/api/connectors/"+id+"/private", h.tokA, map[string]any{"key": "short"}); code != 400 {
		t.Fatalf("bad key: %d %v", code, m)
	}
	if code, _ := h.e.do("POST", "/api/connectors/"+id+"/private", h.tokB, map[string]any{"key": key}); code != 404 {
		t.Fatalf("other user's connector: %d", code)
	}
	code, m := h.e.do("POST", "/api/connectors/"+id+"/private", h.tokA, map[string]any{"key": key})
	if code != 200 || m["private"] != true || m["unlocked_until"] == nil {
		t.Fatalf("enable: %d %v", code, m)
	}
	// List shows private + unlocked.
	_, list := h.e.do("GET", "/api/connectors", h.tokA, nil)
	c := list["connectors"].([]any)[0].(map[string]any)
	if c["private"] != true || c["unlocked_until"] == nil {
		t.Fatalf("list: %v", c)
	}
	if _, isErr := h.mcpSearch(t); isErr {
		t.Fatal("unlocked private connector must work")
	}
	// Lock: a server's call now fails with a clear message, and the hub keeps serving other routes.
	if code, _ := h.e.do("DELETE", "/api/connectors/"+id+"/unlock", h.tokA, nil); code != 200 {
		t.Fatalf("lock: %d", code)
	}
	txt, isErr := h.mcpSearch(t)
	if !isErr || !strings.Contains(txt, "locked") {
		t.Fatalf("locked call: %v %q", isErr, txt)
	}
	if code, _ := h.e.do("GET", "/api/connectors", h.tokA, nil); code != 200 {
		t.Fatalf("hub stopped serving: %d", code)
	}
	// Wrong key: refused; right key: works again.
	if code, m := h.e.do("POST", "/api/connectors/"+id+"/unlock", h.tokA, map[string]any{"key": b64key(9)}); code != 403 || errCodeOf(m) != "wrong_key" {
		t.Fatalf("wrong key: %d %v", code, m)
	}
	if code, m := h.e.do("POST", "/api/connectors/"+id+"/unlock", h.tokA, map[string]any{"key": key, "ttl_s": 300}); code != 200 {
		t.Fatalf("unlock: %d %v", code, m)
	}
	if txt, isErr := h.mcpSearch(t); isErr {
		t.Fatalf("after unlock: %q", txt)
	}
	// Turn it off: back to normal custody, no lease needed.
	if code, m := h.e.do("DELETE", "/api/connectors/"+id+"/private", h.tokA, nil); code != 200 {
		t.Fatalf("disable: %d %v", code, m)
	}
	h.hub.ForgetTokens(h.uidA, id)
	if txt, isErr := h.mcpSearch(t); isErr {
		t.Fatalf("after disable: %q", txt)
	}
	_, list = h.e.do("GET", "/api/connectors", h.tokA, nil)
	if list["connectors"].([]any)[0].(map[string]any)["private"] != false {
		t.Fatalf("still private: %v", list)
	}
}

func TestKeyd_PrivateModeNeedsKeyService(t *testing.T) {
	h := newKeydHarness(t, false)
	id := h.connectGitHub(t)
	code, m := h.e.do("POST", "/api/connectors/"+id+"/private", h.tokA, map[string]any{"key": b64key(1)})
	if code != 503 || errCodeOf(m) != "keyd_unavailable" {
		t.Fatalf("no keyd: %d %v", code, m)
	}
}
