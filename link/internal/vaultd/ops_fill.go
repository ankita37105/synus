package vaultd

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"time"
)

// The old fill / totp_fill typed secrets into the AGENT's Chrome over CDP, where the agent (which controls that
// browser) could read them back. That code path is gone: both op names now run `login` in the vault's own
// browser (ops_vlogin.go) so older agents keep working without a secret ever reaching the agent's browser.

var totpNow = time.Now

// itemOriginSet returns the normalised origins of an item.
func itemOriginSet(it *openItem) map[string]bool {
	m := map[string]bool{}
	for _, o := range it.origins() {
		if n, err := NormOrigin(o); err == nil {
			m[n] = true
		}
	}
	return m
}

// pickItem resolves an item under the store lock.
func (d *Daemon) pickItem(sel string, types ...string) (*openItem, error) {
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	return d.resolve(sel, types...)
}

// cdpOwner checks who listens on the agent's debugging port (see cdpowner.go).
func (d *Daemon) cdpOwner(host string, port int) (string, error) {
	if d.CDPOwnerCheck != nil {
		return d.CDPOwnerCheck(host, port)
	}
	return realCDPOwnerCheck(host, port, d.Cfg.AgentUID, d.Cfg.CDPOwnerStrict)
}

// attach connects to a page of the AGENT's browser. It refuses unless the debugging port is owned by the agent's
// own Chrome: another listener (or a fake CDP server the agent bound after killing Chrome) gets nothing.
func (d *Daemon) attach(ctx context.Context, cdpURL, targetID string) (*cdpConn, error) {
	if err := d.verifyAgentCDP(cdpURL); err != nil {
		return nil, err
	}
	return dialTarget(ctx, cdpURL, targetID, d.Cfg.CDPPorts)
}

func (d *Daemon) verifyAgentCDP(cdpURL string) error {
	hostport, err := parseCDPURL(cdpURL, d.Cfg.CDPPorts)
	if err != nil {
		return err
	}
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return errf("no_target", "cdp_url is invalid")
	}
	port, perr := strconv.Atoi(portStr)
	if perr != nil {
		return errf("no_target", "cdp_url is invalid")
	}
	_, err = d.cdpOwner(host, port)
	return err
}

// requireOrigin reads the live origin and refuses unless it equals one of want.
func requireOrigin(ctx context.Context, c *cdpConn, want map[string]bool) (string, error) {
	cur, err := c.topOrigin(ctx)
	if err != nil {
		return "", err
	}
	if cur == "" || !want[cur] {
		return cur, errf("origin_mismatch", "the page is not on an origin saved for this item")
	}
	return cur, nil
}

// opFillAlias serves old agents' `fill`: the field list and selectors are ignored, the vault logs in itself.
func opFillAlias(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Item     string `json:"item"`
		CDPURL   string `json:"cdp_url"`
		TargetID string `json:"target_id"`
		Fields   []struct {
			Field string `json:"field"`
		} `json:"fields"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	res, err := d.loginCore(ctx, a.Item, "", a.CDPURL, a.TargetID, aud)
	if err != nil {
		return nil, err
	}
	type entry struct {
		Field string `json:"field"`
		OK    bool   `json:"ok"`
	}
	filled := []entry{}
	for _, f := range a.Fields {
		filled = append(filled, entry{Field: f.Field, OK: true})
	}
	if len(filled) == 0 {
		filled = []entry{{"username", true}, {"password", true}}
	}
	return map[string]any{"origin": res.Origin, "filled": filled, "submitted": true, "logged_in": true,
		"cookies_applied": res.Cookies, "note": "logged in by the vault's own browser; reload the page"}, nil
}

// opTOTPFillAlias serves old agents' `totp_fill`. The login op already enters the code when the site asks for it, so
// this only acknowledges a recent login of the same item and never types anything.
func opTOTPFillAlias(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Item string `json:"item"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	it, err := d.pickItem(a.Item, "login")
	if err != nil {
		return nil, err
	}
	aud.item, aud.label = it.ID, it.label()
	d.mu.Lock()
	at, ok := d.recentLog[it.ID]
	d.mu.Unlock()
	if !ok || d.now().Sub(at) > 2*time.Minute {
		return nil, errf("bad_request", "call login: the vault enters the one-time code itself")
	}
	origin := ""
	if os := it.origins(); len(os) > 0 {
		origin, _ = NormOrigin(os[0])
	}
	return map[string]any{"origin": origin, "filled": true, "valid_for_s": 0, "handled_by": "login"}, nil
}
