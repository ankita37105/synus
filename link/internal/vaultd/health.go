package vaultd

// health.go: per-session health (fresh / expiring / expired) computed from cookie expiry, the
// single-session site table, and the "refresh candidates" the link turns into hub requests.
// Nothing here ever returns cookie names or values: only an origin hash, a status and times.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/synus/link/internal/fsutil"
)

// Session health states.
const (
	StatusFresh    = "fresh"
	StatusExpiring = "expiring"
	StatusExpired  = "expired"

	expiringWithin = 24 * time.Hour
	maxSites       = 500
)

// authCookie matches cookie names that look like they carry a login.
var authCookie = regexp.MustCompile(`(?i)(sess|auth|token|sid$|^sid|login|jwt|logged|remember|^li_at$|^c_user$|^xs$|credential|identity)`)

// sessionHealth derives the status of a stored session. expires is the earliest expiry of the
// auth-looking persistent cookies (all persistent cookies when none looks like auth); 0 = the
// session has no known expiry (session cookies only), which is judged by its age alone.
func sessionHealth(st storageState, capturedAt int64, now time.Time) (status string, expires int64) {
	var authMin, allMin float64
	for _, c := range st.Cookies {
		if c.Expires <= 0 {
			continue
		}
		if allMin == 0 || c.Expires < allMin {
			allMin = c.Expires
		}
		if authCookie.MatchString(c.Name) && (authMin == 0 || c.Expires < authMin) {
			authMin = c.Expires
		}
	}
	exp := authMin
	if exp == 0 {
		exp = allMin
	}
	nowU := now.Unix()
	age := time.Duration(nowU-capturedAt) * time.Second
	if age < 0 {
		age = 0
	}
	if exp == 0 {
		// Only session cookies: they die with the browser, so judge by age (the same 30 days the
		// apply op refuses).
		switch {
		case age > sessionMaxAge:
			return StatusExpired, 0
		case age > sessionMaxAge-expiringWithin:
			return StatusExpiring, 0
		}
		return StatusFresh, 0
	}
	expires = int64(exp)
	switch left := time.Duration(expires-nowU) * time.Second; {
	case left <= 0:
		return StatusExpired, expires
	case left < expiringWithin:
		return StatusExpiring, expires
	}
	if age > sessionMaxAge {
		return StatusExpired, expires
	}
	return StatusFresh, expires
}

// ---- single-session site table (hub -> node via pv.sites) ----

type siteRule struct {
	OriginBlind   string `json:"origin_blind"`
	SingleSession bool   `json:"single_session"`
	OwnerNode     string `json:"owner_node"`
	OwnerName     string `json:"owner_name"`
}

type sitesFile struct {
	V     int        `json:"v"`
	Sites []siteRule `json:"sites"`
}

func (s *Store) sitesPath() string { return filepath.Join(s.dir, "sites.json") }

// loadSites reads the rules (empty when none). The file holds no secrets; a forged rule can only
// refuse local use of a site, never reveal anything.
func (s *Store) loadSites() map[string]siteRule {
	out := map[string]siteRule{}
	raw, err := os.ReadFile(s.sitesPath())
	if err != nil {
		return out
	}
	var f sitesFile
	if json.Unmarshal(raw, &f) != nil {
		return out
	}
	for _, r := range f.Sites {
		if r.SingleSession && len(r.OriginBlind) == 43 && validID(r.OriginBlind) {
			out[r.OriginBlind] = r
		}
	}
	return out
}

func (s *Store) saveSites(rules []siteRule) error {
	b, err := json.Marshal(sitesFile{V: 1, Sites: rules})
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.sitesPath(), b, 0o600)
}

func opPVSites(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Sites []siteRule `json:"sites"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if len(a.Sites) > maxSites {
		return nil, errf("too_large", "too many site rules")
	}
	keep := make([]siteRule, 0, len(a.Sites))
	for _, r := range a.Sites {
		if len(r.OriginBlind) != 43 || !validID(r.OriginBlind) {
			return nil, errf("payload_invalid", "origin_blind is invalid")
		}
		if !r.SingleSession {
			continue
		}
		r.OwnerName = truncOp(r.OwnerName)
		if len(r.OwnerNode) > 64 || (r.OwnerNode != "" && !validID(r.OwnerNode)) {
			return nil, errf("payload_invalid", "owner_node is invalid")
		}
		keep = append(keep, r)
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	if err := d.S.saveSites(keep); err != nil {
		return nil, errf("storage_error", "could not store the site rules")
	}
	return map[string]any{}, nil
}

// opPVSessionForget deletes the saved session of one origin hash (hub: "forget session").
func opPVSessionForget(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		OriginBlind string `json:"origin_blind"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if len(a.OriginBlind) != 43 || !validID(a.OriginBlind) {
		return nil, errf("bad_request", "origin_blind is invalid")
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	d.S.shredSessionsOfSite(a.OriginBlind)
	d.queueHealthLocked()
	return map[string]any{}, nil
}

// selfNodeIDLocked returns this server's id from the verified roster ("" when unknown).
func (d *Daemon) selfNodeIDLocked() string {
	r, _, _ := d.currentRoster()
	if r == nil {
		return ""
	}
	if s := rosterSelf(r, d.S.kp.Public[:]); s != nil {
		return s.ID
	}
	return ""
}

// ownerRuleLocked returns the single-session rule when origin is owned by ANOTHER server.
func (d *Daemon) ownerRuleLocked(site string) (siteRule, bool) {
	rule, ok := d.S.loadSites()[site]
	if !ok || rule.OwnerNode == "" {
		return rule, false
	}
	self := d.selfNodeIDLocked()
	if self == "" || self == rule.OwnerNode {
		return rule, false
	}
	return rule, true
}

// checkSiteOwner refuses (site_owned_elsewhere) when origin is a single-session site owned by
// another of the user's servers. It takes the store lock itself.
func (d *Daemon) checkSiteOwner(origin string) error {
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	rule, other := d.ownerRuleLocked(siteHash(origin))
	if !other {
		return nil
	}
	name := rule.OwnerName
	if name == "" {
		name = rule.OwnerNode
	}
	e := errf("site_owned_elsewhere", "this site only allows one login at a time and it is used from server %q", name)
	e.Data = map[string]string{"owner": name, "owner_id": rule.OwnerNode}
	return e
}

// ---- health summary ----

type healthItem struct {
	OriginBlind string `json:"origin_blind"`
	Status      string `json:"status"`
	CapturedAt  int64  `json:"captured_at"`
}

type healthSummary struct {
	Fresh    int          `json:"fresh"`
	Expiring int          `json:"expiring"`
	Expired  int          `json:"expired"`
	Items    []healthItem `json:"items"`
}

// healthLocked summarises every stored session (caller holds S.mu).
func (d *Daemon) healthLocked() healthSummary {
	out := healthSummary{Items: []healthItem{}}
	sites, _ := d.S.sessionSites()
	sort.Strings(sites)
	// The hub only knows origin_blind: several per-item records of one site collapse into one entry
	// carrying the worst status (so an expired account is still noticed), the oldest capture on a tie.
	rank := func(s string) int {
		switch s {
		case StatusFresh:
			return 0
		case StatusExpiring:
			return 1
		}
		return 2
	}
	bySite := map[string]healthItem{}
	var order []string
	for _, s := range sites {
		r, err := d.S.loadSession(s)
		if err != nil {
			continue
		}
		var st storageState
		_ = json.Unmarshal(r.StorageState, &st)
		status, _ := sessionHealth(st, r.CapturedAt, d.now())
		site := siteOfKey(s)
		hi := healthItem{OriginBlind: site, Status: status, CapturedAt: r.CapturedAt}
		cur, ok := bySite[site]
		if !ok {
			order = append(order, site)
		}
		if !ok || rank(hi.Status) > rank(cur.Status) || (rank(hi.Status) == rank(cur.Status) && hi.CapturedAt < cur.CapturedAt) {
			bySite[site] = hi
		}
	}
	for _, site := range order {
		hi := bySite[site]
		switch hi.Status {
		case StatusFresh:
			out.Fresh++
		case StatusExpiring:
			out.Expiring++
		default:
			out.Expired++
		}
		out.Items = append(out.Items, hi)
	}
	return out
}

// queueHealthLocked queues a pv.sessions frame so the hub learns about a changed session soon.
func (d *Daemon) queueHealthLocked() {
	_, _ = d.S.queueOut("pv.sessions", d.healthLocked())
}

type refreshCandidate struct {
	OriginBlind string `json:"origin_blind"`
	Origin      string `json:"origin"`
	Label       string `json:"label"`
}

// opPVHealth is the link's periodic poll: the health summary plus the expired sessions that have
// a login item with a password and keep_alive on (default on), so the hub may refresh them.
func opPVHealth(_ context.Context, d *Daemon, _ Peer, _ json.RawMessage, _ *auditInfo) (any, error) {
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	h := d.healthLocked()
	cands := []refreshCandidate{}
	expired := map[string]bool{}
	for _, it := range h.Items {
		if it.Status == StatusExpired {
			expired[it.OriginBlind] = true
		}
	}
	if len(expired) > 0 {
		all, _ := d.loadAll()
		seen := map[string]bool{}
		for _, it := range all {
			if it.Type != "login" || ps(it.P, "password") == "" {
				continue
			}
			if v, ok := it.P["keep_alive"].(bool); ok && !v {
				continue
			}
			for _, o := range it.origins() {
				n, err := NormOrigin(o)
				if err != nil {
					continue
				}
				site := siteHash(n)
				if !expired[site] || seen[site] {
					continue
				}
				if _, other := d.ownerRuleLocked(site); other {
					continue // only the owner server refreshes a single-session site
				}
				seen[site] = true
				cands = append(cands, refreshCandidate{OriginBlind: site, Origin: n, Label: it.label()})
			}
		}
	}
	return map[string]any{"sessions": h, "refresh": cands}, nil
}
