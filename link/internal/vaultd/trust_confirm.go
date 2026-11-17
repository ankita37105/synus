package vaultd

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/synus/link/internal/fingerprint"
)

// trustConfirmRequired gates a first-use roster behind a local confirmation (PVAULT-NODE 2.1). The daemon
// always runs with it on; tests that exercise unrelated flows turn it off.
var trustConfirmRequired = true

// SetTrustConfirmRequired is for tests in other packages that drive a real daemon through a roster.
func SetTrustConfirmRequired(on bool) { trustConfirmRequired = on }

func init() {
	opTable["trust_confirm"] = opTrustConfirm
	opTable["pv_trust"] = opPVTrust
	linkOps["pv_trust"] = true
	rootOps["trust_confirm"] = true
}

func normFP(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '2' && r <= '7') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// signPubFP is the fingerprint of the pinned signing key, in the vault-key fingerprint format.
func signPubFP(t *Trust) string {
	raw, err := dec(t.SignPub)
	if err != nil {
		return ""
	}
	return fingerprint.Of(raw)
}

// opTrustConfirm (root only) accepts the first-use signing key after the operator compared its fingerprint
// with the one the browser shows in Settings > Private Vault. Args: {"fp":"ABCD-..."}.
func opTrustConfirm(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		FP string `json:"fp"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	t, err := d.S.LoadTrust()
	if err != nil {
		return nil, errf("storage_error", "trust state unreadable")
	}
	if t == nil {
		return nil, errf("roster_required", "no roster has been received yet")
	}
	if !t.Unconfirmed {
		return map[string]any{"confirmed": true, "sign_pub_fp": signPubFP(t)}, nil
	}
	want := normFP(signPubFP(t))
	if want == "" || normFP(a.FP) != want {
		return nil, errf("fp_mismatch", "that fingerprint does not match the pending signing key (%s)", signPubFP(t))
	}
	t.Unconfirmed = false
	if err := d.S.saveTrust(t); err != nil {
		return nil, errf("storage_error", "could not store the confirmation")
	}
	return map[string]any{"confirmed": true, "sign_pub_fp": signPubFP(t)}, nil
}

// checkGrantSig enforces the browser signature on a pv.put grant (PVAULT-CRYPTO 5.1). The sealed_ik field
// is either the bare 80-byte sealed box (legacy browsers) or sealed box || 64-byte Ed25519 signature over
// grantMessage. It returns the bare sealed box. Once this node has accepted one signed grant, unsigned ones
// are refused. Caller holds S.mu.
func (d *Daemon) checkGrantSig(t *Trust, user, itemID, typ string, version int64, ct, field []byte) ([]byte, error) {
	const boxLen = 80
	if len(field) != boxLen+grantSigLen {
		if t.SignedGrants {
			return nil, errf("grant_unsigned", "this server only accepts signed grants")
		}
		return field, nil
	}
	r, _, err := d.currentRoster()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errf("roster_required", "no roster has been accepted yet")
	}
	self := rosterSelf(r, d.S.kp.Public[:])
	if self == nil {
		return nil, errf("roster_mismatch", "this server is not listed in the roster")
	}
	sealed, sig := field[:boxLen], field[boxLen:]
	if !verifySig(t.SignPub, grantMessage(user, itemID, typ, version, self.ID, ct, sealed), sig) {
		return nil, errf("grant_sig_invalid", "grant signature does not verify")
	}
	if !t.SignedGrants {
		t.SignedGrants = true
		if err := d.S.saveTrust(t); err != nil {
			return nil, errf("storage_error", "could not store trust state")
		}
	}
	return sealed, nil
}

const trustPrefix = "pv1|trust|"

// trustMessage is "pv1|trust|"+node_id+"|"+fp+"|"+ts, where fp is this node's own vault fingerprint.
func trustMessage(nodeID, fp string, ts int64) []byte {
	return []byte(trustPrefix + nodeID + "|" + fp + "|" + strconv.FormatInt(ts, 10))
}

// opPVTrust (pv.trust, relayed by the hub) confirms a pending first roster when the browser signed
// "pv1|trust|node_id|fp|ts" with the pinned sign_pub, where fp is this node's vault fingerprint. This is
// explicit trust-on-first-use, NOT protection against a compromised hub: a hub that substituted its own
// sign_pub can sign this too. The install-time --vault-fp (or the local trust-confirm) is the strong path.
func opPVTrust(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Ts  int64  `json:"ts"`
		Sig string `json:"sig"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	r, t, err := d.currentRoster()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errf("roster_required", "no roster has been accepted yet")
	}
	if !t.Unconfirmed {
		return map[string]any{"confirmed": true}, nil
	}
	self := rosterSelf(r, d.S.kp.Public[:])
	if self == nil {
		return nil, errf("roster_mismatch", "this server is not listed in the roster")
	}
	if !tsFresh(d.now(), a.Ts) {
		return nil, errf("sig_stale", "signature timestamp is outside the allowed window")
	}
	sig, err := dec(a.Sig)
	if err != nil || !verifySig(t.SignPub, trustMessage(self.ID, d.vaultFP(), a.Ts), sig) {
		return nil, errf("sig_invalid", "trust confirmation does not verify")
	}
	t.Unconfirmed = false
	if err := d.S.saveTrust(t); err != nil {
		return nil, errf("storage_error", "could not store the confirmation")
	}
	return map[string]any{"confirmed": true}, nil
}
