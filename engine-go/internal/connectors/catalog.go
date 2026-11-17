package connectors

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The embedded copy mirrors connectors-catalog/catalog.json at the repo root
// (go:embed cannot reach outside the module). Refresh it with `go generate`;
// TestEmbeddedCatalogInSync fails when the two drift apart.
//
//go:generate cp ../../../connectors-catalog/catalog.json catalog_embedded.json
//go:embed catalog_embedded.json
var embeddedCatalog []byte

// Catalog entry kinds.
const (
	KindRemoteOAuth = "remote_oauth"
	KindRemoteKey   = "remote_key"
	KindNodeLocal   = "node_local"
)

// CatalogEntry is one row of connectors-catalog/catalog.json. Command and Env
// are passed through unchanged (their shape is owned by the catalog).
type CatalogEntry struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	IconURL     string          `json:"icon_url,omitempty"`
	Kind        string          `json:"kind"`
	MCPURL      string          `json:"mcp_url,omitempty"`
	AuthHeader  string          `json:"auth_header,omitempty"`
	KeyLabel    string          `json:"key_label,omitempty"`
	DocsURL     string          `json:"docs_url,omitempty"`
	Package     string          `json:"package,omitempty"`
	Command     json.RawMessage `json:"command,omitempty"`
	Env         json.RawMessage `json:"env,omitempty"`
	URLTemplate bool            `json:"url_template,omitempty"`
	Aliases     []string        `json:"aliases,omitempty"`
	Maintainer  string          `json:"maintainer,omitempty"`
	License     string          `json:"license,omitempty"`
	Notes       string          `json:"notes,omitempty"`
	Verified    bool            `json:"verified,omitempty"`
	// Params lists the placeholders of a templated mcp_url (computed, not in the file).
	Params []string `json:"params,omitempty"`
}

// ErrNoCatalogEntry is returned for an unknown catalog id.
var ErrNoCatalogEntry = errors.New("connectors: no such catalog entry")

type catalogCache struct {
	path string

	mu      sync.Mutex
	entries []CatalogEntry
	version string
	src     string
	mtime   time.Time
	checked time.Time
}

const catalogRecheck = 30 * time.Second

var placeholderRE = regexp.MustCompile(`[<{]([A-Za-z0-9_-]+)[>}]`)

// templateParams lists the placeholder names of a URL template, in order, de-duplicated.
func templateParams(tmpl string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range placeholderRE.FindAllStringSubmatch(tmpl, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// ParseCatalog decodes and validates catalog JSON, either the object form
// {"version":..., "connectors":[...]} or a bare array. Invalid or duplicate
// entries are skipped.
func ParseCatalog(b []byte) ([]CatalogEntry, error) {
	es, _, err := parseCatalog(b)
	return es, err
}

func parseCatalog(b []byte) ([]CatalogEntry, string, error) {
	var in []CatalogEntry
	version := ""
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '{' {
		var obj struct {
			Version    string         `json:"version"`
			Connectors []CatalogEntry `json:"connectors"`
		}
		if err := json.Unmarshal(b, &obj); err != nil {
			return nil, "", err
		}
		in, version = obj.Connectors, obj.Version
	} else if err := json.Unmarshal(b, &in); err != nil {
		return nil, "", err
	}
	out := make([]CatalogEntry, 0, len(in))
	seen := map[string]bool{}
	for _, e := range in {
		e.ID = strings.TrimSpace(e.ID)
		if e.ID == "" || seen[e.ID] || e.Name == "" {
			continue
		}
		switch e.Kind {
		case KindRemoteOAuth, KindRemoteKey:
			e.Params = templateParams(e.MCPURL)
			u, err := url.Parse(placeholderRE.ReplaceAllString(e.MCPURL, "x"))
			if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
				continue
			}
			if len(e.Params) > 0 {
				e.URLTemplate = true
			}
		case KindNodeLocal:
		default:
			continue
		}
		seen[e.ID] = true
		out = append(out, e)
	}
	return out, version, nil
}

var (
	hostParamRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	hostPortRE  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?(?::[0-9]{1,5})?$`)
	pathParamRE = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)
)

// fillTemplate substitutes user-supplied params into a templated mcp_url.
// Placeholders in the host take hostnames, placeholders in the path take
// slugs; anything else (slashes, @, #, ?, spaces, ...) is refused, so a value
// cannot change the URL's structure. The caller still runs the https and SSRF
// checks on the result.
func fillTemplate(tmpl string, params map[string]string) (string, error) {
	names := templateParams(tmpl)
	for k := range params {
		known := false
		for _, n := range names {
			if n == k {
				known = true
			}
		}
		if !known {
			return "", fmt.Errorf("%w: unknown parameter %q", ErrInvalidArgs, k)
		}
	}
	if len(names) == 0 {
		return tmpl, nil
	}
	authStart, authEnd := 0, len(tmpl)
	if i := strings.Index(tmpl, "://"); i >= 0 {
		authStart = i + 3
		if j := strings.Index(tmpl[authStart:], "/"); j >= 0 {
			authEnd = authStart + j
		}
	}
	var sb strings.Builder
	last := 0
	for _, m := range placeholderRE.FindAllStringSubmatchIndex(tmpl, -1) {
		name := tmpl[m[2]:m[3]]
		val := strings.TrimSpace(params[name])
		if val == "" {
			return "", fmt.Errorf("%w: missing parameter %q", ErrInvalidArgs, name)
		}
		inHost := m[0] < authEnd
		var ok bool
		switch {
		case inHost && m[0] == authStart && m[1] == authEnd:
			ok = hostPortRE.MatchString(val)
		case inHost:
			ok = hostParamRE.MatchString(val)
		default:
			ok = pathParamRE.MatchString(val) && val != "." && val != ".."
		}
		if inHost && strings.Contains(val, "..") {
			ok = false
		}
		if !ok {
			return "", fmt.Errorf("%w: invalid value for parameter %q", ErrInvalidArgs, name)
		}
		sb.WriteString(tmpl[last:m[0]])
		sb.WriteString(val)
		last = m[1]
	}
	sb.WriteString(tmpl[last:])
	return sb.String(), nil
}

func (c *catalogCache) candidates() []string {
	if c.path != "" {
		return []string{c.path}
	}
	return []string{"connectors-catalog/catalog.json", "../connectors-catalog/catalog.json", "/app/connectors-catalog/catalog.json"}
}

// Catalog returns the connector catalog, cached and refreshed when the file changes.
func (m *Manager) Catalog() []CatalogEntry {
	c := &m.cat
	c.mu.Lock()
	defer c.mu.Unlock()
	now := m.now()
	if c.entries != nil && now.Sub(c.checked) < catalogRecheck {
		return c.entries
	}
	c.checked = now
	for _, p := range c.candidates() {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if c.entries != nil && c.src == p && st.ModTime().Equal(c.mtime) {
			return c.entries
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if es, ver, err := parseCatalog(b); err == nil {
			c.entries, c.version, c.src, c.mtime = es, ver, p, st.ModTime()
			return c.entries
		}
	}
	if c.entries == nil {
		es, ver, err := parseCatalog(embeddedCatalog)
		if err != nil {
			es = []CatalogEntry{}
		}
		c.entries, c.version, c.src = es, ver, "embedded"
	}
	return c.entries
}

// CatalogVersion is the version string of the loaded catalog file.
func (m *Manager) CatalogVersion() string {
	m.Catalog()
	m.cat.mu.Lock()
	defer m.cat.mu.Unlock()
	return m.cat.version
}

// CatalogEntry looks one entry up.
func (m *Manager) CatalogEntry(id string) (CatalogEntry, error) {
	for _, e := range m.Catalog() {
		if e.ID == id {
			return e, nil
		}
	}
	return CatalogEntry{}, ErrNoCatalogEntry
}

// CatalogConnectInput is the body of POST /api/connectors/catalog/{id}/connect.
type CatalogConnectInput struct {
	Secret string
	Label  string
	Scopes []string
	// Params fill the placeholders of a templated mcp_url (url_template entries).
	Params map[string]string
	// Binding is the browser nonce for OAuth entries (see StartInput.Binding).
	Binding string
}

// CatalogConnectResult is either an auth URL (OAuth) or a created connector.
type CatalogConnectResult struct {
	AuthURL   string
	Connector *Connector
}

// ErrNodeLocal is returned for node_local entries: they are installed by
// pushing config to a user's servers (NodeLocalSpec / SaveNodeLocal).
var ErrNodeLocal = errors.New("connectors: node-local connectors connect through a server")

var authSchemes = []string{"bearer ", "basic ", "apikey ", "token ", "digest "}

func hasAuthScheme(s string) bool {
	l := strings.ToLower(s)
	for _, p := range authSchemes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// catalogAuth turns the key a user pasted into an mcp auth mode, header name
// and the credential to send, following the entry's auth_header and key_label.
// For mode "bearer" value is the bare token; for "header" it is the full header value.
func catalogAuth(e CatalogEntry, secret string) (mode, header, value string) {
	secret = strings.TrimSpace(secret)
	h := strings.TrimSpace(e.AuthHeader)
	if i := strings.Index(h, ":"); i >= 0 {
		h = strings.TrimSpace(h[:i])
	}
	if h != "" && !strings.EqualFold(h, "authorization") {
		return AuthHeader, h, secret
	}
	if hasAuthScheme(secret) { // the user pasted the complete header value
		if len(secret) > 7 && strings.EqualFold(secret[:7], "bearer ") {
			return AuthBearer, "", strings.TrimSpace(secret[7:])
		}
		return AuthHeader, "Authorization", secret
	}
	l := strings.ToLower(e.KeyLabel)
	switch {
	case strings.Contains(l, "raw value"):
		return AuthHeader, "Authorization", secret
	case strings.Contains(l, "token token="):
		return AuthHeader, "Authorization", "Token token=" + secret
	case strings.Contains(l, "'apikey "):
		return AuthHeader, "Authorization", "ApiKey " + secret
	case strings.Contains(l, "basic <"):
		return AuthHeader, "Authorization", "Basic " + secret
	}
	return AuthBearer, "", secret
}

// ConnectCatalog connects a catalog entry: OAuth entries return an auth URL,
// key entries create the connector straight away.
func (m *Manager) ConnectCatalog(ctx context.Context, userID, id string, in CatalogConnectInput) (CatalogConnectResult, error) {
	e, err := m.CatalogEntry(id)
	if err != nil {
		return CatalogConnectResult{}, err
	}
	label := in.Label
	if strings.TrimSpace(label) == "" {
		label = e.Name
	}
	if e.Kind == KindNodeLocal {
		// node_local entries need a server: the HTTP handler routes them to
		// connectNodeLocal (httpapi/connectors_nodelocal.go) before getting here.
		return CatalogConnectResult{}, ErrNodeLocal
	}
	mcpURL, err := fillTemplate(e.MCPURL, in.Params)
	if err != nil {
		return CatalogConnectResult{}, err
	}
	in.Secret = strings.TrimSpace(in.Secret)
	// remote_oauth entries with an auth_header also accept a key instead of OAuth.
	keyMode := e.Kind == KindRemoteKey || (e.AuthHeader != "" && in.Secret != "")
	if !keyMode {
		u, err := m.Start(ctx, userID, StartInput{Type: TypeMCP, MCPURL: mcpURL, Label: label, Scopes: in.Scopes, CatalogID: e.ID, Binding: in.Binding})
		return CatalogConnectResult{AuthURL: u}, err
	}
	if in.Secret == "" {
		if e.AuthHeader == "" && e.KeyLabel == "" { // hosted server that needs no key
			c, err := m.AddMCP(ctx, userID, AddMCPInput{Label: label, URL: mcpURL, Auth: AuthNone, CatalogID: e.ID})
			if err != nil {
				return CatalogConnectResult{}, err
			}
			return CatalogConnectResult{Connector: &c}, nil
		}
		return CatalogConnectResult{}, fmt.Errorf("%w: secret is required", ErrInvalidArgs)
	}
	mode, name, value := catalogAuth(e, in.Secret)
	c, err := m.AddMCP(ctx, userID, AddMCPInput{Label: label, URL: mcpURL, Auth: mode, Header: name, Secret: value, CatalogID: e.ID})
	if err != nil {
		return CatalogConnectResult{}, err
	}
	return CatalogConnectResult{Connector: &c}, nil
}
