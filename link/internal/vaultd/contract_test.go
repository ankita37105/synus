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
	var execNorm *strings.Replacer   // set once the exec_run command is known
	var signupNorm *strings.Replacer // pending and signup ids of the agent signup cases
	signFPRe := regexp.MustCompile(`"sign_pub_fp":\s*"[^"]*"`)
	dateRe := regexp.MustCompile(`"Date":"[^"]*",?`)
	// finalize normalises everything that differs between runs (ports, ids, tokens, key fingerprints).
	finalize := func(b []byte) json.RawMessage {
		s := norm.Replace(string(b))
		if pendingID != "" {
			s = strings.ReplaceAll(s, pendingID, "p_FIXTURE-PENDING-ID")
			s = strings.ReplaceAll(s, strings.TrimPrefix(pendingID, "p_"), "FIXTURE-SIGNUP-ID") // default signup_id is the pending id
		}
		s = strings.ReplaceAll(s, e.d.vaultFP(), "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH")
		if tr, _ := e.d.S.LoadTrust(); tr != nil {
			s = strings.ReplaceAll(s, signPubFP(tr), "SSSS-SSSS-SSSS-SSSS-SSSS-SSSS-SSSS-SSSS") // random signing key per run
		}
		for k, v := range tokenNorm {
			s = strings.ReplaceAll(s, k, v)
		}
		if execNorm != nil {
			s = execNorm.Replace(s)
		}
		if signupNorm != nil {
			s = signupNorm.Replace(s)
		}
		s = signFPRe.ReplaceAllString(s, `"sign_pub_fp":"AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH"`) // random per run
		s = dateRe.ReplaceAllString(s, "")                                                          // volatile header from the Go test server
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

	// login: the vault logs in in its own browser and hands the cookies to the agent browser. fill / totp_fill are
	// recorded as aliases of it (old agents).
	shortVB(t)
	vsite := newFakeSite(t, "bob", "pw-SENTINEL-1234")
	e.d.BrowserDial = vsite.dial
	f.mu.Lock()
	f.origin = "null" // the agent tab is blank
	f.mu.Unlock()
	res := okOf(run(e, "login_ok", "agent", agentPeer, "login", map[string]any{"item": idLogin, "start_url": "https://shop.example/login",
		"cdp_url": f.url(), "target_id": "T1"}), "login_ok")
	if res["origin"] != "https://shop.example" || res["logged_in"] != true {
		t.Fatalf("%v", res)
	}
	okOf(run(e, "login_by_label_default_url", "agent", agentPeer, "login", map[string]any{"item": "Shop", "cdp_url": f.url(), "target_id": "T1"}), "login label")
	run(e, "login_not_found", "agent", agentPeer, "login", map[string]any{"item": "No Such Login", "cdp_url": f.url(), "target_id": "T1"})
	run(e, "login_no_target", "agent", agentPeer, "login", map[string]any{"item": idLogin, "cdp_url": "http://10.0.0.1:9222", "target_id": "T1"})
	run(e, "login_bad_request", "agent", agentPeer, "login", map[string]any{"item": "", "cdp_url": f.url(), "target_id": "T1"})
	run(e, "login_start_url_origin_mismatch", "agent", agentPeer, "login", map[string]any{"item": idLogin, "start_url": "https://evil.example/login",
		"cdp_url": f.url(), "target_id": "T1"})
	vsite.inactive = true
	run(e, "login_unsafe_field", "agent", agentPeer, "login", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1"})
	vsite.inactive = false
	vsite.pw = "not-the-saved-password"
	run(e, "login_failed", "agent", agentPeer, "login", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1"})
	vsite.pw = "pw-SENTINEL-1234"
	f.mu.Lock()
	f.origin = "https://evil.example"
	f.mu.Unlock()
	run(e, "login_agent_page_origin_mismatch", "agent", agentPeer, "login", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1"})
	f.mu.Lock()
	f.origin = "null"
	f.mu.Unlock()
	// Old names (older agents): fill logs in, totp_fill only acknowledges a login that already entered the code.
	res = okOf(run(e, "fill_alias_ok", "agent", agentPeer, "fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"fields": loginFields("input[name=email]", "#pw"), "submit": nil}), "fill alias")
	if res["origin"] != "https://shop.example" || res["submitted"] != true {
		t.Fatalf("%v", res)
	}
	res = okOf(run(e, "totp_fill_alias_ok", "agent", agentPeer, "totp_fill", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1",
		"selector": "#otp"}), "totp alias")
	if res["filled"] != true {
		t.Fatalf("%v", res)
	}
	if n := len(f.typedTexts()); n != 0 {
		t.Fatalf("%d texts typed into the agent browser", n)
	}

	// save_login, then fill and list by the pending id (the daemon accepts it as the item selector)
	res = okOf(run(e, "save_login_ok", "agent", agentPeer, "save_login", map[string]any{"origin": "https://news.example",
		"username": "carol", "password": "pw-PENDING-SENTINEL", "label": "News"}), "save_login")
	pendingID, _ = res["pending_id"].(string)
	if !strings.HasPrefix(pendingID, "p_") {
		t.Fatalf("%v", res)
	}
	// An agent signup: save_login with signup:true gets a vault-made signup id (never the caller's), a replace
	// keeps it. Run on a separate daemon so the pending list of the later cases stays as it was.
	es := newEnv(t)
	es.grant()
	sres := okOf(run(es, "save_login_signup", "agent", agentPeer, "save_login", map[string]any{"origin": "https://signup.example",
		"username": "dave", "password": "pw-SIGNUP-ONE", "label": "Signup", "signup": true, "signup_id": "ignored-by-vaultd", "notes": "created by the agent"}), "save_login signup")
	spid, _ := sres["pending_id"].(string)
	ssid, _ := sres["signup_id"].(string)
	if !strings.HasPrefix(spid, "p_") || ssid == "" || ssid == "ignored-by-vaultd" {
		t.Fatalf("%v", sres)
	}
	signupNorm = strings.NewReplacer(spid, "p_FIXTURE-SIGNUP-PENDING-ID", ssid, "FIXTURE-SIGNUP-ID")
	okOf(run(es, "save_login_signup_replace", "agent", agentPeer, "save_login", map[string]any{"origin": "https://signup.example",
		"username": "dave", "password": "pw-SIGNUP-TWO", "replaces": spid}), "save_login replace")
	run(es, "save_login_replace_unknown", "agent", agentPeer, "save_login", map[string]any{"origin": "https://signup.example",
		"username": "dave", "password": "pw-SIGNUP-THREE", "replaces": "p_AAAAAAAAAAAAAAAAAAAAAA"})

	f.mu.Lock()
	f.origin = "https://news.example"
	f.mu.Unlock()
	vsite.user, vsite.pw = "carol", "pw-PENDING-SENTINEL"
	res = okOf(run(e, "login_pending_item", "agent", agentPeer, "login", map[string]any{"item": pendingID, "cdp_url": f.url(), "target_id": "T1"}), "login pending")
	vsite.user, vsite.pw = "bob", "pw-SENTINEL-1234"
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
	run(e, "login_site_owned_elsewhere", "agent", agentPeer, "login", map[string]any{"item": idLogin, "cdp_url": f.url(), "target_id": "T1"})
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

	// exec_run + approval (CLI = agent uid; approval_issue = link uid). exec_env no longer exists: the agent
	// never receives values, vaultd runs the approved command and returns redacted output.
	e.d.ExecDial = InProcessExecDial
	xargv, xcwd := execHelperArgv(), execCwd()
	xbind, err := InspectExec(xargv, xcwd, agentUID)
	if err != nil {
		t.Fatal(err)
	}
	esc := func(v string) string { b, _ := json.Marshal(v); return string(b[1 : len(b)-1]) }
	execNorm = strings.NewReplacer(esc(xbind.ExePath), "/usr/local/bin/fixture-cmd", esc(xcwd), "/work",
		xbind.ExeSHA, strings.Repeat("e", 64), xbind.Digest, strings.Repeat("d", 64), ArgvSHA256(xargv), strings.Repeat("a", 64))
	runArgs := map[string]any{"labels": []any{"Shop API"}, "argv": xargv, "cwd": xcwd,
		"env": map[string]any{"HOME": "/home/synus", "LANG": "C.UTF-8"}}
	run(e, "exec_run_approval_required", "cli", agentPeer, "exec_run", runArgs)
	run(e, "exec_env_agent_refused", "cli", agentPeer, "exec_env", map[string]any{"labels": []any{"Shop API"},
		"argv_sha256": strings.Repeat("ab", 32), "approval_token": "x"})
	tok := okOf(run(e, "approval_issue_ok", "link", linkPeer, "approval_issue",
		map[string]any{"labels": []any{"Shop API"}, "argv": xargv, "cwd": xcwd, "expect": xbind, "ttl_s": 300}), "issue")["approval_token"].(string)
	tokenNorm[tok] = "FIXTURE-APPROVAL-TOKEN"
	runArgs["approval_token"] = tok
	okOf(run(e, "exec_run_ok", "cli", agentPeer, "exec_run", runArgs), "exec")
	run(e, "exec_run_token_reused", "cli", agentPeer, "exec_run", runArgs)
	run(e, "approval_issue_agent_refused", "agent", agentPeer, "approval_issue",
		map[string]any{"labels": []any{"Shop API"}, "argv": xargv, "cwd": xcwd, "expect": xbind})

	for _, r := range raws {
		cases = append(cases, fixtureCase{Name: r.name, Peer: r.peer, Request: finalize(r.rq), Response: finalize(r.rs)})
	}
	for _, c := range cases {
		if strings.Contains(string(c.Request)+string(c.Response), "pw-PENDING-SENTINEL") && c.Name != "save_login_ok" {
			t.Fatalf("%s leaks the pending password", c.Name)
		}
	}
	for _, c := range cases {
		// No op hands back values (exec_run returns redacted output). Everything else must be value-free.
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
