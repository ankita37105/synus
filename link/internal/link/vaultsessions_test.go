package link

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/fingerprint"
)

func (r *pvRig) framesOf(typ string) []map[string]any {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []map[string]any
	for _, f := range r.s.frames {
		if f["_type"] == typ {
			out = append(out, f)
		}
	}
	return out
}

func (r *pvRig) clearFrames() {
	r.s.mu.Lock()
	r.s.frames = nil
	r.s.mu.Unlock()
}

// rosterWithSibling lists this server (n_1) and a sibling n_2.
func (r *pvRig) rosterWithSibling(ts int, sib *[32]byte) map[string]any {
	canon := fmt.Sprintf(`{"inbox_pub":%q,"nodes":[{"fp":%q,"id":"n_1","pub_b64":%q},{"fp":%q,"id":"n_2","pub_b64":%q}],"ts":%d,"user_id":"u_1","v":1}`,
		rb.EncodeToString(r.inboxPub[:]), r.identity.FP, r.identity.VaultPub, fingerprint.Of(sib[:]), rb.EncodeToString(sib[:]), ts)
	sig := ed25519.Sign(r.signPriv, append([]byte("pv1|roster|"), canon...))
	return map[string]any{"roster": canon, "sig": rb.EncodeToString(sig), "sign_pub": rb.EncodeToString(r.signPub)}
}

func (r *pvRig) putLogin(t *testing.T, id string, payload map[string]any) {
	t.Helper()
	ik := make([]byte, 32)
	_, _ = rand.Read(ik)
	pt, _ := json.Marshal(payload)
	padded := make([]byte, 512)
	copy(padded, pt)
	padded[len(pt)] = 0x80
	aead, _ := chacha20poly1305.NewX(ik)
	nonce := make([]byte, 24)
	_, _ = rand.Read(nonce)
	aad := fmt.Sprintf("pv1|item|u_1|%s|login|1", id)
	ct := append(append([]byte{1}, nonce...), aead.Seal(nil, nonce, padded, []byte(aad))...)
	sealed, _ := box.SealAnonymous(nil, ik, &r.vaultPub, rand.Reader)
	if a := r.frame(t, TypePVPut, map[string]any{"user_id": "u_1", "item_id": id, "version": 1, "type": "login",
		"ct": rb.EncodeToString(ct), "sealed_ik": rb.EncodeToString(sealed)}); a["ok"] != true {
		t.Fatalf("put login: %v", a)
	}
}

func TestPVHealthTickReportsChangesAndAsksForRefreshOnlyForKeepAliveLogins(t *testing.T) {
	r := newPVRig(t)
	sibPub, _, _ := box.GenerateKey(rand.Reader)
	if a := r.frame(t, TypePVRoster, r.rosterWithSibling(10, sibPub)); a["ok"] != true {
		t.Fatalf("roster: %v", a)
	}
	const origin = "https://shop.example"
	site := func(o string) string { return siteHashForTest(o) }

	// A login with a password (keep_alive defaults to on) and an expired synced session.
	r.putLogin(t, "AAAAAAAAAAAAAAAAAAAAAA", map[string]any{"v": 1, "label": "Shop", "url": origin, "origins": []string{origin},
		"username": "bob", "password": "pw-SENTINEL", "allowed_hosts": []string{}})
	state := map[string]any{"cookies": []map[string]any{{"name": "sid", "value": "COOKIE-SENTINEL", "domain": "shop.example", "path": "/",
		"expires": float64(time.Now().Add(-time.Hour).Unix()), "httpOnly": true, "secure": true, "sameSite": "Lax"}}, "origins": []any{}}
	body, _ := json.Marshal(map[string]any{"origin": origin, "storage_state": state})
	sealed, _ := box.SealAnonymous(nil, body, &r.vaultPub, rand.Reader)
	if a := r.frame(t, TypePVSessionSync, map[string]any{"origin_blind": site(origin), "from_node": "n_2",
		"captured_at": time.Now().Unix() - 7200, "sealed": rb.EncodeToString(sealed)}); a["ok"] != true {
		t.Fatalf("sync: %v", a)
	}
	r.clearFrames()

	now := time.Now()
	r.h.pvHealthTick(now)
	sess := r.framesOf(TypePVSessions)
	req := r.framesOf(TypePVRefreshRequest)
	if len(sess) != 1 || sess[0]["expired"].(float64) != 1 {
		t.Fatalf("sessions %v", sess)
	}
	item := sess[0]["items"].([]any)[0].(map[string]any)
	if item["origin_blind"] != site(origin) || item["status"] != "expired" {
		t.Fatalf("%v", item)
	}
	if len(req) != 1 || req[0]["origin"] != origin || req[0]["label"] != "Shop" || req[0]["origin_blind"] != site(origin) {
		t.Fatalf("refresh requests %v", req)
	}
	// Nothing secret in either frame.
	all, _ := json.Marshal(append(sess, req...))
	if strings.Contains(string(all), "SENTINEL") || strings.Contains(string(all), `"sid"`) {
		t.Fatalf("leak: %s", all)
	}

	// Within 5 minutes the tick does nothing; at 6 minutes nothing changed and the request was sent less
	// than 30 minutes ago; after 31 minutes the report is resent and the request asked again.
	r.clearFrames()
	r.h.pvHealthTick(now.Add(time.Minute))
	r.h.pvHealthTick(now.Add(6 * time.Minute))
	if len(r.framesOf(TypePVSessions))+len(r.framesOf(TypePVRefreshRequest)) != 0 {
		t.Fatalf("repeated: %v", r.s.frames)
	}
	r.h.pvHealthTick(now.Add(31 * time.Minute))
	if len(r.framesOf(TypePVSessions)) != 1 || len(r.framesOf(TypePVRefreshRequest)) != 1 {
		t.Fatalf("not resent: %v", r.s.frames)
	}

	// keep_alive off: the session is still reported, but no refresh is asked for.
	r2 := newPVRig(t)
	sib2, _, _ := box.GenerateKey(rand.Reader)
	r2.frame(t, TypePVRoster, r2.rosterWithSibling(10, sib2))
	r2.putLogin(t, "BBBBBBBBBBBBBBBBBBBBBB", map[string]any{"v": 1, "label": "Shop", "url": origin, "origins": []string{origin},
		"username": "bob", "password": "pw", "allowed_hosts": []string{}, "keep_alive": false})
	sealed2, _ := box.SealAnonymous(nil, body, &r2.vaultPub, rand.Reader)
	r2.frame(t, TypePVSessionSync, map[string]any{"origin_blind": site(origin), "from_node": "n_2", "captured_at": time.Now().Unix() - 7200, "sealed": rb.EncodeToString(sealed2)})
	r2.clearFrames()
	r2.h.pvHealthTick(now)
	if len(r2.framesOf(TypePVSessions)) != 1 || len(r2.framesOf(TypePVRefreshRequest)) != 0 {
		t.Fatalf("%v", r2.s.frames)
	}
}

func TestPVSitesAndForgetFramesReachVaultd(t *testing.T) {
	r := newPVRig(t)
	site := siteHashForTest("https://shop.example")
	rules := map[string]any{"sites": []any{map[string]any{"origin_blind": site, "single_session": true, "owner_node": "n_2", "owner_name": "vps-2"}}}
	if a := r.frame(t, TypePVSites, rules); a["ok"] != true {
		t.Fatalf("%v", a)
	}
	if a := r.frame(t, TypePVSites, map[string]any{"sites": []any{map[string]any{"origin_blind": "../bad", "single_session": true}}}); a["ok"] != false || a["code"] != "payload_invalid" {
		t.Fatalf("%v", a)
	}
	if a := r.frame(t, TypePVSessionForget, map[string]any{"origin_blind": site}); a["ok"] != true {
		t.Fatalf("%v", a)
	}
	if a := r.frame(t, TypePVSessionForget, map[string]any{"origin_blind": "x"}); a["ok"] != false || a["code"] != "bad_request" {
		t.Fatalf("%v", a)
	}
}

func siteHashForTest(origin string) string {
	sum := sha256.Sum256([]byte("pv1|site|" + origin))
	return rb.EncodeToString(sum[:])
}
