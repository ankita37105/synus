package vaultd

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/synus/link/internal/fingerprint"
)

// openItem is a decrypted item (or node-pending login) held only for one op.
type openItem struct {
	ID      string
	Type    string
	Version int64
	P       map[string]any
	Pending bool
}

func ps(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func pstrs(m map[string]any, k string) []string {
	arr, _ := m[k].([]any)
	var out []string
	for _, v := range arr {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (it *openItem) label() string {
	if it.Type == "note" {
		return ps(it.P, "title")
	}
	return ps(it.P, "label")
}

// fieldNames lists the field names an agent may reference (never values).
func (it *openItem) fieldNames() []string {
	switch it.Type {
	case "login":
		f := []string{"username", "password"}
		if ps(it.P, "totp_secret") != "" {
			f = append(f, "totp")
		}
		if ps(it.P, "url") != "" {
			f = append(f, "url")
		}
		if ps(it.P, "notes") != "" {
			f = append(f, "notes")
		}
		return f
	case "env":
		f := []string{"value"}
		if ps(it.P, "notes") != "" {
			f = append(f, "notes")
		}
		return f
	}
	return []string{}
}

// field returns the value of a referenced field; ok=false when the item has no such field.
func (it *openItem) field(name string) (string, bool) {
	switch it.Type {
	case "login":
		switch name {
		case "username", "password", "url", "notes":
			return ps(it.P, name), true
		case "totp":
			sp := ps(it.P, "totp_secret")
			if sp == "" {
				return "", false
			}
			spec, err := parseTOTP(sp)
			if err != nil {
				return "", false
			}
			c, _ := spec.code(totpNow())
			return c, true
		}
	case "env":
		switch name {
		case "value", "notes":
			return ps(it.P, name), true
		}
	}
	return "", false
}

func (it *openItem) origins() []string {
	if it.Type == "login" {
		return pstrs(it.P, "origins")
	}
	if it.Type == "session" {
		if o := ps(it.P, "origin"); o != "" {
			return []string{o}
		}
	}
	return nil
}

func (it *openItem) allowedHosts() []string {
	if it.Type == "login" || it.Type == "env" {
		return pstrs(it.P, "allowed_hosts")
	}
	return nil
}

// decryptItem opens a stored item under the pinned user.
func (d *Daemon) decryptItem(user, id string) (*openItem, error) {
	rec, err := d.S.loadItem(user, id)
	if err != nil {
		return nil, err
	}
	ik, err := dec(rec.IK)
	if err != nil || len(ik) != 32 {
		return nil, errors.New("record is corrupt")
	}
	defer zero(ik)
	ct, err := dec(rec.CT)
	if err != nil {
		return nil, errors.New("record is corrupt")
	}
	pt, err := openBlob(ik, ct, aadItem(user, id, rec.Type, rec.Version))
	if err != nil {
		return nil, errors.New("record failed authentication")
	}
	defer zero(pt)
	un, err := unpad(pt)
	if err != nil {
		return nil, errors.New("record is corrupt")
	}
	var m map[string]any
	if err := json.Unmarshal(un, &m); err != nil {
		return nil, errors.New("record is corrupt")
	}
	return &openItem{ID: id, Type: rec.Type, Version: rec.Version, P: m}, nil
}

// loadAll decrypts every stored item plus pending logins.
func (d *Daemon) loadAll() ([]*openItem, error) {
	var out []*openItem
	t, err := d.S.LoadTrust()
	if err != nil {
		return nil, err
	}
	if t != nil {
		ids, err := d.S.itemIDs()
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			it, err := d.decryptItem(t.UserID, id)
			if err != nil {
				continue // a damaged record must not break the others
			}
			out = append(out, it)
		}
	}
	synced := syncedLogins{}
	for _, it := range out {
		synced.add(it)
	}
	pids, _ := d.S.pendingIDs()
	for _, id := range pids {
		p, err := d.S.loadPending(id)
		if err != nil {
			continue
		}
		if !p.Legacy && p.Origin != "" && synced.has(p.Origin, p.Username, p.Password) {
			_ = shred(d.S.pendingPath(id)) // the user's synced copy is the same login: it replaces this one
			continue
		}
		m := map[string]any{"label": p.Label, "origins": []any{p.Origin}, "username": p.Username,
			"password": p.Password, "allowed_hosts": []any{}, "url": p.Origin}
		itemID := "p_" + id
		if p.Legacy {
			itemID = id // legacy-<id>
			m["url"] = p.SiteURL
			if p.Extra != "" {
				m["notes"] = p.Extra
			}
		}
		if p.Notes != "" && !p.Legacy {
			m["notes"] = p.Notes
		}
		if p.Origin == "" {
			m["origins"] = []any{}
		}
		out = append(out, &openItem{ID: itemID, Type: "login", Pending: true, P: m})
	}
	return out, nil
}

// loginKey is origins[0] (normalised) + NUL + username of a login payload; "" when it has no usable origin.
func loginKey(m map[string]any) string {
	og := pstrs(m, "origins")
	if len(og) == 0 {
		return ""
	}
	n, err := NormOrigin(og[0])
	if err != nil {
		return ""
	}
	return n + "\x00" + ps(m, "username")
}

// syncedLogins maps origin+NUL+username of the user's synced login items to the passwords they hold. A pending
// record is a duplicate of a synced login only when the password is the same too: a pending record with a
// different password is a newer or different credential (a fresh signup or password change) and must stay usable.
type syncedLogins map[string][]string

func (s syncedLogins) add(it *openItem) {
	if it.Type != "login" {
		return
	}
	if k := loginKey(it.P); k != "" {
		s[k] = append(s[k], ps(it.P, "password"))
	}
}

func (s syncedLogins) has(origin, username, password string) bool {
	for _, pw := range s[origin+"\x00"+username] {
		if pw == password {
			return true
		}
	}
	return false
}

// syncedLogins decrypts every synced login item. Caller holds S.mu.
func (d *Daemon) syncedLogins() syncedLogins {
	out := syncedLogins{}
	t, err := d.S.LoadTrust()
	if err != nil || t == nil {
		return out
	}
	ids, _ := d.S.itemIDs()
	for _, iid := range ids {
		if it, err := d.decryptItem(t.UserID, iid); err == nil {
			out.add(it)
		}
	}
	return out
}

// syncedSignup returns the signup id and revision of a synced login item for origin+username that carries
// a signup id (the user imported an agent-created login). Caller holds S.mu.
func (d *Daemon) syncedSignup(origin, username string) (id string, rev int64, ok bool) {
	t, err := d.S.LoadTrust()
	if err != nil || t == nil {
		return "", 0, false
	}
	ids, _ := d.S.itemIDs()
	for _, iid := range ids {
		it, err := d.decryptItem(t.UserID, iid)
		if err != nil || it.Type != "login" || loginKey(it.P) != origin+"\x00"+username {
			continue
		}
		sid := ps(it.P, "signup_id")
		if sid == "" || !signupIDRe.MatchString(sid) {
			continue
		}
		var r int64
		if f, isNum := it.P["signup_rev"].(float64); isNum && f > 0 && f < 1<<53 {
			r = int64(f)
		}
		if !ok || r > rev {
			id, rev, ok = sid, r, true
		}
	}
	return id, rev, ok
}

// shredPendingMatching deletes every non-legacy pending record that is the same login (origin, username AND
// password) as one in synced. Caller holds S.mu.
func (d *Daemon) shredPendingMatching(synced syncedLogins) {
	ids, _ := d.S.pendingIDs()
	for _, id := range ids {
		p, err := d.S.loadPending(id)
		if err != nil || p.Legacy || p.Origin == "" {
			continue
		}
		if synced.has(p.Origin, p.Username, p.Password) {
			_ = shred(d.S.pendingPath(id))
		}
	}
}

// sweepPending removes stale pending records. Past 30 days a record goes only when the user's synced copy
// exists (same origin+username); otherwise it stays, up to 365 days. A record that came from another server
// (Source "peer") goes after 90 days even without a synced copy: its origin server holds its own for longer.
// Items are decrypted only when a record
// is past 30 days (it runs at start and hourly). Caller holds S.mu (or the daemon is not serving yet).
func (d *Daemon) sweepPending() {
	ids, _ := d.S.pendingIDs()
	var synced syncedLogins
	for _, id := range ids {
		p, err := d.S.loadPending(id)
		if err != nil || p.Legacy {
			continue
		}
		age := d.now().Sub(time.Unix(p.CreatedAt, 0))
		if age <= pendingMaxAge {
			continue
		}
		if age > pendingHardAge || (p.Source == "peer" && age > pendingPeerMaxAge) {
			_ = shred(d.S.pendingPath(id))
			continue
		}
		if synced == nil {
			synced = d.syncedLogins()
		}
		if p.Origin != "" && synced.has(p.Origin, p.Username, p.Password) {
			_ = shred(d.S.pendingPath(id))
		}
	}
}

// resolve finds one item by id or case-insensitive label. Types limits the match.
func (d *Daemon) resolve(sel string, types ...string) (*openItem, error) {
	sel = strings.TrimSpace(sel)
	if sel == "" {
		return nil, errf("bad_request", "item is required")
	}
	all, err := d.loadAll()
	if err != nil {
		return nil, errf("internal", "could not read the vault")
	}
	ok := func(it *openItem) bool {
		if len(types) == 0 {
			return true
		}
		for _, t := range types {
			if it.Type == t {
				return true
			}
		}
		return false
	}
	for _, it := range all {
		if it.ID == sel && ok(it) {
			return it, nil
		}
	}
	var hit []*openItem
	for _, it := range all {
		if ok(it) && strings.EqualFold(it.label(), sel) {
			hit = append(hit, it)
		}
	}
	switch len(hit) {
	case 0:
		return nil, errf("not_found", "no item with that label")
	case 1:
		return hit[0], nil
	}
	return nil, errf("ambiguous_label", "several items share that label; use item_id")
}

// ---- ops: status, identity, list, state ----

func (d *Daemon) vaultFP() string { return fingerprint.Of(d.S.kp.Public[:]) }

func opStatus(_ context.Context, d *Daemon, _ Peer, _ json.RawMessage, _ *auditInfo) (any, error) {
	t, err := d.S.LoadTrust()
	if err != nil {
		return nil, errf("internal", "trust state unreadable")
	}
	ids, _ := d.S.itemIDs()
	res := map[string]any{"version": Version, "initialized": t != nil, "items": len(ids),
		"roster_ts": int64(0), "vault_pub_fp": d.vaultFP()}
	if t != nil {
		res["user_id"] = t.UserID
		res["roster_ts"] = t.RosterTS
		res["sign_pub_fp"] = signPubFP(t)
		res["trust_unconfirmed"] = t.Unconfirmed && trustConfirmRequired
		res["signed_grants"] = t.SignedGrants
	}
	return res, nil
}

func opIdentity(_ context.Context, d *Daemon, _ Peer, _ json.RawMessage, _ *auditInfo) (any, error) {
	t, _ := d.S.LoadTrust()
	var ts int64
	if t != nil {
		ts = t.RosterTS
	}
	return map[string]any{"vault_pub": enc(d.S.kp.Public[:]), "fp": d.vaultFP(), "vaultd_version": Version,
		"roster_ts": ts, "boot_id": d.boot}, nil
}

func opList(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Type string `json:"type"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	all, err := d.loadAll()
	if err != nil {
		return nil, errf("internal", "could not read the vault")
	}
	sites := map[string]bool{}
	ss, _ := d.S.sessionSites()
	for _, s := range ss {
		sites[s] = true
	}
	items := []map[string]any{}
	for _, it := range all {
		if a.Type != "" && it.Type != a.Type {
			continue
		}
		hasSess := false
		for _, o := range it.origins() {
			if n, err := NormOrigin(o); err == nil && (sites[siteHash(n)] || sites[sessionKey(siteHash(n), it.ID)]) {
				hasSess = true
			}
		}
		ah := it.allowedHosts()
		if ah == nil {
			ah = []string{}
		}
		og := it.origins()
		if og == nil {
			og = []string{}
		}
		entry := map[string]any{"item_id": it.ID, "type": it.Type, "label": it.label(),
			"fields": it.fieldNames(), "origins": og, "allowed_hosts": ah,
			"node_pending": it.Pending, "has_session": hasSess}
		if it.Type == "login" {
			// An account identifier, not a secret; password, TOTP and notes are never listed.
			entry["username"] = ps(it.P, "username")
		}
		if it.Type == "env" {
			// The variable name and the website the key belongs to: how a bot picks the right key. Never the value.
			entry["variable"] = ps(it.P, "name")
			entry["site"] = ps(it.P, "site")
			if n := []rune(strings.TrimSpace(ps(it.P, "notes"))); len(n) > 0 {
				entry["note"] = string(n[:min(len(n), 200)]) // "Note for your bots": written for them, never a secret field
			}
		}
		items = append(items, entry)
	}
	sort.Slice(items, func(i, j int) bool {
		return strings.ToLower(items[i]["label"].(string)) < strings.ToLower(items[j]["label"].(string))
	})
	return map[string]any{"items": items}, nil
}

func opPVState(_ context.Context, d *Daemon, _ Peer, _ json.RawMessage, _ *auditInfo) (any, error) {
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	t, _ := d.S.LoadTrust()
	items := []map[string]any{}
	ids, _ := d.S.itemIDs()
	for _, id := range ids {
		if h, err := d.S.itemHeader(id); err == nil {
			items = append(items, map[string]any{"item_id": id, "version": h.N})
		}
	}
	var ts int64
	if t != nil {
		ts = t.RosterTS
	}
	return map[string]any{"items": items, "roster_ts": ts, "sessions": d.healthLocked(), "site_rules": len(d.S.loadSites())}, nil
}

func opPullOutbox(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Max int `json:"max"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	f, err := d.S.pullOut(a.Max)
	if err != nil {
		return nil, errf("storage_error", "outbox unreadable")
	}
	return map[string]any{"frames": f}, nil
}

func opAckOutbox(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		IDs []string `json:"ids"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	d.S.ackOut(a.IDs)
	return map[string]any{}, nil
}

func opWipe(_ context.Context, d *Daemon, _ Peer, _ json.RawMessage, _ *auditInfo) (any, error) {
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	if err := d.S.Wipe(); err != nil {
		return nil, errf("storage_error", "wipe was incomplete")
	}
	d.doneOnce.Do(func() { close(d.Done) })
	return map[string]any{}, nil
}

func opTrustReset(_ context.Context, d *Daemon, _ Peer, _ json.RawMessage, _ *auditInfo) (any, error) {
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	if err := shred(d.S.trustPath()); err != nil {
		return nil, errf("storage_error", "could not reset trust")
	}
	return map[string]any{}, nil
}

var labelRe = regexp.MustCompile(`^[A-Za-z0-9._ -]{1,64}$`)
