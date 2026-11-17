package vaultd

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/fingerprint"
)

// signedSetPin builds a browser-signed pv.recover set_pin frame.
func (e *tenv) signedSetPin(id, sealedReq string, ts int64) map[string]any {
	raw := mustDec(sealedReq)
	sig := ed25519.Sign(e.signPriv, recoverMessage("set_pin", id, raw, ts))
	return map[string]any{"action": "set_pin", "recovery_id": id, "sealed_request": sealedReq, "ts": ts, "sig": enc(sig)}
}

// signedPut returns pv.put args whose sealed_ik carries the browser's grant signature.
func (e *tenv) signedPut(id, typ string, version int64, payload map[string]any, nodeID string) map[string]any {
	m := e.putArgs(id, typ, version, payload)
	sealed := mustDec(m["sealed_ik"].(string))
	sig := ed25519.Sign(e.signPriv, grantMessage(e.user, id, typ, version, nodeID, mustDec(m["ct"].(string)), sealed))
	m["sealed_ik"] = enc(append(append([]byte{}, sealed...), sig...))
	return m
}

func TestSetPinNeedsSignatureAndRejectsReplay(t *testing.T) {
	e := newEnv(t)
	e.grant()
	seal := func(v any) string {
		b, _ := json.Marshal(v)
		s, _ := box.SealAnonymous(nil, b, &e.d.S.kp.Public, rand.Reader)
		return enc(s)
	}
	now := time.Now().Unix()
	req := seal(map[string]string{"pin": "1234567890"})
	// A hub-sealed PIN with no signature is refused.
	e.wantErr(linkPeer, "pv_recover", map[string]any{"action": "set_pin", "recovery_id": "r1", "sealed_request": req}, "sig_required")
	// Signed by some other key: refused.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	bad := e.signedSetPin("r1", req, now)
	bad["sig"] = enc(ed25519.Sign(other, recoverMessage("set_pin", "r1", mustDec(req), now)))
	e.wantErr(linkPeer, "pv_recover", bad, "sig_invalid")
	// A signature over a different sealed_request does not carry over.
	sw := e.signedSetPin("r1", req, now)
	sw["sealed_request"] = seal(map[string]string{"pin": "9999999999"})
	e.wantErr(linkPeer, "pv_recover", sw, "sig_invalid")
	// Stale and future timestamps.
	e.wantErr(linkPeer, "pv_recover", e.signedSetPin("r2", req, now-11*60), "sig_stale")
	e.wantErr(linkPeer, "pv_recover", e.signedSetPin("r3", req, now+11*60), "sig_stale")
	// Good frame works once; the identical frame is a replay.
	good := e.signedSetPin("r4", req, now)
	if r := e.must(linkPeer, "pv_recover", good); r["status"] != "ready" {
		t.Fatalf("%v", r)
	}
	e.wantErr(linkPeer, "pv_recover", good, "replay")
	// A signed rotation over an existing PIN is accepted (new recovery_id).
	if r := e.must(linkPeer, "pv_recover", e.signedSetPin("r5", seal(map[string]string{"pin": "2222222222"}), now)); r["status"] != "ready" {
		t.Fatalf("%v", r)
	}
}

func TestSignedGrantsAndDowngradeGuard(t *testing.T) {
	e := newEnv(t)
	e.grant()
	// Legacy unsigned grant still works until the node has seen a signed one.
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
	// A signed grant (sealed_ik || sig) is verified and flips the flag.
	e.must(linkPeer, "pv_put", e.signedPut(idLogin, "login", 1, loginPayload(), "n_1"))
	if tr, _ := e.d.S.LoadTrust(); !tr.SignedGrants {
		t.Fatal("signed_grants flag not recorded")
	}
	// Now an unsigned put is refused, including one without sealed_ik.
	e.wantErr(linkPeer, "pv_put", e.putArgs("CCCCCCCCCCCCCCCCCCCCCC", "env", 1, envPayload()), "grant_unsigned")
	upd := e.putArgs(idEnv, "env", 2, envPayload())
	delete(upd, "sealed_ik")
	e.wantErr(linkPeer, "pv_put", upd, "grant_unsigned")
	// Tampering: a hub-replaced ct under a valid signature, wrong node id.
	m := e.signedPut("DDDDDDDDDDDDDDDDDDDDDD", "env", 1, envPayload(), "n_1")
	other := e.putArgs("DDDDDDDDDDDDDDDDDDDDDD", "env", 1, envPayload())
	m["ct"] = other["ct"]
	e.wantErr(linkPeer, "pv_put", m, "grant_sig_invalid")
	e.wantErr(linkPeer, "pv_put", e.signedPut("DDDDDDDDDDDDDDDDDDDDDD", "env", 1, envPayload(), "n_2"), "grant_sig_invalid")
	// A sealed_ik swapped by the hub (valid box for another key, old signature) fails.
	m2 := e.signedPut("EEEEEEEEEEEEEEEEEEEEEE", "env", 1, envPayload(), "n_1")
	swapped := e.putArgs("EEEEEEEEEEEEEEEEEEEEEE", "env", 1, envPayload())
	sig := mustDec(m2["sealed_ik"].(string))[80:]
	swapped["sealed_ik"] = enc(append(mustDec(swapped["sealed_ik"].(string)), sig...))
	e.wantErr(linkPeer, "pv_put", swapped, "grant_sig_invalid")
	// Roster updates keep the flag.
	e.grant()
	if tr, _ := e.d.S.LoadTrust(); !tr.SignedGrants {
		t.Fatal("flag lost on roster update")
	}
}

func TestFirstRosterNeedsLocalConfirm(t *testing.T) {
	e := newEnv(t)
	trustConfirmRequired = true
	defer func() { trustConfirmRequired = false }()
	e.grant()
	e.wantErr(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()), "trust_unconfirmed")
	e.wantErr(linkPeer, "pv_recover", map[string]any{"action": "poll", "recovery_id": "x"}, "trust_unconfirmed")
	st := e.must(rootPeer, "status", map[string]any{})
	fp, _ := st["sign_pub_fp"].(string)
	if fp == "" || st["trust_unconfirmed"] != true {
		t.Fatalf("status %v", st)
	}
	// Only root may confirm; the link cannot; a wrong fingerprint is refused.
	if r := e.call(linkPeer, "trust_confirm", map[string]any{"fp": fp}); r.OK {
		t.Fatal("link peer confirmed trust")
	}
	e.wantErr(rootPeer, "trust_confirm", map[string]any{"fp": "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH"}, "fp_mismatch")
	e.must(rootPeer, "trust_confirm", map[string]any{"fp": fp})
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
	// A roster update from the same key does not need confirming again.
	e.grant()
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, loginPayload()))
}

// ---- shared vectors (docs/specs/pvault-vectors.json, produced by the browser) ----

func TestSignatureVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/specs/pvault-vectors.json")
	if err != nil {
		t.Skipf("vectors unavailable: %v", err)
	}
	var v struct {
		Inputs struct {
			UserID      string `json:"user_id"`
			ItemID      string `json:"item_id"`
			Type        string `json:"type"`
			Version     int64  `json:"version"`
			NodeID      string `json:"grant_node_id"`
			SealedIKHex string `json:"grant_sealed_ik_hex"`
			RecoverID   string `json:"recover_id"`
			RecoverTS   int64  `json:"recover_ts"`
			SealedReq   string `json:"recover_sealed_request_hex"`
		} `json:"inputs"`
		Expected struct {
			SignPub  string `json:"sign_pub"`
			ItemBlob string `json:"item_payload_blob"`
			GrantMsg string `json:"grant_message"`
			GrantSig string `json:"grant_sig"`
			RecMsg   string `json:"recover_set_pin_message"`
			RecSig   string `json:"recover_set_pin_sig"`
		} `json:"expected"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	hx := func(s string) []byte {
		b := make([]byte, len(s)/2)
		for i := range b {
			n, _ := strconv.ParseUint(s[2*i:2*i+2], 16, 8)
			b[i] = byte(n)
		}
		return b
	}
	in := v.Inputs
	gm := grantMessage(in.UserID, in.ItemID, in.Type, in.Version, in.NodeID, mustDec(v.Expected.ItemBlob), hx(in.SealedIKHex))
	if string(gm) != v.Expected.GrantMsg {
		t.Fatalf("grant message\n%s\n%s", gm, v.Expected.GrantMsg)
	}
	if !verifySig(v.Expected.SignPub, gm, mustDec(v.Expected.GrantSig)) {
		t.Fatal("grant signature vector does not verify")
	}
	rm := recoverMessage("set_pin", in.RecoverID, hx(in.SealedReq), in.RecoverTS)
	if string(rm) != v.Expected.RecMsg {
		t.Fatalf("recover message\n%s\n%s", rm, v.Expected.RecMsg)
	}
	if !verifySig(v.Expected.SignPub, rm, mustDec(v.Expected.RecSig)) {
		t.Fatal("recover signature vector does not verify")
	}
}

func TestInstallTimeVaultFPAutoConfirmsAndRefusesOtherKeys(t *testing.T) {
	e := newEnv(t)
	trustConfirmRequired = true
	defer func() { trustConfirmRequired = false }()
	// vaultd.json carries the fingerprint of a different key: the roster is refused, nothing is pinned.
	e.d.Cfg.VaultFP = "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH"
	e.rosterTS++
	e.wantErr(linkPeer, "pv_roster", e.signRoster(e.canonRoster(e.rosterTS, []RosterNode{e.selfNode("n_1")})), "trust_fp_mismatch")
	if tr, _ := e.d.S.LoadTrust(); tr != nil {
		t.Fatal("a mismatching roster was pinned")
	}
	// The right fingerprint (lower case, no dashes is fine): accepted and already confirmed.
	e.d.Cfg.VaultFP = strings.ToLower(strings.ReplaceAll(fingerprint.Of(e.signPub), "-", ""))
	e.rosterTS++
	e.must(linkPeer, "pv_roster", e.signRoster(e.canonRoster(e.rosterTS, []RosterNode{e.selfNode("n_1")})))
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
}

func TestPanelTrustConfirmation(t *testing.T) {
	e := newEnv(t)
	trustConfirmRequired = true
	defer func() { trustConfirmRequired = false }()
	now := time.Now().Unix()
	sign := func(nodeID, fp string, ts int64, key ed25519.PrivateKey) map[string]any {
		return map[string]any{"ts": ts, "sig": enc(ed25519.Sign(key, trustMessage(nodeID, fp, ts)))}
	}
	e.wantErr(linkPeer, "pv_trust", sign("n_1", e.d.vaultFP(), now, e.signPriv), "roster_required")
	e.grant()
	e.wantErr(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()), "trust_unconfirmed")
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	e.wantErr(linkPeer, "pv_trust", sign("n_1", e.d.vaultFP(), now, other), "sig_invalid")
	e.wantErr(linkPeer, "pv_trust", sign("n_2", e.d.vaultFP(), now, e.signPriv), "sig_invalid")                             // another node's id
	e.wantErr(linkPeer, "pv_trust", sign("n_1", "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH", now, e.signPriv), "sig_invalid") // another vault key
	e.wantErr(linkPeer, "pv_trust", sign("n_1", e.d.vaultFP(), now-11*60, e.signPriv), "sig_stale")
	// The agent cannot call it.
	if r := e.call(agentPeer, "pv_trust", sign("n_1", e.d.vaultFP(), now, e.signPriv)); r.OK {
		t.Fatal("agent peer confirmed trust")
	}
	e.must(linkPeer, "pv_trust", sign("n_1", e.d.vaultFP(), now, e.signPriv))
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
}

func TestTrustVector(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/specs/pvault-vectors.json")
	if err != nil {
		t.Skip(err)
	}
	var v struct {
		Inputs struct {
			TrustNodeID string `json:"trust_node_id"`
			TrustTS     int64  `json:"trust_ts"`
		} `json:"inputs"`
		Expected struct {
			SignPub, NodeFP, Msg, Sig string
		} `json:"-"`
		E map[string]string `json:"expected"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	msg := trustMessage(v.Inputs.TrustNodeID, v.E["node_fp"], v.Inputs.TrustTS)
	if string(msg) != v.E["trust_message"] || !verifySig(v.E["sign_pub"], msg, mustDec(v.E["trust_sig"])) {
		t.Fatalf("trust vector: %s", msg)
	}
}
