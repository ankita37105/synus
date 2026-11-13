package vaultd

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	httpMaxBody     = 1 << 20
	httpMaxResponse = 1 << 20
	httpMaxTimeout  = 30 * time.Second
)

var (
	placeholderRe = regexp.MustCompile(`\{\{vault:([^}]+)\}\}`)
	headerNameRe  = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$")
	errBlockedIP  = errors.New("blocked destination address")
	httpMethods   = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true}
	droppedHeader = map[string]bool{"set-cookie": true, "set-cookie2": true, "authorization": true, "proxy-authenticate": true, "proxy-authorization": true}
	forbiddenReq  = map[string]bool{"host": true, "content-length": true, "transfer-encoding": true, "connection": true}
)

var blockedPrefixes = func() []netip.Prefix {
	var p []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "2001:db8::/32"} {
		p = append(p, netip.MustParsePrefix(s))
	}
	return p
}()

// blockedIP reports whether ip is loopback, private, link-local, CGNAT, metadata, multicast
// or otherwise not a public unicast address.
func blockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// hostAllowed applies the allowed_hosts rules (PVAULT-NODE 3.2) to host and port.
func hostAllowed(entries []string, host, port string) bool {
	host = strings.ToLower(host)
	if port == "" {
		port = "443"
	}
	isIP := net.ParseIP(host) != nil
	for _, e := range entries {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if i := strings.LastIndex(e, ":"); i > 0 && !strings.HasSuffix(e, "]") {
			// host:port entry
			if e[:i] == host && e[i+1:] == port {
				return true
			}
			continue
		}
		if ev := strings.Trim(e, "[]"); ev == host && port == "443" {
			return true
		}
		if strings.HasPrefix(e, "*.") && !isIP && port == "443" {
			suffix := e[1:] // ".x.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		}
	}
	return false
}

type httpRef struct {
	item  *openItem
	field string
}

type substituter struct {
	d     *Daemon
	items map[string]*openItem // by lower label
	refs  []httpRef
	red   *Redactor
}

func (s *substituter) apply(in string) (string, error) {
	var ferr error
	out := placeholderRe.ReplaceAllStringFunc(in, func(m string) string {
		if ferr != nil {
			return ""
		}
		inner := placeholderRe.FindStringSubmatch(m)[1]
		i := strings.LastIndex(inner, ".")
		if i <= 0 || i == len(inner)-1 {
			ferr = errf("bad_request", "placeholder must look like {{vault:label.field}}")
			return ""
		}
		label, field := inner[:i], inner[i+1:]
		key := strings.ToLower(label)
		it := s.items[key]
		if it == nil {
			var err error
			s.d.S.mu.Lock()
			it, err = s.d.resolve(label, "login", "env")
			s.d.S.mu.Unlock()
			if err != nil {
				ferr = err
				return ""
			}
			s.items[key] = it
		}
		v, ok := it.field(field)
		if !ok {
			ferr = errf("field_not_found", "item has no field %q", truncOp(field))
			return ""
		}
		s.refs = append(s.refs, httpRef{it, field})
		s.red.Add(it.label()+"."+field, v)
		return v
	})
	return out, ferr
}

func (s *substituter) hostsOK(host, port string) bool {
	for _, r := range s.refs {
		if !hostAllowed(r.item.allowedHosts(), host, port) {
			return false
		}
	}
	return true
}

func opHTTP(ctx context.Context, d *Daemon, _ Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Method          string            `json:"method"`
		URL             string            `json:"url"`
		Headers         map[string]string `json:"headers"`
		Body            string            `json:"body"`
		BodyB64         string            `json:"body_b64"`
		TimeoutMS       int               `json:"timeout_ms"`
		MaxResponse     int               `json:"max_response_bytes"`
		FollowRedirects bool              `json:"follow_redirects"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	method := strings.ToUpper(a.Method)
	if method == "" {
		method = "GET"
	}
	if !httpMethods[method] {
		return nil, errf("bad_request", "unsupported method")
	}
	if strings.Contains(a.URL, "{{") && !placeholderRe.MatchString(a.URL) {
		return nil, errf("bad_request", "malformed placeholder in url")
	}
	sub := &substituter{d: d, items: map[string]*openItem{}, red: NewRedactor()}
	rawURL, err := sub.apply(a.URL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errf("bad_request", "url is invalid")
	}
	if strings.ToLower(u.Scheme) != "https" {
		return nil, errf("host_not_allowed", "only https is allowed")
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	aud.target = host
	hdr := http.Header{}
	for k, v := range a.Headers {
		if !headerNameRe.MatchString(k) || strings.Contains(k, "{{") || forbiddenReq[strings.ToLower(k)] {
			return nil, errf("bad_request", "header name is not allowed")
		}
		nv, err := sub.apply(v)
		if err != nil {
			return nil, err
		}
		if strings.ContainsAny(nv, "\r\n\x00") {
			return nil, errf("bad_request", "header value contains control characters")
		}
		hdr.Set(k, nv)
	}
	var body []byte
	if a.BodyB64 != "" {
		if body, err = base64.StdEncoding.DecodeString(a.BodyB64); err != nil {
			return nil, errf("bad_request", "body_b64 is invalid")
		}
	} else if a.Body != "" {
		nb, err := sub.apply(a.Body)
		if err != nil {
			return nil, err
		}
		body = []byte(nb)
	}
	if len(body) > httpMaxBody {
		return nil, errf("too_large", "request body is too large")
	}
	// Host check: every referenced item must allow the final destination.
	if !sub.hostsOK(host, port) {
		return nil, errf("host_not_allowed", "this credential is not allowed for that host")
	}
	for _, r := range sub.refs {
		aud.item, aud.label = r.item.ID, r.item.label()
		break
	}
	timeout := time.Duration(a.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if timeout > httpMaxTimeout {
		timeout = httpMaxTimeout
	}
	maxResp := a.MaxResponse
	if maxResp <= 0 || maxResp > httpMaxResponse {
		maxResp = httpMaxResponse
	}
	client := d.newHTTPClient(timeout, a.FollowRedirects, sub)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rdr io.Reader
	if len(body) > 0 {
		rdr = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(cctx, method, rawURL, rdr)
	if err != nil {
		return nil, errf("bad_request", "request could not be built")
	}
	req.Header = hdr
	resp, err := client.Do(req)
	if err != nil {
		return nil, d.httpError(err, sub.red)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxResp)+1))
	if err != nil && len(raw) == 0 {
		return nil, d.httpError(err, sub.red)
	}
	truncated := false
	if len(raw) > maxResp {
		// Drop a tail as long as the longest needle so a cut secret cannot leak a prefix.
		raw = raw[:maxResp]
		truncated = true
		cut := 0
		for _, p := range sub.red.pairs {
			if len(p.needle) > cut {
				cut = len(p.needle)
			}
		}
		if cut > len(raw) {
			cut = len(raw)
		}
		raw = raw[:len(raw)-cut]
	}
	total := 0
	text, n := sub.red.Redact(string(raw))
	total += n
	headers := map[string]string{}
	for k, vs := range resp.Header {
		if droppedHeader[strings.ToLower(k)] {
			continue
		}
		hv, n := sub.red.Redact(strings.Join(vs, ", "))
		total += n
		headers[k] = hv
	}
	res := map[string]any{"status": resp.StatusCode, "headers": headers, "truncated": truncated, "redacted": total}
	if utf8.ValidString(text) {
		res["body"] = text
	} else {
		res["body_b64"] = base64.StdEncoding.EncodeToString([]byte(text))
	}
	return res, nil
}

func (d *Daemon) newHTTPClient(timeout time.Duration, follow bool, sub *substituter) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !d.AllowPrivate {
		dialer.Control = func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || blockedIP(ap.Addr()) {
				return errBlockedIP
			}
			return nil
		}
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if d.TLSConfig != nil {
		tc = d.TLSConfig.Clone()
		tc.MinVersion = tls.VersionTLS12
	}
	tr := &http.Transport{
		Proxy:                  nil, // never honour HTTP(S)_PROXY: it would bypass the address guard
		DialContext:            dialer.DialContext,
		TLSClientConfig:        tc,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  timeout,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if !follow {
				return http.ErrUseLastResponse
			}
			if len(via) > 3 {
				return errors.New("too many redirects")
			}
			if r.URL.Scheme != "https" || !sub.hostsOK(strings.ToLower(r.URL.Hostname()), r.URL.Port()) {
				return errRedirectHost
			}
			return nil
		},
	}
}

var errRedirectHost = errors.New("redirect to a host that is not allowed")

// httpError turns a client error into a coded error without the URL, query or headers.
func (d *Daemon) httpError(err error, red *Redactor) error {
	switch {
	case errors.Is(err, errBlockedIP):
		return errf("host_not_allowed", "destination address is not allowed")
	case errors.Is(err, errRedirectHost):
		return errf("host_not_allowed", "redirect to a host that is not allowed")
	case errors.Is(err, context.DeadlineExceeded):
		return errf("timeout", "request timed out")
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return errf("timeout", "request timed out")
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return errf("internal", "request failed: network error (%s)", op.Op)
	}
	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return errf("internal", "request failed: certificate verification")
	}
	msg, _ := red.Redact("request failed")
	return errf("internal", "%s", msg)
}
