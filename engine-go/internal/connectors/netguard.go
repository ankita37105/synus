package connectors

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

var errBlockedAddr = errors.New("connectors: address is not allowed (private, loopback or link-local)")

// blockedPrefixes are special-purpose ranges (RFC 6890 and friends) that the
// net/netip predicates do not cover. Shared address space, "this network",
// benchmarking, documentation, reserved/broadcast, the 6to4 relay anycast and
// their IPv6 counterparts are never legitimate MCP or OAuth destinations.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), // includes 255.255.255.255
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),      // Teredo: embeds an obfuscated IPv4 we do not decode
	netip.MustParsePrefix("2001:2::/48"),    // benchmarking
	netip.MustParsePrefix("2001:db8::/32"),  // documentation
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64 (RFC 8215)
	netip.MustParsePrefix("fec0::/10"),      // deprecated site-local
}

var (
	nat64WKP   = netip.MustParsePrefix("64:ff9b::/96") // RFC 6052 well-known prefix
	sixToFour  = netip.MustParsePrefix("2002::/16")    // RFC 3056
	ipv4Compat = netip.MustParsePrefix("::/96")        // deprecated IPv4-compatible
)

// embeddedIPv4 returns the IPv4 address carried inside an IPv6 address by
// NAT64 (64:ff9b::/96), 6to4 (2002::/16) or the IPv4-compatible form (::/96).
// On hosts with a NAT64/6to4 path these reach the embedded IPv4 destination.
func embeddedIPv4(ip netip.Addr) (netip.Addr, bool) {
	if !ip.Is6() {
		return netip.Addr{}, false
	}
	b := ip.As16()
	switch {
	case nat64WKP.Contains(ip), ipv4Compat.Contains(ip):
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case sixToFour.Contains(ip):
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	return netip.Addr{}, false
}

// blockedIP reports whether ip must not be dialled from the hub.
func blockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	ip = ip.WithZone("")
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	if v4, ok := embeddedIPv4(ip); ok {
		return blockedIP(v4)
	}
	return false
}

// validateURL checks a user- or server-supplied URL: https (http only when
// allowPrivate), a host, no credentials, and no blocked address literal or
// resolution. The dialer repeats the address check at connect time, which is
// the real guard against DNS rebinding and redirects.
func validateURL(ctx context.Context, raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: invalid url", ErrInvalidArgs)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: url must not contain credentials", ErrInvalidArgs)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowPrivate {
			return nil, fmt.Errorf("%w: url must be https", ErrInvalidArgs)
		}
	default:
		return nil, fmt.Errorf("%w: url must be https", ErrInvalidArgs)
	}
	if allowPrivate {
		return u, nil
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") {
		return nil, fmt.Errorf("%w: host is not allowed", ErrInvalidArgs)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if blockedIP(ip) {
			return nil, fmt.Errorf("%w: host is not allowed", ErrInvalidArgs)
		}
		return u, nil
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(rctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("%w: host does not resolve", ErrInvalidArgs)
	}
	for _, a := range addrs {
		if blockedIP(a) {
			return nil, fmt.Errorf("%w: host is not allowed", ErrInvalidArgs)
		}
	}
	return u, nil
}

// guardedClient is an HTTP client for user-controlled destinations (MCP
// servers, OAuth discovery). It never uses proxies, re-checks every dialled
// address and limits redirects to https.
func guardedClient(allowPrivate bool, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errBlockedAddr
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || blockedIP(ip) {
				return errBlockedAddr
			}
			return nil
		}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           d.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: guardedRedirect(allowPrivate),
	}
}

// guardedRedirect is the redirect policy for requests that may carry secrets
// (MCP auth headers, token/registration/revocation bodies). Go only strips
// Authorization/Cookie on cross-host redirects and replays bodies on 307/308,
// so: non-GET requests never follow redirects, and GETs only follow them to
// the same scheme and host (custom headers like X-API-Key are re-sent).
func guardedRedirect(allowPrivate bool) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		first := via[0]
		if first.Method != http.MethodGet && first.Method != http.MethodHead {
			return errors.New("redirect refused for " + first.Method + " request")
		}
		if !strings.EqualFold(req.URL.Scheme, first.URL.Scheme) || !strings.EqualFold(req.URL.Host, first.URL.Host) {
			return errors.New("cross-origin redirect refused")
		}
		if req.URL.Scheme != "https" && !allowPrivate {
			return errors.New("redirect to non-https url")
		}
		return nil
	}
}
