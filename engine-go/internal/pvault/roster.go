package pvault

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// Domain-separation prefixes of browser signatures (PVAULT-CRYPTO 6, 8).
const (
	RosterPrefix = "pv1|roster|"
	StepupPrefix = "pv1|stepup|"
)

// RosterNode is one server entry of a roster.
type RosterNode struct {
	FP     string `json:"fp"`
	ID     string `json:"id"`
	PubB64 string `json:"pub_b64"`
}

// Roster is the browser-signed server list.
type Roster struct {
	InboxPub string       `json:"inbox_pub"`
	Nodes    []RosterNode `json:"nodes"`
	TS       int64        `json:"ts"`
	UserID   string       `json:"user_id"`
	V        int          `json:"v"`
}

// Roster errors.
var (
	ErrRosterInvalid  = errors.New("pvault: roster invalid")
	ErrRosterSig      = errors.New("pvault: roster signature invalid")
	ErrRosterRollback = errors.New("pvault: roster ts is not newer")
)

// ParseRoster verifies a roster string exactly as the hub must (PVAULT-API 7):
// the signature over "pv1|roster|"+bytes with signPub, canonical form (parse,
// re-canonicalise, equal bytes), v, user_id, inbox_pub, node shape, and ts >
// prevTS. Node ownership is checked by the caller.
func ParseRoster(roster, sigB64, signPubB64, userID, inboxPubB64 string, prevTS int64) (Roster, error) {
	pub, err := DecodeB64Len(signPubB64, ed25519.PublicKeySize)
	if err != nil {
		return Roster{}, fmt.Errorf("%w: sign_pub", ErrRosterInvalid)
	}
	sig, err := DecodeB64Len(sigB64, ed25519.SignatureSize)
	if err != nil {
		return Roster{}, fmt.Errorf("%w: sig encoding", ErrRosterSig)
	}
	msg := append([]byte(RosterPrefix), roster...)
	if !ed25519.Verify(ed25519.PublicKey(pub), msg, sig) {
		return Roster{}, ErrRosterSig
	}
	canon, err := CanonicalizeJSON([]byte(roster))
	if err != nil || !bytes.Equal(canon, []byte(roster)) {
		return Roster{}, fmt.Errorf("%w: not canonical", ErrRosterInvalid)
	}
	var r Roster
	if err := json.Unmarshal([]byte(roster), &r); err != nil {
		return Roster{}, fmt.Errorf("%w: %v", ErrRosterInvalid, err)
	}
	if r.V != 1 {
		return Roster{}, fmt.Errorf("%w: unsupported v", ErrRosterInvalid)
	}
	if r.UserID != userID {
		return Roster{}, fmt.Errorf("%w: user_id", ErrRosterInvalid)
	}
	if r.InboxPub != inboxPubB64 {
		return Roster{}, fmt.Errorf("%w: inbox_pub differs from the vault's", ErrRosterInvalid)
	}
	if r.TS <= prevTS {
		return Roster{}, ErrRosterRollback
	}
	if !sort.SliceIsSorted(r.Nodes, func(i, j int) bool { return r.Nodes[i].ID < r.Nodes[j].ID }) {
		return Roster{}, fmt.Errorf("%w: nodes not sorted", ErrRosterInvalid)
	}
	seen := map[string]bool{}
	for _, n := range r.Nodes {
		if n.ID == "" || n.FP == "" || seen[n.ID] {
			return Roster{}, fmt.Errorf("%w: node entry", ErrRosterInvalid)
		}
		seen[n.ID] = true
		if _, err := DecodeB64Len(n.PubB64, 32); err != nil {
			return Roster{}, fmt.Errorf("%w: node key", ErrRosterInvalid)
		}
	}
	return r, nil
}

// VerifyStepup checks the no-factor fallback proof: an Ed25519 signature by the
// vault signing key over "pv1|stepup|"+nonce.
func VerifyStepup(signPubB64 string, nonce []byte, sigB64 string) bool {
	pub, err := DecodeB64Len(signPubB64, ed25519.PublicKeySize)
	if err != nil {
		return false
	}
	sig, err := DecodeB64Len(sigB64, ed25519.SignatureSize)
	if err != nil {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), append([]byte(StepupPrefix), nonce...), sig)
}

// ParseRosterNodes returns the node ids of an already verified, stored roster.
func ParseRosterNodes(roster string) ([]string, error) {
	var r Roster
	if err := json.Unmarshal([]byte(roster), &r); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(r.Nodes))
	for _, n := range r.Nodes {
		ids = append(ids, n.ID)
	}
	return ids, nil
}
