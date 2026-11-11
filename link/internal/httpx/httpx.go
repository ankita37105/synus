// Package httpx builds the HTTP clients synus-link uses to talk to the hub:
// https only, TLS 1.2+, at most 5 redirects, never to plain http, and the
// Authorization header is dropped as soon as a redirect changes host.
package httpx

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// MaxRedirects bounds redirect chains.
const MaxRedirects = 5

// IsLoopback reports whether host (no port) is localhost or a loopback IP.
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CheckRedirect enforces the redirect policy. insecureDev additionally allows
// http:// redirects that stay on a loopback host (local testing only).
func CheckRedirect(insecureDev bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= MaxRedirects {
			return errors.New("too many redirects")
		}
		switch req.URL.Scheme {
		case "https":
		case "http":
			if !insecureDev || !IsLoopback(req.URL.Hostname()) {
				return fmt.Errorf("refusing redirect to non-https url (%s)", req.URL.Host)
			}
		default:
			return fmt.Errorf("refusing redirect to scheme %q", req.URL.Scheme)
		}
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
		}
		return nil
	}
}

// Client returns a hub client with the redirect policy and the given overall timeout
// (0 = none; use a context deadline instead).
func Client(timeout time.Duration, insecureDev bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: CheckRedirect(insecureDev)}
}
