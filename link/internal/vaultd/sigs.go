package vaultd

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// Browser-signed frames (PVAULT-CRYPTO 6.2, PVAULT-NODE 2.1 and 6). A compromised hub can forge any
// anonymous sealed box addressed to this node, so every hub-relayed state change that matters carries an
// Ed25519 signature by the user's vault signing key, which is the key pinned as Trust.SignPub.
const (
	grantPrefix   = "pv1|grant|"
	recoverPrefix = "pv1|recover|"
	sigSkew       = 10 * time.Minute
	grantSigLen   = ed25519.SignatureSize
)

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// grantMessage is "pv1|grant|"+user+"|"+item_id+"|"+type+"|"+version+"|"+node_id+"|"+hex(sha256(ct))+"|"+hex(sha256(sealed_ik)).
// ct and sealed_ik are the decoded bytes (sealed_ik is the 80-byte sealed box, without any signature suffix).
func grantMessage(user, itemID, typ string, version int64, nodeID string, ct, sealedIK []byte) []byte {
	return []byte(grantPrefix + user + "|" + itemID + "|" + typ + "|" + strconv.FormatInt(version, 10) + "|" + nodeID +
		"|" + sha256hex(ct) + "|" + sha256hex(sealedIK))
}

// recoverMessage is "pv1|recover|"+action+"|"+recovery_id+"|"+hex(sha256(sealed_request))+"|"+ts.
func recoverMessage(action, recoveryID string, sealedRequest []byte, ts int64) []byte {
	return []byte(recoverPrefix + action + "|" + recoveryID + "|" + sha256hex(sealedRequest) + "|" + strconv.FormatInt(ts, 10))
}

func verifySig(signPubB64 string, msg []byte, sig []byte) bool {
	pub, err := dec(signPubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, msg, sig)
}

// tsFresh reports whether ts (unix seconds) is within the allowed skew of now.
func tsFresh(now time.Time, ts int64) bool {
	d := now.Sub(time.Unix(ts, 0))
	return d < sigSkew && d > -sigSkew
}
