package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// asMeta is what the generic MCP OAuth flow needs to know about the
// authorization server (RFC 9728 protected-resource metadata, RFC 8414
// authorization server metadata).
type asMeta struct {
	Issuer      string
	AuthURL     string
	TokenURL    string
	RegURL      string
	RevokeURL   string
	Resource    string
	PKCEMethods []string
	// IssParam: the server sends RFC 9207 "iss" in authorization responses.
	IssParam bool
}

type asDoc struct {
	Issuer              string   `json:"issuer"`
	AuthorizationEP     string   `json:"authorization_endpoint"`
	TokenEP             string   `json:"token_endpoint"`
	RegistrationEP      string   `json:"registration_endpoint"`
	RevocationEP        string   `json:"revocation_endpoint"`
	CodeChallengeMethod []string `json:"code_challenge_methods_supported"`
	IssParamSupported   bool     `json:"authorization_response_iss_parameter_supported"`
}

type clientBlob struct {
	ClientID     string `json:"cid"`
	ClientSecret string `json:"cs,omitempty"`
	RedirectURI  string `json:"redirect"`
}

var resourceMetaRE = regexp.MustCompile(`resource_metadata="([^"]+)"`)

func (m *Manager) getJSON(ctx context.Context, rawURL string, v any) error {
	if _, err := validateURL(ctx, rawURL, m.cfg.AllowPrivate); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "synus-hub")
	resp, err := m.gc.Do(req)
	if err != nil {
		return errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(v)
}

// discover resolves the OAuth endpoints for a remote MCP server.
func (m *Manager) discover(ctx context.Context, mcp *url.URL) (asMeta, error) {
	origin := mcp.Scheme + "://" + mcp.Host
	path := strings.TrimRight(mcp.EscapedPath(), "/")

	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	var cands []string
	if path != "" {
		cands = append(cands, origin+"/.well-known/oauth-protected-resource"+path)
	}
	cands = append(cands, origin+"/.well-known/oauth-protected-resource")
	found := false
	for _, c := range cands {
		if m.getJSON(ctx, c, &prm) == nil && len(prm.AuthorizationServers) > 0 {
			found = true
			break
		}
	}
	if !found { // fall back to the WWW-Authenticate hint of an unauthenticated request
		if hint := m.probeResourceMetadata(ctx, mcp.String()); hint != "" && m.getJSON(ctx, hint, &prm) == nil && len(prm.AuthorizationServers) > 0 {
			found = true
		}
	}
	issuer := origin // legacy servers act as their own authorization server
	if found {
		issuer = strings.TrimRight(prm.AuthorizationServers[0], "/")
		// RFC 9728 section 3.3: the metadata must describe the resource we are
		// connecting to, or it may have been served for someone else's.
		if prm.Resource != "" && !resourceMatches(prm.Resource, mcp) {
			return asMeta{}, flowErr("discovery_failed", "the server's protected-resource metadata is for a different resource")
		}
	}
	iu, err := url.Parse(issuer)
	if err != nil || iu.Host == "" || iu.RawQuery != "" || iu.Fragment != "" {
		return asMeta{}, flowErr("discovery_failed", "the server advertises an invalid authorization server")
	}
	if _, err := validateURL(ctx, issuer, m.cfg.AllowPrivate); err != nil {
		return asMeta{}, flowErr("discovery_failed", "the server advertises a disallowed authorization server")
	}
	iorigin := iu.Scheme + "://" + iu.Host
	ipath := strings.TrimRight(iu.EscapedPath(), "/")
	var asc []string
	if ipath != "" {
		asc = append(asc,
			iorigin+"/.well-known/oauth-authorization-server"+ipath,
			iorigin+"/.well-known/openid-configuration"+ipath,
			issuer+"/.well-known/openid-configuration")
	} else {
		asc = append(asc, iorigin+"/.well-known/oauth-authorization-server", iorigin+"/.well-known/openid-configuration")
	}
	var md asDoc
	ok := false
	for _, c := range asc {
		md = asDoc{}
		if m.getJSON(ctx, c, &md) == nil && md.AuthorizationEP != "" && md.TokenEP != "" {
			ok = true
			break
		}
	}
	if !ok {
		return asMeta{}, flowErr("discovery_failed", "this server does not advertise OAuth sign-in")
	}
	// RFC 8414 section 3.3: the metadata's issuer must be the issuer we asked
	// for, or a server could impersonate another authorization server.
	if strings.TrimRight(md.Issuer, "/") != issuer {
		return asMeta{}, flowErr("discovery_failed", "the authorization server metadata has a mismatched issuer")
	}
	// The MCP authorization spec requires PKCE: refuse servers that do not
	// advertise S256 instead of assuming they enforce it.
	if !slices.Contains(md.CodeChallengeMethod, "S256") {
		return asMeta{}, flowErr("discovery_failed", "the authorization server does not support PKCE S256")
	}
	for _, e := range []string{md.AuthorizationEP, md.TokenEP, md.RegistrationEP, md.RevocationEP} {
		if e == "" {
			continue
		}
		if _, err := validateURL(ctx, e, m.cfg.AllowPrivate); err != nil {
			return asMeta{}, flowErr("discovery_failed", "the authorization server advertises a disallowed endpoint")
		}
	}
	res := mcp.String()
	if prm.Resource != "" {
		res = prm.Resource
	}
	return asMeta{
		Issuer: issuer, AuthURL: md.AuthorizationEP, TokenURL: md.TokenEP, RegURL: md.RegistrationEP,
		RevokeURL: md.RevocationEP, Resource: res, PKCEMethods: md.CodeChallengeMethod, IssParam: md.IssParamSupported,
	}, nil
}

// resourceMatches reports whether a protected-resource "resource" value
// identifies the MCP URL: same scheme and host, and a path that is the MCP
// path or one of its parent segments.
func resourceMatches(resource string, mcp *url.URL) bool {
	ru, err := url.Parse(resource)
	if err != nil || ru.User != nil || ru.Fragment != "" {
		return false
	}
	if !strings.EqualFold(ru.Scheme, mcp.Scheme) || !strings.EqualFold(ru.Host, mcp.Host) {
		return false
	}
	rp := strings.TrimRight(ru.EscapedPath(), "/")
	mp := strings.TrimRight(mcp.EscapedPath(), "/")
	return rp == "" || rp == mp || strings.HasPrefix(mp, rp+"/")
}

func (m *Manager) probeResourceMetadata(ctx context.Context, mcpURL string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mcpURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "text/event-stream, application/json")
	resp, err := m.gc.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if mm := resourceMetaRE.FindStringSubmatch(resp.Header.Get("Www-Authenticate")); mm != nil {
		return mm[1]
	}
	return ""
}

// clientFor returns the user's registered OAuth client for the authorization
// server, registering one (RFC 7591) when needed.
func (m *Manager) clientFor(ctx context.Context, userID string, meta asMeta) (clientBlob, error) {
	aadID := "client:" + meta.Issuer
	if blob, err := m.st.GetClient(ctx, userID, meta.Issuer); err == nil {
		var cb clientBlob
		up, oerr := m.openJSON(ctx, PurposeConnectorClient, userID, aadID, blob, &cb)
		if oerr == nil && cb.ClientID != "" && cb.RedirectURI == m.redirectURI() {
			if up != nil { // lazy migration of the stored client blob (best effort)
				_ = m.st.PutClient(ctx, userID, meta.Issuer, up)
			}
			return cb, nil
		}
	}
	if meta.RegURL == "" {
		return clientBlob{}, flowErr("dcr_unsupported", "this server does not support automatic client registration")
	}
	reg, _ := json.Marshal(map[string]any{
		"client_name":                "Synus",
		"redirect_uris":              []string{m.redirectURI()},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.RegURL, bytes.NewReader(reg))
	if err != nil {
		return clientBlob{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := m.gc.Do(req)
	if err != nil {
		return clientBlob{}, flowErr("registration_failed", "could not register with the authorization server")
	}
	defer resp.Body.Close()
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if resp.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&out) != nil || out.ClientID == "" {
		return clientBlob{}, flowErr("registration_failed", "the authorization server refused client registration")
	}
	cb := clientBlob{ClientID: out.ClientID, ClientSecret: out.ClientSecret, RedirectURI: m.redirectURI()}
	blob, err := m.sealJSON(ctx, PurposeConnectorClient, userID, aadID, cb, nil)
	if err != nil {
		return clientBlob{}, err
	}
	if err := m.st.PutClient(ctx, userID, meta.Issuer, blob); err != nil {
		return clientBlob{}, err
	}
	return cb, nil
}

// startMCP begins the OAuth flow for a remote MCP server.
func (m *Manager) startMCP(ctx context.Context, userID string, in StartInput) (string, error) {
	u, err := validateURL(ctx, in.MCPURL, m.cfg.AllowPrivate)
	if err != nil {
		return "", err
	}
	label, err := cleanLabel(in.Label, u.Hostname())
	if err != nil {
		return "", err
	}
	existing, err := m.st.ListConnectors(ctx, userID)
	if err != nil {
		return "", err
	}
	exceptID := ""
	for _, e := range existing {
		if e.Type == TypeMCP && e.MCPURL == u.String() {
			exceptID = e.ID // reconnecting the same server keeps its record
		}
	}
	if err := m.checkLabelFree(existing, label, exceptID); err != nil {
		return "", err
	}
	meta, err := m.discover(ctx, u)
	if err != nil {
		return "", err
	}
	cb, err := m.clientFor(ctx, userID, meta)
	if err != nil {
		return "", err
	}
	verifier, state := randToken(32), randToken(32)
	pb := pendingBlob{
		Type: TypeMCP, Label: label, CatalogID: in.CatalogID, Verifier: verifier, MCPURL: u.String(),
		ClientID: cb.ClientID, ClientSecret: cb.ClientSecret, TokenURL: meta.TokenURL,
		RevokeURL: meta.RevokeURL, Resource: meta.Resource,
		Binding: bindingHash(in.Binding), Issuer: meta.Issuer, IssRequired: meta.IssParam,
	}
	if err := m.putPending(ctx, userID, state, pb); err != nil {
		return "", err
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {cb.ClientID},
		"redirect_uri":          {m.redirectURI()},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	if meta.Resource != "" {
		q.Set("resource", meta.Resource)
	}
	if len(in.Scopes) > 0 {
		q.Set("scope", strings.Join(in.Scopes, " "))
	}
	return withQuery(meta.AuthURL, q), nil
}
