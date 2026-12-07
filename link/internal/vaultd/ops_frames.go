package vaultd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/fingerprint"
)

var itemTypes = map[string]bool{"env": true, "login": true, "note": true, "session": true, "connector_dek": true}

var (
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	hostEntry = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	ipv6Entry = regexp.MustCompile(`^\[[0-9a-f:]+\](:[0-9]{1,5})?$`)
)

// validAllowedHosts checks the allowed_hosts shape (lowercase hostnames, "*." wildcard,
// optional :port).
func validAllowedHosts(h []string) bool {
	for _, e := range h {
		if e != strings.ToLower(e) || !(hostEntry.MatchString(e) || ipv6Entry.MatchString(e)) {
			return false
		}
	}
	return true
}

// validatePayload checks the plaintext item shape (PVAULT-CRYPTO 4). Unknown fields are kept.
func validatePayload(typ string, m map[string]any) error {
	if v, ok := m["v"].(float64); !ok || v != 1 {
		return errf("payload_invalid", "unsupported payload version")
	}
	bad := func(msg string) error { return errf("payload_invalid", "%s", msg) }
	label := ps(m, "label")
	switch typ {
	case "env":
		if !labelRe.MatchString(label) || !envNameRe.MatchString(ps(m, "name")) {
			return bad("env label or name is invalid")
		}
		if _, ok := m["value"].(string); !ok {
			return bad("env value is missing")
		}
		if !validAllowedHosts(pstrs(m, "allowed_hosts")) {
			return bad("allowed_hosts is invalid")
		}
		if site := ps(m, "site"); site != "" && (strings.HasPrefix(site, "*.") || !validAllowedHosts([]string{site})) {
			return bad("site is invalid")
		}
	case "login":
		if !labelRe.MatchString(label) {
			return bad("login label is invalid")
		}
		og := pstrs(m, "origins")
		if len(og) == 0 {
			return bad("login needs origins")
		}
		for _, o := range og {
			if _, err := NormOrigin(o); err != nil {
				return bad("login origin is invalid")
			}
		}
		if _, ok := m["username"].(string); !ok {
			return bad("login username is missing")
		}
		if _, ok := m["password"].(string); !ok {
			return bad("login password is missing")
		}
		if t := ps(m, "totp_secret"); t != "" {
			if _, err := parseTOTP(t); err != nil {
				return bad("totp_secret is invalid")
			}
		}
		if !validAllowedHosts(pstrs(m, "allowed_hosts")) {
			return bad("allowed_hosts is invalid")
		}
	case "note":
		if ps(m, "title") == "" {
			return bad("note title is missing")
		}
	case "session":
		if _, err := NormOrigin(ps(m, "origin")); err != nil {
			return bad("session origin is invalid")
		}
		if _, ok := m["storage_state"].(map[string]any); !ok {
			return bad("session storage_state is missing")
		}
	case "connector_dek":
		if raw, err := dec(ps(m, "dek")); err != nil || len(raw) != 32 {
			return bad("connector dek is invalid")
		}
	default:
		return bad("unknown item type")
	}
	return nil
}

func okItem(id string, ver int64) map[string]any {
	return map[string]any{"item_id": id, "version": ver}
}

func opPVPut(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		UserID    string   `json:"user_id"`
		ItemID    string   `json:"item_id"`
		Version   int64    `json:"version"`
		Type      string   `json:"type"`
		CT        string   `json:"ct"`
		SealedIK  string   `json:"sealed_ik"`
		BlindSite string   `json:"blind_site"`
		Sites     []string `json:"sites"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	aud.item = a.ItemID
	if !validID(a.ItemID) || !itemTypes[a.Type] || a.Version < 1 || a.UserID == "" {
		return nil, errf("bad_request", "invalid item fields")
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	t, err := d.S.LoadTrust()
	if err != nil {
		return nil, errf("storage_error", "trust state unreadable")
	}
	if t == nil {
		return nil, errf("roster_required", "no roster has been accepted yet")
	}
	if a.UserID != t.UserID {
		return nil, errf("user_mismatch", "item belongs to another user")
	}
	if t.Unconfirmed && trustConfirmRequired {
		return nil, errf("trust_unconfirmed", "run synus-vaultd trust-confirm locally first")
	}
	ct, err := dec(a.CT)
	if err != nil {
		return nil, errf("bad_request", "ct is not valid base64")
	}
	limit := 64 << 10
	if a.Type == "session" {
		limit = 1 << 20
	}
	if len(ct) > limit {
		return nil, errf("too_large", "ct is too large")
	}
	var existing *itemRec
	ids, _ := d.S.itemIDs()
	isNew := true
	for _, id := range ids {
		if id == a.ItemID {
			isNew = false
		}
	}
	if !isNew {
		existing, err = d.S.loadItem(t.UserID, a.ItemID)
		if err != nil {
			return nil, errf("storage_error", "stored item is unreadable")
		}
		if existing.Type != a.Type {
			return nil, errf("payload_invalid", "item type cannot change")
		}
		if a.Version < existing.Version {
			return nil, errf("version_stale", "a newer version is stored")
		}
		if a.Version == existing.Version {
			if existing.CT == a.CT {
				return okItem(a.ItemID, a.Version), nil
			}
			return nil, errf("version_stale", "that version is already stored")
		}
	} else if len(ids) >= maxItems {
		return nil, errf("too_large", "too many items")
	}
	var ik []byte
	if a.SealedIK != "" {
		sealed, err := dec(a.SealedIK)
		if err != nil {
			return nil, errf("ik_open_failed", "sealed_ik is not valid base64")
		}
		if sealed, err = d.checkGrantSig(t, a.UserID, a.ItemID, a.Type, a.Version, ct, sealed); err != nil {
			return nil, err
		}
		ik, err = d.S.kp.Open(sealed)
		if err != nil || len(ik) != 32 {
			zero(ik)
			return nil, errf("ik_open_failed", "item key could not be opened")
		}
	} else {
		if existing == nil {
			return nil, errf("ik_open_failed", "no item key for a new item")
		}
		if t.SignedGrants {
			return nil, errf("grant_unsigned", "this server only accepts signed grants")
		}
		ik, err = dec(existing.IK)
		if err != nil || len(ik) != 32 {
			return nil, errf("storage_error", "stored item key is unreadable")
		}
	}
	defer zero(ik)
	pt, err := openBlob(ik, ct, aadItem(t.UserID, a.ItemID, a.Type, a.Version))
	if err != nil {
		return nil, errf("ct_open_failed", "item payload could not be opened")
	}
	defer zero(pt)
	un, err := unpad(pt)
	if err != nil {
		return nil, errf("payload_invalid", "payload padding is invalid")
	}
	var m map[string]any
	if err := json.Unmarshal(un, &m); err != nil {
		return nil, errf("payload_invalid", "payload is not a JSON object")
	}
	if err := validatePayload(a.Type, m); err != nil {
		return nil, err
	}
	aud.label = ps(m, "label")
	rec := &itemRec{Type: a.Type, Version: a.Version, CT: a.CT, IK: enc(ik), BlindSite: a.BlindSite, Sites: a.Sites}
	if err := d.S.saveItem(t.UserID, a.ItemID, rec); err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, errf("storage_error", "could not store the item")
	}
	if a.Type == "login" {
		if k := loginKey(m); k != "" {
			// Only the same login (same password) is a duplicate; a pending one with another password stays.
			d.shredPendingMatching(syncedLogins{k: {ps(m, "password")}})
		}
	}
	return okItem(a.ItemID, a.Version), nil
}

func opPVDelete(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		UserID  string `json:"user_id"`
		ItemID  string `json:"item_id"`
		Version int64  `json:"version"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	aud.item = a.ItemID
	if !validID(a.ItemID) {
		return nil, errf("bad_request", "invalid item id")
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	t, err := d.S.LoadTrust()
	if err != nil {
		return nil, errf("storage_error", "trust state unreadable")
	}
	if t == nil {
		return okItem(a.ItemID, a.Version), nil // nothing can be stored without a roster
	}
	if a.UserID != t.UserID {
		return nil, errf("user_mismatch", "item belongs to another user")
	}
	h, err := d.S.itemHeader(a.ItemID)
	if err != nil {
		return okItem(a.ItemID, a.Version), nil // idempotent
	}
	if h.N > a.Version {
		return nil, errf("version_stale", "a newer version is stored")
	}
	if it, err := d.decryptItem(t.UserID, a.ItemID); err == nil {
		for _, o := range it.origins() {
			if n, err := NormOrigin(o); err == nil {
				_ = shred(d.S.sessionPath(siteHash(n)))
				_ = shred(d.S.sessionPath(sessionKey(siteHash(n), a.ItemID)))
			}
		}
	}
	if err := d.S.deleteItem(a.ItemID); err != nil {
		return nil, errf("storage_error", "could not delete the item")
	}
	d.queueHealthLocked()
	return okItem(a.ItemID, a.Version), nil
}

func opPVRoster(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Roster  string `json:"roster"`
		Sig     string `json:"sig"`
		SignPub string `json:"sign_pub"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	r, err := ParseRoster(a.Roster, a.Sig, a.SignPub)
	if err != nil {
		return nil, err
	}
	t, err := d.S.LoadTrust()
	if err != nil {
		return nil, errf("storage_error", "trust state unreadable")
	}
	if t != nil {
		if t.UserID != r.UserID {
			return nil, errf("user_mismatch", "roster is for another user")
		}
		if t.SignPub != a.SignPub {
			return nil, errf("trust_conflict", "roster is signed by a different key; run synus-vaultd trust-reset locally")
		}
		if r.TS <= t.RosterTS {
			return nil, errf("roster_rollback", "roster is not newer than the accepted one")
		}
	}
	self := rosterSelf(r, d.S.kp.Public[:])
	if self == nil || self.FP != d.vaultFP() {
		return nil, errf("roster_mismatch", "this server is not listed in the roster")
	}
	nt := &Trust{UserID: r.UserID, SignPub: a.SignPub, Roster: a.Roster, RosterSig: a.Sig, RosterTS: r.TS}
	if t != nil {
		nt.Unconfirmed, nt.SignedGrants = t.Unconfirmed, t.SignedGrants
	} else if want := normFP(d.Cfg.VaultFP); want != "" {
		// install.sh was told which signing key to expect: a different key is refused, the right one needs no confirming.
		if normFP(signPubFP(nt)) != want {
			return nil, errf("trust_fp_mismatch", "roster is signed by a key other than the one this server was installed for")
		}
	} else {
		nt.Unconfirmed = true // first use: wait for a confirmation (panel button, install flag or trust-confirm)
	}
	if err := d.S.saveTrust(nt); err != nil {
		return nil, errf("storage_error", "could not store the roster")
	}
	d.flushPendingToInbox(r)
	return map[string]any{"roster_ts": r.TS}, nil
}

func rosterSelf(r *Roster, pub []byte) *RosterNode {
	for i := range r.Nodes {
		raw, err := dec(r.Nodes[i].PubB64)
		if err == nil && bytes.Equal(raw, pub) {
			return &r.Nodes[i]
		}
	}
	return nil
}

// currentRoster returns the verified, pinned roster (nil if none). Caller holds S.mu.
func (d *Daemon) currentRoster() (*Roster, *Trust, error) {
	t, err := d.S.LoadTrust()
	if err != nil || t == nil {
		return nil, t, err
	}
	// Re-verify what is on disk: a tampered trust.json must not redirect inbox sealing.
	r, err := ParseRoster(t.Roster, t.RosterSig, t.SignPub)
	if err != nil {
		return nil, t, errf("roster_invalid", "stored roster failed verification")
	}
	return r, t, nil
}

// queueInbox seals {"type","payload","node_id","ts"} to the roster inbox_pub and queues pv.inbox.
func (d *Daemon) queueInbox(r *Roster, id, typ string, payload any) error {
	ip, err := dec(r.InboxPub)
	if err != nil || len(ip) != 32 {
		return errf("roster_invalid", "bad inbox key")
	}
	var pub [32]byte
	copy(pub[:], ip)
	nodeID := ""
	if s := rosterSelf(r, d.S.kp.Public[:]); s != nil {
		nodeID = s.ID
	}
	msg, err := json.Marshal(map[string]any{"type": typ, "payload": payload, "node_id": nodeID, "ts": d.now().Unix()})
	if err != nil {
		return err
	}
	defer zero(msg)
	sealed, err := box.SealAnonymous(nil, msg, &pub, rand.Reader)
	if err != nil {
		return errf("internal", "seal failed")
	}
	if len(sealed) > 256<<10 {
		return errf("too_large", "inbox entry is too large")
	}
	_, err = d.S.queueOut("pv.inbox", map[string]any{"id": id, "sealed": enc(sealed)})
	return err
}

// flushPendingToInbox seals pending logins that were saved before a roster existed.
func (d *Daemon) flushPendingToInbox(r *Roster) {
	ids, _ := d.S.pendingIDs()
	for _, id := range ids {
		p, err := d.S.loadPending(id)
		if err != nil || p.Legacy {
			continue
		}
		changed := false
		// A fresh row id every time: the hub drops a row whose id it already holds, and the pending id may have
		// been used by an earlier send of this record.
		if !p.Inboxed && d.queueInbox(r, newID(), "save_login", pendingInboxPayload(p)) == nil {
			p.Inboxed, changed = true, true
		}
		// Peer delivery: every other roster server gets it again on each roster arrival (idempotent, see queuePeers).
		// A record that itself came from a peer is never forwarded.
		if p.Source != "peer" {
			if to := d.queuePeers(r, id, p); len(to) > 0 {
				p.PeerNodes = to
				changed = true
			}
		}
		if changed {
			_ = d.S.savePending(id, p)
		}
	}
}

func opPVSessionSync(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		OriginBlind string `json:"origin_blind"`
		FromNode    string `json:"from_node"`
		CapturedAt  int64  `json:"captured_at"`
		Sealed      string `json:"sealed"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if !validID(a.OriginBlind) || len(a.OriginBlind) != 43 {
		return nil, errf("bad_request", "origin_blind is invalid")
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	r, _, err := d.currentRoster()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errf("roster_required", "no roster has been accepted yet")
	}
	known := false
	for _, n := range r.Nodes {
		if n.ID == a.FromNode {
			known = true
		}
	}
	if !known {
		return nil, errf("roster_mismatch", "sender is not in the roster")
	}
	sealed, err := dec(a.Sealed)
	if err != nil {
		return nil, errf("bad_request", "sealed is not valid base64")
	}
	pt, err := d.S.kp.Open(sealed)
	if err != nil {
		return nil, errf("ct_open_failed", "session could not be opened")
	}
	defer zero(pt)
	state, origin, perr := parseSyncedSession(pt)
	if perr != nil {
		return nil, perr
	}
	if origin != "" && siteHash(origin) != a.OriginBlind {
		return nil, errf("payload_invalid", "session origin does not match origin_blind")
	}
	// A sealed item_id (new senders) files the session under that login item; the hub never sees it.
	key := a.OriginBlind
	var meta struct {
		ItemID string `json:"item_id"`
	}
	if json.Unmarshal(pt, &meta) == nil && meta.ItemID != "" && validID(meta.ItemID) {
		key = sessionKey(a.OriginBlind, meta.ItemID)
	}
	if cur, err := d.S.loadSession(key); err == nil && cur.CapturedAt > a.CapturedAt {
		return map[string]any{}, nil // local copy is newer
	}
	rec := &sessionRec{Origin: origin, StorageState: json.RawMessage(append([]byte(nil), state...)), CapturedAt: a.CapturedAt, FromNode: a.FromNode, ItemID: itemOfKey(key)}
	if err := d.S.saveSession(key, rec); err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, errf("storage_error", "could not store the session")
	}
	d.queueHealthLocked()
	return map[string]any{}, nil
}

// verifyRosterSig is exported for tests of the signature rule alone.
func verifyRosterSig(canon, sig, signPub string) bool {
	pub, err := dec(signPub)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	s, err := dec(sig)
	if err != nil {
		return false
	}
	return ed25519.Verify(pub, append([]byte(rosterPrefix), canon...), s)
}

var _ = fingerprint.Of

// parseSyncedSession reads the opened pv.session_sync plaintext (PVAULT-NODE 1). Current senders seal
// {"origin","storage_state"}; an older sibling sealed the bare storage_state, whose origin is then taken from
// origins[0] when it has one (it has none when the page used no localStorage). Returns the storage_state JSON
// and the normalised origin ("" when unknown).
func parseSyncedSession(pt []byte) (state []byte, origin string, err error) {
	var env struct {
		Origin       string          `json:"origin"`
		StorageState json.RawMessage `json:"storage_state"`
		Origins      []struct {
			Origin string `json:"origin"`
		} `json:"origins"`
	}
	if json.Unmarshal(pt, &env) != nil || !json.Valid(pt) {
		return nil, "", errf("payload_invalid", "session is not valid JSON")
	}
	state = pt
	if len(env.StorageState) > 0 && string(env.StorageState) != "null" {
		state = env.StorageState
		var inner struct {
			Origins []struct {
				Origin string `json:"origin"`
			} `json:"origins"`
		}
		if json.Unmarshal(state, &inner) != nil {
			return nil, "", errf("payload_invalid", "session is not valid JSON")
		}
		env.Origins = inner.Origins
	}
	switch {
	case env.Origin != "":
		o, oerr := NormOrigin(env.Origin)
		if oerr != nil {
			return nil, "", errf("payload_invalid", "session origin is invalid")
		}
		origin = o
	case len(env.Origins) > 0:
		origin, _ = NormOrigin(env.Origins[0].Origin)
	}
	return state, origin, nil
}
