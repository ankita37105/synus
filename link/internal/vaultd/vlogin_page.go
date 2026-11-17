package vaultd

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Page automation inside the vault's own browser. Every secret is typed only after the strict checks below:
//   - the matched node is an <input> of an allowed type, in the TOP document (not an iframe, not shadow DOM),
//   - document.activeElement is that node right after focusing it,
//   - the browser's own security origin of the top frame (Page.getFrameTree) and location.origin both equal an
//     origin the item allows.
//
// Nothing here is returned to the agent.

const vlHelpers = `var vl={
vis:function(e){try{var r=e.getBoundingClientRect(),s=getComputedStyle(e);return r.width>0&&r.height>0&&s.visibility!=='hidden'&&s.display!=='none'&&!e.disabled&&!e.readOnly&&e.type!=='hidden'}catch(x){return false}},
all:function(){return Array.prototype.slice.call(document.querySelectorAll('input')).filter(vl.vis)},
isOtp:function(e){var t=[e.autocomplete,e.name,e.id,e.getAttribute('aria-label'),e.placeholder].join(' ');
 return ['text','tel','number',''].indexOf(e.type)>=0&&(/one-time-code/i.test(e.autocomplete||'')||/(^|[^a-z])(otp|totp|2fa|mfa|tfa)([^a-z]|$)|verification|security.?code|one.?time|authenticator|auth.?code/i.test(t))},
pw:function(){return vl.all().filter(function(e){return e.type==='password'})},
otp:function(){return vl.all().filter(function(e){return vl.isOtp(e)})},
usr:function(){return vl.all().filter(function(e){return (e.type==='text'||e.type==='email'||e.type==='')&&!vl.isOtp(e)})},
pickUsr:function(){var u=vl.usr(),p=vl.pw()[0];if(!p)return u[0]||null;var best=null;u.forEach(function(e){if(e.compareDocumentPosition(p)&4)best=e});return best||u[0]||null}
};`

const jsInspect = `/*vl:inspect*/(function(){` + vlHelpers + `return JSON.stringify({origin:location.origin,top:window.top===window,ready:document.readyState,href:location.href,pw:vl.pw().length,usr:vl.usr().length,otp:vl.otp().length})})()`

const jsActive = `/*vl:active*/(function(){var a=document.activeElement;var ok=!!a&&a.tagName==='INPUT'&&['password','text','email','tel','number',''].indexOf(a.type)>=0&&window.top===window;return JSON.stringify({ok:ok,origin:location.origin})})()`

var jsFind = map[string]string{
	"pw":  `/*vl:find:pw*/(function(){` + vlHelpers + `return vl.pw()[0]||null})()`,
	"usr": `/*vl:find:usr*/(function(){` + vlHelpers + `return vl.pickUsr()})()`,
	"otp": `/*vl:find:otp*/(function(){` + vlHelpers + `return vl.otp()[0]||null})()`,
}

var jsAllowedTypes = map[string]string{"pw": `['password']`, "usr": `['text','email','']`, "otp": `['text','tel','number','']`}

func jsFocusCheck(kind string) string {
	return `/*vl:focus:` + kind + `*/function(){try{var okT=this.tagName==='INPUT'&&` + jsAllowedTypes[kind] + `.indexOf(this.type)>=0;` +
		`var inTop=(window.top===window)&&this.ownerDocument===document&&this.isConnected;` +
		`if(okT&&inTop){this.focus();if(this.select)this.select()}` +
		`var act=document.activeElement===this;` +
		`return JSON.stringify({ok:!!(okT&&inTop&&act),type:okT,top:inTop,active:act,origin:location.origin})}catch(e){return JSON.stringify({ok:false})}}`
}

type vlState struct {
	Origin string `json:"origin"`
	Top    bool   `json:"top"`
	Ready  string `json:"ready"`
	Href   string `json:"href"`
	PW     int    `json:"pw"`
	Usr    int    `json:"usr"`
	OTP    int    `json:"otp"`
}

func vlInspect(ctx context.Context, s cdpCaller) (vlState, error) {
	var st vlState
	raw, err := evalStringOn(ctx, s, jsInspect)
	if err != nil {
		return st, err
	}
	if json.Unmarshal([]byte(raw), &st) != nil {
		return st, errf("cdp_error", "unexpected page state")
	}
	return st, nil
}

// vlOrigin is the browser's own security origin of the top frame ("" for about:blank and opaque origins).
func vlOrigin(ctx context.Context, s cdpCaller) (string, error) {
	var ft struct {
		FrameTree struct {
			Frame struct {
				SecurityOrigin string `json:"securityOrigin"`
				URL            string `json:"url"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := s.call(ctx, "Page.getFrameTree", map[string]any{}, &ft); err != nil {
		return "", err
	}
	o := ft.FrameTree.Frame.SecurityOrigin
	if o == "" || o == "null" || o == "://" {
		return "", nil
	}
	n, err := NormOrigin(o)
	if err != nil {
		return "", nil
	}
	return n, nil
}

func vlAllowedNow(ctx context.Context, s cdpCaller, allowed map[string]bool) error {
	o, err := vlOrigin(ctx, s)
	if err != nil {
		return err
	}
	if o == "" || !allowed[o] {
		return errf("origin_mismatch", "the page left the origins saved for this item; nothing was typed")
	}
	return nil
}

func sameOriginString(raw string, allowed map[string]bool) bool {
	n, err := NormOrigin(raw)
	return err == nil && allowed[n]
}

// vlType focuses the field of the given kind, runs the strict checks and types text into it.
func vlType(ctx context.Context, s cdpCaller, kind, text string, allowed map[string]bool) error {
	if err := vlAllowedNow(ctx, s, allowed); err != nil {
		return err
	}
	var ev struct {
		Result struct {
			ObjectID string `json:"objectId"`
			Subtype  string `json:"subtype"`
		} `json:"result"`
	}
	if err := s.call(ctx, "Runtime.evaluate", map[string]any{"expression": jsFind[kind], "returnByValue": false}, &ev); err != nil {
		return err
	}
	if ev.Result.ObjectID == "" || ev.Result.Subtype == "null" {
		return errf("field_not_found", "the page has no %s field to fill", kind)
	}
	var fn struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := s.call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": ev.Result.ObjectID,
		"functionDeclaration": jsFocusCheck(kind), "returnByValue": true}, &fn); err != nil {
		return err
	}
	var raw string
	var chk struct {
		OK     bool   `json:"ok"`
		Origin string `json:"origin"`
	}
	if len(fn.ExceptionDetails) > 0 || json.Unmarshal(fn.Result.Value, &raw) != nil || json.Unmarshal([]byte(raw), &chk) != nil || !chk.OK {
		return errf("unsafe_field", "the login field failed the safety checks (focus, frame or type); nothing was typed")
	}
	if !sameOriginString(chk.Origin, allowed) {
		return errf("origin_mismatch", "the page is not on an origin saved for this item; nothing was typed")
	}
	return s.call(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

// vlSubmit presses Enter in the field that is still the focused input of an allowed origin.
func vlSubmit(ctx context.Context, s cdpCaller, allowed map[string]bool) error {
	raw, err := evalStringOn(ctx, s, jsActive)
	if err != nil {
		return err
	}
	var chk struct {
		OK     bool   `json:"ok"`
		Origin string `json:"origin"`
	}
	if json.Unmarshal([]byte(raw), &chk) != nil || !chk.OK {
		return errf("unsafe_field", "the focused element is not a login field; nothing was submitted")
	}
	if !sameOriginString(chk.Origin, allowed) {
		return errf("origin_mismatch", "the page left the origins saved for this item")
	}
	if err := vlAllowedNow(ctx, s, allowed); err != nil {
		return err
	}
	for _, typ := range []string{"keyDown", "keyUp"} {
		p := map[string]any{"type": typ, "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13}
		if typ == "keyDown" {
			p["text"] = "\r"
		}
		if err := s.call(ctx, "Input.dispatchKeyEvent", p, nil); err != nil {
			return err
		}
	}
	return nil
}

func vlSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return errf("timeout", "the login took too long")
	case <-t.C:
		return nil
	}
}

// vlSettle waits until the page differs from before (navigated, or the form changed) and has finished loading.
func vlSettle(ctx context.Context, s cdpCaller, before vlState) error {
	deadline := time.Now().Add(vbSettleLimit)
	for time.Now().Before(deadline) {
		if err := vlSleep(ctx, vbPoll); err != nil {
			return err
		}
		st, err := vlInspect(ctx, s)
		if err != nil {
			continue // mid-navigation: the old context is gone
		}
		if st.Ready == "complete" && (st.Href != before.Href || st.PW != before.PW || st.OTP != before.OTP || st.Usr != before.Usr || st.Origin != before.Origin) {
			return vlSleep(ctx, vbPoll)
		}
	}
	return nil
}

func vlWaitLoaded(ctx context.Context, s cdpCaller) (vlState, error) {
	deadline := time.Now().Add(vbLoadLimit)
	var st vlState
	for time.Now().Before(deadline) {
		if err := vlSleep(ctx, vbPoll); err != nil {
			return st, err
		}
		var err error
		if st, err = vlInspect(ctx, s); err == nil && st.Ready == "complete" {
			return st, nil
		}
	}
	return st, errf("timeout", "the login page did not finish loading")
}

// runLoginFlow drives the form in the vault's browser and returns the session cookies for the allowed origins only.
func runLoginFlow(ctx context.Context, s cdpCaller, startURL string, allowed map[string]bool, user, pw string, totp *totpSpec) ([]pwCookie, bool, error) {
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := s.call(ctx, "Page.navigate", map[string]any{"url": startURL}, &nav); err != nil || nav.ErrorText != "" {
		return nil, false, errf("navigation_failed", "the vault's browser could not open the login page")
	}
	st, err := vlWaitLoaded(ctx, s)
	if err != nil {
		return nil, false, err
	}
	// The start URL was validated, but redirects can leave the allowed origins: check where the browser really is.
	if err := vlAllowedNow(ctx, s, allowed); err != nil {
		return nil, false, err
	}
	var userTyped, pwTyped, usedTOTP bool
	otpTyped := 0
loop:
	for step := 0; step < 6; step++ {
		if step > 0 {
			if st, err = vlInspect(ctx, s); err != nil {
				return nil, false, err
			}
		}
		if o, err := vlOrigin(ctx, s); err != nil {
			return nil, false, err
		} else if o == "" || !allowed[o] {
			if pwTyped {
				break loop // the site sent us elsewhere after the password; nothing more is typed
			}
			return nil, false, errf("origin_mismatch", "the page left the origins saved for this item; nothing was typed")
		}
		switch {
		case st.PW > 0 && !pwTyped:
			if st.Usr > 0 && user != "" && !userTyped {
				if err := vlType(ctx, s, "usr", user, allowed); err != nil {
					return nil, false, err
				}
				userTyped = true
			}
			if err := vlType(ctx, s, "pw", pw, allowed); err != nil {
				return nil, false, err
			}
			pwTyped = true
			if err := vlSubmit(ctx, s, allowed); err != nil {
				return nil, false, err
			}
			if err := vlSettle(ctx, s, st); err != nil {
				return nil, false, err
			}
		case st.PW == 0 && st.Usr > 0 && !userTyped && !pwTyped && user != "":
			if err := vlType(ctx, s, "usr", user, allowed); err != nil {
				return nil, false, err
			}
			userTyped = true
			if err := vlSubmit(ctx, s, allowed); err != nil {
				return nil, false, err
			}
			if err := vlSettle(ctx, s, st); err != nil {
				return nil, false, err
			}
		case st.OTP > 0 && totp != nil && otpTyped < 2 && pwTyped:
			code, valid := totp.code(totpNow())
			if valid < 2 { // about to roll over: wait for the next code
				if err := vlSleep(ctx, time.Duration(valid)*time.Second+200*time.Millisecond); err != nil {
					return nil, false, err
				}
				code, _ = totp.code(totpNow())
			}
			if err := vlType(ctx, s, "otp", code, allowed); err != nil {
				return nil, false, err
			}
			otpTyped++
			usedTOTP = true
			if err := vlSubmit(ctx, s, allowed); err != nil {
				return nil, false, err
			}
			if err := vlSettle(ctx, s, st); err != nil {
				return nil, false, err
			}
		case st.OTP > 0 && totp == nil && pwTyped:
			return nil, false, errf("second_factor_required", "the site asks for a verification code this login does not have; finish it by hand")
		default:
			break loop
		}
	}
	if st, err = vlInspect(ctx, s); err != nil {
		return nil, false, err
	}
	if !pwTyped || st.PW > 0 || st.OTP > 0 {
		return nil, false, errf("login_failed", "the site did not accept the login (wrong password, captcha or an approval the vault cannot give)")
	}
	cookies, err := readAllowedCookies(ctx, s, allowed)
	if err != nil {
		return nil, false, err
	}
	if len(cookies) == 0 {
		return nil, false, errf("login_failed", "the site did not set a session for the saved origins")
	}
	return cookies, usedTOTP, nil
}

// readAllowedCookies reads the cookies the browser would send to the allowed origins (Network.getCookies with urls
// limited to them) and drops any that do not apply to one of those hosts.
func readAllowedCookies(ctx context.Context, s cdpCaller, allowed map[string]bool) ([]pwCookie, error) {
	var urls []string
	for o := range allowed {
		urls = append(urls, o+"/")
	}
	sort.Strings(urls)
	var res struct {
		Cookies []cdpCookie `json:"cookies"`
	}
	if err := s.call(ctx, "Network.getCookies", map[string]any{"urls": urls}, &res); err != nil {
		return nil, err
	}
	hosts := hostsOf(allowed)
	var out []pwCookie
	for _, k := range res.Cookies {
		if !cookieAppliesToAny(k.Domain, hosts) || strings.TrimSpace(k.Name) == "" {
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
		out = append(out, pwCookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path,
			Expires: exp, HTTPOnly: k.HTTPOnly, Secure: k.Secure, SameSite: ss})
	}
	return out, nil
}
