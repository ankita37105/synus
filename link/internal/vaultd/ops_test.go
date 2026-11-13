package vaultd

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/fingerprint"
)

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---- totp ----

func TestTOTPRFC6238Vectors(t *testing.T) {
	// RFC 6238 appendix B, SHA-1, secret "12345678901234567890", 8 digits.
	spec, err := parseTOTP("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ")
	if err != nil {
		t.Fatal(err)
	}
	spec.digits = 8
	for ts, want := range map[int64]string{59: "94287082", 1111111109: "07081804", 1111111111: "14050471", 1234567890: "89005924", 2000000000: "69279037"} {
		got, _ := spec.code(time.Unix(ts, 0))
		if got != want {
			t.Fatalf("T=%d got %s want %s", ts, got, want)
		}
	}
	s6, _ := parseTOTP("otpauth://totp/x?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=6&period=30")
	if c, valid := s6.code(time.Unix(59, 0)); c != "287082" || valid != 1 {
		t.Fatal(c, valid)
	}
}

func TestNormOrigin(t *testing.T) {
	ok := map[string]string{
		"https://Shop.Example:443/login?x=1": "https://shop.example",
		"https://shop.example:8443/":         "https://shop.example:8443",
		"http://localhost:80":                "http://localhost",
		"http://127.0.0.1:3000/x":            "http://127.0.0.1:3000",
	}
	for in, want := range ok {
		got, err := NormOrigin(in)
		if err != nil || got != want {
			t.Fatalf("%s -> %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"http://shop.example", "ftp://x", "", "not a url", "https://", "https://exämple.com"} {
		if _, err := NormOrigin(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// ---- fill ----

func fillSetup(t *testing.T, origin string) (*tenv, *fakeCDP) {
	e := newEnv(t)
	f := newFakeCDP(t, origin)
	e.d.Cfg.CDPPorts = []int{f.port()}
	e.grant()
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, loginPayload()))
	return e, f
}

func fillArgs(f *fakeCDP) map[string]any {
	return map[string]any{"item": "shop", "cdp_url": f.url(), "target_id": "T1",
		"fields": []any{map[string]any{"field": "username", "selector": "input[name=email]", "clear": true},
			map[string]any{"field": "password", "selector": "#pw"}}, "submit": "key:Enter"}
}

func TestFillTypesOnExactOrigin(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	res := e.must(agentPeer, "fill", fillArgs(f))
	if res["origin"] != "https://shop.example" || res["submitted"] != true {
		t.Fatalf("%v", res)
	}
	typed := f.typedTexts()
	if len(typed) != 2 || typed[0].text != "bob" || typed[0].node != 11 || typed[1].text != "pw-SENTINEL-1234" || typed[1].node != 12 {
		t.Fatalf("%+v", typed)
	}
	// The result carries names and flags only, never a value.
	if s := toJSON(res); strings.Contains(s, "pw-SENTINEL") || strings.Contains(s, "bob") {
		t.Fatalf("fill result leaked a value: %s", s)
	}
	if len(f.keys) != 2 {
		t.Fatalf("enter not pressed: %v", f.keys)
	}
}

func TestFillOriginMismatchTypesNothing(t *testing.T) {
	for _, origin := range []string{"https://evil.example", "https://shop.example.evil.example", "http://shop.example", "https://shop.example:8443", "null", ""} {
		e, f := fillSetup(t, origin)
		e.wantErr(agentPeer, "fill", fillArgs(f), "origin_mismatch")
		if n := len(f.typedTexts()); n != 0 {
			t.Fatalf("origin %q: %d texts typed", origin, n)
		}
		e.wantErr(agentPeer, "totp_fill", map[string]any{"item": "Shop", "cdp_url": f.url(), "target_id": "T1", "selector": "#otp"}, "origin_mismatch")
		if n := len(f.typedTexts()); n != 0 {
			t.Fatalf("origin %q: totp typed", origin)
		}
	}
}

func TestFillStopsWhenPageNavigatesAway(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	f.originAfter = 2 // initial check + first field pass; then the page "navigates"
	f.originLater = "https://evil.example"
	e.wantErr(agentPeer, "fill", fillArgs(f), "origin_mismatch")
	if n := len(f.typedTexts()); n > 1 {
		t.Fatalf("typed %d fields after navigation", n)
	}
	for _, tt := range f.typedTexts() {
		if tt.text == "pw-SENTINEL-1234" {
			t.Fatal("password typed off-origin")
		}
	}
}

func TestFillRefusals(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	// Non-loopback / disallowed port.
	bad := fillArgs(f)
	bad["cdp_url"] = "http://10.0.0.5:9222"
	e.wantErr(agentPeer, "fill", bad, "no_target")
	bad["cdp_url"] = "http://127.0.0.1:1"
	e.wantErr(agentPeer, "fill", bad, "no_target")
	bad2 := fillArgs(f)
	bad2["target_id"] = "nope"
	e.wantErr(agentPeer, "fill", bad2, "no_target")
	// Unknown label, unknown field, missing selector match.
	nf := fillArgs(f)
	nf["item"] = "Nope"
	e.wantErr(agentPeer, "fill", nf, "not_found")
	uf := fillArgs(f)
	uf["fields"] = []any{map[string]any{"field": "ssn", "selector": "#pw"}}
	e.wantErr(agentPeer, "fill", uf, "field_not_found")
	miss := fillArgs(f)
	miss["fields"] = []any{map[string]any{"field": "username", "selector": "#missing"}, map[string]any{"field": "password", "selector": "#pw"}}
	res := e.must(agentPeer, "fill", miss)
	fl := res["filled"].([]any)
	if fl[0].(map[string]any)["ok"] != false || fl[0].(map[string]any)["code"] != "field_not_found" || fl[1].(map[string]any)["ok"] != true {
		t.Fatalf("%v", res)
	}
	if res["submitted"] != false {
		t.Fatal("submitted despite a failed field")
	}
	// Peers outside the agent set.
	e.wantErr(linkPeer, "fill", fillArgs(f), "unauthorized_peer")
}

func TestTOTPFillTypesCodeNeverReturnsIt(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	totpNow = func() time.Time { return time.Unix(59, 0).Add(-20 * time.Second) } // 11 s into step
	defer func() { totpNow = time.Now }()
	res := e.must(agentPeer, "totp_fill", map[string]any{"item": "Shop", "cdp_url": f.url(), "target_id": "T1", "selector": "#otp"})
	if res["filled"] != true {
		t.Fatalf("%v", res)
	}
	typed := f.typedTexts()
	if len(typed) != 1 || len(typed[0].text) != 6 {
		t.Fatalf("%+v", typed)
	}
	if strings.Contains(toJSON(res), typed[0].text) {
		t.Fatal("code returned")
	}
}

// ---- http ----

func httpSetup(t *testing.T, h http.HandlerFunc) (*tenv, *httptest.Server, string) {
	e := newEnv(t)
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	e.d.AllowPrivate = true
	e.d.TLSConfig = &tls.Config{RootCAs: pool}
	u, _ := url.Parse(srv.URL)
	hostport := u.Host // 127.0.0.1:port
	e.grant()
	lp := loginPayload()
	lp["allowed_hosts"] = []any{hostport}
	ep := envPayload()
	ep["allowed_hosts"] = []any{hostport}
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, lp))
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, ep))
	return e, srv, hostport
}

func TestHTTPSubstitutionAndRedaction(t *testing.T) {
	const key = "sk-SENTINEL-ENVKEY-0123456789abcdef"
	var gotAuth, gotBody string
	e, srv, _ := httpSetup(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b := make([]byte, 200)
		n, _ := r.Body.Read(b)
		gotBody = string(b[:n])
		w.Header().Set("Set-Cookie", "session=abc")
		w.Header().Set("X-Echo", "echo:"+key)
		// Echo the key raw, URL-encoded, base64 and inside JSON, plus an unrelated token.
		w.Write([]byte(`{"raw":"` + key + `","b64":"` + base64.StdEncoding.EncodeToString([]byte(key)) + `","hex":"` +
			hex.EncodeToString([]byte(key)) + `","tok":"ghp_abcdefghijklmnopqrstuvwxyz0123456789","pw":"pw-SENTINEL-1234"}`))
	})
	res := e.must(agentPeer, "http", map[string]any{"method": "POST", "url": srv.URL + "/orders",
		"headers": map[string]any{"Authorization": "Bearer {{vault:Shop API.value}}"},
		"body":    `{"user":"{{vault:Shop.username}}"}`})
	if gotAuth != "Bearer "+key {
		t.Fatalf("substitution did not happen: %q", gotAuth)
	}
	if gotBody != `{"user":"bob"}` {
		t.Fatalf("body %q", gotBody)
	}
	out := toJSON(res)
	for _, leak := range []string{key, base64.StdEncoding.EncodeToString([]byte(key)), hex.EncodeToString([]byte(key)), "ghp_abcdef"} {
		if strings.Contains(out, leak) {
			t.Fatalf("response leaked %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, "«vault:Shop API.value»") || res["redacted"].(float64) < 4 {
		t.Fatalf("not redacted: %s", out)
	}
	hdrs := res["headers"].(map[string]any)
	if _, ok := hdrs["Set-Cookie"]; ok {
		t.Fatal("Set-Cookie not dropped")
	}
	if strings.Contains(toJSON(hdrs), key) {
		t.Fatal("header leaked")
	}
	// The password was not requested, so it is not a vault value for redaction purposes, but
	// the requested username must be.
	_ = res
}

func TestHTTPHostEnforcement(t *testing.T) {
	e, srv, hostport := httpSetup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	// A credential is never sent to a host it is not allowed for.
	e.wantErr(agentPeer, "http", map[string]any{"url": "https://evil.example/x",
		"headers": map[string]any{"X-K": "{{vault:Shop API.value}}"}}, "host_not_allowed")
	// Host smuggled in through the substituted value is also checked on the final URL.
	e.wantErr(agentPeer, "http", map[string]any{"url": "https://{{vault:Shop.username}}/x",
		"headers": map[string]any{"X-K": "{{vault:Shop API.value}}"}}, "host_not_allowed")
	// Plain http and unknown labels / fields.
	e.wantErr(agentPeer, "http", map[string]any{"url": "http://" + hostport + "/"}, "host_not_allowed")
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL, "headers": map[string]any{"X": "{{vault:Nope.value}}"}}, "not_found")
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL, "headers": map[string]any{"X": "{{vault:Shop API.nothing}}"}}, "field_not_found")
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL, "headers": map[string]any{"X": "{{vault:bad}}"}}, "bad_request")
	// Header injection through a value.
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL, "headers": map[string]any{"X\r\nY": "v"}}, "bad_request")
	// Allowed host works.
	e.must(agentPeer, "http", map[string]any{"url": srv.URL + "/ok", "headers": map[string]any{"X": "{{vault:Shop API.value}}"}})
	// Items with no allowed_hosts are never usable.
	e.must(linkPeer, "pv_put", e.putArgs("CCCCCCCCCCCCCCCCCCCCCC", "env", 1, map[string]any{"label": "Open", "name": "OPEN", "value": "v1"}))
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL, "headers": map[string]any{"X": "{{vault:Open.value}}"}}, "host_not_allowed")
}

func TestHostAllowedRules(t *testing.T) {
	cases := []struct {
		entries    []string
		host, port string
		want       bool
	}{
		{[]string{"shop.example"}, "shop.example", "", true},
		{[]string{"shop.example"}, "shop.example", "443", true},
		{[]string{"shop.example"}, "shop.example", "8443", false},
		{[]string{"shop.example:8443"}, "shop.example", "8443", true},
		{[]string{"shop.example:8443"}, "shop.example", "443", false},
		{[]string{"*.shop.example"}, "api.shop.example", "", true},
		{[]string{"*.shop.example"}, "shop.example", "", false},
		{[]string{"*.shop.example"}, "evilshop.example", "", false},
		{[]string{"*.shop.example"}, "a.b.shop.example", "", true},
		{[]string{"203.0.113.9"}, "203.0.113.9", "", true},
		{[]string{"*.0.113.9"}, "203.0.113.9", "", false},
		{nil, "shop.example", "", false},
	}
	for _, c := range cases {
		if got := hostAllowed(c.entries, c.host, c.port); got != c.want {
			t.Errorf("%v %s:%s got %v", c.entries, c.host, c.port, got)
		}
	}
}

func TestHTTPSSRFGuardAndRedirects(t *testing.T) {
	hits := 0
	e, srv, hostport := httpSetup(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/redir" {
			http.Redirect(w, r, "https://evil.example/steal", http.StatusFound)
			return
		}
		w.Write([]byte("ok"))
	})
	// Redirects are not followed by default: the 302 is returned as is.
	res := e.must(agentPeer, "http", map[string]any{"url": srv.URL + "/redir", "headers": map[string]any{"X": "{{vault:Shop API.value}}"}})
	if res["status"].(float64) != 302 {
		t.Fatalf("%v", res)
	}
	// Followed redirect to a host that is not allowed: refused.
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL + "/redir", "follow_redirects": true,
		"headers": map[string]any{"X": "{{vault:Shop API.value}}"}}, "host_not_allowed")

	// Without the test knob the loopback destination is blocked even though it is allow-listed.
	e.d.AllowPrivate = false
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL + "/x", "headers": map[string]any{"X": "{{vault:Shop API.value}}"}}, "host_not_allowed")
	_ = hostport
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.1", "172.16.5.5", "169.254.169.254", "100.64.0.1", "::1", "fd00::1", "fe80::1", "0.0.0.0", "::ffff:10.0.0.1"} {
		if !blockedIP(mustAddr(ip)) {
			t.Errorf("%s not blocked", ip)
		}
	}
	for _, ip := range []string{"93.184.216.34", "8.8.8.8", "2606:4700:4700::1111"} {
		if blockedIP(mustAddr(ip)) {
			t.Errorf("%s blocked", ip)
		}
	}
}

func TestHTTPResponseCapAndTimeout(t *testing.T) {
	e, srv, _ := httpSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			time.Sleep(1500 * time.Millisecond)
		}
		w.Write([]byte(strings.Repeat("a", 5000)))
	})
	res := e.must(agentPeer, "http", map[string]any{"url": srv.URL + "/big", "max_response_bytes": 1000})
	if res["truncated"] != true || len(res["body"].(string)) != 1000 {
		t.Fatalf("%v", len(res["body"].(string)))
	}
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL + "/slow", "timeout_ms": 300}, "timeout")
	e.wantErr(agentPeer, "http", map[string]any{"url": srv.URL + "/x", "body": strings.Repeat("x", 1<<20+1), "method": "POST"}, "too_large")
}

// ---- exec_env ----

func execSetup(t *testing.T) (*tenv, map[string]any) {
	e := newEnv(t)
	e.grant()
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, loginPayload()))
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
	sum := sha256.Sum256([]byte("curl\x00https://x"))
	return e, map[string]any{"labels": []any{"Shop API", "Shop"}, "argv_sha256": hex.EncodeToString(sum[:])}
}

func issue(e *tenv, args map[string]any) string {
	r := e.must(linkPeer, "approval_issue", map[string]any{"labels": args["labels"], "argv_sha256": args["argv_sha256"], "ttl_s": 60})
	return r["approval_token"].(string)
}

func TestExecEnvRequiresApproval(t *testing.T) {
	e, args := execSetup(t)
	// No token: refused, nothing returned.
	r := e.call(agentPeer, "exec_env", args)
	if r.OK || r.Error.Code != "approval_required" || strings.Contains(toJSON(r), "SENTINEL") {
		t.Fatalf("%+v", r)
	}
	// A made-up token.
	args["approval_token"] = enc(randBytes(32))
	e.wantErr(agentPeer, "exec_env", args, "approval_invalid")
	// The agent cannot mint a token for itself.
	e.wantErr(agentPeer, "approval_issue", map[string]any{"labels": []any{"Shop"}, "argv_sha256": args["argv_sha256"]}, "unauthorized_peer")

	// Good token: values returned once, and ONLY then.
	tok := issue(e, args)
	args["approval_token"] = tok
	res := e.must(agentPeer, "exec_env", args)
	env := res["env"].(map[string]any)
	if env["SHOP_API_KEY"] != "sk-SENTINEL-ENVKEY-0123456789abcdef" || env["SYNUS_SECRET_SHOP_USERNAME"] != "bob" || env["SYNUS_SECRET_SHOP_PASSWORD"] != "pw-SENTINEL-1234" {
		t.Fatalf("%v", env)
	}
	if res["refs"].(map[string]any)["SHOP_API_KEY"] != "Shop API.value" {
		t.Fatalf("%v", res["refs"])
	}
	// Reuse is refused.
	e.wantErr(agentPeer, "exec_env", args, "approval_invalid")
}

func TestExecEnvBindings(t *testing.T) {
	e, args := execSetup(t)
	// Wrong argv hash.
	tok := issue(e, args)
	wrong := map[string]any{"labels": args["labels"], "argv_sha256": strings.Repeat("a", 64), "approval_token": tok}
	e.wantErr(agentPeer, "exec_env", wrong, "approval_invalid")
	// ...and the token is burnt by the failed attempt.
	args["approval_token"] = tok
	e.wantErr(agentPeer, "exec_env", args, "approval_invalid")
	// Different labels than approved.
	tok2 := issue(e, args)
	other := map[string]any{"labels": []any{"Shop API"}, "argv_sha256": args["argv_sha256"], "approval_token": tok2}
	e.wantErr(agentPeer, "exec_env", other, "approval_invalid")
	// Label order and case do not matter.
	tok3 := issue(e, args)
	reordered := map[string]any{"labels": []any{"shop", "SHOP API"}, "argv_sha256": args["argv_sha256"], "approval_token": tok3}
	e.must(agentPeer, "exec_env", reordered)
	// Expired.
	tok4 := issue(e, args)
	e.d.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	args["approval_token"] = tok4
	e.wantErr(agentPeer, "exec_env", args, "approval_invalid")
	e.d.Now = time.Now
	// Link and root peers may not call it at all.
	e.wantErr(linkPeer, "exec_env", args, "unauthorized_peer")
}

// ---- save_login / inbox ----

func TestSaveLoginSealedToInbox(t *testing.T) {
	e := newEnv(t)
	// Before a roster: the pending record exists and is usable, but nothing is queued.
	r1 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://New.Example/login", "username": "alice", "password": "pw-PENDING-1", "label": "New"})
	if r1["queued_to_inbox"] != false || !strings.HasPrefix(r1["pending_id"].(string), "p_") {
		t.Fatalf("%v", r1)
	}
	if strings.Contains(toJSON(r1), "pw-PENDING-1") {
		t.Fatal("save_login returned the password")
	}
	l := e.must(agentPeer, "list", map[string]any{})["items"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["node_pending"] != true || l[0].(map[string]any)["label"] != "New" {
		t.Fatalf("%v", l)
	}
	if out := e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any); len(out) != 0 {
		t.Fatalf("queued without roster: %v", out)
	}
	// The roster arrives: the pending login is sealed to inbox_pub.
	e.grant()
	frames := e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any)
	if len(frames) != 1 {
		t.Fatalf("%d frames", len(frames))
	}
	inbox := openInbox(t, e, frames[0].(map[string]any))
	pl := inbox["payload"].(map[string]any)
	if inbox["type"] != "save_login" || pl["origin"] != "https://new.example" || pl["username"] != "alice" || pl["password"] != "pw-PENDING-1" || inbox["node_id"] != "n_1" {
		t.Fatalf("%v", inbox)
	}
	// A second save while a roster exists goes straight to the inbox.
	r2 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "bob", "password": "pw-PENDING-2"})
	if r2["queued_to_inbox"] != true {
		t.Fatalf("%v", r2)
	}
	frames = e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any)
	var ids []any
	for _, f := range frames {
		ids = append(ids, f.(map[string]any)["outbox_id"])
	}
	if len(frames) != 2 { // the first is still unacked: redelivery
		t.Fatalf("%d frames", len(frames))
	}
	e.must(linkPeer, "ack_outbox", map[string]any{"ids": ids})
	if out := e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any); len(out) != 0 {
		t.Fatalf("outbox not drained: %v", out)
	}
	// The sealed text is bound to inbox_pub: nobody else can open it.
	var other [32]byte
	_, osk, _ := box.GenerateKey(rand.Reader)
	other = *osk
	if _, ok := box.OpenAnonymous(nil, mustDec(frames[1].(map[string]any)["data"].(map[string]any)["sealed"].(string)), &e.inboxPub, &other); ok {
		t.Fatal("opened with a foreign key")
	}
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "http://insecure.example", "username": "x", "password": "y"}, "bad_request")
}

func openInbox(t *testing.T, e *tenv, f map[string]any) map[string]any {
	t.Helper()
	if f["type"] != "pv.inbox" {
		t.Fatalf("type %v", f["type"])
	}
	data := f["data"].(map[string]any)
	if len(data["id"].(string)) != 22 {
		t.Fatalf("inbox id %q", data["id"])
	}
	pt, ok := box.OpenAnonymous(nil, mustDec(data["sealed"].(string)), &e.inboxPub, &e.inboxSk)
	if !ok {
		t.Fatal("inbox entry did not open with the inbox secret key")
	}
	var m map[string]any
	if err := json.Unmarshal(pt, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// ---- legacy env migration ----

func TestEnvJSONMigrationDeletesFile(t *testing.T) {
	e := newEnv(t)
	home := t.TempDir()
	p := filepath.Join(home, "secrets", "env.json")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	entries := []EnvEntry{{ID: "e1", Label: "GitHub Main", SiteURL: "https://github.com", Username: "octo", Password: "hunter2-LEGACY", Extra: "x"}}
	b, _ := json.Marshal(entries)
	_ = os.WriteFile(p, b, 0o600)
	n, err := e.d.MigrateEnvJSON(p)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("env.json still exists")
	}
	if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
		t.Fatal("empty secrets dir left behind")
	}
	// Usable through list and exec_env, with no value in list.
	l := e.must(agentPeer, "list", map[string]any{})
	if s := toJSON(l); !strings.Contains(s, "GitHub Main") || strings.Contains(s, "hunter2") || strings.Contains(s, "octo") {
		t.Fatalf("%s", s)
	}
	sum := strings.Repeat("b", 64)
	tok := e.must(linkPeer, "approval_issue", map[string]any{"labels": []any{"GitHub Main"}, "argv_sha256": sum})["approval_token"]
	env := e.must(agentPeer, "exec_env", map[string]any{"labels": []any{"GitHub Main"}, "argv_sha256": sum, "approval_token": tok})["env"].(map[string]any)
	if env["SYNUS_SECRET_GITHUB_MAIN_PASSWORD"] != "hunter2-LEGACY" || env["SYNUS_SECRET_GITHUB_MAIN_USERNAME"] != "octo" {
		t.Fatalf("%v", env)
	}
	// Missing file is not an error. put_env / delete_env keep working through the daemon.
	if n, err := e.d.MigrateEnvJSON(p); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	e.must(agentPeer, "put_env", map[string]any{"id": "e2", "label": "Other", "site_url": "other.example", "username": "u", "password": "p"})
	if n := len(e.must(agentPeer, "list", map[string]any{})["items"].([]any)); n != 2 {
		t.Fatalf("%d", n)
	}
	e.must(agentPeer, "delete_env", map[string]any{"id": "e2"})
	if n := len(e.must(agentPeer, "list", map[string]any{})["items"].([]any)); n != 1 {
		t.Fatalf("%d", n)
	}
}

// ---- sessions ----

func TestSessionCaptureAndApply(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	f.cookies = []map[string]any{
		{"name": "sid", "value": "SESSION-SENTINEL", "domain": "shop.example", "path": "/", "expires": -1, "httpOnly": true, "secure": true, "sameSite": "Lax", "session": true},
		{"name": "pref", "value": "dark", "domain": ".shop.example", "path": "/", "expires": 2000000000, "httpOnly": false, "secure": true, "sameSite": "None"},
		{"name": "other", "value": "NOPE", "domain": "tracker.example", "path": "/"},
	}
	f.localStore = `[{"name":"token","value":"LS-SENTINEL"}]`
	// A sibling server in the roster gets the session sealed to its vault key.
	sibPub, sibSk, _ := box.GenerateKey(rand.Reader)
	sib := RosterNode{ID: "n_2", PubB64: enc(sibPub[:]), FP: fpOf(sibPub[:])}
	e.grant(sib)

	args := map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://shop.example"}
	res := e.must(agentPeer, "session_capture", args)
	if res["cookies"].(float64) != 2 || res["origins"].(float64) != 1 || toJSON(res["synced_to"]) != `["n_2"]` {
		t.Fatalf("%v", res)
	}
	if strings.Contains(toJSON(res), "SENTINEL") {
		t.Fatal("capture result leaked a value")
	}
	// Origin mismatch: nothing captured.
	f.mu.Lock()
	f.origin = "https://evil.example"
	f.mu.Unlock()
	e.wantErr(agentPeer, "session_capture", args, "origin_mismatch")
	f.mu.Lock()
	f.origin = "https://shop.example"
	f.mu.Unlock()

	frames := e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any)
	var sawInbox, sawSync bool
	for _, fr := range frames {
		m := fr.(map[string]any)
		switch m["type"] {
		case "pv.inbox":
			in := openInbox(t, e, m)
			if in["type"] != "session" || !strings.Contains(toJSON(in["payload"]), "SESSION-SENTINEL") {
				t.Fatalf("%v", in)
			}
			sawInbox = true
		case "pv.session_sync":
			d := m["data"].(map[string]any)
			to := d["to"].([]any)[0].(map[string]any)
			pt, ok := box.OpenAnonymous(nil, mustDec(to["sealed"].(string)), sibPub, sibSk)
			if !ok || to["node_id"] != "n_2" || !strings.Contains(string(pt), "LS-SENTINEL") || d["origin_blind"] != siteHash("https://shop.example") {
				t.Fatalf("bad sync frame: %v", d)
			}
			sawSync = true
		}
	}
	if !sawInbox || !sawSync {
		t.Fatalf("inbox=%v sync=%v", sawInbox, sawSync)
	}
	st := e.must(agentPeer, "session_status", map[string]any{})["sessions"].([]any)
	if len(st) != 1 || st[0].(map[string]any)["origin"] != "https://shop.example" {
		t.Fatalf("%v", st)
	}

	// Apply on a blank tab: cookies set (only those for the origin), localStorage script queued.
	f.mu.Lock()
	f.origin = "null"
	f.mu.Unlock()
	ap := e.must(agentPeer, "session_apply", args)
	if ap["applied"] != true || ap["cookies"].(float64) != 2 {
		t.Fatalf("%v", ap)
	}
	f.mu.Lock()
	if len(f.setCookies) != 2 || len(f.scripts) != 1 || !strings.Contains(f.scripts[0], "LS-SENTINEL") || !strings.Contains(f.scripts[0], `"https://shop.example"`) {
		t.Fatalf("%v / %v", f.setCookies, f.scripts)
	}
	f.origin = "https://evil.example"
	f.mu.Unlock()
	e.wantErr(agentPeer, "session_apply", args, "origin_mismatch")
	// Stale after 30 days.
	e.d.Now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	f.mu.Lock()
	f.origin = "null"
	f.mu.Unlock()
	if st := e.must(agentPeer, "session_apply", args); st["applied"] != false || st["stale"] != true {
		t.Fatalf("%v", st)
	}
	// Unknown origin.
	e.d.Now = time.Now
	e.wantErr(agentPeer, "session_apply", map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://nope.example"}, "not_found")
}

func TestSessionSyncReceive(t *testing.T) {
	e := newEnv(t)
	sibPub, _, _ := box.GenerateKey(rand.Reader)
	e.grant(RosterNode{ID: "n_2", PubB64: enc(sibPub[:]), FP: fpOf(sibPub[:])})
	state := `{"cookies":[],"origins":[{"origin":"https://shop.example","localStorage":[{"name":"a","value":"b"}]}]}`
	sealed, _ := box.SealAnonymous(nil, []byte(state), &e.d.S.kp.Public, rand.Reader)
	args := map[string]any{"origin_blind": siteHash("https://shop.example"), "from_node": "n_2", "captured_at": 1000, "sealed": enc(sealed)}
	e.must(linkPeer, "pv_session_sync", args)
	st := e.must(agentPeer, "session_status", map[string]any{"origin": "https://shop.example"})["sessions"].([]any)
	if len(st) != 1 || st[0].(map[string]any)["origin"] != "https://shop.example" {
		t.Fatalf("%v", st)
	}
	// Older copy does not replace a newer one; unknown sender refused; bad sealed refused.
	args["captured_at"] = 500
	e.must(linkPeer, "pv_session_sync", args)
	bad := map[string]any{"origin_blind": args["origin_blind"], "from_node": "n_9", "captured_at": 2000, "sealed": args["sealed"]}
	e.wantErr(linkPeer, "pv_session_sync", bad, "roster_mismatch")
	bad["from_node"] = "n_2"
	bad["sealed"] = enc(make([]byte, 64))
	e.wantErr(linkPeer, "pv_session_sync", bad, "ct_open_failed")
}

// ---- recovery ----

func TestRecoveryFlow(t *testing.T) {
	e := newEnv(t)
	e.grant()
	seal := func(v any) string {
		b, _ := json.Marshal(v)
		s, _ := box.SealAnonymous(nil, b, &e.d.S.kp.Public, rand.Reader)
		return enc(s)
	}
	// Weak PIN.
	r := e.must(linkPeer, "pv_recover", map[string]any{"action": "set_pin", "sealed_request": seal(map[string]string{"pin": "1234"})})
	if r["code"] != "pin_weak" {
		t.Fatalf("%v", r)
	}
	e.must(linkPeer, "pv_recover", map[string]any{"action": "set_pin", "sealed_request": seal(map[string]string{"pin": "1234567890"})})

	ephPub, ephSk, _ := box.GenerateKey(rand.Reader)
	uvk := randBytes(32)
	wrap, _ := box.SealAnonymous(nil, uvk, &e.d.S.kp.Public, rand.Reader)
	start := func(pin string) map[string]any {
		return e.must(linkPeer, "pv_recover", map[string]any{"action": "start", "recovery_id": "rec1",
			"sealed_request": seal(map[string]string{"pin": pin, "eph_pub": enc(ephPub[:]), "device_spki": "x", "recovery_id": "rec1"}), "node_wrap": enc(wrap)})
	}
	if r := start("0000000000"); r["code"] != "pin_wrong" || r["attempts_left"].(float64) != 4 {
		t.Fatalf("%v", r)
	}
	if r := start("1234567890"); r["status"] != "pending" || r["attempts_left"].(float64) != 5 {
		t.Fatalf("%v", r)
	}
	poll := func() map[string]any {
		return e.must(linkPeer, "pv_recover", map[string]any{"action": "poll", "recovery_id": "rec1"})
	}
	if r := poll(); r["status"] != "pending" {
		t.Fatalf("%v", r)
	}
	e.d.Now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	r = poll()
	if r["status"] != "ready" {
		t.Fatalf("%v", r)
	}
	got, ok := box.OpenAnonymous(nil, mustDec(r["sealed_uvk"].(string)), ephPub, ephSk)
	if !ok || string(got) != string(uvk) {
		t.Fatal("sealed_uvk does not hold the UVK")
	}
	// The request is forgotten after the answer.
	if r := poll(); r["code"] != "unknown" {
		t.Fatalf("%v", r)
	}
	// Lockout after 5 wrong attempts.
	e.d.Now = time.Now
	for i := 0; i < 5; i++ {
		start("1111111111")
	}
	if r := start("1234567890"); r["code"] != "locked" {
		t.Fatalf("%v", r)
	}
}

func mustDec(s string) []byte {
	b, err := dec(s)
	if err != nil {
		panic(err)
	}
	return b
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }

func fpOf(raw []byte) string { return fingerprint.Of(raw) }

func TestSessionSyncOriginField(t *testing.T) {
	e := newEnv(t)
	sibPub, _, _ := box.GenerateKey(rand.Reader)
	e.grant(RosterNode{ID: "n_2", PubB64: enc(sibPub[:]), FP: fpOf(sibPub[:])})
	seal := func(v string) string {
		s, _ := box.SealAnonymous(nil, []byte(v), &e.d.S.kp.Public, rand.Reader)
		return enc(s)
	}
	send := func(blindOrigin, sealed string) Response {
		return e.call(linkPeer, "pv_session_sync", map[string]any{"origin_blind": siteHash(blindOrigin),
			"from_node": "n_2", "captured_at": 1000, "sealed": sealed})
	}
	// New form: origin travels inside the sealed bytes (no localStorage, so origins[] is empty).
	if r := send("https://shop.example", seal(`{"origin":"https://shop.example","storage_state":{"cookies":[],"origins":[]}}`)); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	st := e.must(agentPeer, "session_status", map[string]any{"origin": "https://shop.example"})["sessions"].([]any)
	if len(st) != 1 || st[0].(map[string]any)["origin"] != "https://shop.example" {
		t.Fatalf("origin lost: %v", st)
	}
	// The stored state is the inner storage_state, not the wrapper.
	rec, err := e.d.S.loadSession(siteHash("https://shop.example"))
	if err != nil || strings.Contains(string(rec.StorageState), `"storage_state"`) {
		t.Fatalf("%v %s", err, rec.StorageState)
	}
	// Origin that does not hash to origin_blind is refused.
	if r := send("https://other.example", seal(`{"origin":"https://shop.example","storage_state":{"cookies":[],"origins":[]}}`)); r.OK || r.Error.Code != "payload_invalid" {
		t.Fatalf("%+v", r)
	}
	// Legacy bare storage_state without any origin still stores (origin unknown).
	if r := send("https://legacy.example", seal(`{"cookies":[],"origins":[]}`)); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
}
