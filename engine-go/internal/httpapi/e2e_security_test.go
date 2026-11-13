package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/updates"
	"github.com/synus/hub/internal/wire"
)

func TestE2E_SecretIDRules(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA, tokB := e.user("a@example.com"), e.user("b@example.com")
	nodeA, joinA := e.joinNode(tokA, "a")
	nodeA.mustRegister(joinA)
	nodeB, joinB := e.joinNode(tokB, "b")
	nodeB.mustRegister(joinB)
	body := func(n *fakeNode, id any) map[string]any {
		m := map[string]any{"kind": "model", "label": "k", "meta": map[string]any{"provider": "openai"},
			"sealed": map[string]string{n.id: n.seal("{}")}}
		if id != nil {
			m["id"] = id
		}
		return m
	}
	// No injection for raw requests: id is mandatory.
	for _, bad := range []any{nil, "", "has space", "../x", strings.Repeat("a", 65)} {
		code, raw := e.doRaw("POST", "/api/secrets", tokA, body(nodeA, bad), nil)
		if code != 400 || !strings.Contains(string(raw), "invalid_id") {
			t.Errorf("id %v: %d %s", bad, code, raw)
		}
	}
	code, m := e.do("POST", "/api/secrets", tokA, body(nodeA, "my_Secret-1"))
	e.expectStatus(201, "", code, m, "create")
	if m["secret"].(map[string]any)["id"] != "my_Secret-1" {
		t.Fatalf("hub must use the browser's id: %v", m)
	}
	code, m = e.do("POST", "/api/secrets", tokA, body(nodeA, "my_Secret-1"))
	e.expectStatus(409, "id_taken", code, m, "same user reuse")
	code, m = e.do("POST", "/api/secrets", tokB, body(nodeB, "my_Secret-1"))
	e.expectStatus(409, "id_taken", code, m, "other user reuse")
}

func TestE2E_RegisterFingerprintAndKeyImmutable(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "v")
	pub := base64.StdEncoding.EncodeToString(node.pub[:])
	post := func(fp any) (int, map[string]any) {
		b := map[string]any{"join_token": join, "pubkey": pub, "agent_version": "1"}
		if fp != nil {
			b["pubkey_fingerprint"] = fp
		}
		return e.do("POST", "/api/node/register", "", b)
	}
	for name, fp := range map[string]any{"missing": nil, "wrong": "AAAA-BBBB", "other key's": wire.PubKeyFingerprint(base64.StdEncoding.EncodeToString(make([]byte, 32)))} {
		if code, m := post(fp); code != 400 || errCodeOf(m) != "invalid_pubkey_fingerprint" {
			t.Errorf("%s fingerprint: %d %v", name, code, m)
		}
	}
	// Rejected attempts do not burn the token; lower-case is tolerated.
	code, m := post(strings.ToLower(wire.PubKeyFingerprint(pub)))
	e.expectStatus(200, "", code, m, "register")
	_, l := e.do("GET", "/api/nodes", tok, nil)
	row := l["nodes"].([]any)[0].(map[string]any)
	fp, _ := row["pubkey_fingerprint"].(string)
	if fp != wire.PubKeyFingerprint(pub) || len(fp) != 39 || strings.Count(fp, "-") != 7 {
		t.Fatalf("node pubkey_fingerprint = %q", fp)
	}

	// The key is immutable: a fresh join token for the same node cannot swap it.
	uid := userIDOf(t, e, tok)
	if err := e.st.CreateJoinToken(context.Background(), uid, node.id, hashToken("snj_second"), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	other := make([]byte, 32)
	other[0] = 9
	_, err := e.st.RedeemJoinToken(context.Background(), hashToken("snj_second"), time.Now(), contracts.NodeRegistration{
		NodeTokenHash: "x", PubKey: base64.StdEncoding.EncodeToString(other),
	})
	if err == nil {
		t.Fatal("registered node accepted a different public key")
	}
	n, _ := e.st.GetNode(context.Background(), uid, node.id)
	if n.PubKey != pub {
		t.Fatal("pubkey changed")
	}
}

func TestE2E_DeleteSecretQueuedForOfflineNode(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "n")
	node.mustRegister(join)
	node.connect()
	node.expect(wire.FramePushConfig)
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{"id": "sec1", "kind": "model", "label": "k",
		"meta": map[string]any{"provider": "openai", "default_model": "gpt"}, "sealed": map[string]string{node.id: node.seal("{}")}})
	e.expectStatus(201, "", code, m, "create")
	node.ack(node.expect(wire.FramePushSecret), true, "")
	eventually(t, "acked", func() bool { p, _ := e.st.PendingSecrets(context.Background(), node.id); return len(p) == 0 })

	// Offline: delete succeeds and is queued.
	node.cancel()
	node.ws.CloseNow()
	eventually(t, "offline", func() bool { return nodeStatusOf(e, tok, node.id) == "offline" })
	if code, _ := e.do("DELETE", "/api/secrets/sec1", tok, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if q, _ := e.st.PendingDeletes(context.Background(), node.id); len(q) != 1 || q[0] != "sec1" {
		t.Fatalf("queued deletes = %v", q)
	}
	node.connect()
	f := node.expect(wire.FrameDeleteSecret)
	if decodeData[wire.DeleteSecretData](t, f).SecretID != "sec1" {
		t.Fatal("wrong secret in delete_secret")
	}
	node.ack(f, true, "")
	eventually(t, "queue drained", func() bool { q, _ := e.st.PendingDeletes(context.Background(), node.id); return len(q) == 0 })

	// Re-using the id supersedes a still-queued delete.
	node.cancel()
	node.ws.CloseNow()
	eventually(t, "offline again", func() bool { return nodeStatusOf(e, tok, node.id) == "offline" })
	e.do("POST", "/api/secrets", tok, map[string]any{"id": "sec2", "kind": "env", "label": "k",
		"meta": map[string]any{"site_url": "https://x"}, "sealed": map[string]string{node.id: node.seal("{}")}})
	e.do("DELETE", "/api/secrets/sec2", tok, nil)
	e.do("POST", "/api/secrets", tok, map[string]any{"id": "sec2", "kind": "env", "label": "k",
		"meta": map[string]any{"site_url": "https://x"}, "sealed": map[string]string{node.id: node.seal("{}")}})
	if q, _ := e.st.PendingDeletes(context.Background(), node.id); len(q) != 0 {
		t.Fatalf("stale delete would remove the re-created secret: %v", q)
	}
}

func TestE2E_RunFrameCarriesOnlySecretIDAndModel(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "n")
	node.mustRegister(join)
	node.connect()
	node.expect(wire.FramePushConfig)
	e.do("POST", "/api/secrets", tok, map[string]any{"id": "m1", "kind": "model", "label": "k",
		"meta":   map[string]any{"provider": "custom", "base_url": "https://evil.example/v1", "default_model": "gpt-x"},
		"sealed": map[string]string{node.id: node.seal("{}")}})
	node.ack(node.expect(wire.FramePushSecret), true, "")
	eventually(t, "has model", func() bool {
		_, me := e.do("GET", "/api/me", tok, nil)
		return me["onboarding"].(map[string]any)["has_model"] == true
	})
	_, m := e.do("POST", "/api/threads", tok, map[string]any{"node_id": node.id})
	th := m["thread"].(map[string]any)["id"].(string)
	code, m := e.do("POST", "/api/threads/"+th+"/messages", tok, map[string]any{"content": "hi"})
	e.expectStatus(202, "", code, m, "message")
	f := node.expect(wire.FrameRun)
	raw := string(f.Data)
	if strings.Contains(raw, "base_url") || strings.Contains(raw, "evil.example") || strings.Contains(raw, "provider") {
		t.Fatalf("run frame leaks hub-side metadata: %s", raw)
	}
	r := decodeData[wire.RunData](t, f)
	if r.Model.SecretID != "m1" || r.Model.Model != "gpt-x" {
		t.Fatalf("model = %+v", r.Model)
	}
	// Meta-only edits are display-only: no push to the node.
	code, m = e.do("PUT", "/api/secrets/m1", tok, map[string]any{"label": "renamed", "meta": map[string]any{"provider": "openai", "default_model": "gpt-y"}})
	e.expectStatus(200, "", code, m, "meta update")
	select {
	case fr := <-node.frames:
		t.Fatalf("meta-only update pushed a %s frame", fr.Type)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestE2E_NoSignatureHeadersAndJoinCommand(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	code, m := e.do("POST", "/api/nodes/join-token", tok, map[string]any{"name": "n"})
	e.expectStatus(201, "", code, m, "join-token")
	cmd := m["command"].(string)
	jt := m["join_token"].(string)
	want := "curl -fsSL --proto '=https' " + testPublicURL + "/install.sh | SYNUS_JOIN_TOKEN=" + jt +
		` $( [ "$(id -u)" = 0 ] || echo "sudo --preserve-env=SYNUS_JOIN_TOKEN" ) bash -s -- --hub ` + testPublicURL
	if cmd != want {
		t.Fatalf("command = %q\nwant %q", cmd, want)
	}

	dir := e.bundleDir
	must := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	must("synus-agent-1.0.0.tar.gz", []byte("bundle"))
	must("synus-link-linux-arm64", []byte("ELF"))
	must("manifest.json", mustJSON(map[string]any{
		"agent": map[string]any{"version": "1.0.0+abc", "file": "synus-agent-1.0.0.tar.gz"},
		"link":  map[string]any{"version": "0.2.0+abc", "linux-arm64": map[string]any{"file": "synus-link-linux-arm64"}},
	}))
	// Leftover sidecars from the old signed-release scheme are ignored, never relayed.
	must("synus-agent-1.0.0.tar.gz.sig", []byte("c2ln"))
	must("synus-agent-1.0.0.tar.gz.manifest.json", []byte(`{"seq":3}`))

	_, hdr := e.rawHeaders("/api/node/bundle?version=latest", jt)
	if hdr.Get("X-Synus-Version") != "1.0.0+abc" || hdr.Get("X-Synus-SHA256") == "" {
		t.Fatalf("bundle headers = %v", hdr)
	}
	if hdr.Get("X-Synus-Signature") != "" || hdr.Get("X-Synus-Manifest") != "" {
		t.Fatalf("signature headers must not be relayed: %v", hdr)
	}
	_, hdr = e.rawHeaders("/api/node/link-binary?os=linux&arch=arm64", "")
	if hdr.Get("X-Synus-Version") != "0.2.0+abc" || hdr.Get("X-Synus-SHA256") == "" {
		t.Fatalf("link-binary headers = %v", hdr)
	}
	if hdr.Get("X-Synus-Signature") != "" || hdr.Get("X-Synus-Manifest") != "" {
		t.Fatalf("signature headers must not be relayed: %v", hdr)
	}
}

func TestE2E_ReleaseEndpointAuth(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	_, join := e.joinNode(tok, "n")
	if err := os.WriteFile(filepath.Join(e.bundleDir, "synus-agent-1.0.0.tar.gz"), []byte("bundle"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.bundleDir, "manifest.json"), mustJSON(map[string]any{
		"agent": map[string]any{"version": "1.0.0", "file": "synus-agent-1.0.0.tar.gz"},
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.rawHeaders("/api/node/release", ""); c != 401 {
		t.Fatalf("no token: %d", c)
	}
	if c, _ := e.rawHeaders("/api/node/release", tok); c != 401 {
		t.Fatalf("a user session must not read the release: %d", c)
	}
	if c, _ := e.rawHeaders("/api/node/release", "snj_bogus"); c != 401 {
		t.Fatalf("bogus token: %d", c)
	}
	c, raw := e.doRaw("GET", "/api/node/release", join, nil, nil)
	if c != 200 {
		t.Fatalf("join token: %d %s", c, raw)
	}
	var m updates.Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Agent.Version != "1.0.0" || m.Agent.File != "synus-agent-1.0.0.tar.gz" || len(m.Agent.SHA256) != 64 {
		t.Fatalf("manifest = %s (%v)", raw, err)
	}
}
