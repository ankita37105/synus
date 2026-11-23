package vaultd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"
)

var signupIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// newSignupID makes a signup id from 16 fresh random bytes drawn on their own. It is deliberately unrelated to
// the pending id and to every inbox or peer row id: those ids are visible to the hub, while the signup id
// must stay a secret between this server, the user's other servers and the user's browser.
func newSignupID() string { return enc(randBytes(16)) }

// recVersion is the version stamp of a pending record: the time of its newest password. It is the ts of the
// peer deliveries sealed from it and grows on every replace.
func recVersion(p *pendingRec) int64 {
	if p.UpdatedAt > p.CreatedAt {
		return p.UpdatedAt
	}
	return p.CreatedAt
}

// pendingInboxPayload is the sealed save_login message body for a pending record. signup_id is present only
// when the record has one (it is never derived from another id).
func pendingInboxPayload(p *pendingRec) map[string]any {
	m := map[string]any{"origin": p.Origin, "username": p.Username, "password": p.Password, "label": p.Label}
	if p.SignupID != "" {
		m["signup_id"] = p.SignupID
		if p.SignupRev > 0 {
			m["signup_rev"] = p.SignupRev // the browser applies a version only when it is newer than the one it holds
		}
	}
	if p.Notes != "" {
		m["notes"] = p.Notes
	}
	return m
}

func opSaveLogin(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Origin   string `json:"origin"`
		Username string `json:"username"`
		Password string `json:"password"`
		Label    string `json:"label"`
		Replaces string `json:"replaces"`
		// SignupID is accepted for compatibility and IGNORED: the id is generated here (see Signup), so neither the
		// caller, the model nor the hub ever picks or sees it.
		SignupID string `json:"signup_id"`
		// Signup marks a login the agent created itself (create_login). Only then does a NEW record get a signup id.
		Signup bool   `json:"signup"`
		Notes  string `json:"notes"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	origin, err := NormOrigin(a.Origin)
	if err != nil {
		return nil, errf("bad_request", "origin is invalid")
	}
	aud.target = origin
	if a.Password == "" || len(a.Password) > 4096 || len(a.Username) > 1024 {
		return nil, errf("bad_request", "username or password is invalid")
	}
	notes := strings.TrimSpace(a.Notes)
	if utf8.RuneCountInString(notes) > 500 {
		return nil, errf("bad_request", "notes are too long")
	}
	explicitLabel := strings.TrimSpace(a.Label)
	label := explicitLabel
	if label == "" {
		label = originHost(origin)
	}
	if !labelRe.MatchString(label) {
		label = sanitizeLabel(label)
	}
	aud.label = label
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	roster, _, rerr := d.currentRoster()
	haveRoster := rerr == nil && roster != nil

	if a.Replaces != "" {
		rid := strings.TrimPrefix(a.Replaces, "p_")
		bad := errf("bad_request", "replaces does not name a pending login for this site and username")
		if rid == a.Replaces || !validID(rid) {
			return nil, bad
		}
		rec, err := d.S.loadPending(rid)
		if err != nil && errors.Is(err, fs.ErrNotExist) {
			// The record is gone because the user imported it (the browser synced the same login, so the pending
			// twin was shredded). The agent may still want to replace that password: continue the signup of the
			// synced item (same origin and username, which this call names itself) one revision further.
			sid, srev, ok := d.syncedSignup(origin, a.Username)
			if !ok {
				return nil, bad
			}
			if pids, _ := d.S.pendingIDs(); len(pids) >= maxItems {
				return nil, errf("too_large", "too many pending logins")
			}
			rec = &pendingRec{Origin: origin, Username: a.Username, Password: a.Password, Label: label,
				CreatedAt: d.now().Unix(), SignupID: sid, SignupRev: srev + 1, Notes: notes}
		} else if err != nil || rec.Legacy || rec.Origin != origin || rec.Username != a.Username {
			return nil, bad
		} else {
			if rec.Source == "peer" {
				// Another server owns this login; changing it here would fork the copies.
				return nil, errf("bad_request", "that login came from another server")
			}
			rec.Password = a.Password
			if explicitLabel != "" {
				rec.Label = label
			}
			if notes != "" {
				rec.Notes = notes
			}
			// A replace stays the same signup: the stored signup id (maybe none) is kept as is, so the browser
			// updates the item instead of asking the user to review a "new password" for it. It is never invented
			// or taken from an id here. The revision tells the browser which version is newer.
			if rec.SignupID != "" {
				rec.SignupRev = max(rec.SignupRev, 1) + 1
			}
			prev := recVersion(rec)
			rec.UpdatedAt = d.now().Unix()
			if rec.UpdatedAt <= prev {
				rec.UpdatedAt = prev + 1 // the peer copies order replaces by this stamp
			}
		}
		queued := false
		// A fresh inbox row id: the earlier row (same id) may already be stored by the web side.
		if haveRoster && d.queueInbox(roster, newID(), "save_login", pendingInboxPayload(rec)) == nil {
			queued = true
		}
		rec.Inboxed = queued
		if haveRoster {
			rec.PeerNodes = d.queuePeers(roster, rid, rec)
		}
		if err := d.S.savePending(rid, rec); err != nil {
			return nil, errf("storage_error", "could not store the login")
		}
		aud.item, aud.label = "p_"+rid, rec.Label
		return saveLoginResult("p_"+rid, queued, rec.SignupID, true), nil
	}

	id := newID()
	pids, _ := d.S.pendingIDs()
	if len(pids) >= maxItems {
		return nil, errf("too_large", "too many pending logins")
	}
	rec := &pendingRec{Origin: origin, Username: a.Username, Password: a.Password, Label: label,
		CreatedAt: d.now().Unix(), Notes: notes}
	if a.Signup {
		rec.SignupID = newSignupID() // independent randomness: not id, not any inbox/peer row id
		rec.SignupRev = 1
	}
	queued := false
	if haveRoster && d.queueInbox(roster, id, "save_login", pendingInboxPayload(rec)) == nil {
		rec.Inboxed, queued = true, true
	}
	if haveRoster {
		rec.PeerNodes = d.queuePeers(roster, id, rec)
	}
	if err := d.S.savePending(id, rec); err != nil {
		return nil, errf("storage_error", "could not store the login")
	}
	aud.item = "p_" + id
	return saveLoginResult("p_"+id, queued, rec.SignupID, false), nil
}

// saveLoginResult is the op result; signup_id is only there when the record has one.
func saveLoginResult(pid string, queued bool, signupID string, replaced bool) map[string]any {
	m := map[string]any{"pending_id": pid, "queued_to_inbox": queued, "replaced": replaced}
	if signupID != "" {
		m["signup_id"] = signupID
	}
	return m
}

// sanitizeLabel maps arbitrary text onto the label charset.
func sanitizeLabel(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._ -", r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return "login"
	}
	return b.String()
}

// EnvEntry mirrors vault.EnvEntry (secrets/env.json) without importing it.
type EnvEntry struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	SiteURL  string `json:"site_url"`
	Username string `json:"username"`
	Password string `json:"password"`
	Extra    string `json:"extra"`
}

// putLegacy stores one legacy website login as a node-local record (file legacy-<id>).
func (d *Daemon) putLegacy(e EnvEntry) error {
	if !validID(e.ID) {
		return errf("bad_request", "invalid id")
	}
	origin := ""
	if o, err := NormOrigin(e.SiteURL); err == nil {
		origin = o
	} else if o, err := NormOrigin("https://" + strings.TrimSpace(e.SiteURL)); err == nil && e.SiteURL != "" {
		origin = o
	}
	label := e.Label
	if !labelRe.MatchString(label) {
		label = sanitizeLabel(label)
	}
	rec := &pendingRec{Origin: origin, Username: e.Username, Password: e.Password, Label: label,
		CreatedAt: d.now().Unix(), Inboxed: true, Legacy: true, Extra: e.Extra, SiteURL: e.SiteURL}
	return d.S.savePending("legacy-"+e.ID, rec)
}

func opPutEnv(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var e EnvEntry
	if err := decodeArgs(args, &e); err != nil {
		return nil, err
	}
	aud.item, aud.label = "legacy-"+e.ID, e.Label
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	if err := d.putLegacy(e); err != nil {
		return nil, err
	}
	return map[string]any{"id": e.ID}, nil
}

func opDeleteEnv(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if !validID(a.ID) {
		return nil, errf("bad_request", "invalid id")
	}
	aud.item = "legacy-" + a.ID
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	if err := shred(d.S.pendingPath("legacy-" + a.ID)); err != nil {
		return nil, errf("storage_error", "could not delete")
	}
	return map[string]any{}, nil
}

func opImportEnv(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Entries []EnvEntry `json:"entries"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	n := 0
	for _, e := range a.Entries {
		if err := d.putLegacy(e); err != nil {
			return nil, err
		}
		n++
	}
	return map[string]any{"imported": n}, nil
}
