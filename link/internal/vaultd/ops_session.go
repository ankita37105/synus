package vaultd

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/box"
)

const sessionMaxAge = 30 * 24 * time.Hour

type pwCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite"`
}

type cdpCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite"`
	Session  bool    `json:"session"`
}

// cookieAppliesTo reports whether a cookie would be sent to host. Domain cookies (leading
// dot) match the domain and its subdomains; host-only cookies match the exact host. (No
// public-suffix list is used: this is never wider than what the browser would send.)
func cookieAppliesTo(domain, host string) bool {
	host = strings.ToLower(host)
	d := strings.ToLower(domain)
	if strings.HasPrefix(d, ".") {
		d = d[1:]
		return host == d || strings.HasSuffix(host, "."+d)
	}
	return host == d
}

type storageState struct {
	Cookies []pwCookie    `json:"cookies"`
	Origins []originStore `json:"origins"`
}

type originStore struct {
	Origin       string      `json:"origin"`
	LocalStorage []nameValue `json:"localStorage"`
}

type nameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// sessionItem resolves the optional login item a session belongs to ("" = the legacy per-site record).
// The item must be a login that lists the origin, so a session is never filed under an unrelated account.
func (d *Daemon) sessionItem(sel, origin string, aud *auditInfo) (string, error) {
	if strings.TrimSpace(sel) == "" {
		return "", nil
	}
	it, err := d.pickItem(sel, "login")
	if err != nil {
		return "", err
	}
	if !loginAllowedOrigins(it)[origin] {
		return "", errf("origin_mismatch", "that login item is not saved for this origin")
	}
	if !validID(it.ID) {
		return "", errf("bad_request", "item id is not usable for a session")
	}
	aud.item, aud.label = it.ID, it.label()
	return it.ID, nil
}

func opSessionCapture(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		CDPURL   string `json:"cdp_url"`
		TargetID string `json:"target_id"`
		Origin   string `json:"origin"`
		Item     string `json:"item"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	origin, err := NormOrigin(a.Origin)
	if err != nil {
		return nil, errf("bad_request", "origin is invalid")
	}
	aud.target = origin
	itemID, err := d.sessionItem(a.Item, origin, aud)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := d.attach(cctx, a.CDPURL, a.TargetID)
	if err != nil {
		return nil, err
	}
	defer c.close()
	if _, err := requireOrigin(cctx, c, map[string]bool{origin: true}); err != nil {
		return nil, err
	}
	host := originHost(origin)
	var all struct {
		Cookies []cdpCookie `json:"cookies"`
	}
	if err := c.call(cctx, "Network.getAllCookies", map[string]any{}, &all); err != nil {
		return nil, err
	}
	st := storageState{Cookies: []pwCookie{}, Origins: []originStore{}}
	for _, k := range all.Cookies {
		if !cookieAppliesTo(k.Domain, host) {
			continue
		}
		exp := k.Expires
		if k.Session || exp <= 0 {
			exp = -1
		}
		ss := k.SameSite
		if ss != "Strict" && ss != "None" {
			ss = "Lax"
		}
		st.Cookies = append(st.Cookies, pwCookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path,
			Expires: exp, HTTPOnly: k.HTTPOnly, Secure: k.Secure, SameSite: ss})
	}
	// Re-check: the page must still be on the origin after reading the cookies.
	if _, err := requireOrigin(cctx, c, map[string]bool{origin: true}); err != nil {
		return nil, err
	}
	ls, err := c.evalString(cctx, `JSON.stringify(Object.keys(localStorage).map(function(k){return {name:k,value:localStorage.getItem(k)}}))`)
	if err != nil {
		return nil, err
	}
	var items []nameValue
	if json.Unmarshal([]byte(ls), &items) != nil {
		return nil, errf("cdp_error", "unexpected localStorage result")
	}
	if len(items) > 0 {
		st.Origins = append(st.Origins, originStore{Origin: origin, LocalStorage: items})
	}
	stJSON, err := json.Marshal(st)
	if err != nil {
		return nil, errf("internal", "encode failed")
	}
	defer zero(stJSON)
	captured := d.now().Unix()
	site := siteHash(origin)
	key := sessionKey(site, itemID)

	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	roster, _, _ := d.currentRoster()
	selfID := ""
	if roster != nil {
		if s := rosterSelf(roster, d.S.kp.Public[:]); s != nil {
			selfID = s.ID
		}
	}
	rec := &sessionRec{Origin: origin, StorageState: append(json.RawMessage(nil), stJSON...), CapturedAt: captured, FromNode: selfID, ItemID: itemID}
	if err := d.S.saveSession(key, rec); err != nil {
		if e, ok := err.(*Error); ok {
			return nil, e
		}
		return nil, errf("storage_error", "could not store the session")
	}
	synced := []string{}
	if roster != nil {
		_ = d.queueInbox(roster, site[:22], "session", map[string]any{"origin": origin,
			"storage_state": json.RawMessage(stJSON), "captured_at": captured})
		// Sibling payload: the origin travels inside the sealed bytes (the hub relays them opaquely).
		syncM := map[string]any{"origin": origin, "storage_state": json.RawMessage(stJSON)}
			if itemID != "" {
				syncM["item_id"] = itemID // sealed: only sibling servers learn which account it belongs to
			}
			syncPT, _ := json.Marshal(syncM)
		defer zero(syncPT)
		var to []map[string]string
		for _, n := range roster.Nodes {
			if n.ID == selfID {
				continue
			}
			raw, err := dec(n.PubB64)
			if err != nil || len(raw) != 32 {
				continue
			}
			var pub [32]byte
			copy(pub[:], raw)
			sealed, err := box.SealAnonymous(nil, syncPT, &pub, rand.Reader)
			if err != nil {
				continue
			}
			to = append(to, map[string]string{"node_id": n.ID, "sealed": enc(sealed)})
			synced = append(synced, n.ID)
		}
		if len(to) > 0 {
			_, _ = d.S.queueOut("pv.session_sync", map[string]any{"origin_blind": site, "to": to, "captured_at": captured})
		}
	}
	d.queueHealthLocked()
	return map[string]any{"origin": origin, "captured_at": captured, "cookies": len(st.Cookies),
		"origins": len(st.Origins), "synced_to": synced}, nil
}

func opSessionApply(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		CDPURL   string `json:"cdp_url"`
		TargetID string `json:"target_id"`
		Origin   string `json:"origin"`
		Item     string `json:"item"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	origin, err := NormOrigin(a.Origin)
	if err != nil {
		return nil, errf("bad_request", "origin is invalid")
	}
	aud.target = origin
	itemID, err := d.sessionItem(a.Item, origin, aud)
	if err != nil {
		return nil, err
	}
	if err := d.checkSiteOwner(origin); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	// With an item only that item's own record is read: never the legacy per-site file (it may belong to
	// another account). Without an item, only the legacy per-site record.
	rec, lerr := d.S.loadSession(sessionKey(siteHash(origin), itemID))
	d.S.mu.Unlock()
	if lerr != nil {
		return nil, errf("not_found", "no saved session for that origin")
	}
	if rec.ItemID != itemID || (rec.Origin != "" && rec.Origin != origin) {
		return nil, errf("not_found", "no saved session for that origin")
	}
	age := d.now().Unix() - rec.CapturedAt
	if age < 0 {
		age = 0
	}
	if time.Duration(age)*time.Second > sessionMaxAge {
		return map[string]any{"applied": false, "cookies": 0, "age_s": age, "stale": true}, nil
	}
	var st storageState
	if err := json.Unmarshal(rec.StorageState, &st); err != nil {
		return nil, errf("internal", "stored session is unreadable")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := d.attach(cctx, a.CDPURL, a.TargetID)
	if err != nil {
		return nil, err
	}
	defer c.close()
	// The tab must already be on the origin, or still blank (apply happens before navigation).
	cur, err := c.topOrigin(cctx)
	if err != nil {
		return nil, err
	}
	if cur != "" && cur != origin {
		return nil, errf("origin_mismatch", "the page is on a different origin")
	}
	host := originHost(origin)
	var cookies []map[string]any
	for _, k := range st.Cookies {
		if !cookieAppliesTo(k.Domain, host) {
			continue
		}
		m := map[string]any{"name": k.Name, "value": k.Value, "domain": k.Domain, "path": k.Path,
			"httpOnly": k.HTTPOnly, "secure": k.Secure, "sameSite": k.SameSite}
		if k.Expires > 0 {
			m["expires"] = k.Expires
		}
		cookies = append(cookies, m)
	}
	if len(cookies) > 0 {
		if err := c.call(cctx, "Network.setCookies", map[string]any{"cookies": cookies}, nil); err != nil {
			return nil, err
		}
	}
	for _, o := range st.Origins {
		if n, err := NormOrigin(o.Origin); err != nil || n != origin || len(o.LocalStorage) == 0 {
			continue
		}
		items, _ := json.Marshal(o.LocalStorage)
		oj, _ := json.Marshal(origin)
		script := fmt.Sprintf(`(function(){try{if(location.origin!==%s)return;var a=%s;for(var i=0;i<a.length;i++){localStorage.setItem(a[i].name,a[i].value)}}catch(e){}})();`, oj, items)
		if err := c.call(cctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": script}, nil); err != nil {
			zero(items)
			return nil, err
		}
		if cur == origin {
			_ = c.call(cctx, "Runtime.evaluate", map[string]any{"expression": script}, nil)
		}
		zero(items)
	}
	return map[string]any{"applied": true, "cookies": len(cookies), "age_s": age}, nil
}

func opSessionStatus(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Origin string `json:"origin"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	only := ""
	if a.Origin != "" {
		o, err := NormOrigin(a.Origin)
		if err != nil {
			return nil, errf("bad_request", "origin is invalid")
		}
		only = siteHash(o)
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	rules := d.S.loadSites()
	sites, _ := d.S.sessionSites()
	out := []map[string]any{}
	for _, s := range sites {
		if only != "" && siteOfKey(s) != only {
			continue
		}
		r, err := d.S.loadSession(s)
		if err != nil {
			continue
		}
		age := d.now().Unix() - r.CapturedAt
		if age < 0 {
			age = 0
		}
		var sst storageState
		_ = json.Unmarshal(r.StorageState, &sst)
		status, exp := sessionHealth(sst, r.CapturedAt, d.now())
		site := siteOfKey(s)
		rule, hasRule := rules[site]
		m := map[string]any{"origin": r.Origin, "captured_at": r.CapturedAt, "age_s": age, "status": status,
			"expires_at": exp, "single_session": hasRule}
		if hasRule {
			m["owner"] = rule.OwnerName
			_, m["owned_elsewhere"] = d.ownerRuleLocked(site)
		}
		if id := itemOfKey(s); id != "" {
			m["item_id"] = id
		}
		out = append(out, m)
	}
	return map[string]any{"sessions": out}, nil
}
