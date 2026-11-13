package vaultd

import (
	"strings"
	"testing"
	"time"
)

func TestSessionHealthStatus(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	at := func(d time.Duration) float64 { return float64(now.Add(d).Unix()) }
	ck := func(name string, exp float64) pwCookie {
		return pwCookie{Name: name, Domain: "shop.example", Path: "/", Expires: exp}
	}
	cases := []struct {
		name     string
		cookies  []pwCookie
		captured int64
		want     string
		wantExp  int64
	}{
		{"auth far", []pwCookie{ck("sessionid", at(72*time.Hour)), ck("_ga", at(2*time.Hour))}, now.Unix(), StatusFresh, int64(at(72 * time.Hour))},
		{"auth expiring beats far tracker", []pwCookie{ck("auth_token", at(5*time.Hour)), ck("pref", at(900*time.Hour))}, now.Unix(), StatusExpiring, int64(at(5 * time.Hour))},
		{"auth expired", []pwCookie{ck("sid", at(-time.Minute)), ck("pref", at(900*time.Hour))}, now.Unix(), StatusExpired, int64(at(-time.Minute))},
		{"no auth-looking cookie uses all", []pwCookie{ck("a", at(3*time.Hour)), ck("b", at(900*time.Hour))}, now.Unix(), StatusExpiring, int64(at(3 * time.Hour))},
		{"session cookies only, young", []pwCookie{ck("sid", -1)}, now.Unix() - 3600, StatusFresh, 0},
		{"session cookies only, 31 days", []pwCookie{ck("sid", -1)}, now.Unix() - 31*24*3600, StatusExpired, 0},
		{"no cookies", nil, now.Unix(), StatusFresh, 0},
		{"far expiry but captured 31 days ago", []pwCookie{ck("sid", at(9000*time.Hour))}, now.Unix() - 31*24*3600, StatusExpired, int64(at(9000 * time.Hour))},
	}
	for _, c := range cases {
		got, exp := sessionHealth(storageState{Cookies: c.cookies}, c.captured, now)
		if got != c.want || exp != c.wantExp {
			t.Errorf("%s: got %s/%d want %s/%d", c.name, got, exp, c.want, c.wantExp)
		}
	}
}

func captureShop(t *testing.T, e *tenv, f *fakeCDP, cookies []map[string]any) {
	t.Helper()
	f.cookies = cookies
	f.localStore = `[]`
	e.must(agentPeer, "session_capture", map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://shop.example"})
}

func TestSessionStatusAndPVStateExposeStatusOnly(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	soon := float64(time.Now().Add(2 * time.Hour).Unix())
	captureShop(t, e, f, []map[string]any{
		{"name": "COOKIE-NAME-SENTINEL-sid", "value": "COOKIE-VALUE-SENTINEL", "domain": "shop.example", "path": "/", "expires": soon, "httpOnly": true, "secure": true, "sameSite": "Lax"},
	})
	site := siteHash("https://shop.example")

	st := e.must(agentPeer, "session_status", map[string]any{})["sessions"].([]any)
	row := st[0].(map[string]any)
	if row["status"] != StatusExpiring || row["expires_at"].(float64) != soon || row["single_session"] != false {
		t.Fatalf("%v", row)
	}

	state := e.must(linkPeer, "pv_state", map[string]any{})
	s := state["sessions"].(map[string]any)
	if s["expiring"].(float64) != 1 || s["fresh"].(float64) != 0 || s["expired"].(float64) != 0 {
		t.Fatalf("%v", s)
	}
	it := s["items"].([]any)[0].(map[string]any)
	if it["origin_blind"] != site || it["status"] != StatusExpiring {
		t.Fatalf("%v", it)
	}
	for _, v := range []any{state, e.must(linkPeer, "pv_health", map[string]any{})} {
		j := toJSON(v)
		if strings.Contains(j, "SENTINEL") || strings.Contains(j, "shop.example/") && strings.Contains(j, "cookie") {
			t.Fatalf("health leaked cookie data: %s", j)
		}
	}
	// pv_state never names the origin, only its hash.
	if strings.Contains(toJSON(state), "shop.example") {
		t.Fatalf("pv_state names an origin: %s", toJSON(state))
	}

	// Time passes: expired, and a login with a password (keep_alive default on) is a refresh candidate.
	e.d.Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	h := e.must(linkPeer, "pv_health", map[string]any{})
	if h["sessions"].(map[string]any)["expired"].(float64) != 1 {
		t.Fatalf("%v", h)
	}
	cands := h["refresh"].([]any)
	if len(cands) != 1 || cands[0].(map[string]any)["origin"] != "https://shop.example" || cands[0].(map[string]any)["origin_blind"] != site {
		t.Fatalf("candidates %v", cands)
	}
	if strings.Contains(toJSON(cands), "pw-SENTINEL") {
		t.Fatal("candidate leaked the password")
	}
}

func TestKeepAliveOffAndNoPasswordAreNotRefreshed(t *testing.T) {
	for name, mut := range map[string]func(p map[string]any){
		"keep_alive off": func(p map[string]any) { p["keep_alive"] = false },
		"no password":    func(p map[string]any) { p["password"] = "" },
	} {
		e, f := fillSetup(t, "https://shop.example")
		p := loginPayload()
		mut(p)
		e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 2, p))
		captureShop(t, e, f, []map[string]any{{"name": "sid", "value": "v", "domain": "shop.example", "path": "/", "expires": float64(time.Now().Add(time.Hour).Unix())}})
		e.d.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
		if c := e.must(linkPeer, "pv_health", map[string]any{})["refresh"].([]any); len(c) != 0 {
			t.Fatalf("%s: %v", name, c)
		}
	}
}

func TestSessionCaptureQueuesHealthFrame(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	captureShop(t, e, f, []map[string]any{{"name": "sid", "value": "v", "domain": "shop.example", "path": "/", "expires": float64(time.Now().Add(100 * time.Hour).Unix())}})
	var saw bool
	for _, fr := range e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any) {
		m := fr.(map[string]any)
		if m["type"] == "pv.sessions" {
			saw = true
			if strings.Contains(toJSON(m), "shop.example") {
				t.Fatalf("frame names an origin: %v", m)
			}
		}
	}
	if !saw {
		t.Fatal("no pv.sessions frame after capture")
	}
}

func TestSingleSessionOwnerRefusal(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	captureShop(t, e, f, []map[string]any{{"name": "sid", "value": "v", "domain": "shop.example", "path": "/", "expires": float64(time.Now().Add(100 * time.Hour).Unix())}})
	site := siteHash("https://shop.example")
	rules := func(owner string) map[string]any {
		return map[string]any{"sites": []any{map[string]any{"origin_blind": site, "single_session": true, "owner_node": owner, "owner_name": "vps-2"}}}
	}
	// Owned by n_2 (we are n_1): fill, totp_fill and session_apply refuse and name the owner; nothing is typed.
	e.must(linkPeer, "pv_sites", rules("n_2"))
	r := e.call(agentPeer, "fill", fillArgs(f))
	if r.OK || r.Error.Code != "site_owned_elsewhere" || r.Error.Data["owner"] != "vps-2" || !strings.Contains(r.Error.Message, "vps-2") {
		t.Fatalf("%+v", r.Error)
	}
	if n := len(f.typedTexts()); n != 0 {
		t.Fatalf("%d texts typed", n)
	}
	e.wantErr(agentPeer, "session_apply", map[string]any{"cdp_url": f.url(), "target_id": "T1", "origin": "https://shop.example"}, "site_owned_elsewhere")
	row := e.must(agentPeer, "session_status", map[string]any{})["sessions"].([]any)[0].(map[string]any)
	if row["single_session"] != true || row["owned_elsewhere"] != true || row["owner"] != "vps-2" {
		t.Fatalf("%v", row)
	}
	// Other origins are unaffected by the rule.
	if _, ok := e.d.S.loadSites()[siteHash("https://other.example")]; ok {
		t.Fatal("rule leaked to another origin")
	}
	// A non-owner never asks for a refresh of that site.
	e.d.Now = func() time.Time { return time.Now().Add(200 * time.Hour) }
	if c := e.must(linkPeer, "pv_health", map[string]any{})["refresh"].([]any); len(c) != 0 {
		t.Fatalf("non-owner proposed a refresh: %v", c)
	}
	e.d.Now = time.Now

	// We own it: allowed.
	e.must(linkPeer, "pv_sites", rules("n_1"))
	e.must(agentPeer, "fill", fillArgs(f))
	// Rule removed: allowed.
	e.must(linkPeer, "pv_sites", map[string]any{"sites": []any{}})
	e.must(agentPeer, "fill", fillArgs(f))
	// Malformed rules are refused.
	e.wantErr(linkPeer, "pv_sites", map[string]any{"sites": []any{map[string]any{"origin_blind": "../x", "single_session": true}}}, "payload_invalid")
	// Agents cannot set rules.
	e.wantErr(agentPeer, "pv_sites", rules("n_1"), "unauthorized_peer")
}

func TestSessionForget(t *testing.T) {
	e, f := fillSetup(t, "https://shop.example")
	captureShop(t, e, f, []map[string]any{{"name": "sid", "value": "v", "domain": "shop.example", "path": "/", "expires": float64(time.Now().Add(100 * time.Hour).Unix())}})
	e.must(linkPeer, "pv_session_forget", map[string]any{"origin_blind": siteHash("https://shop.example")})
	if st := e.must(agentPeer, "session_status", map[string]any{})["sessions"].([]any); len(st) != 0 {
		t.Fatalf("%v", st)
	}
	e.wantErr(linkPeer, "pv_session_forget", map[string]any{"origin_blind": "short"}, "bad_request")
}
