package llm

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// API styles.
const (
	StyleOpenAIChat      = "openai_chat"
	StyleOpenAIResponses = "openai_responses"
	StyleAnthropic       = "anthropic_messages"
)

type providerDefault struct{ baseURL, style, model string }

// Defaults per provider. model is a sensible fallback when the user did not
// set default_model ("" = the user must choose one).
var providers = map[string]providerDefault{
	"openai":     {"https://api.openai.com/v1", StyleOpenAIChat, "gpt-4o-mini"},
	"anthropic":  {"https://api.anthropic.com/v1", StyleAnthropic, "claude-sonnet-5-5"},
	"openrouter": {"https://openrouter.ai/api/v1", StyleOpenAIChat, ""},
	"google":     {"https://generativelanguage.googleapis.com/v1beta/openai", StyleOpenAIChat, "gemini-2.0-flash"},
	"xai":        {"https://api.x.ai/v1", StyleOpenAIChat, "grok-3-mini"},
	"groq":       {"https://api.groq.com/openai/v1", StyleOpenAIChat, "llama-3.3-70b-versatile"},
	"deepseek":   {"https://api.deepseek.com/v1", StyleOpenAIChat, "deepseek-chat"},
	"mistral":    {"https://api.mistral.ai/v1", StyleOpenAIChat, "mistral-large-latest"},
	"together":   {"https://api.together.xyz/v1", StyleOpenAIChat, ""},
	"fireworks":  {"https://api.fireworks.ai/inference/v1", StyleOpenAIChat, ""},
	"ollama":     {"http://localhost:11434/v1", StyleOpenAIChat, ""},
	"custom":     {"", "", ""},
}

// KnownProvider reports whether provider is supported.
func KnownProvider(p string) bool { _, ok := providers[p]; return ok }

// ValidStyle reports whether s is a supported api_style.
func ValidStyle(s string) bool {
	return s == StyleOpenAIChat || s == StyleOpenAIResponses || s == StyleAnthropic
}

// DefaultStyle is the api_style used when none is configured ("" for custom).
func DefaultStyle(provider string) string { return providers[provider].style }

// DefaultModel is a fallback model id for the provider ("" if none).
func DefaultModel(provider string) string { return providers[provider].model }

// AllowPrivateHosts reports SYNUS_ALLOW_PRIVATE_HOSTS=1 (dev only).
func AllowPrivateHosts() bool {
	return strings.TrimSpace(os.Getenv("SYNUS_ALLOW_PRIVATE_HOSTS")) == "1"
}

// ValidateBaseURL checks a base URL: https (http only when private hosts are
// allowed), a host, and no credentials, query or fragment. It returns the
// URL without a trailing slash.
func ValidateBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("base_url must be a valid URL")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !AllowPrivateHosts() {
			return "", errors.New("base_url must use https")
		}
	default:
		return "", errors.New("base_url must use https")
	}
	if u.User != nil {
		return "", errors.New("base_url must not contain credentials")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("base_url must not contain a query or fragment")
	}
	if !AllowPrivateHosts() {
		h := strings.ToLower(u.Hostname())
		if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".internal") {
			return "", errors.New("base_url must not point at a private host")
		}
		if ip := net.ParseIP(h); ip != nil && privateIP(ip) {
			return "", errors.New("base_url must not point at a private address")
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// blockedPrefixes are special-purpose ranges that the net.IP helpers do not
// cover: "this network", CGNAT (Tailscale, some cloud metadata endpoints),
// IETF protocol assignments, documentation, benchmarking, reserved, the
// IPv4-compatible IPv6 block, NAT64 local-use, Teredo, documentation v6 and
// ORCHID.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:10::/28"),
	netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2001:db8::/32"),
}

var (
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour   = netip.MustParsePrefix("2002::/16")
)

func privateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.Equal(net.IPv4bcast) {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	// IPv6 forms that embed an IPv4 address: judge the embedded address.
	if a.Is6() {
		b := a.As16()
		var v4 net.IP
		switch {
		case nat64Prefix.Contains(a):
			v4 = net.IPv4(b[12], b[13], b[14], b[15])
		case sixToFour.Contains(a):
			v4 = net.IPv4(b[2], b[3], b[4], b[5])
		}
		if v4 != nil {
			return privateIP(v4)
		}
	}
	return false
}

func guardControl(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || privateIP(ip) {
		return errors.New("connection to a private address is not allowed")
	}
	return nil
}

// noRedirect makes the client return a 3xx response as-is (do reports it
// as an error) instead of following it with the key and extra headers.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// buildHTTPClient builds a client that never follows redirects, never uses
// an environment proxy (the dial guard would otherwise only see the proxy)
// and, when guarded, refuses to connect to private addresses (checked after
// DNS resolution). No client-wide timeout: calls stream, so the caller's
// context bounds them.
func buildHTTPClient(guarded bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if guarded {
		d.Control = guardControl
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           d.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{Transport: tr, CheckRedirect: noRedirect}
}

var (
	guardedOnce, openOnce     sync.Once
	guardedClient, openClient *http.Client
)

// guardedHTTPClient returns the shared client (one Transport per mode, so
// connections are reused across requests and keys). The guard is skipped only
// when SYNUS_ALLOW_PRIVATE_HOSTS=1.
func guardedHTTPClient() *http.Client {
	if AllowPrivateHosts() {
		openOnce.Do(func() { openClient = buildHTTPClient(false) })
		return openClient
	}
	guardedOnce.Do(func() { guardedClient = buildHTTPClient(true) })
	return guardedClient
}

// New builds a Client for cfg, validating the base URL and defaulting the
// api style and base URL from the provider.
func New(cfg Config) (Client, error) {
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	def, ok := providers[prov]
	if !ok {
		return nil, fmt.Errorf("llm: unknown provider %q", cfg.Provider)
	}
	style := cfg.APIStyle
	if style == "" {
		style = def.style
	}
	if style == "" {
		return nil, errors.New("llm: api_style is required for a custom provider")
	}
	if !ValidStyle(style) {
		return nil, fmt.Errorf("llm: unknown api_style %q", style)
	}
	raw := strings.TrimSpace(cfg.BaseURL)
	if raw == "" {
		raw = def.baseURL
		if raw == "" {
			return nil, errors.New("llm: base_url is required for a custom provider")
		}
	}
	baseURL, err := ValidateBaseURL(raw)
	if err != nil {
		return nil, fmt.Errorf("llm: %w", err)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = guardedHTTPClient()
	}
	for k := range cfg.ExtraHeaders {
		if !validHeaderName(k) {
			return nil, fmt.Errorf("llm: invalid header name %q", k)
		}
	}
	b := &base_{provider: prov, style: style, baseURL: baseURL, key: cfg.APIKey, extra: cfg.ExtraHeaders, hc: hc}
	switch style {
	case StyleOpenAIChat:
		return &openAIChat{b}, nil
	case StyleOpenAIResponses:
		return &openAIResponses{b}, nil
	default:
		return &anthropicMessages{b}, nil
	}
}

// credentialHints are substrings of header names that carry credentials.
var credentialHints = []string{"auth", "key", "token", "secret", "passw", "cookie", "credential", "session", "signature", "jwt"}

// CredentialHeader reports whether an extra-header name looks like it carries
// a credential (x-goog-api-key, ocp-apim-subscription-key, proxy-authorization,
// cf-aig-authorization, ...). Such values belong in the encrypted key field,
// never in plaintext metadata.
func CredentialHeader(k string) bool {
	k = strings.ToLower(k)
	for _, h := range credentialHints {
		if strings.Contains(k, h) {
			return true
		}
	}
	return false
}

// ValidHeaderName reports whether k is a safe extra-header name.
func ValidHeaderName(k string) bool { return validHeaderName(k) }

func validHeaderName(k string) bool {
	if k == "" || len(k) > 100 {
		return false
	}
	for _, c := range k {
		if !(c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	switch strings.ToLower(k) {
	case "host", "content-length", "transfer-encoding", "connection":
		return false
	}
	return true
}

// DefaultBaseURL is the provider's default endpoint ("" for custom or unknown).
func DefaultBaseURL(provider string) string { return providers[provider].baseURL }

// GuardedHTTPClient is the shared HTTP client the adapters use: no redirects,
// no environment proxy, and (unless SYNUS_ALLOW_PRIVATE_HOSTS=1) no private
// addresses. Raw pass-through callers (the hub LLM proxy) must use it too.
func GuardedHTTPClient() *http.Client { return guardedHTTPClient() }
