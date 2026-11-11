package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// spaCSPBase is the web app's Content-Security-Policy. buildSPACSP appends the
// sha256 source of each inline <script> found in the embedded index.html (the
// pre-paint theme script from web-panel/src/app.html and SvelteKit's
// bootstrap), so no 'unsafe-inline' is needed for scripts.
var spaCSPDirectives = []string{
	"default-src 'self'",
	"script-src 'self' 'wasm-unsafe-eval'%s", // libsodium (sealing) is WASM-only
	"style-src 'self' 'unsafe-inline'",
	"img-src 'self' data: blob:",
	"font-src 'self'",
	"connect-src 'self' wss: https:",
	"frame-ancestors 'none'",
	"base-uri 'none'",
	"form-action 'self'",
	"object-src 'none'",
}

// apiCSP is served on /api/* responses: JSON never needs to load anything.
const apiCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// permissionsPolicy disables powerful features the app does not use.
const permissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), bluetooth=(), hid=(), midi=(), magnetometer=(), gyroscope=(), accelerometer=(), browsing-topics=()"

// hstsValue is sent only on HTTPS requests (direct TLS, or X-Forwarded-Proto
// https from a trusted proxy). includeSubDomains is deliberately omitted: the
// hub is often deployed on a subdomain of a domain the operator also uses for
// plain-HTTP services.
const hstsValue = "max-age=31536000"

func buildSPACSP(hashes []string) string {
	extra := ""
	for _, h := range hashes {
		extra += " '" + h + "'"
	}
	parts := make([]string, len(spaCSPDirectives))
	for i, d := range spaCSPDirectives {
		if strings.Contains(d, "%s") {
			d = strings.Replace(d, "%s", extra, 1)
		}
		parts[i] = d
	}
	return strings.Join(parts, "; ")
}

var inlineScriptRe = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
var scriptSrcAttrRe = regexp.MustCompile(`(?i)\bsrc\s*=`)

// scriptHashes returns the CSP sha256 sources ("sha256-<b64>") of every inline
// <script> body (scripts with a src attribute are skipped), sorted, deduped.
func scriptHashes(html []byte) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range inlineScriptRe.FindAllSubmatch(html, -1) {
		if scriptSrcAttrRe.Match(m[1]) {
			continue
		}
		sum := sha256.Sum256(m[2])
		h := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

// inlineScriptHashes hashes the inline scripts of the embedded index.html.
// Computing them at startup (rather than hard-coding) keeps the CSP correct
// across web builds: SvelteKit's bootstrap script changes every build, and the
// theme script's bytes depend on the checkout's line endings.
func inlineScriptHashes() []string {
	inlineHashOnce.Do(func() { inlineHashes = computeInlineScriptHashes() })
	return inlineHashes
}

var (
	inlineHashOnce sync.Once
	inlineHashes   []string
)

func computeInlineScriptHashes() []string {
	sub, err := fs.Sub(webdist, "webdist")
	if err != nil {
		return nil
	}
	b, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		return nil
	}
	h := scriptHashes(b)
	if len(h) > 0 {
		log.Printf("httpapi: CSP allows %d inline script(s) of index.html by hash", len(h))
	}
	return h
}

// isHTTPS reports whether the client connection is HTTPS: direct TLS, or (with
// SYNUS_TRUST_PROXY=1) the trusted proxy's X-Forwarded-Proto says https.
func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if trustProxy {
		if v := r.Header.Values("X-Forwarded-Proto"); len(v) > 0 {
			parts := strings.Split(v[len(v)-1], ",")
			return strings.EqualFold(strings.TrimSpace(parts[len(parts)-1]), "https")
		}
	}
	return false
}

// cacheControlFor picks the Cache-Control value by path.
func cacheControlFor(path string) string {
	switch {
	case strings.HasPrefix(path, "/api/"), path == "/api", path == "/ws", path == "/install.sh":
		return "no-store"
	case strings.HasPrefix(path, "/_app/immutable/"):
		// Content-hashed filenames: safe to cache forever.
		return "public, max-age=31536000, immutable"
	default:
		// index.html / version.json / favicon etc.: always revalidate so a
		// deploy is picked up immediately.
		return "no-cache"
	}
}

// withCommon applies panic recovery, security headers and cache policy to
// every response.
func (s *server) withCommon(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("httpapi: panic: %v", rec)
				writeErrCode(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		if isHTTPS(r) {
			h.Set("Strict-Transport-Security", hstsValue)
		}
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") || p == "/ws" || p == "/install.sh" {
			h.Set("Content-Security-Policy", apiCSP)
		} else {
			h.Set("Content-Security-Policy", s.spaCSP)
		}
		h.Set("Cache-Control", cacheControlFor(p))
		next.ServeHTTP(w, r)
	})
}
