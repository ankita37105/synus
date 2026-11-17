package vaultd

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSite is a scripted vault browser behind a NUL-framed pipe: the same wire a real Chromium speaks with
// --remote-debugging-pipe. It models one login form (single page or two steps, optional TOTP page) and records what
// was typed, so tests can assert exactly where each secret went.

type siteTyped struct{ kind, text string }

type fakeSite struct {
	t *testing.T

	mu       sync.Mutex
	origin   string // the top frame's security origin (what Page.getFrameTree reports)
	path     string
	stage    string // login | user | pass | otp | in
	twoStep  bool
	needOTP  bool
	user     string
	pw       string
	otpCode  string
	redirect string // Page.navigate lands on this origin instead

	// Safety-check knobs: what the page's focus check reports.
	inactive bool // document.activeElement !== the node
	inIframe bool // the node is not in the top document

	focused string
	curUser string
	curPW   string
	curOTP  string
	typed   []siteTyped
	keys    int
	cookies []map[string]any
	urls    []string // Network.getCookies urls
	dials   int
	navURL  string
	closed  bool
}

func newFakeSite(t *testing.T, user, pw string) *fakeSite {
	return &fakeSite{t: t, stage: "login", user: user, pw: pw,
		cookies: []map[string]any{
			{"name": "sid", "value": "SESSION-SENTINEL", "domain": "shop.example", "path": "/", "expires": -1, "httpOnly": true, "secure": true, "sameSite": "Lax", "session": true},
			{"name": "wide", "value": "WIDE-SENTINEL", "domain": ".shop.example", "path": "/", "expires": 1900000000, "httpOnly": false, "secure": true, "sameSite": "None"},
			{"name": "nsid", "value": "NEWS-SENTINEL", "domain": "news.example", "path": "/", "expires": -1, "httpOnly": true, "secure": true, "sameSite": "Lax", "session": true},
			{"name": "other", "value": "OTHER-SENTINEL", "domain": "tracker.example", "path": "/", "expires": -1, "session": true},
			{"name": "sibling", "value": "SIBLING-SENTINEL", "domain": "evil.shop.example.net", "path": "/", "expires": -1, "session": true},
		}}
}

func (f *fakeSite) dial(ctx context.Context) (net.Conn, error) {
	f.mu.Lock()
	f.dials++
	f.mu.Unlock()
	c1, c2 := net.Pipe()
	go f.serve(c2)
	return c1, nil
}

func (f *fakeSite) typedAll() []siteTyped {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]siteTyped(nil), f.typed...)
}

func (f *fakeSite) wasClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *fakeSite) serve(c net.Conn) {
	tr := newPipeTransport(c)
	defer func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		_ = c.Close()
	}()
	for {
		data, err := tr.recv()
		if err != nil {
			return
		}
		var req struct {
			ID        int64           `json:"id"`
			Method    string          `json:"method"`
			SessionID string          `json:"sessionId"`
			Params    json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(data, &req)
		res := f.handle(req.Method, req.Params)
		out := map[string]any{"id": req.ID, "result": res}
		if req.SessionID != "" {
			out["sessionId"] = req.SessionID
		}
		b, _ := json.Marshal(out)
		if err := tr.send(context.Background(), b); err != nil {
			return
		}
	}
}

func (f *fakeSite) counts() (pw, usr, otp int) {
	switch f.stage {
	case "login":
		return 1, 1, 0
	case "user":
		return 0, 1, 0
	case "pass":
		return 1, 0, 0
	case "otp":
		return 0, 0, 1
	}
	return 0, 0, 0
}

func (f *fakeSite) href() string { return f.origin + "/" + f.path + "/" + f.stage }

func (f *fakeSite) handle(method string, params json.RawMessage) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p map[string]any
	_ = json.Unmarshal(params, &p)
	switch method {
	case "Target.createTarget":
		return map[string]any{"targetId": "VT1"}
	case "Target.attachToTarget":
		return map[string]any{"sessionId": "S1"}
	case "Page.navigate":
		u, _ := p["url"].(string)
		f.navURL = u
		pu, _ := url.Parse(u)
		o := pu.Scheme + "://" + pu.Host
		if f.redirect != "" {
			o = f.redirect
		}
		f.origin, f.path = o, "p"
		f.stage = "login"
		f.curUser, f.curPW, f.curOTP, f.focused = "", "", "", ""
		if f.twoStep {
			f.stage = "user"
		}
		return map[string]any{"frameId": "F1"}
	case "Page.getFrameTree":
		return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"securityOrigin": f.origin, "url": f.href()}}}
	case "Runtime.evaluate":
		expr, _ := p["expression"].(string)
		switch {
		case strings.Contains(expr, "/*vl:inspect*/"):
			pw, usr, otp := f.counts()
			b, _ := json.Marshal(map[string]any{"origin": f.origin, "top": true, "ready": "complete", "href": f.href(), "pw": pw, "usr": usr, "otp": otp})
			return map[string]any{"result": map[string]any{"type": "string", "value": string(b)}}
		case strings.Contains(expr, "/*vl:active*/"):
			b, _ := json.Marshal(map[string]any{"ok": f.focused != "" && !f.inactive, "origin": f.origin})
			return map[string]any{"result": map[string]any{"type": "string", "value": string(b)}}
		case strings.Contains(expr, "/*vl:find:"):
			kind := strings.TrimSuffix(strings.SplitN(expr, "/*vl:find:", 2)[1][:3], "*")
			kind = strings.TrimSuffix(kind, "/")
			pw, usr, otp := f.counts()
			has := map[string]bool{"pw": pw > 0, "usr": usr > 0, "otp": otp > 0}[kind]
			if !has {
				return map[string]any{"result": map[string]any{"type": "object", "subtype": "null"}}
			}
			return map[string]any{"result": map[string]any{"type": "object", "objectId": "obj-" + kind}}
		}
		return map[string]any{"result": map[string]any{"type": "undefined"}}
	case "Runtime.callFunctionOn":
		decl, _ := p["functionDeclaration"].(string)
		oid, _ := p["objectId"].(string)
		kind := strings.TrimPrefix(oid, "obj-")
		if strings.Contains(decl, "/*vl:focus:") {
			ok := !f.inactive && !f.inIframe
			if ok {
				f.focused = kind
			} else {
				f.focused = ""
			}
			b, _ := json.Marshal(map[string]any{"ok": ok, "type": true, "top": !f.inIframe, "active": !f.inactive, "origin": f.origin})
			return map[string]any{"result": map[string]any{"type": "string", "value": string(b)}}
		}
		return map[string]any{}
	case "Input.insertText":
		txt, _ := p["text"].(string)
		f.typed = append(f.typed, siteTyped{f.focused, txt})
		switch f.focused {
		case "usr":
			f.curUser = txt
		case "pw":
			f.curPW = txt
		case "otp":
			f.curOTP = txt
		}
		return map[string]any{}
	case "Input.dispatchKeyEvent":
		if ty, _ := p["type"].(string); ty == "keyDown" {
			f.keys++
			f.submit()
		}
		return map[string]any{}
	case "Network.getCookies":
		us, _ := p["urls"].([]any)
		for _, u := range us {
			f.urls = append(f.urls, u.(string))
		}
		return map[string]any{"cookies": f.cookies}
	}
	return map[string]any{}
}

func (f *fakeSite) submit() {
	switch f.stage {
	case "login":
		if f.curUser == f.user && f.curPW == f.pw {
			f.stage = "in"
			if f.needOTP {
				f.stage = "otp"
			}
		}
	case "user":
		if f.curUser == f.user {
			f.stage = "pass"
		}
	case "pass":
		if f.curPW == f.pw {
			f.stage = "in"
			if f.needOTP {
				f.stage = "otp"
			}
		}
	case "otp":
		if f.curOTP == f.otpCode {
			f.stage = "in"
		}
	}
}

func shortVB(t *testing.T) {
	t.Helper()
	oldP, oldS, oldL, oldR := vbPoll, vbSettleLimit, vbLoadLimit, loginRatePerMin
	loginRatePerMin = 1000
	vbPoll, vbSettleLimit, vbLoadLimit = 2*time.Millisecond, 200*time.Millisecond, 2*time.Second
	t.Cleanup(func() { vbPoll, vbSettleLimit, vbLoadLimit, loginRatePerMin = oldP, oldS, oldL, oldR })
}
