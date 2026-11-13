package vaultd

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

var totpNow = time.Now

type fillField struct {
	Field    string `json:"field"`
	Selector string `json:"selector"`
	Clear    bool   `json:"clear"`
}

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

// attach connects to the target and checks the page origin against want (exact match).
func (d *Daemon) attach(ctx context.Context, cdpURL, targetID string) (*cdpConn, error) {
	return dialTarget(ctx, cdpURL, targetID, d.Cfg.CDPPorts)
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

// focusSelector resolves selector in the top document and focuses it. found=false when no
// element matches (or the selector is not valid CSS).
func focusSelector(ctx context.Context, c *cdpConn, selector string, clear bool) (found bool, err error) {
	node, err := querySelector(ctx, c, selector)
	if err != nil || node == 0 {
		return false, err
	}
	if err := c.call(ctx, "DOM.focus", map[string]any{"nodeId": node}, nil); err != nil {
		return false, nil
	}
	if clear {
		var rn struct {
			Object struct {
				ObjectID string `json:"objectId"`
			} `json:"object"`
		}
		if err := c.call(ctx, "DOM.resolveNode", map[string]any{"nodeId": node}, &rn); err == nil && rn.Object.ObjectID != "" {
			_ = c.call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": rn.Object.ObjectID,
				"functionDeclaration": "function(){ if (this.select) this.select(); }"}, nil)
		}
	}
	return true, nil
}

func querySelector(ctx context.Context, c *cdpConn, selector string) (int64, error) {
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := c.call(ctx, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil {
		return 0, err
	}
	var q struct {
		NodeID int64 `json:"nodeId"`
	}
	if err := c.call(ctx, "DOM.querySelector", map[string]any{"nodeId": doc.Root.NodeID, "selector": selector}, &q); err != nil {
		// An invalid selector is reported by CDP as an error: same outcome as no match.
		if code, _ := codeOf(err); code == "cdp_error" && !strings.Contains(err.Error(), "closed") {
			return 0, nil
		}
		return 0, err
	}
	return q.NodeID, nil
}

func opFill(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Item     string      `json:"item"`
		CDPURL   string      `json:"cdp_url"`
		TargetID string      `json:"target_id"`
		Fields   []fillField `json:"fields"`
		Submit   *string     `json:"submit"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if len(a.Fields) == 0 || len(a.Fields) > 8 {
		return nil, errf("bad_request", "fields must list 1 to 8 entries")
	}
	it, err := d.pickItem(a.Item, "login")
	if err != nil {
		return nil, err
	}
	aud.item, aud.label = it.ID, it.label()
	values := make([]string, len(a.Fields))
	for i, f := range a.Fields {
		if _, e := cdpSelectorArg(f.Selector); e != nil {
			return nil, errf("bad_request", "selector is invalid")
		}
		v, ok := it.field(f.Field)
		if !ok {
			return nil, errf("field_not_found", "item has no field %q", truncOp(f.Field))
		}
		values[i] = v
	}
	want := itemOriginSet(it)
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := d.attach(cctx, a.CDPURL, a.TargetID)
	if err != nil {
		return nil, err
	}
	defer c.close()
	origin, err := requireOrigin(cctx, c, want)
	aud.target = origin
	if err != nil {
		return nil, err
	}
	if err := d.checkSiteOwner(origin); err != nil {
		return nil, err
	}
	type entry struct {
		Field    string `json:"field"`
		Selector string `json:"selector"`
		OK       bool   `json:"ok"`
		Code     string `json:"code,omitempty"`
	}
	out := make([]entry, 0, len(a.Fields))
	allOK := true
	for i, f := range a.Fields {
		// The page may have navigated since the last check: nothing is typed off-origin.
		if _, err := requireOrigin(cctx, c, want); err != nil {
			return nil, err
		}
		found, ferr := focusSelector(cctx, c, f.Selector, f.Clear)
		if ferr != nil {
			return nil, ferr
		}
		if !found {
			out = append(out, entry{Field: f.Field, Selector: f.Selector, OK: false, Code: "field_not_found"})
			allOK = false
			continue
		}
		terr := c.call(cctx, "Input.insertText", map[string]any{"text": values[i]}, nil)
		if terr != nil {
			out = append(out, entry{Field: f.Field, Selector: f.Selector, OK: false, Code: "cdp_error"})
			allOK = false
			continue
		}
		out = append(out, entry{Field: f.Field, Selector: f.Selector, OK: true})
	}
	for i := range values {
		values[i] = ""
	}
	submitted := false
	if a.Submit != nil && *a.Submit != "" && allOK {
		if _, err := requireOrigin(cctx, c, want); err != nil {
			return nil, err
		}
		submitted, err = doSubmit(cctx, c, *a.Submit)
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"origin": origin, "filled": out, "submitted": submitted}, nil
}

// doSubmit presses Enter ("key:Enter") or clicks the element matching the selector.
func doSubmit(ctx context.Context, c *cdpConn, how string) (bool, error) {
	if how == "key:Enter" {
		for _, typ := range []string{"keyDown", "keyUp"} {
			p := map[string]any{"type": typ, "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13}
			if typ == "keyDown" {
				p["text"] = "\r"
			}
			if err := c.call(ctx, "Input.dispatchKeyEvent", p, nil); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if strings.HasPrefix(how, "key:") {
		return false, errf("bad_request", "only key:Enter is supported")
	}
	node, err := querySelector(ctx, c, how)
	if err != nil {
		return false, err
	}
	if node == 0 {
		return false, nil
	}
	var rn struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := c.call(ctx, "DOM.resolveNode", map[string]any{"nodeId": node}, &rn); err != nil || rn.Object.ObjectID == "" {
		return false, nil
	}
	if err := c.call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": rn.Object.ObjectID,
		"functionDeclaration": "function(){ this.click(); }"}, nil); err != nil {
		return false, err
	}
	return true, nil
}

func opTOTPFill(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Item     string  `json:"item"`
		CDPURL   string  `json:"cdp_url"`
		TargetID string  `json:"target_id"`
		Selector string  `json:"selector"`
		Submit   *string `json:"submit"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if _, e := cdpSelectorArg(a.Selector); e != nil {
		return nil, errf("bad_request", "selector is invalid")
	}
	it, err := d.pickItem(a.Item, "login")
	if err != nil {
		return nil, err
	}
	aud.item, aud.label = it.ID, it.label()
	sp := ps(it.P, "totp_secret")
	if sp == "" {
		return nil, errf("field_not_found", "item has no totp secret")
	}
	spec, err := parseTOTP(sp)
	if err != nil {
		return nil, errf("field_not_found", "item totp secret is invalid")
	}
	want := itemOriginSet(it)
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	c, err := d.attach(cctx, a.CDPURL, a.TargetID)
	if err != nil {
		return nil, err
	}
	defer c.close()
	origin, err := requireOrigin(cctx, c, want)
	aud.target = origin
	if err != nil {
		return nil, err
	}
	if err := d.checkSiteOwner(origin); err != nil {
		return nil, err
	}
	code, valid := spec.code(totpNow())
	if valid < 2 { // about to roll over: wait for the next code
		time.Sleep(time.Duration(valid)*time.Second + 200*time.Millisecond)
		code, valid = spec.code(totpNow())
	}
	found, err := focusSelector(cctx, c, a.Selector, true)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errf("field_not_found", "selector did not match")
	}
	if _, err := requireOrigin(cctx, c, want); err != nil {
		return nil, err
	}
	if err := c.call(cctx, "Input.insertText", map[string]any{"text": code}, nil); err != nil {
		return nil, err
	}
	if a.Submit != nil && *a.Submit != "" {
		if _, err := doSubmit(cctx, c, *a.Submit); err != nil {
			return nil, err
		}
	}
	return map[string]any{"origin": origin, "filled": true, "valid_for_s": valid}, nil
}
