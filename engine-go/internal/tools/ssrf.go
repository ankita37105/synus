// Package tools implements the hub agent's tools: web_search, fetch_url,
// create_file and read_file.
package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrBlocked is returned for URLs the SSRF guard refuses.
var ErrBlocked = errors.New("blocked address")

var blockedPrefixes = mustPrefixes(
	"0.0.0.0/8",          // "this" network
	"100.64.0.0/10",      // carrier-grade NAT
	"192.0.0.0/24",       // IETF protocol assignments
	"192.0.2.0/24",       // documentation
	"198.18.0.0/15",      // benchmarking
	"198.51.100.0/24",    // documentation
	"203.0.113.0/24",     // documentation
	"240.0.0.0/4",        // reserved
	"::/96",              // IPv4-compatible (deprecated, embeds an IPv4 address)
	"64:ff9b::/96",       // NAT64 (embeds an IPv4 address)
	"64:ff9b:1::/48",     // local-use NAT64
	"100::/64",           // discard-only
	"2001::/32",          // Teredo (embeds an IPv4 server and client address)
	"2001:2::/48",        // benchmarking
	"2001:10::/28",       // ORCHID (deprecated)
	"2001:20::/28",       // ORCHIDv2
	"2001:db8::/32",      // documentation
	"2002::/16",          // 6to4 (embeds an IPv4 address)
	"fec0::/10",          // deprecated site-local
	"169.254.0.0/16",     // link-local incl. cloud metadata 169.254.169.254
	"fd00:ec2::/32",      // AWS IPv6 metadata
	"192.88.99.0/24",     // 6to4 relay anycast
	"255.255.255.255/32", // broadcast
)

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// IsBlockedIP reports whether ip is not a public internet address: loopback,
// private, link-local (cloud metadata), multicast, unspecified, CGNAT, and the
// IPv6 forms that embed IPv4 addresses.
func IsBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Guard decides which URLs the agent may fetch.
type Guard struct {
	// AllowPrivate disables the address deny-list (SYNUS_ALLOW_PRIVATE_HOSTS=1,
	// development and tests only).
	AllowPrivate bool
	// Resolve looks a host name up; defaults to the system resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
}

var allowedPorts = map[string]bool{"": true, "80": true, "443": true, "8080": true, "8443": true}

func (g *Guard) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if g.Resolve != nil {
		return g.Resolve(ctx, host)
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	return ips, nil
}

// Check validates a URL before it is requested: scheme, no credentials, port
// allow-list, and every address the host name resolves to must be public.
func (g *Guard) Check(ctx context.Context, u *url.URL) error {
	if u == nil {
		return fmt.Errorf("%w: empty url", ErrBlocked)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: only http and https are allowed", ErrBlocked)
	}
	if u.User != nil {
		return fmt.Errorf("%w: credentials in the url are not allowed", ErrBlocked)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlocked)
	}
	if g.AllowPrivate {
		return nil
	}
	if !allowedPorts[u.Port()] {
		return fmt.Errorf("%w: port %s is not allowed", ErrBlocked, u.Port())
	}
	lh := strings.ToLower(strings.TrimSuffix(host, "."))
	if lh == "localhost" || strings.HasSuffix(lh, ".localhost") || strings.HasSuffix(lh, ".local") ||
		strings.HasSuffix(lh, ".internal") || strings.HasSuffix(lh, ".lan") || strings.HasSuffix(lh, ".home.arpa") {
		return fmt.Errorf("%w: internal host name", ErrBlocked)
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if IsBlockedIP(ip) {
			return fmt.Errorf("%w: private or reserved address", ErrBlocked)
		}
		return nil
	}
	// Numeric forms such as 2130706433 or 0x7f.1 are parsed by some resolvers
	// as IPv4: refuse a host that is only digits/dots/hex.
	if looksNumeric(lh) {
		return fmt.Errorf("%w: numeric host", ErrBlocked)
	}
	ips, err := g.resolve(ctx, host)
	if err != nil {
		return fmt.Errorf("could not resolve %s", host)
	}
	if len(ips) == 0 {
		return fmt.Errorf("could not resolve %s", host)
	}
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			return fmt.Errorf("%w: %s resolves to a private or reserved address", ErrBlocked, host)
		}
	}
	return nil
}

func looksNumeric(h string) bool {
	if h == "" {
		return false
	}
	for _, r := range h {
		if !(r >= '0' && r <= '9' || r == '.' || r == 'x' || r == 'X' || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	// Plain hex-looking words such as "cafe" or "dead.beef" are real names only
	// when they contain a non-numeric TLD: require at least one digit or 0x.
	return strings.ContainsAny(h, "0123456789")
}

// controlDial verifies the address actually being connected to, which defeats
// DNS rebinding between Check and the dial.
func (g *Guard) controlDial(_, address string, _ syscall.RawConn) error {
	if g.AllowPrivate {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: bad address", ErrBlocked)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || IsBlockedIP(ip) {
		return fmt.Errorf("%w: private or reserved address", ErrBlocked)
	}
	return nil
}

// NewClient returns an HTTP client whose every connection and redirect is
// checked by the guard. It never uses proxies from the environment.
func (g *Guard) NewClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: g.controlDial}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return g.Check(req.Context(), req.URL)
		},
	}
}
