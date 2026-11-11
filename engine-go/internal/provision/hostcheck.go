// Package provision installs the Synus agent on a user's VPS over SSH
// (docs/SECURITY.md section 5): SSRF-safe host validation, host-key pinning
// (TOFU confirmed by the user), in-memory-only credentials, argv-safe remote
// execution and redacted progress logs.
package provision

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// ErrHostDenied marks a target the hub refuses to connect to. Its message is
// safe to show to the user.
var ErrHostDenied = errors.New("host is not allowed")

// blocked lists address ranges that must never be dialled from the hub: the
// hub sits next to the database, the metadata service and other internal
// services, so a "VPS" at one of these addresses is an SSRF attempt.
var blocked = mustPrefixes(
	"0.0.0.0/8",       // "this" network
	"10.0.0.0/8",      // RFC1918
	"100.64.0.0/10",   // CGNAT
	"127.0.0.0/8",     // loopback
	"169.254.0.0/16",  // link-local incl. cloud metadata 169.254.169.254
	"172.16.0.0/12",   // RFC1918
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // TEST-NET-1
	"192.88.99.0/24",  // 6to4 relay
	"192.168.0.0/16",  // RFC1918
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved + broadcast
	"::/128",          // unspecified
	"::1/128",         // loopback
	"64:ff9b::/96",    // NAT64 (can embed any IPv4)
	"100::/64",        // discard
	"2001::/32",       // Teredo
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4 (embeds IPv4)
	"fc00::/7",        // unique local
	"fe80::/10",       // link-local
	"ff00::/8",        // multicast
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// IPAllowed reports whether ip is a public, routable address.
func IPAllowed(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return a.IsValid() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsPrivate() &&
		!a.IsLinkLocalUnicast() && !a.IsLinkLocalMulticast() && !a.IsMulticast()
}

// Resolver resolves a hostname to IPs.
type Resolver func(ctx context.Context, host string) ([]net.IP, error)

func defaultResolver(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

// HostPolicy validates SSH targets.
type HostPolicy struct {
	// AllowPrivate disables the address deny-list (dev only: SYNUS_ALLOW_PRIVATE_HOSTS=1).
	AllowPrivate bool
	Resolver     Resolver
}

// deniedNames are rejected before any DNS lookup.
func deniedName(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		h == "metadata.google.internal" || strings.HasSuffix(h, ".internal") ||
		strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".localdomain") ||
		strings.HasSuffix(h, ".home.arpa") || strings.HasSuffix(h, ".lan")
}

// ValidPort allows 22 and the unprivileged range; privileged ports other than
// 22 (SMTP, HTTP, databases, ...) are refused so the provisioner cannot be used
// to probe them.
func ValidPort(port int) bool {
	return port == 22 || (port >= 1024 && port <= 65535)
}

// Validate checks host/port and returns the single IP the caller must dial
// (resolve-then-pin: connecting to the IP, not the name, defeats DNS rebinding).
// Every resolved address must be allowed, so a name with one public and one
// private record is refused.
func (p HostPolicy) Validate(ctx context.Context, host string, port int) (net.IP, error) {
	host = strings.TrimSpace(host)
	if host == "" || len(host) > 253 || strings.ContainsAny(host, " \t\r\n/\\@?#%[]") && net.ParseIP(host) == nil {
		return nil, fmt.Errorf("%w: invalid host", ErrHostDenied)
	}
	if !ValidPort(port) {
		return nil, fmt.Errorf("%w: port must be 22 or between 1024 and 65535", ErrHostDenied)
	}
	if ip := net.ParseIP(host); ip != nil {
		if !p.AllowPrivate && !IPAllowed(ip) {
			return nil, fmt.Errorf("%w: address is private, loopback, link-local or reserved", ErrHostDenied)
		}
		return ip, nil
	}
	if !p.AllowPrivate && deniedName(host) {
		return nil, fmt.Errorf("%w: internal host name", ErrHostDenied)
	}
	res := p.Resolver
	if res == nil {
		res = defaultResolver
	}
	ips, err := res(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("%w: host name did not resolve", ErrHostDenied)
	}
	if !p.AllowPrivate {
		for _, ip := range ips {
			if !IPAllowed(ip) {
				return nil, fmt.Errorf("%w: host resolves to a private, loopback, link-local or reserved address", ErrHostDenied)
			}
		}
	}
	// Prefer IPv4 for predictability.
	for _, ip := range ips {
		if ip.To4() != nil {
			return ip, nil
		}
	}
	return ips[0], nil
}
