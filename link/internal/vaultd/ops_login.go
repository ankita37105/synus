package vaultd

import (
	"context"
	"encoding/json"
	"strings"
)

func opSaveLogin(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Origin   string `json:"origin"`
		Username string `json:"username"`
		Password string `json:"password"`
		Label    string `json:"label"`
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
	label := strings.TrimSpace(a.Label)
	if label == "" {
		label = originHost(origin)
	}
	if !labelRe.MatchString(label) {
		label = sanitizeLabel(label)
	}
	aud.label = label
	id := newID()
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	pids, _ := d.S.pendingIDs()
	if len(pids) >= maxItems {
		return nil, errf("too_large", "too many pending logins")
	}
	rec := &pendingRec{Origin: origin, Username: a.Username, Password: a.Password, Label: label, CreatedAt: d.now().Unix()}
	roster, _, rerr := d.currentRoster()
	queued := false
	if rerr == nil && roster != nil {
		payload := map[string]any{"origin": origin, "username": a.Username, "password": a.Password, "label": label}
		if d.queueInbox(roster, id, "save_login", payload) == nil {
			rec.Inboxed, queued = true, true
		}
	}
	if err := d.S.savePending(id, rec); err != nil {
		return nil, errf("storage_error", "could not store the login")
	}
	aud.item = "p_" + id
	return map[string]any{"pending_id": "p_" + id, "queued_to_inbox": queued}, nil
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
