package vaultd

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/nacl/box"
)

// Peer delivery (PVAULT-NODE frame pv.peer): a login this server saved is sealed to every OTHER server of the
// user's roster and relayed by the hub, so those servers can use it while the user's vault is still locked in
// the browser. The hub only ever holds ciphertext.
//
// The box is authenticated (NaCl box: sender's vault secret key + target's vault public key, both from the
// browser-signed roster), not an anonymous seal: the hub knows every node's public key and could otherwise
// forge a delivery. Wire form: nonce(24) || box.

const (
	peerNonceLen = 24
	peerMaxBytes = 64 << 10
)

// peerMsg is the plaintext of a pv.peer box.
type peerMsg struct {
	V          int    `json:"v"`
	Type       string `json:"type"`
	OriginNode string `json:"origin_node"`
	ToNode     string `json:"to_node"`
	SignupID   string `json:"signup_id,omitempty"`
	SignupRev  int64  `json:"signup_rev,omitempty"` // version of the signup (only with signup_id)
	CreatedAt  int64  `json:"created_at"`
	TS         int64  `json:"ts"`
	Payload    struct {
		Origin   string `json:"origin"`
		Username string `json:"username"`
		Password string `json:"password"`
		Label    string `json:"label"`
		Notes    string `json:"notes"`
	} `json:"payload"`
}

// peerDeliveryID is the hub row id of one delivery: a keyed hash of (pending record, target node, version), so
// sending the same version again lands on the same row (the hub ignores an id it already holds) while a replaced
// password gets a new one. The key is the data key, so the id reveals nothing about the record.
func (s *Store) peerDeliveryID(pendingID, toNode string, ver int64) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("pv1|peer-id|" + pendingID + "|" + toNode + "|" + strconv.FormatInt(ver, 10)))
	return enc(mac.Sum(nil))[:22]
}

// queuePeers seals p to every roster node other than this one and queues one pv.peer frame each. It returns
// the node ids it queued for. Records that came from a peer are never forwarded. Caller holds S.mu.
//
// There is no acknowledgement from the hub for a node-to-hub pv.peer (like pv.inbox, it is fire and forget), so
// "sent" can not be told from "stored". Instead every roster arrival (flushPendingToInbox) and every save sends
// to ALL other nodes again. That is safe: the row id is deterministic per (record, target, version), so the hub
// keeps one row; and ts is the record's version stamp, so a copy the target already has is a no-op there (the
// peer replay memory acks it without storing).
func (d *Daemon) queuePeers(r *Roster, pendingID string, p *pendingRec) []string {
	if p.Legacy || p.Source == "peer" || p.Origin == "" {
		return nil
	}
	self := rosterSelf(r, d.S.kp.Public[:])
	if self == nil {
		return nil
	}
	ver := recVersion(p)
	var sent []string
	for _, n := range r.Nodes {
		if n.ID == self.ID {
			continue
		}
		raw, err := dec(n.PubB64)
		if err != nil || len(raw) != 32 {
			continue
		}
		var pub [32]byte
		copy(pub[:], raw)
		m := peerMsg{V: 1, Type: "peer_login", OriginNode: self.ID, ToNode: n.ID, SignupID: p.SignupID,
			CreatedAt: p.CreatedAt, TS: ver}
		if p.SignupID != "" {
			m.SignupRev = p.SignupRev
		}
		m.Payload.Origin, m.Payload.Username, m.Payload.Password = p.Origin, p.Username, p.Password
		m.Payload.Label, m.Payload.Notes = p.Label, p.Notes
		pt, err := json.Marshal(m)
		if err != nil {
			continue
		}
		var nonce [peerNonceLen]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			zero(pt)
			continue
		}
		sealed := box.Seal(nonce[:], pt, &nonce, &pub, &d.S.kp.Private)
		zero(pt)
		if _, err := d.S.queueOut("pv.peer", map[string]any{"id": d.S.peerDeliveryID(pendingID, n.ID, ver), "to_node": n.ID, "sealed": enc(sealed)}); err != nil {
			continue
		}
		sent = append(sent, n.ID)
	}
	return sent
}

// opPVPeer handles a hub pv.peer frame: open with this vault's secret key against the sender's roster key,
// then store a node-local pending login (Source "peer", Inboxed, never forwarded again).
func opPVPeer(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		ID        string `json:"id"`
		FromNode  string `json:"from_node"`
		CreatedAt int64  `json:"created_at"`
		Sealed    string `json:"sealed"`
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
	if t.Unconfirmed && trustConfirmRequired {
		return nil, errf("trust_unconfirmed", "run synus-vaultd trust-confirm locally first")
	}
	self := rosterSelf(r, d.S.kp.Public[:])
	if self == nil {
		return nil, errf("roster_mismatch", "this server is not listed in the roster")
	}
	var from *RosterNode
	for i := range r.Nodes {
		if r.Nodes[i].ID == a.FromNode && a.FromNode != self.ID {
			from = &r.Nodes[i]
		}
	}
	if from == nil {
		return nil, errf("roster_mismatch", "sender is not in the roster")
	}
	fromPub, err := dec(from.PubB64)
	if err != nil || len(fromPub) != 32 {
		return nil, errf("roster_invalid", "sender key is invalid")
	}
	sealed, err := dec(a.Sealed)
	if err != nil {
		return nil, errf("bad_request", "sealed is not valid base64")
	}
	if len(sealed) < peerNonceLen+box.Overhead || len(sealed) > peerMaxBytes {
		return nil, errf("bad_request", "sealed has the wrong size")
	}
	var nonce [peerNonceLen]byte
	copy(nonce[:], sealed[:peerNonceLen])
	var sp [32]byte
	copy(sp[:], fromPub)
	pt, ok := box.Open(nil, sealed[peerNonceLen:], &nonce, &sp, &d.S.kp.Private)
	if !ok {
		return nil, errf("ct_open_failed", "delivery could not be opened")
	}
	defer zero(pt)
	var m peerMsg
	if json.Unmarshal(pt, &m) != nil || m.V != 1 || m.Type != "peer_login" {
		return nil, errf("payload_invalid", "delivery is not a login")
	}
	if m.OriginNode != from.ID || m.ToNode != self.ID {
		return nil, errf("payload_invalid", "delivery names other servers")
	}
	origin, err := NormOrigin(m.Payload.Origin)
	if err != nil || m.Payload.Password == "" || len(m.Payload.Password) > 4096 || len(m.Payload.Username) > 1024 ||
		(m.SignupID != "" && !signupIDRe.MatchString(m.SignupID)) || utf8.RuneCountInString(strings.TrimSpace(m.Payload.Notes)) > 500 || m.TS <= 0 {
		return nil, errf("payload_invalid", "delivery fields are invalid")
	}
	aud.target = origin
	label := strings.TrimSpace(m.Payload.Label)
	if label == "" {
		label = originHost(origin)
	}
	if !labelRe.MatchString(label) {
		label = sanitizeLabel(label)
	}
	aud.label = label
	notes := strings.TrimSpace(m.Payload.Notes)
	var rev int64
	if m.SignupID != "" && m.SignupRev > 0 {
		rev = m.SignupRev
	}
	now := d.now().Unix()
	created := m.CreatedAt
	if created <= 0 || created > now {
		created = now
	}

	// Replay memory (peer_seen.go): a delivery that is not newer than the last one handled for this
	// (sender, signup id | origin+username) is acknowledged but not stored, even when the record is gone since.
	seenKey := peerSeenKey(from.ID, m.SignupID, origin, m.Payload.Username)
	seen, err := d.S.loadPeerSeen()
	if err != nil {
		return nil, errf("storage_error", "peer state unreadable")
	}
	if cur, ok := seen.Entries[seenKey]; ok && m.TS <= cur.TS {
		return map[string]any{"stored": false, "replay": true}, nil
	}
	noteSeen := func() error {
		if err := d.peerSeenRecord(seenKey, m.TS); err != nil {
			return errf("storage_error", "could not store the login")
		}
		return nil
	}

	// Same (origin node, origin, username, signup_id): replace the password, unless the delivery is older.
	ids, _ := d.S.pendingIDs()
	for _, id := range ids {
		p, err := d.S.loadPending(id)
		if err != nil || p.Source != "peer" || p.SourceNode != from.ID || p.Origin != origin ||
			p.Username != m.Payload.Username || p.SignupID != m.SignupID {
			continue
		}
		if m.TS < p.PeerTS {
			return map[string]any{"stored": false, "stale": true}, nil
		}
		p.Password, p.Label, p.Notes, p.PeerTS, p.UpdatedAt = m.Payload.Password, label, notes, m.TS, now
		p.SignupRev = rev
		if err := d.S.savePending(id, p); err != nil {
			return nil, errf("storage_error", "could not store the login")
		}
		aud.item = "p_" + id
		if err := noteSeen(); err != nil {
			return nil, err
		}
		return map[string]any{"stored": true, "replaced": true}, nil
	}
	// The user's own synced copy of the SAME login (same password) wins: nothing to keep. A different password is
	// a newer or separate credential and is kept.
	if d.syncedLogins().has(origin, m.Payload.Username, m.Payload.Password) {
		if err := noteSeen(); err != nil {
			return nil, err
		}
		return map[string]any{"stored": false, "synced": true}, nil
	}
	if len(ids) >= maxItems {
		return nil, errf("storage_error", "too many pending logins")
	}
	id := newID()
	rec := &pendingRec{Origin: origin, Username: m.Payload.Username, Password: m.Payload.Password, Label: label,
		CreatedAt: created, Inboxed: true, SignupID: m.SignupID, Notes: notes,
		SignupRev: rev, Source: "peer", SourceNode: from.ID, PeerTS: m.TS}
	if err := d.S.savePending(id, rec); err != nil {
		return nil, errf("storage_error", "could not store the login")
	}
	aud.item = "p_" + id
	if err := noteSeen(); err != nil {
		return nil, err
	}
	return map[string]any{"stored": true, "replaced": false}, nil
}
