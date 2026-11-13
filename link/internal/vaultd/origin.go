package vaultd

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// NormOrigin implements normOrigin (PVAULT-CRYPTO 0): scheme://host[:port], lowercase,
// default ports dropped, no path/query/fragment. https only, except http for localhost,
// 127.0.0.1 and [::1]. Hosts must already be ASCII (punycode): CDP and the browser both
// report punycode, so IDNA conversion is not needed here and non-ASCII hosts are rejected.
func NormOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Opaque != "" || u.User != nil {
		return "", errors.New("invalid origin")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("invalid origin")
	}
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 || host[i] <= 0x20 {
			return "", errors.New("invalid origin host")
		}
	}
	port := u.Port()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	switch scheme {
	case "https":
		if port == "443" {
			port = ""
		}
	case "http":
		if !local {
			return "", errors.New("origin must be https")
		}
		if port == "80" {
			port = ""
		}
	default:
		return "", errors.New("origin must be https")
	}
	h := host
	if strings.Contains(host, ":") {
		h = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	return scheme + "://" + h, nil
}

// originHost returns the lowercase hostname of a normalised origin.
func originHost(o string) string {
	u, err := url.Parse(o)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
