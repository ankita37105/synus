package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// adminNodeUp registers and connects a node that announces the given caps.
func adminNodeUp(t *testing.T, e *e2e, tok, name string, caps []string) *fakeNode {
	t.Helper()
	node, join := e.joinNode(tok, name)
	node.mustRegister(join)
	node.connect()
	eventually(t, "node online", func() bool { return nodeStatusOf(e, tok, node.id) == "online" })
	if caps != nil {
		if _, err := e.st.UpdateNode(context.Background(), userIDOf(t, e, tok), node.id, contracts.NodePatch{Caps: &caps}); err != nil {
			t.Fatal(err)
		}
	}
	return node
}

// ackWith answers the next frame of type typ with an ack carrying extra fields.
func ackWith(n *fakeNode, typ string, extra map[string]any) <-chan wire.Frame {
	ch := make(chan wire.Frame, 1)
	go func() {
		for f := range n.frames {
			if f.Type != typ {
				continue
			}
			d := map[string]any{"ref_id": f.ID, "ok": true}
			for k, v := range extra {
				d[k] = v
			}
			n.send(wire.FrameAck, d)
			ch <- f
			return
		}
	}()
	return ch
}

var allAdminCaps = []string{wire.CapAgentAPI, wire.CapAgentConfig, wire.CapDiagnostics}

func TestE2E_NodeAdmin_SkillsAndLogsRoundTrip(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)

	// skills list through the agent_api proxy
	got := ackWith(node, wire.FrameAgentAPI, map[string]any{"status": 200, "body": map[string]any{"data": []string{"web-research"}}})
	code, m := e.do("GET", "/api/nodes/"+node.id+"/agent/v1/skills?limit=5", tok, nil)
	e.expectStatus(200, "", code, m, "skills")
	f := <-got
	req := decodeData[wire.AgentAPIData](t, f)
	if req.Method != "GET" || req.Path != "/v1/skills" || req.Query != "limit=5" {
		t.Fatalf("frame = %+v", req)
	}
	if m["status"] != float64(200) {
		t.Fatalf("status = %v", m["status"])
	}
	if b, _ := json.Marshal(m["body"]); !strings.Contains(string(b), "web-research") {
		t.Fatalf("body = %s", b)
	}

	// POST with a body, agent answers 404 inside a 200 relay
	got = ackWith(node, wire.FrameAgentAPI, map[string]any{"status": 404, "body": map[string]any{"error": "nope"}})
	code, m = e.do("POST", "/api/nodes/"+node.id+"/agent/api/jobs/abc/run", tok, map[string]any{"x": 1})
	e.expectStatus(200, "", code, m, "job run")
	if m["status"] != float64(404) {
		t.Fatalf("agent status = %v", m["status"])
	}
	if r := decodeData[wire.AgentAPIData](t, <-got); r.Method != "POST" || string(r.Body) != `{"x":1}` {
		t.Fatalf("frame = %+v body=%s", r, r.Body)
	}

	// logs
	got = ackWith(node, wire.FrameDiagnostics, map[string]any{
		"sections": map[string]string{"agent_log": "line one\nline two"}, "collected_at": 123})
	code, m = e.do("GET", "/api/nodes/"+node.id+"/logs?sections=agent_log,system&lines=50", tok, nil)
	e.expectStatus(200, "", code, m, "logs")
	d := decodeData[wire.DiagnosticsData](t, <-got)
	if len(d.Sections) != 2 || d.Lines != 50 {
		t.Fatalf("diag frame = %+v", d)
	}
	if m["sections"].(map[string]any)["agent_log"] != "line one\nline two" || m["collected_at"] != float64(123) {
		t.Fatalf("logs reply = %v", m)
	}

	// restart
	got = ackWith(node, wire.FrameRestartAgent, map[string]any{"deferred": true})
	code, m = e.do("POST", "/api/nodes/"+node.id+"/restart", tok, map[string]any{})
	e.expectStatus(200, "", code, m, "restart")
	if r := decodeData[wire.RestartAgentData](t, <-got); r.Force {
		t.Fatal("force should default to false")
	}
	if m["deferred"] != true || m["restarted"] != false {
		t.Fatalf("restart reply = %v", m)
	}

	// config get / set
	got = ackWith(node, wire.FrameAgentConfig, map[string]any{"values": map[string]any{"approvals.mode": "smart", "secret.key": "leak"}})
	code, m = e.do("GET", "/api/nodes/"+node.id+"/agent-config", tok, nil)
	e.expectStatus(200, "", code, m, "config get")
	<-got
	vals := m["values"].(map[string]any)
	if vals["approvals.mode"] != "smart" || vals["secret.key"] != nil {
		t.Fatalf("config values = %v", vals)
	}
	got = ackWith(node, wire.FrameAgentConfig, map[string]any{"applied": []string{"approvals.mode"}, "restart_pending": true})
	code, m = e.do("PUT", "/api/nodes/"+node.id+"/agent-config", tok, map[string]any{"values": map[string]any{"approvals.mode": "manual"}})
	e.expectStatus(200, "", code, m, "config set")
	if c := decodeData[wire.AgentConfigData](t, <-got); c.Op != "set" || string(c.Values["approvals.mode"]) != `"manual"` {
		t.Fatalf("config frame = %+v", c)
	}
	if m["restart_pending"] != true || len(m["applied"].([]any)) != 1 {
		t.Fatalf("config set reply = %v", m)
	}

	// audit lines exist and carry no body
	if out := e.logs.String(); !strings.Contains(out, "audit: node_admin") || strings.Contains(out, "manual") {
		t.Fatalf("audit log missing or leaks values:\n%s", out)
	}
}

func TestE2E_NodeAdmin_OwnerAndAllowlist(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	node := adminNodeUp(t, e, tokA, "vps", allAdminCaps)
	base := "/api/nodes/" + node.id

	// another user's node: 404 on every route, nothing reaches the node
	for _, c := range []struct{ method, path string }{
		{"GET", base + "/agent/v1/skills"}, {"GET", base + "/agent-config"}, {"PUT", base + "/agent-config"},
		{"GET", base + "/logs"}, {"POST", base + "/restart"}, {"POST", base + "/platform-token"},
	} {
		code, m := e.do(c.method, c.path, tokB, map[string]any{"values": map[string]any{"web.backend": "x"}})
		if code != 404 {
			t.Fatalf("%s %s as other user = %d %v, want 404", c.method, c.path, code, m)
		}
	}
	// no session: 401
	if code, _ := e.do("GET", base+"/logs", "", nil); code != 401 {
		t.Fatalf("anonymous logs = %d", code)
	}
	// not on the allowlist: 403, never relayed
	code, m := e.do("GET", base+"/agent/v1/secrets", tokA, nil)
	e.expectStatus(403, wire.CodeNotAllowed, code, m, "route")
	code, m = e.do("DELETE", base+"/agent/v1/skills", tokA, nil)
	e.expectStatus(403, wire.CodeNotAllowed, code, m, "method")
	code, m = e.do("PUT", base+"/agent-config", tokA, map[string]any{"values": map[string]any{"model.api_key": "x"}})
	e.expectStatus(403, wire.CodeNotAllowed, code, m, "config key")
	code, m = e.do("GET", base+"/logs?sections=shadow", tokA, nil)
	e.expectStatus(400, "", code, m, "section")
	select {
	case f := <-node.frames:
		if f.Type == wire.FrameAgentAPI || f.Type == wire.FrameAgentConfig || f.Type == wire.FrameDiagnostics {
			t.Fatalf("refused call reached the node: %s", f.Type)
		}
	default:
	}
}

func TestE2E_NodeAdmin_RateLimitAndFailures(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	base := "/api/nodes/" + node.id

	// node refuses
	ch := node.answer(wire.FrameRestartAgent, false, "systemctl failed")
	code, m := e.do("POST", base+"/restart", tok, map[string]any{"force": true})
	e.expectStatus(502, "node_error", code, m, "refused")
	if f := decodeData[wire.RestartAgentData](t, <-ch); !f.Force {
		t.Fatal("force not relayed")
	}

	// restart limiter: 6 per minute per user and node; one used above
	for i := 0; i < adminRestartMax-1; i++ {
		ch := node.answer(wire.FrameRestartAgent, true, "")
		if code, m := e.do("POST", base+"/restart", tok, nil); code != 200 {
			t.Fatalf("restart %d = %d %v", i, code, m)
		}
		<-ch
	}
	code, m = e.do("POST", base+"/restart", tok, nil)
	e.expectStatus(429, "rate_limited", code, m, "rate limit")

	// a node whose link lacks the capability
	old := adminNodeUp(t, e, tok, "old", []string{wire.CapSteer})
	code, m = e.do("GET", "/api/nodes/"+old.id+"/logs", tok, nil)
	e.expectStatus(501, wire.CodeNotImplemented, code, m, "old link")

	// offline node
	off := adminNodeUp(t, e, tok, "off", allAdminCaps)
	off.ws.CloseNow()
	eventually(t, "offline", func() bool { return nodeStatusOf(e, tok, off.id) != "online" })
	code, m = e.do("GET", "/api/nodes/"+off.id+"/logs", tok, nil)
	e.expectStatus(409, "node_offline", code, m, "offline")
}

func TestE2E_NodeAdmin_PlatformToken(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	base := "/api/nodes/" + node.id + "/platform-token"

	// the secret id sealed in the envelope is required
	sealed := node.seal(`{"v":1,"id":"tg1","kind":"platform_token","platform":"telegram","env":"TELEGRAM_BOT_TOKEN","value":"123:abc","ts":1}`)
	code, m := e.do("POST", base, tok, map[string]any{"platform": "telegram", "sealed": sealed})
	e.expectStatus(400, "invalid_id", code, m, "missing id")
	code, m = e.do("POST", base, tok, map[string]any{"platform": "matrix", "sealed": sealed, "id": "tg1"})
	e.expectStatus(400, "invalid_platform", code, m, "platform")
	code, m = e.do("POST", base, tok, map[string]any{"platform": "telegram", "sealed": "###", "id": "tg1"})
	e.expectStatus(400, "invalid_sealed", code, m, "sealed")

	code, m = e.do("POST", base, tok, map[string]any{"platform": "telegram", "sealed": sealed, "id": "tg1"})
	e.expectStatus(202, "", code, m, "push")
	f := node.expect(wire.FramePushSecret)
	node.ack(f, true, "")
	d := decodeData[wire.PushSecretData](t, f)
	if d.SecretID != "tg1" || d.Kind != wire.SecretKindPlatformToken {
		t.Fatalf("push_secret = %+v", d)
	}
	if !strings.Contains(node.open(d.Sealed), "123:abc") {
		t.Fatal("node cannot open the sealed token")
	}
	if strings.Contains(m["secret"].(map[string]any)["label"].(string), "123:abc") {
		t.Fatal("token leaked")
	}

	// pasting a new token replaces the old one
	sealed2 := node.seal(`{"v":1,"id":"tg2","kind":"platform_token","platform":"telegram","env":"TELEGRAM_BOT_TOKEN","value":"456:def","ts":2}`)
	code, m = e.do("POST", base, tok, map[string]any{"platform": "telegram", "sealed": sealed2, "id": "tg2"})
	e.expectStatus(202, "", code, m, "replace")
	node.ack(node.expect(wire.FramePushSecret), true, "")
	node.ack(node.expect(wire.FrameDeleteSecret), true, "")
	secs, _ := e.st.ListSecrets(context.Background(), userIDOf(t, e, tok))
	if len(secs) != 1 || secs[0].ID != "tg2" {
		t.Fatalf("secrets after replace = %+v", secs)
	}

	// remove
	code, _ = e.do("DELETE", base+"/telegram", tok, nil)
	if code != 204 {
		t.Fatalf("delete = %d", code)
	}
	node.ack(node.expect(wire.FrameDeleteSecret), true, "")
	if secs, _ := e.st.ListSecrets(context.Background(), userIDOf(t, e, tok)); len(secs) != 0 {
		t.Fatalf("secrets after delete = %+v", secs)
	}
}
