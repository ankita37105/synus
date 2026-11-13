package vaultd

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func TestRosterAcceptAndSealedIKOpen(t *testing.T) {
	e := newEnv(t)
	e.grant()
	st := e.must(rootPeer, "status", map[string]any{})
	if st["initialized"] != true || st["user_id"] != "u_test" {
		t.Fatalf("%v", st)
	}
	// sealed_ik is opened with the vault key and the item is usable afterwards.
	args := e.putArgs(idLogin, "login", 1, loginPayload())
	res := e.must(linkPeer, "pv_put", args)
	if res["item_id"] != idLogin || res["version"].(float64) != 1 {
		t.Fatalf("%v", res)
	}
	l := e.must(agentPeer, "list", map[string]any{})
	items := l["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["label"] != "Shop" {
		t.Fatalf("%v", l)
	}
	// list never carries values.
	if b := toJSON(l); strings.Contains(b, "pw-SENTINEL") || strings.Contains(b, "bob") {
		t.Fatalf("list leaked a value: %s", b)
	}
}

func TestRosterSignatureRules(t *testing.T) {
	e := newEnv(t)
	good := e.canonRoster(1, []RosterNode{e.selfNode("n_1")})
	args := e.signRoster(good)

	// Tampered canonical string: signature no longer verifies.
	bad := map[string]any{"roster": strings.Replace(good, "n_1", "n_9", 1), "sig": args["sig"], "sign_pub": args["sign_pub"]}
	e.wantErr(linkPeer, "pv_roster", bad, "roster_invalid")

	// Signed by someone else.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	forged := e.signRoster(good)
	forged["sig"] = enc(ed25519.Sign(other, append([]byte(rosterPrefix), good...)))
	e.wantErr(linkPeer, "pv_roster", forged, "roster_invalid")

	// Correctly signed but not canonical (whitespace / unsorted keys).
	spaced := strings.Replace(good, `{"inbox_pub"`, `{ "inbox_pub"`, 1)
	e.wantErr(linkPeer, "pv_roster", e.signRoster(spaced), "roster_invalid")
	unsorted := `{"v":1,` + strings.TrimPrefix(good, "{")
	e.wantErr(linkPeer, "pv_roster", e.signRoster(unsorted), "roster_invalid")

	// Non-canonical base64 in the signature.
	nb := e.signRoster(good)
	nb["sig"] = nb["sig"].(string) + "="
	e.wantErr(linkPeer, "pv_roster", nb, "roster_invalid")

	// This node not listed.
	other2 := RosterNode{ID: "n_2", PubB64: enc(make([]byte, 32)), FP: "x"}
	_ = other2
	e.rosterTS = 5
	notMe := e.canonRoster(6, nil)
	e.wantErr(linkPeer, "pv_roster", e.signRoster(notMe), "roster_mismatch")

	// Finally the good one is accepted.
	e.must(linkPeer, "pv_roster", args)
}

func TestRosterTOFURollbackAndKeyChange(t *testing.T) {
	e := newEnv(t)
	e.grant() // ts 1, pins sign_pub (trust on first use)

	// Replay of the same ts / older ts is refused.
	same := e.signRoster(e.canonRoster(1, []RosterNode{e.selfNode("n_1")}))
	e.wantErr(linkPeer, "pv_roster", same, "roster_rollback")

	// A newer roster signed by the SAME key is fine.
	e.grant()

	// A different signing key is refused until trust-reset.
	oldPub, oldPriv := e.signPub, e.signPriv
	e.signPub, e.signPriv, _ = ed25519.GenerateKey(rand.Reader)
	e.rosterTS += 5
	changed := e.signRoster(e.canonRoster(e.rosterTS, []RosterNode{e.selfNode("n_1")}))
	e.wantErr(linkPeer, "pv_roster", changed, "trust_conflict")

	// Link may not reset trust; root can (the local `synus-vaultd trust-reset`).
	e.wantErr(linkPeer, "trust_reset", map[string]any{}, "unauthorized_peer")
	e.must(rootPeer, "trust_reset", map[string]any{})
	e.must(linkPeer, "pv_roster", changed)

	// Another user's roster after a reset pins that user; the old one is now a mismatch.
	_ = oldPub
	_ = oldPriv
	e.user = "u_other"
	e.rosterTS++
	e.wantErr(linkPeer, "pv_roster", e.signRoster(e.canonRoster(e.rosterTS, []RosterNode{e.selfNode("n_1")})), "user_mismatch")
}

func TestPutRules(t *testing.T) {
	e := newEnv(t)
	// No roster yet.
	e.wantErr(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()), "roster_required")
	e.grant()

	// Wrong user.
	wu := e.putArgs(idEnv, "env", 1, envPayload())
	wu["user_id"] = "u_evil"
	e.wantErr(linkPeer, "pv_put", wu, "user_mismatch")

	// Tampered ct: AAD binds item, type and version.
	a := e.putArgs(idEnv, "env", 1, envPayload())
	ct, _ := dec(a["ct"].(string))
	ct[len(ct)-1] ^= 1
	a["ct"] = enc(ct)
	e.wantErr(linkPeer, "pv_put", a, "ct_open_failed")
	b := e.putArgs(idEnv, "env", 1, envPayload())
	b["version"] = 2 // AAD says 1
	e.wantErr(linkPeer, "pv_put", b, "ct_open_failed")
	c := e.putArgs(idEnv, "env", 1, envPayload())
	c["type"] = "login"
	e.wantErr(linkPeer, "pv_put", c, "ct_open_failed")

	// sealed_ik for another node cannot be opened.
	d := e.putArgs(idEnv, "env", 1, envPayload())
	d["sealed_ik"] = enc(make([]byte, 80))
	e.wantErr(linkPeer, "pv_put", d, "ik_open_failed")

	// Payload shape.
	bad := envPayload()
	bad["name"] = "1BAD NAME"
	e.wantErr(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, bad), "payload_invalid")

	// Good put, then stale / equal / newer versions.
	ik := randBytes(32)
	v2 := e.putArgsIK(idEnv, "env", 2, envPayload(), ik, true)
	e.must(linkPeer, "pv_put", v2)
	e.must(linkPeer, "pv_put", v2) // identical re-delivery is idempotent
	e.wantErr(linkPeer, "pv_put", e.putArgsIK(idEnv, "env", 1, envPayload(), ik, true), "version_stale")
	e.wantErr(linkPeer, "pv_put", e.putArgsIK(idEnv, "env", 2, envPayload(), ik, true), "version_stale") // same version, different ct

	// Content-only update (no sealed_ik): the stored IK is reused.
	pl := envPayload()
	pl["value"] = "new-value"
	e.must(linkPeer, "pv_put", e.putArgsIK(idEnv, "env", 3, pl, ik, false))
	r := e.must(linkPeer, "pv_state", map[string]any{})
	it := r["items"].([]any)[0].(map[string]any)
	if it["version"].(float64) != 3 {
		t.Fatalf("%v", r)
	}
	e.wantErr(linkPeer, "pv_put", e.putArgsIK(idEnv, "env", 3, pl, ik, false), "version_stale")

	// Delete: stale refused, current accepted, repeat idempotent.
	e.wantErr(linkPeer, "pv_delete", map[string]any{"user_id": e.user, "item_id": idEnv, "version": 1}, "version_stale")
	e.must(linkPeer, "pv_delete", map[string]any{"user_id": e.user, "item_id": idEnv, "version": 3})
	e.must(linkPeer, "pv_delete", map[string]any{"user_id": e.user, "item_id": idEnv, "version": 3})
	if n := len(e.must(linkPeer, "pv_state", map[string]any{})["items"].([]any)); n != 0 {
		t.Fatalf("%d items after delete", n)
	}
}
