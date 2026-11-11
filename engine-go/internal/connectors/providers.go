package connectors

import (
	"sort"
	"strings"
)

// Endpoints are a provider's OAuth URLs (overridable for tests).
type Endpoints struct {
	Auth, Token, Revoke, UserInfo string
}

type provider struct {
	typ      string
	id, sec  string
	ep       Endpoints
	scopes   map[string]string // user-facing name -> OAuth scope string
	identity []string          // identity-only scopes always requested
	defaults []string
}

func (p *provider) enabled() bool { return p.id != "" && p.sec != "" }

func (p *provider) scopeNames() []string {
	out := make([]string, 0, len(p.scopes))
	for k := range p.scopes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

const gapi = "https://www.googleapis.com/auth/"

func googleProvider(id, sec string, ep *Endpoints) *provider {
	p := &provider{
		typ: TypeGoogle, id: id, sec: sec,
		ep: Endpoints{
			Auth:     "https://accounts.google.com/o/oauth2/v2/auth",
			Token:    "https://oauth2.googleapis.com/token",
			Revoke:   "https://oauth2.googleapis.com/revoke",
			UserInfo: "https://openidconnect.googleapis.com/v1/userinfo",
		},
		scopes: map[string]string{
			"gmail.readonly":    gapi + "gmail.readonly",
			"gmail.compose":     gapi + "gmail.compose",
			"gmail.send":        gapi + "gmail.send",
			"calendar.events":   gapi + "calendar.events",
			"calendar.readonly": gapi + "calendar.readonly",
			"drive.readonly":    gapi + "drive.readonly",
			"drive.file":        gapi + "drive.file",
		},
		// Identity only, so the connector can show which account it is.
		identity: []string{"openid", "email"},
	}
	if ep != nil {
		p.ep = *ep
	}
	return p
}

func githubProvider(id, sec string, ep *Endpoints) *provider {
	p := &provider{
		typ: TypeGitHub, id: id, sec: sec,
		ep: Endpoints{
			Auth:     "https://github.com/login/oauth/authorize",
			Token:    "https://github.com/login/oauth/access_token",
			Revoke:   "https://api.github.com/applications/{client_id}/grant",
			UserInfo: "https://api.github.com/user",
		},
		scopes:   map[string]string{"repo": "repo", "public_repo": "public_repo", "read:user": "read:user"},
		defaults: []string{"repo"},
	}
	if ep != nil {
		p.ep = *ep
	}
	return p
}

// normalizeScopes validates picked scope names (accepting full Google URLs)
// and returns de-duplicated user-facing names.
func (p *provider) normalizeScopes(in []string) ([]string, error) {
	if len(in) == 0 {
		in = p.defaults
	}
	if len(in) == 0 {
		return nil, errScopes("pick at least one permission")
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimPrefix(strings.TrimSpace(s), gapi)
		if _, ok := p.scopes[s]; !ok {
			return nil, errScopes("unknown scope " + s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// oauthScopes converts user-facing names to the OAuth scope parameter.
func (p *provider) oauthScopes(names []string) string {
	parts := append([]string(nil), p.identity...)
	for _, n := range names {
		parts = append(parts, p.scopes[n])
	}
	return strings.Join(parts, " ")
}

// grantedNames maps the scope string returned by the provider back to the
// user-facing names (Google may grant fewer scopes than requested).
func (p *provider) grantedNames(granted string, requested []string) []string {
	granted = strings.TrimSpace(granted)
	if granted == "" {
		return requested
	}
	have := map[string]bool{}
	for _, t := range strings.FieldsFunc(granted, func(r rune) bool { return r == ' ' || r == ',' }) {
		have[t] = true
	}
	var out []string
	for _, n := range requested {
		if have[p.scopes[n]] {
			out = append(out, n)
		}
	}
	return out
}

// ToolsForScopes lists the stable tool names a set of user-facing scopes enables.
func ToolsForScopes(typ string, scopes []string) []string {
	has := map[string]bool{}
	for _, s := range scopes {
		has[s] = true
	}
	var out []string
	add := func(cond bool, names ...string) {
		if cond {
			out = append(out, names...)
		}
	}
	switch typ {
	case TypeGoogle:
		add(has["gmail.readonly"], "gmail_search", "gmail_read")
		add(has["gmail.compose"], "gmail_draft")
		add(has["gmail.send"], "gmail_send")
		add(has["calendar.readonly"] || has["calendar.events"], "calendar_list")
		add(has["calendar.events"], "calendar_create_event", "calendar_update_event")
		add(has["drive.readonly"], "drive_search", "drive_read")
		add(has["drive.file"], "drive_upload")
	case TypeGitHub:
		add(has["repo"] || has["public_repo"] || has["read:user"], "github_search", "github_read")
		add(has["repo"] || has["public_repo"], "github_create_issue", "github_comment")
	}
	return out
}

type scopeErr string

func errScopes(m string) error     { return scopeErr(m) }
func (e scopeErr) Error() string   { return "connectors: invalid scopes: " + string(e) }
func (e scopeErr) Is(t error) bool { return t == ErrInvalidArgs }
