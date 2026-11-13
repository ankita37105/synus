package vaultd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// Contract fixtures: request/response pairs generated from the real daemon and pinned in
// docs/specs/pvault-node-fixtures.json. The Python client (agent/tests/synus/test_vault_contract.py)
// replays the same file against its encoder and parser, so both sides are tied to the same examples.
//
// Regenerate with: UPDATE_PVAULT_FIXTURES=1 go test ./internal/vaultd -run TestContractFixtures

const fixturesRel = "../../../docs/specs/pvault-node-fixtures.json"

type fixtureCase struct {
	Name     string          `json:"name"`
	Peer     string          `json:"peer"` // agent | link | cli (the synus-secrets CLI runs as the agent uid)
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`
}

type fixtureFile struct {
	Note       string        `json:"_note"`
	Version    int           `json:"version"`
	ErrorCodes []string      `json:"error_codes"`
	Cases      []fixtureCase `json:"cases"`
}

var errfCodeRe = regexp.MustCompile(`errf\("([a-z_]+)"`)

// daemonErrorCodes scans this package's sources for every error code the daemon can emit, plus the
// one the link adds when the socket is unreachable.
func daemonErrorCodes(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	set := map[string]bool{"vaultd_unavailable": true}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range errfCodeRe.FindAllSubmatch(b, -1) {
			set[string(m[1])] = true
		}
	}
	var out []string
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func TestContractFixtures(t *testing.T) {
	fixedNow := time.Unix(1_760_000_000, 0)
	totpNow = func() time.Time { return time.Unix(59, 0).Add(-20 * time.Second) } // 11 s into the step
	defer func() { totpNow = time.Now }()

	// One browser fake for fill/session, one TLS server for http. Both normalised below.
	e := newEnv(t)
	e.d.Now = func() time.Time { return fixedNow }
	f := newFakeCDP(t, "https://shop.example")
	e.d.Cfg.CDPPorts = []int{f.port()}
	e2, srv, hostport := httpSetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo", "echo:sk-SENTINEL-ENVKEY-0123456789abcdef")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"orders":[],"key":"sk-SENTINEL-ENVKEY-0123456789abcdef"}`))
	})
	e2.d.Now = func() time.Time { return fixedNow }
	e.grant()
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, loginPayload()))
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))

	norm := strings.NewReplacer(f.url(), "http://127.0.0.1:9222", srv.URL, "https://api.shop.example",
		hostport, "api.shop.example")

	var cases []fixtureCase
	var pendingID string
	type rawCase struct {
		name, peer string
		rq, rs     []byte
	}
	var raws []rawCase
	tokenNorm := map[string]string{}
	dateRe := regexp.MustCompile(`"Date":"[^"]*",?`)
	// finalize normalises everything that differs between runs (ports, ids, tokens, key fingerprints).
	finalize := func(b []byte) json.RawMessage {
		s := norm.Replace(string(b))
		if pendingID != "" {
			s = strings.ReplaceAll(s, pendingID, "p_FIXTURE-PENDING-ID")
		}
		s = strings.ReplaceAll(s, e.d.vaultFP(), "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH")
		for k, v := range tokenNorm {
			s = strings.ReplaceAll(s, k, v)
		}
		s = dateRe.ReplaceAllString(s, "") // volatile header from the Go test server
		s = strings.ReplaceAll(s, `,}`, `}`)
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(s), "      ", "  "); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
		return json.RawMessage(buf.Bytes())
	}
	run := func(env *tenv, name, peer string, p Peer, op string, args map[string]any) Response {
		t.Helper()
		raw, _ := json.Marshal(args)
		req := Request{V: 1, ID: "fixture", Op: op, Args: raw}
		resp := env.d.Handle(context.Background(), p, req)
		rq, _ := json.Marshal(req)
		rs, _ := json.Marshal(resp)
		raws = append(raws, rawCase{name, peer, rq, rs})
		return resp
	}
	okOf := func(r Response, name string) map[string]any {
		t.Helper()
		if !r.OK {
			t.Fatalf("%s: %+v", name, r.Error)
		}
		b, _ := json.Marshal(r.Result)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}

	loginFields := func(sel1, sel2 string) []any {
		return []any{map[string]any{"field": "username", "selector": sel1, "clear": true},
			map[string]any{"field": "password", "selector": sel2, "clear": true}}
	}

	// status / list
	okOf(run(e, "status", "agent", agentPeer, "status", map[string]any{}), "status")
	okOf(run(e, "list", "agent", agentPeer, "list", map[string]any{}), "list")
	okOf(run(e, "list_env_only", "agent", agentPeer, "list", map[string]any{"type": "env"}), "list env")

	// fill: success with submit, missing selector (per-entry failure), refusals
	res := okOf(run(e, "fill_ok", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": nil}), "fill_ok")
	if res["origin"] != "https://shop.example" || res["submitted"] != false {
		t.Fatalf("%v", res)
	}
	okOf(run(e, "fill_ok_submit_enter", "agent", agentPeer, "fill", map[string]any{"item": "Shop", "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": "key:Enter"}), "fill submit")
	res = okOf(run(e, "fill_selector_missing", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#nope"), "submit": nil}), "fill missing")
	if ent := res["filled"].([]any)[1].(map[string]any); ent["ok"] != false || ent["code"] != "field_not_found" {
		t.Fatalf("%v", ent)
	}
	run(e, "fill_not_found", "agent", agentPeer, "fill", map[string]any{"item": "No Such Login", "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": nil})
	run(e, "fill_no_target", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": "http://10.0.0.1:9222", "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": nil})
	run(e, "fill_bad_request", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"fields": []any{}, "submit": nil})
	f.mu.Lock()
	f.origin = "https://evil.example"
	f.mu.Unlock()
	run(e, "fill_origin_mismatch", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": nil})
	f.mu.Lock()
	f.origin = "https://shop.example"
	f.mu.Unlock()

	// totp_fill
	res = okOf(run(e, "totp_fill_ok", "agent", agentPeer, "totp_fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"selector": "#otp"}), "totp")
	if res["filled"] != true {
		t.Fatalf("%v", res)
	}

	// save_login, then fill and list by the pending id (the daemon accepts it as the item selector)
	res = okOf(run(e, "save_login_ok", "agent", agentPeer, "save_login", map[string]any{"origin": "https://news.example",
		"username": "carol", "password": "pw-PENDING-SENTINEL", "label": "News"}), "save_login")
	pendingID, _ = res["pending_id"].(string)
	if !strings.HasPrefix(pendingID, "p_") {
		t.Fatalf("%v", res)
	}
	f.mu.Lock()
	f.origin = "https://news.example"
	f.mu.Unlock()
	res = okOf(run(e, "fill_pending_item", "agent", agentPeer, "fill", map[string]any{"item": pendingID, "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": nil}), "fill pending")
	if res["origin"] != "https://news.example" {
		t.Fatalf("%v", res)
	}
	okOf(run(e, "list_with_pending", "agent", agentPeer, "list", map[string]any{"type": "login"}), "list pending")
	f.mu.Lock()
	f.origin = "https://shop.example"
	f.mu.Unlock()

	// sessions
	f.cookies = []map[string]any{{"name": "sid", "value": "SESSION-SENTINEL", "domain": "shop.example", "path": "/",
		"expires": -1, "httpOnly": true, "secure": true, "sameSite": "Lax", "session": true}}
	cap := map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://shop.example"}
	okOf(run(e, "session_capture_ok", "agent", agentPeer, "session_capture", cap), "capture")
	okOf(run(e, "session_status_one", "agent", agentPeer, "session_status", map[string]any{"origin": "https://shop.example"}), "status")
	okOf(run(e, "session_status_all", "agent", agentPeer, "session_status", map[string]any{}), "status all")
	f.mu.Lock()
	f.origin = "null" // blank tab: apply happens before navigation
	f.mu.Unlock()
	res = okOf(run(e, "session_apply_blank_tab", "agent", agentPeer, "session_apply", cap), "apply")
	if res["applied"] != true {
		t.Fatalf("%v", res)
	}
	f.mu.Lock()
	f.origin = "https://evil.example"
	f.mu.Unlock()
	run(e, "session_apply_origin_mismatch", "agent", agentPeer, "session_apply", cap)
	f.mu.Lock()
	f.origin = "null"
	f.mu.Unlock()
	run(e, "session_apply_not_found", "agent", agentPeer, "session_apply",
		map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://nope.example"})
	e.d.Now = func() time.Time { return fixedNow.Add(31 * 24 * time.Hour) }
	res = okOf(run(e, "session_apply_stale", "agent", agentPeer, "session_apply", cap), "apply stale")
	if res["stale"] != true {
		t.Fatalf("%v", res)
	}
	e.d.Now = func() time.Time { return fixedNow }

	// session health and single-session sites
	okOf(run(e, "pv_health_ok", "link", linkPeer, "pv_health", map[string]any{}), "health")
	site := siteHash("https://shop.example")
	rule := func(owner string) map[string]any {
		return map[string]any{"sites": []any{map[string]any{"origin_blind": site, "single_session": true, "owner_node": owner, "owner_name": "vps-2"}}}
	}
	okOf(run(e, "pv_sites_set_owner_elsewhere", "link", linkPeer, "pv_sites", rule("n_2")), "sites")
	f.mu.Lock()
	f.origin = "https://shop.example"
	f.mu.Unlock()
	run(e, "fill_site_owned_elsewhere", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"fields": []any{map[string]any{"field": "username", "selector": "input[name=email]"}}, "submit": nil})
	run(e, "session_apply_site_owned_elsewhere", "agent", agentPeer, "session_apply", cap)
	okOf(run(e, "session_status_single_session", "agent", agentPeer, "session_status", map[string]any{"origin": "https://shop.example"}), "status single")
	okOf(run(e, "pv_sites_clear", "link", linkPeer, "pv_sites", map[string]any{"sites": []any{}}), "sites clear")

	// http (second daemon, TLS test server)
	httpReq := func(u string) map[string]any {
		return map[string]any{"method": "GET", "url": u, "headers": map[string]any{"Authorization": "Bearer {{vault:Shop API.value}}"},
			"timeout_ms": 15000, "max_response_bytes": 1048576, "follow_redirects": false}
	}
	res = okOf(run(e2, "http_ok_redacted", "agent", agentPeer, "http", httpReq(srv.URL+"/orders")), "http")
	if !strings.Contains(toJSON(res), "«vault:Shop API.value»") || strings.Contains(toJSON(res), "sk-SENTINEL") {
		t.Fatalf("%v", res)
	}
	run(e2, "http_host_not_allowed", "agent", agentPeer, "http", httpReq("https://evil.example/x"))
	run(e2, "http_label_not_found", "agent", agentPeer, "http", map[string]any{"method": "GET", "url": srv.URL + "/x",
		"headers": map[string]any{"X": "{{vault:Nope.value}}"}, "timeout_ms": 15000, "max_response_bytes": 1048576, "follow_redirects": false})

	// exec_env + approval (CLI = agent uid; approval_issue = link uid)
	execArgs := map[string]any{"labels": []any{"Shop API"}, "argv_sha256": strings.Repeat("ab", 32)}
	run(e, "exec_env_approval_required", "cli", agentPeer, "exec_env", execArgs)
	tok := okOf(run(e, "approval_issue_ok", "link", linkPeer, "approval_issue",
		map[string]any{"labels": []any{"Shop API"}, "argv_sha256": strings.Repeat("ab", 32), "ttl_s": 300}), "issue")["approval_token"].(string)
	tokenNorm[tok] = "FIXTURE-APPROVAL-TOKEN"
	ea := map[string]any{"labels": []any{"Shop API"}, "argv_sha256": strings.Repeat("ab", 32), "approval_token": tok}
	okOf(run(e, "exec_env_ok", "cli", agentPeer, "exec_env", ea), "exec")
	run(e, "exec_env_token_reused", "cli", agentPeer, "exec_env", ea)
	run(e, "approval_issue_agent_refused", "agent", agentPeer, "approval_issue",
		map[string]any{"labels": []any{"Shop API"}, "argv_sha256": strings.Repeat("ab", 32)})

	for _, r := range raws {
		cases = append(cases, fixtureCase{Name: r.name, Peer: r.peer, Request: finalize(r.rq), Response: finalize(r.rs)})
	}
	for _, c := range cases {
		if strings.Contains(string(c.Request)+string(c.Response), "pw-PENDING-SENTINEL") && c.Name != "save_login_ok" {
			t.Fatalf("%s leaks the pending password", c.Name)
		}
	}
	for _, c := range cases {
		// Only exec_env hands back values. Everything else must be value-free.
		if c.Peer != "cli" && c.Name != "save_login_ok" && strings.Contains(string(c.Response), "SENTINEL") && c.Name != "http_ok_redacted" {
			t.Fatalf("%s response carries a value", c.Name)
		}
	}

	out := fixtureFile{
		Note: "Generated by link/internal/vaultd TestContractFixtures from the real daemon. Python replays it in " +
			"agent/tests/synus/test_vault_contract.py. Regenerate: UPDATE_PVAULT_FIXTURES=1 go test ./internal/vaultd -run TestContractFixtures. " +
			"Values are test sentinels; ids/tokens/ports are normalised. peer: agent = synus agent uid, link = synus-link uid, cli = synus-secrets (agent uid).",
		Version: 1, ErrorCodes: daemonErrorCodes(t), Cases: cases,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		t.Fatal(err)
	}
	got := bytes.ReplaceAll(buf.Bytes(), []byte("\r\n"), []byte("\n"))
	path := filepath.FromSlash(fixturesRel)
	if os.Getenv("UPDATE_PVAULT_FIXTURES") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with UPDATE_PVAULT_FIXTURES=1 to create it)", err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(want, got) {
		t.Fatalf("docs/specs/pvault-node-fixtures.json is out of date with the daemon; regenerate with " +
			"UPDATE_PVAULT_FIXTURES=1 go test ./internal/vaultd -run TestContractFixtures")
	}
}
