package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/orch"
)

func (p *pvH) sessStore() contracts.PVSessionStore {
	p.t.Helper()
	ss, ok := p.pv.(contracts.PVSessionStore)
	if !ok {
		p.t.Fatal("no PVSessionStore")
	}
	return ss
}

func (p *pvH) node(name string) string {
	p.t.Helper()
	n, err := p.cs.CreateNode(context.Background(), contracts.Node{UserID: p.uid, Name: name, Status: contracts.NodeStatusOffline, PubKey: "pk-" + name})
	if err != nil {
		p.t.Fatal(err)
	}
	return n.ID
}

func TestPVSessionsListMapsNodesAndRefreshState(t *testing.T) {
	p := newPVH(t, false)
	tok := p.setup()
	ss := p.sessStore()
	ctx := context.Background()
	n1, n2 := p.node("vps-1"), p.node("vps-2")
	site := linkhub.SiteHash("https://shop.example")
	if err := ss.PVReplaceSessionHealth(ctx, p.uid, n1, []contracts.PVSessionHealth{{NodeID: n1, BlindSite: site, Status: "expired", CapturedAt: 50}}, 60); err != nil {
		t.Fatal(err)
	}
	if err := ss.PVReplaceSessionHealth(ctx, p.uid, n2, []contracts.PVSessionHealth{{NodeID: n2, BlindSite: site, Status: "fresh", CapturedAt: 70}}, 80); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := ss.PVBeginRefresh(ctx, p.uid, site, n1, 100, contracts.PVRefreshGap); err != nil || !ok {
		t.Fatal(err)
	}
	_ = ss.PVFinishRefresh(ctx, p.uid, site, "t1", contracts.PVRefreshFailed, "captcha", 120)

	// Works with a plain session (vault need not be open); a vault that was never set up is refused.
	fresh := p.session()
	m := p.want(p.call(fresh, "GET", "/api/pvault/sessions", nil), http.StatusOK, "")
	rows := m["sessions"].([]any)
	if len(rows) != 2 {
		t.Fatalf("%v", m)
	}
	r0 := rows[0].(map[string]any)
	if r0["blind_site"] != site || r0["node_id"] != n1 || r0["node_name"] != "vps-1" || r0["status"] != "expired" || r0["captured_at"].(float64) != 50 {
		t.Fatalf("%v", r0)
	}
	rf := r0["refresh"].(map[string]any)
	if rf["state"] != "failed" || rf["error"] != "captcha" || rf["at"].(float64) != 120 {
		t.Fatalf("%v", rf)
	}
	// No cookie data, origin or label anywhere in the answer.
	for _, k := range []string{"origin", "label", "cookies", "storage_state"} {
		if _, ok := r0[k]; ok {
			t.Fatalf("response has %q", k)
		}
	}
	// Another user sees nothing.
	other := newPVH(t, false)
	otherTok := other.setup()
	if got := other.want(other.call(otherTok, "GET", "/api/pvault/sessions", nil), http.StatusOK, "")["sessions"].([]any); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	_ = tok
}

func TestPVSessionsRoutesNeedVaultAndOpen(t *testing.T) {
	p := newPVH(t, false)
	site := linkhub.SiteHash("https://shop.example")
	closed := p.session()
	p.want(p.call(closed, "GET", "/api/pvault/sessions", nil), http.StatusNotFound, "not_initialized")
	p.setup()
	closed = p.session() // a new browser that has not run any handshake: still open
	p.want(p.call(closed, "GET", "/api/pvault/sessions", nil), http.StatusOK, "")
	p.want(p.call(closed, "GET", "/api/pvault/sites", nil), http.StatusOK, "")
	for _, r := range []struct {
		m, path string
		body	any
	}{
		{"DELETE", "/api/pvault/sessions/" + site, nil},
		{"PUT", "/api/pvault/sites/" + site, map[string]any{"single_session": false}},
		{"POST", "/api/pvault/sessions/refresh", map[string]any{}},
	} {
		// whatever else they answer, they no longer demand an open window
		if rec := p.call(closed, r.m, r.path, r.body); rec.Code == http.StatusForbidden || rec.Code == http.StatusLocked {
			t.Errorf("%s %s: %d %s", r.m, r.path, rec.Code, rec.Body)
		}
	}
	// API tokens are refused like everywhere else in the vault.
	p.want(p.do("", "GET", "/api/pvault/sessions", nil, false), http.StatusUnauthorized, "")
}

func TestPVSitesPolicyValidation(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.open()
	site := linkhub.SiteHash("https://shop.example")
	node := p.node("vps-1")
	other := newPVH(t, false)
	foreign := other.node("theirs")

	p.want(p.call(tok, "PUT", "/api/pvault/sites/short", map[string]any{"single_session": true, "owner_node": node}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "PUT", "/api/pvault/sites/"+site, map[string]any{"single_session": true}), http.StatusBadRequest, "owner_required")
	p.want(p.call(tok, "PUT", "/api/pvault/sites/"+site, map[string]any{"single_session": true, "owner_node": foreign}), http.StatusNotFound, "node_not_found")
	m := p.want(p.call(tok, "PUT", "/api/pvault/sites/"+site, map[string]any{"single_session": true, "owner_node": node}), http.StatusOK, "")
	if m["blind_site"] != site || m["single_session"] != true || m["owner_node"] != node {
		t.Fatalf("%v", m)
	}
	l := p.want(p.call(tok, "GET", "/api/pvault/sites", nil), http.StatusOK, "")["sites"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["owner_node"] != node {
		t.Fatalf("%v", l)
	}
	// Turning it off removes the rule.
	p.want(p.call(tok, "PUT", "/api/pvault/sites/"+site, map[string]any{"single_session": false, "owner_node": node}), http.StatusOK, "")
	if l = p.want(p.call(tok, "GET", "/api/pvault/sites", nil), http.StatusOK, "")["sites"].([]any); len(l) != 0 {
		t.Fatalf("%v", l)
	}
}

func TestPVForgetSessionDropsRowsEverywhere(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.open()
	ss := p.sessStore()
	ctx := context.Background()
	n1, n2 := p.node("a"), p.node("b")
	site, keep := linkhub.SiteHash("https://shop.example"), linkhub.SiteHash("https://keep.example")
	for _, n := range []string{n1, n2} {
		_ = ss.PVReplaceSessionHealth(ctx, p.uid, n, []contracts.PVSessionHealth{
			{NodeID: n, BlindSite: site, Status: "fresh"}, {NodeID: n, BlindSite: keep, Status: "fresh"}}, 1)
	}
	p.want(p.call(tok, "DELETE", "/api/pvault/sessions/nope", nil), http.StatusBadRequest, "invalid_request")
	rec := p.call(tok, "DELETE", "/api/pvault/sessions/"+site, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rows, _ := ss.PVListSessionHealth(ctx, p.uid)
	if len(rows) != 2 || rows[0].BlindSite != keep || rows[1].BlindSite != keep {
		t.Fatalf("%+v", rows)
	}
}

func TestPVRefreshRequestValidationAndErrorShape(t *testing.T) {
	p := newPVH(t, false)
	p.setup()
	tok := p.open()
	site := linkhub.SiteHash("https://shop.example")
	// Origin, hash and label must describe the same site.
	p.want(p.call(tok, "POST", "/api/pvault/sessions/refresh", map[string]any{"blind_site": site, "origin": "https://evil.example", "label": "Shop"}), http.StatusBadRequest, "invalid_request")
	p.want(p.call(tok, "POST", "/api/pvault/sessions/refresh", map[string]any{"blind_site": site, "origin": "https://shop.example", "label": "  "}), http.StatusBadRequest, "invalid_request")
	// Without the link hub there is nothing to run the task on.
	p.want(p.call(tok, "POST", "/api/pvault/sessions/refresh", map[string]any{"blind_site": site, "origin": "https://shop.example", "label": "Shop"}), http.StatusServiceUnavailable, "unavailable")

	// The rate-limit refusal tells the browser how long to wait, in the body and in Retry-After.
	rec := httptest.NewRecorder()
	writeRefreshErr(rec, &orch.RefreshError{Status: 429, Code: "refresh_rate_limited", Message: "x", RetryAfter: 4321})
	m := decodeMap(t, rec)
	e := m["error"].(map[string]any)
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "4321" || e["code"] != "refresh_rate_limited" || e["retry_after_s"].(float64) != 4321 {
		t.Fatalf("%d %v %v", rec.Code, rec.Header(), m)
	}
}

// The emailed cancel link lands on /settings/vault (the web panel forwards it to the vault section
// and cancels with the token).
func TestRecoveryEmailCarriesTheCancelLink(t *testing.T) {
	p := newPVH(t, true)
	p.verifyEmail()
	before := p.mail.count()
	s := &server{deps: Deps{Store: p.cs, Mailer: p.mail, PublicURL: "https://hub.example.test/", TokenSecret: []byte("0123456789abcdef0123456789abcdef")},
		signer: newTokenSigner([]byte("0123456789abcdef0123456789abcdef"))}
	rt := &pvRuntime{s: s}
	id, token := "RECOVERYID0123456789ab", "dXNlcg.AAAA_bbbb-CCCC"
	rt.mailRecoveryNotice(p.uid, id, token)
	waitUntil(t, "recovery email", func() bool { return p.mail.count() > before })
	p.mail.mu.Lock()
	body := p.mail.sent[len(p.mail.sent)-1].body
	p.mail.mu.Unlock()
	want := "https://hub.example.test/settings/vault?cancel_recovery=" + id + "&token=" + token
	if !strings.Contains(body, want) {
		t.Fatalf("link missing from %q", body)
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
