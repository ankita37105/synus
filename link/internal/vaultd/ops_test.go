package vaultd

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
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

// ---- login (formerly fill / totp_fill) ----

// fillSetup returns a daemon holding the "Shop" login, a fake AGENT browser (f, websocket CDP on the allowed port) and,
// in e.site, the scripted vault browser the daemon logs in with.
func fillSetup(t *testing.T, origin string) (*tenv, *fakeCDP) {
	shortVB(t)
	e := newEnv(t)
	f := newFakeCDP(t, origin)
	e.d.Cfg.CDPPorts = []int{f.port()}
	e.site = newFakeSite(t, "bob", "pw-SENTINEL-1234")
	e.d.BrowserDial = e.site.dial
	e.grant()
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, loginPayload()))
	return e, f
}

func fillArgs(f *fakeCDP) map[string]any {
	return map[string]any{"item": "shop", "cdp_url": f.url(), "target_id": "T1"}
}

func loginArgs(f *fakeCDP, extra map[string]any) map[string]any {
	a := fillArgs(f)
	for k, v := range extra {
		a[k] = v
	}
	return a
}

func TestLoginTypesOnlyInTheVaultBrowser(t *testing.T) {
	e, f := fillSetup(t, "null") // the agent tab is blank
	res := e.must(agentPeer, "login", loginArgs(f, map[string]any{"start_url": "https://shop.example/login"}))
	if res["origin"] != "https://shop.example" || res["logged_in"] != true {
		t.Fatalf("%v", res)
	}
	typed := e.site.typedAll()
	if len(typed) != 2 || typed[0] != (siteTyped{"usr", "bob"}) || typed[1] != (siteTyped{"pw", "pw-SENTINEL-1234"}) {
		t.Fatalf("%+v", typed)
	}
	if e.site.keys != 1 || e.site.navURL != "https://shop.example/login" {
		t.Fatalf("keys=%d nav=%q", e.site.keys, e.site.navURL)
	}
	// Nothing was typed into the AGENT browser, and the reply carries no value.
	if n := len(f.typedTexts()); n != 0 {
		t.Fatalf("%d texts typed into the agent browser", n)
	}
	if s := toJSON(res); strings.Contains(s, "pw-SENTINEL") || strings.Contains(s, "bob") || strings.Contains(s, "SESSION-SENTINEL") {
		t.Fatalf("login result leaked a value: %s", s)
	}
	waitFor(t, "vault browser closed", e.site.wasClosed)
	// Cookies read for the allowed origin only, and only those that apply to it are injected into the agent browser.
	if strings.Join(e.site.urls, ",") != "https://api.shop.example/,https://shop.example/" {
		t.Fatalf("getCookies urls: %v", e.site.urls)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for _, c := range f.setCookies {
		names = append(names, c["name"].(string))
	}
	if len(names) != 2 || names[0] != "sid" || names[1] != "wide" || res["cookies_applied"].(float64) != 2 {
		t.Fatalf("injected %v (%v)", names, res)
	}
}

func TestLoginOldNamesAreAliases(t *testing.T) {
	e, f := fillSetup(t, "null")
	// totp_fill before any login: nothing to acknowledge, nothing typed.
	e.wantErr(agentPeer, "totp_fill", map[string]any{"item": "Shop", "cdp_url": f.url(), "target_id": "T1", "selector": "#otp"}, "bad_request")
	args := fillArgs(f)
	args["fields"] = []any{map[string]any{"field": "username", "selector": "input[name=email]"}, map[string]any{"field": "password", "selector": "#pw"}}
	res := e.must(agentPeer, "fill", args)
	if res["logged_in"] != true || res["submitted"] != true || len(res["filled"].([]any)) != 2 {
		t.Fatalf("%v", res)
	}
	if n := len(f.typedTexts()); n != 0 {
		t.Fatalf("%d texts typed into the agent browser", n)
	}
	r := e.must(agentPeer, "totp_fill", map[string]any{"item": "Shop", "cdp_url": f.url(), "target_id": "T1", "selector": "#otp"})
	if r["filled"] != true || r["handled_by"] != "login" || len(e.site.typedAll()) != 2 {
		t.Fatalf("%v %+v", r, e.site.typedAll())
	}
	e.wantErr(linkPeer, "login", fillArgs(f), "unauthorized_peer")
}

func TestLoginStartURLMustBeAnAllowedOrigin(t *testing.T) {
	e, f := fillSetup(t, "null")
	for _, u := range []string{"https://evil.example/login", "https://shop.example.evil.example/", "http://shop.example/login",
		"https://shop.example:8443/", "https://user:pw@shop.example/", "ftp://shop.example/", "javascript:alert(1)", "https://api.shop.example.evil/"} {
		r := e.call(agentPeer, "login", loginArgs(f, map[string]any{"start_url": u}))
		if r.OK {
			t.Fatalf("start_url %q accepted", u)
		}
	}
	if e.site.dials != 0 || len(e.site.typedAll()) != 0 {
		t.Fatalf("a browser was started or text typed for a refused start_url (dials=%d)", e.site.dials)
	}
	e.wantErr(agentPeer, "login", loginArgs(f, map[string]any{"start_url": "https://evil.example/login"}), "origin_mismatch")
	// allowed_hosts count as allowed origins; the item saved login URL is the default.
	e.must(agentPeer, "login", loginArgs(f, map[string]any{"start_url": "https://api.shop.example/sso"}))
	if e.site.navURL != "https://api.shop.example/sso" {
		t.Fatalf("nav %q", e.site.navURL)
	}
	e.must(agentPeer, "login", fillArgs(f))
	if e.site.navURL != "https://shop.example/login" {
		t.Fatalf("nav %q", e.site.navURL)
	}
}

func TestLoginRefusesRedirectOffOrigin(t *testing.T) {
	e, f := fillSetup(t, "null")
	e.site.redirect = "https://evil.example"
	e.wantErr(agentPeer, "login", fillArgs(f), "origin_mismatch")
	if n := len(e.site.typedAll()); n != 0 {
		t.Fatalf("typed %d texts on a redirected page", n)
	}
}

func TestLoginRefusesFieldThatIsNotTheActiveElement(t *testing.T) {
	e, f := fillSetup(t, "null")
	e.site.inactive = true
	e.wantErr(agentPeer, "login", fillArgs(f), "unsafe_field")
	if n := len(e.site.typedAll()); n != 0 {
		t.Fatalf("typed %d texts into a field that was not the active element", n)
	}
	if n := len(f.setCookies); n != 0 {
		t.Fatalf("cookies applied after a refusal: %d", n)
	}
}

func TestLoginRefusesFieldInAnIframe(t *testing.T) {
	e, f := fillSetup(t, "null")
	e.site.inIframe = true
	e.wantErr(agentPeer, "login", fillArgs(f), "unsafe_field")
	if n := len(e.site.typedAll()); n != 0 {
		t.Fatalf("typed %d texts into an iframe field", n)
	}
}

func TestLoginTwoStepFormWithTOTP(t *testing.T) {
	e, f := fillSetup(t, "null")
	totpNow = func() time.Time { return time.Unix(59, 0).Add(-20 * time.Second) } // 11 s into the step
	defer func() { totpNow = time.Now }()
	spec, err := parseTOTP("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := spec.code(totpNow())
	e.site.twoStep, e.site.needOTP, e.site.otpCode = true, true, code
	res := e.must(agentPeer, "login", fillArgs(f))
	if res["logged_in"] != true || res["second_factor"] != true {
		t.Fatalf("%v", res)
	}
	typed := e.site.typedAll()
	want := []siteTyped{{"usr", "bob"}, {"pw", "pw-SENTINEL-1234"}, {"otp", code}}
	if len(typed) != 3 || typed[0] != want[0] || typed[1] != want[1] || typed[2] != want[2] {
		t.Fatalf("%+v", typed)
	}
	if strings.Contains(toJSON(res), code) {
		t.Fatal("the code was returned")
	}
	if n := len(f.typedTexts()); n != 0 {
		t.Fatalf("%d texts typed into the agent browser", n)
	}
}

func TestLoginFailureAppliesNothing(t *testing.T) {
	e, f := fillSetup(t, "null")
	e.site.pw = "another-password" // the site rejects the saved one
	e.wantErr(agentPeer, "login", fillArgs(f), "login_failed")
	if len(f.setCookies) != 0 {
		t.Fatal("cookies applied after a failed login")
	}
	// A site that wants a code the item does not have.
	e.site.pw = "pw-SENTINEL-1234"
	e.site.needOTP = true
	p := loginPayload()
	delete(p, "totp_secret")
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 2, p))
	e.wantErr(agentPeer, "login", fillArgs(f), "second_factor_required")
	if len(f.setCookies) != 0 {
		t.Fatal("cookies applied without finishing the second factor")
	}
}

func TestLoginRefusesWhenAgentBrowserCannotBeVerified(t *testing.T) {
	e, f := fillSetup(t, "null")
	e.d.CDPOwnerCheck = func(string, int) (string, error) {
		return "", errf("cdp_not_agent_browser", "not the agent browser")
	}
	e.wantErr(agentPeer, "login", fillArgs(f), "cdp_not_agent_browser")
	if e.site.dials != 0 || len(e.site.typedAll()) != 0 || len(f.setCookies) != 0 {
		t.Fatalf("browser started or session applied (dials=%d)", e.site.dials)
	}
}

func TestLoginRefusals(t *testing.T) {
	e, f := fillSetup(t, "null")
	bad := fillArgs(f)
	bad["cdp_url"] = "http://10.0.0.5:9222"
	e.wantErr(agentPeer, "login", bad, "no_target")
	bad["cdp_url"] = "http://127.0.0.1:1"
	e.wantErr(agentPeer, "login", bad, "no_target")
	bad = fillArgs(f)
	bad["target_id"] = "bad id!"
	e.wantErr(agentPeer, "login", bad, "no_target")
	nf := fillArgs(f)
	nf["item"] = "Nope"
	e.wantErr(agentPeer, "login", nf, "not_found")
	// The agent tab is on a foreign origin: the session is not injected there.
	f.mu.Lock()
	f.origin = "https://evil.example"
	f.mu.Unlock()
	e.wantErr(agentPeer, "login", fillArgs(f), "origin_mismatch")
	if len(f.setCookies) != 0 {
		t.Fatal("cookies applied to a page on another origin")
	}
	// No vault browser installed.
	e.d.BrowserDial = nil
	e.d.Cfg.BrowserSocket = filepath.Join(t.TempDir(), "none.sock")
	f.mu.Lock()
	f.origin = "null"
	f.mu.Unlock()
	e.wantErr(agentPeer, "login", fillArgs(f), "no_browser")
}

func TestSessionApplyRefusesWhenAgentBrowserCannotBeVerified(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	captureShop(t, e, f, []map[string]any{{"name": "sid", "value": "v", "domain": "shop.example", "path": "/", "expires": float64(time.Now().Add(100 * time.Hour).Unix())}})
	f.mu.Lock()
	f.origin = "null"
	f.mu.Unlock()
	e.d.CDPOwnerCheck = func(string, int) (string, error) {
		return "", errf("cdp_not_agent_browser", "not the agent browser")
	}
	e.wantErr(agentPeer, "session_apply", map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://shop.example"}, "cdp_not_agent_browser")
	if len(f.setCookies) != 0 {
		t.Fatal("session applied to an unverified browser")
	}
}

func TestReadAllowedCookiesDropsOtherHosts(t *testing.T) {
	site := newFakeSite(t, "u", "p")
	c1, c2 := net.Pipe()
	go site.serve(c2)
	c := newCDPConn(newPipeTransport(c1))
	defer c.close()
	s := &cdpSession{c: c, sid: "S1"}
	got, err := readAllowedCookies(context.Background(), s, map[string]bool{"https://shop.example": true})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, k := range got {
		names = append(names, k.Name)
	}
	if strings.Join(names, ",") != "sid,wide" {
		t.Fatalf("%v", names)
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

// ---- exec_run (the old exec_env tests live in exec_run_test.go) ----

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
	if s := toJSON(l); !strings.Contains(s, "GitHub Main") || strings.Contains(s, "hunter2") {
		t.Fatalf("%s", s)
	}
	// Usable through exec_run (run through the daemon, redacted), never returned as a value.
	e.d.ExecDial = InProcessExecDial
	argv, cwd := execHelperArgv(), execCwd()
	tok := issueFor(e, []any{"GitHub Main"}, argv, cwd)
	r := e.must(agentPeer, "exec_run", map[string]any{"labels": []any{"GitHub Main"}, "argv": argv, "cwd": cwd, "approval_token": tok})
	if js := toJSON(r); strings.Contains(js, "hunter2") || strings.Contains(js, "octo") ||
		!strings.Contains(js, "«vault:GitHub Main.password»") {
		t.Fatalf("%s", js)
	}
	// Missing file is not an error. put_env / delete_env work for the link, never for the agent.
	if n, err := e.d.MigrateEnvJSON(p); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	e.wantErr(agentPeer, "put_env", map[string]any{"id": "e2", "label": "Other", "site_url": "other.example", "username": "u", "password": "p"}, "unauthorized_peer")
	e.must(linkPeer, "put_env", map[string]any{"id": "e2", "label": "Other", "site_url": "other.example", "username": "u", "password": "p"})
	if n := len(e.must(agentPeer, "list", map[string]any{})["items"].([]any)); n != 2 {
		t.Fatalf("%d", n)
	}
	e.wantErr(agentPeer, "delete_env", map[string]any{"id": "e2"}, "unauthorized_peer")
	e.must(linkPeer, "delete_env", map[string]any{"id": "e2"})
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
	r := e.must(linkPeer, "pv_recover", e.signedSetPin("rs1", seal(map[string]string{"pin": "1234"}), time.Now().Unix()))
	if r["code"] != "pin_weak" {
		t.Fatalf("%v", r)
	}
	e.must(linkPeer, "pv_recover", e.signedSetPin("rs2", seal(map[string]string{"pin": "1234567890"}), time.Now().Unix()))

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

func TestListShowsLoginUsernameOnly(t *testing.T) {
	e, _ := fillSetup(t, "https://shop.example")
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
	for _, it := range e.must(agentPeer, "list", map[string]any{})["items"].([]any) {
		m := it.(map[string]any)
		switch m["type"] {
		case "login":
			if m["username"] != "bob" {
				t.Fatalf("login username: %v", m)
			}
		default:
			if _, has := m["username"]; has {
				t.Fatalf("non-login item has username: %v", m)
			}
		}
		if js := toJSON(m); strings.Contains(js, "SENTINEL") || strings.Contains(js, "GEZDGNBV") {
			t.Fatalf("list leaked a secret: %s", js)
		}
	}
	// A login without a username lists an empty string.
	p := loginPayload()
	p["label"], p["username"] = "Anon", ""
	e.must(linkPeer, "pv_put", e.putArgs("CCCCCCCCCCCCCCCCCCCCCC", "login", 1, p))
	for _, it := range e.must(agentPeer, "list", map[string]any{"type": "login"})["items"].([]any) {
		m := it.(map[string]any)
		if m["label"] == "Anon" && m["username"] != "" {
			t.Fatalf("%v", m)
		}
	}
}

func TestSessionPerItemNoCrossAccountLeak(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	const idB = "DDDDDDDDDDDDDDDDDDDDDD"
	pb := loginPayload()
	pb["label"], pb["username"] = "Shop B", "alice"
	e.must(linkPeer, "pv_put", e.putArgs(idB, "login", 1, pb))
	origin := "https://shop.example"
	args := func(item string) map[string]any {
		a := map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": origin}
		if item != "" {
			a["item"] = item
		}
		return a
	}
	setCookie := func(v string) {
		f.mu.Lock()
		f.cookies = []map[string]any{{"name": "sid", "value": v, "domain": "shop.example", "path": "/", "expires": -1, "secure": true, "sameSite": "Lax", "session": true}}
		f.localStore = `[]`
		f.origin = origin
		f.mu.Unlock()
	}
	blank := func() {
		f.mu.Lock()
		f.origin, f.setCookies = "null", nil
		f.mu.Unlock()
	}
	applied := func() string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return toJSON(f.setCookies)
	}
	setCookie("COOKIE-A")
	e.must(agentPeer, "session_capture", args(idLogin))
	setCookie("COOKIE-B")
	e.must(agentPeer, "session_capture", args(idB))

	blank()
	e.must(agentPeer, "session_apply", args(idLogin))
	if got := applied(); !strings.Contains(got, "COOKIE-A") || strings.Contains(got, "COOKIE-B") {
		t.Fatalf("item A got %s", got)
	}
	blank()
	e.must(agentPeer, "session_apply", args(idB))
	if got := applied(); !strings.Contains(got, "COOKIE-B") || strings.Contains(got, "COOKIE-A") {
		t.Fatalf("item B got %s", got)
	}
	// No legacy record and no item: nothing to apply; per-item records are not a site-wide fallback.
	e.wantErr(agentPeer, "session_apply", args(""), "not_found")
	// An item that never captured anything gets nothing (not B's session).
	pc := loginPayload()
	pc["label"], pc["username"] = "Shop C", "carol"
	e.must(linkPeer, "pv_put", e.putArgs("EEEEEEEEEEEEEEEEEEEEEE", "login", 1, pc))
	e.wantErr(agentPeer, "session_apply", args("EEEEEEEEEEEEEEEEEEEEEE"), "not_found")
	// An item that does not list the origin is refused.
	po := loginPayload()
	po["label"], po["origins"] = "Other site", []any{"https://other.example"}
	e.must(linkPeer, "pv_put", e.putArgs("FFFFFFFFFFFFFFFFFFFFFF", "login", 1, po))
	e.wantErr(agentPeer, "session_capture", args("FFFFFFFFFFFFFFFFFFFFFF"), "origin_mismatch")

	// Status shows both accounts; health collapses them to one origin_blind entry.
	st := e.must(agentPeer, "session_status", map[string]any{})["sessions"].([]any)
	if len(st) != 2 {
		t.Fatalf("%v", st)
	}
	e.d.S.mu.Lock()
	h := e.d.healthLocked()
	e.d.S.mu.Unlock()
	if len(h.Items) != 1 || h.Items[0].OriginBlind != siteHash(origin) || h.Fresh != 1 {
		t.Fatalf("%+v", h)
	}
	// list marks only the items that have their own session (or a legacy one).
	has := map[string]any{}
	for _, it := range e.must(agentPeer, "list", map[string]any{})["items"].([]any) {
		m := it.(map[string]any)
		has[m["item_id"].(string)] = m["has_session"]
	}
	if has[idLogin] != true || has[idB] != true {
		t.Fatalf("%v", has)
	}

	// A legacy per-site record exists now; item B (own record) and item C (none) must not read it.
	blank()
	setCookie("COOKIE-LEGACY")
	e.must(agentPeer, "session_capture", args(""))
	blank()
	e.wantErr(agentPeer, "session_apply", args("EEEEEEEEEEEEEEEEEEEEEE"), "not_found")
	if got := applied(); got != "null" {
		t.Fatalf("item C received cookies: %s", got)
	}
	blank()
	e.must(agentPeer, "session_apply", args(idB))
	if got := applied(); !strings.Contains(got, "COOKIE-B") || strings.Contains(got, "LEGACY") || strings.Contains(got, "COOKIE-A") {
		t.Fatalf("item B after legacy: %s", got)
	}
	// Without an item only the legacy record applies.
	blank()
	e.must(agentPeer, "session_apply", args(""))
	if got := applied(); !strings.Contains(got, "COOKIE-LEGACY") || strings.Contains(got, "COOKIE-A") || strings.Contains(got, "COOKIE-B") {
		t.Fatalf("legacy apply: %s", got)
	}
	// A record whose bound item does not match the requested one is refused (file swapped on disk).
	keyA, keyB := sessionKey(siteHash(origin), idLogin), sessionKey(siteHash(origin), idB)
	e.d.S.mu.Lock()
	recA, _ := e.d.S.loadSession(keyA)
	e.d.S.mu.Unlock()
	e.d.S.mu.Lock()
	_ = e.d.S.saveSession(keyB, recA)
	e.d.S.mu.Unlock()
	blank()
	e.wantErr(agentPeer, "session_apply", args(idB), "not_found")
	// Hub-bound state never carries a username.
	st2 := toJSON(e.must(linkPeer, "pv_state", map[string]any{}))
	hh := toJSON(e.must(linkPeer, "pv_health", map[string]any{}))
	for _, js := range []string{st2, hh} {
		if strings.Contains(js, "bob") || strings.Contains(js, "alice") || strings.Contains(js, "username") {
			t.Fatalf("hub-bound output has a username: %s", js)
		}
	}
	// Forgetting the site removes every record of it.
	e.must(linkPeer, "pv_session_forget", map[string]any{"origin_blind": siteHash(origin)})
	if st := e.must(agentPeer, "session_status", map[string]any{})["sessions"].([]any); len(st) != 0 {
		t.Fatalf("%v", st)
	}
}
