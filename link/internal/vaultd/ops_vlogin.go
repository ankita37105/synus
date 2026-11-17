package vaultd

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

// login (PVAULT-NODE 3.8): the vault logs in to a site in ITS OWN headless browser, then hands the resulting session
// cookies (for the item's allowed origins only) to the agent's browser. The password and the TOTP seed are typed
// into the vault's browser only; the agent gets no secret from this op and its own browser never sees them.
//
// Residual risk (accepted): the session cookies end up in the agent's browser, because the agent needs to act
// logged in. Passwords and TOTP seeds never leave the vault browser.

// Two vault browsers at most at a time (the socket unit allows the same).
var loginSlots = make(chan struct{}, 2)

const loginTimeout = 90 * time.Second

// loginRatePerMin caps login (and its old names fill / totp_fill) per agent account.
var loginRatePerMin = 10

// loginResult is what loginCore reports; it holds no secret.
type loginResult struct {
	Origin       string
	Cookies      int
	SecondFactor bool
}

// loginAllowedOrigins is the item's origins plus https://<allowed_host> for each allowed host.
func loginAllowedOrigins(it *openItem) map[string]bool {
	m := itemOriginSet(it)
	for _, h := range it.allowedHosts() {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" || strings.ContainsAny(h, "/:@ *") {
			continue
		}
		if n, err := NormOrigin("https://" + h); err == nil {
			m[n] = true
		}
	}
	return m
}

// resolveStartURL returns the URL to open and its origin. The origin must be one the item allows.
func resolveStartURL(it *openItem, raw string, allowed map[string]bool) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = ps(it.P, "url")
		if raw != "" {
			if u, err := url.Parse(raw); err != nil || u.Host == "" || !allowed[originOfURL(u)] {
				raw = ""
			}
		}
	}
	if raw == "" {
		os := it.origins()
		if len(os) == 0 {
			return "", "", errf("origin_mismatch", "this item has no saved origin to log in to")
		}
		raw = os[0]
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "\x00\r\n\t") {
		return "", "", errf("bad_request", "start_url is invalid")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", errf("bad_request", "start_url is invalid")
	}
	o := originOfURL(u)
	if o == "" || !allowed[o] {
		return "", "", errf("origin_mismatch", "start_url is not on an origin saved for this item")
	}
	u.Fragment = ""
	return u.String(), o, nil
}

func originOfURL(u *url.URL) string {
	n, err := NormOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return ""
	}
	return n
}

func opLogin(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Item     string `json:"item"`
		Label    string `json:"label"`
		StartURL string `json:"start_url"`
		CDPURL   string `json:"cdp_url"`
		TargetID string `json:"target_id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	sel := a.Item
	if sel == "" {
		sel = a.Label
	}
	res, err := d.loginCore(ctx, sel, a.StartURL, a.CDPURL, a.TargetID, aud)
	if err != nil {
		return nil, err
	}
	return map[string]any{"origin": res.Origin, "logged_in": true, "cookies_applied": res.Cookies,
		"second_factor": res.SecondFactor, "next": "reload or navigate the page: it is logged in"}, nil
}

func (d *Daemon) loginCore(ctx context.Context, sel, startURL, cdpURL, targetID string, aud *auditInfo) (*loginResult, error) {
	it, err := d.pickItem(sel, "login")
	if err != nil {
		return nil, err
	}
	aud.item, aud.label = it.ID, it.label()
	allowed := loginAllowedOrigins(it)
	full, origin, err := resolveStartURL(it, startURL, allowed)
	aud.target = origin
	if err != nil {
		return nil, err
	}
	if err := d.checkSiteOwner(origin); err != nil {
		return nil, err
	}
	user, pw := ps(it.P, "username"), ps(it.P, "password")
	if pw == "" {
		return nil, errf("field_not_found", "item has no password")
	}
	var totp *totpSpec
	if sp := ps(it.P, "totp_secret"); sp != "" {
		if t, err := parseTOTP(sp); err == nil {
			totp = t
		}
	}
	// Refuse before a browser is started when the session could not be handed over anyway.
	if cdpURL == "" || !validTargetID(targetID) {
		return nil, errf("no_target", "cdp_url and target_id of the agent's page are required")
	}
	if err := d.verifyAgentCDP(cdpURL); err != nil {
		return nil, err
	}
	select {
	case loginSlots <- struct{}{}:
		defer func() { <-loginSlots }()
	default:
		return nil, errf("rate_limited", "another login is in progress")
	}
	cctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	page, err := d.openVaultBrowser(cctx)
	if err != nil {
		return nil, err
	}
	defer page.close()

	cookies, usedTOTP, err := runLoginFlow(cctx, page.s, full, allowed, user, pw, totp)
	if err != nil {
		return nil, err
	}
	// Hand the session to the agent's browser (owner of the debugging port re-verified by attach).
	n, err := d.applyCookiesToAgent(cctx, cdpURL, targetID, allowed, cookies)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.recentLog == nil {
		d.recentLog = map[string]time.Time{}
	}
	d.recentLog[it.ID] = d.now()
	d.mu.Unlock()
	return &loginResult{Origin: origin, Cookies: n, SecondFactor: usedTOTP}, nil
}

// applyCookiesToAgent injects cookies into the agent's page over its CDP, limited to the allowed origins.
func (d *Daemon) applyCookiesToAgent(ctx context.Context, cdpURL, targetID string, allowed map[string]bool, cookies []pwCookie) (int, error) {
	c, err := d.attach(ctx, cdpURL, targetID)
	if err != nil {
		return 0, err
	}
	defer c.close()
	cur, err := c.topOrigin(ctx)
	if err != nil {
		return 0, err
	}
	if cur != "" && !allowed[cur] { // blank tab, or already on an allowed origin
		return 0, errf("origin_mismatch", "the agent's page is on a different origin")
	}
	out := cookieParams(cookies, hostsOf(allowed))
	if len(out) > 0 {
		if err := c.call(ctx, "Network.setCookies", map[string]any{"cookies": out}, nil); err != nil {
			return 0, err
		}
	}
	return len(out), nil
}

func hostsOf(allowed map[string]bool) []string {
	var hs []string
	for o := range allowed {
		if h := originHost(o); h != "" {
			hs = append(hs, h)
		}
	}
	return hs
}

func cookieAppliesToAny(domain string, hosts []string) bool {
	for _, h := range hosts {
		if cookieAppliesTo(domain, h) {
			return true
		}
	}
	return false
}

// cookieParams converts stored cookies to Network.setCookies parameters, dropping any that would not be sent to one of
// the allowed hosts.
func cookieParams(cookies []pwCookie, hosts []string) []map[string]any {
	var out []map[string]any
	for _, k := range cookies {
		if !cookieAppliesToAny(k.Domain, hosts) {
			continue
		}
		m := map[string]any{"name": k.Name, "value": k.Value, "domain": k.Domain, "path": k.Path,
			"httpOnly": k.HTTPOnly, "secure": k.Secure, "sameSite": k.SameSite}
		if k.Expires > 0 {
			m["expires"] = k.Expires
		}
		out = append(out, m)
	}
	return out
}
