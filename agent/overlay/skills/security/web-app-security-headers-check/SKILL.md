---
name: web-app-security-headers-check
description: "Check HTTPS, TLS expiry, security headers and cookie flags on the user's own sites, then propose fixes. Use after deploys or on a schedule."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [security, headers, csp, hsts, tls, cookies, caddy, web]
    related_skills: [vps-deploy-caddy, domain-ssl-setup, fullstack-webapp, monitoring]
---

# Web app security headers check (own sites only)

Use after deploying a site, when the user asks "is my site secure", or as a weekly scheduled check. Only sites the user owns or operates. Do not run this against third-party sites; one or two GET requests per URL, no crawling or fuzzing.

## Inputs to ask for
- URLs to check (homepage plus one logged-in or API URL if relevant).
- Does the site embed third-party scripts, fonts, iframes, or analytics? (needed for a working CSP)
- Where it is served from: Caddy, nginx, Next.js, FastAPI, static host.

## 1. Run the checker
```bash
python3 <skill-dir>/scripts/check_headers.py https://app.example.com https://app.example.com/api/health \
  --json ~/synus/outputs/<slug>/headers.json
```
`scripts/check_headers.py` (stdlib only) checks per URL: HTTP -> HTTPS redirect, TLS certificate days left, HSTS, CSP (and `unsafe-inline`/`unsafe-eval`/`*`), X-Content-Type-Options, clickjacking protection (`frame-ancestors` or X-Frame-Options), Referrer-Policy, Permissions-Policy, Cross-Origin-Opener-Policy, version-leaking `Server`/`X-Powered-By`, CORS `*` with credentials, and `Secure`/`HttpOnly`/`SameSite` on every Set-Cookie. Output: PASS/WARN/FAIL lines plus a score; exit 1 if any FAIL.

Manual spot check: `curl -sSI https://app.example.com | sed -n '1,30p'`.

## 2. Fix at the right layer
**Caddy** (preferred, one place for all apps):
```
app.example.com {
    header {
        Strict-Transport-Security "max-age=31536000; includeSubDomains"
        X-Content-Type-Options nosniff
        Referrer-Policy strict-origin-when-cross-origin
        Permissions-Policy "camera=(), microphone=(), geolocation=()"
        Cross-Origin-Opener-Policy same-origin
        Content-Security-Policy "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'"
        -Server
        -X-Powered-By
    }
    reverse_proxy 127.0.0.1:3100
}
```
`caddy validate --config <file> --adapter caddyfile` (adapter flag needed unless the file is named `Caddyfile`) then `caddy reload --config <file> --adapter caddyfile` or `sudo systemctl reload caddy` (system Caddy needs sudo; ask first).
**nginx**: `add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;` etc., `server_tokens off;`.
**Next.js**: `headers()` in `next.config.js`; `poweredByHeader: false`. **Express**: `npm i helmet` and `app.use(helmet())`. **FastAPI/Starlette**: a small middleware setting the same headers.
**Cookies**: set `Secure; HttpOnly; SameSite=Lax` (or `Strict`) on session cookies in the app's session config.

## 3. CSP rollout
1. Start with `Content-Security-Policy-Report-Only` using the policy above, load every main page in a browser (Playwright if available), and read console violations.
2. Add only the origins actually needed (`script-src 'self' https://plausible.io`). Avoid `unsafe-inline`; use nonces/hashes if the framework supports them.
3. Switch to enforcing `Content-Security-Policy` and re-test the core flows.

## Definition of done
- Rerun of `check_headers.py` shows no FAIL; any remaining WARN is listed with reason.
- Core user flow still works (page loads, login, forms) with zero CSP console errors.
- `~/synus/outputs/<slug>/headers-report.md`: before/after results, config diff, where headers are set.
- Certificate has more than 14 days left, or the user is told why renewal is failing.

## Pitfalls
- HSTS `preload` and long `includeSubDomains` are hard to undo; only add preload if the user asks and all subdomains serve HTTPS.
- A strict CSP breaks inline scripts, analytics, and embeds; always go through Report-Only first.
- Headers set both in the app and the proxy duplicate; set each in one layer.
- `X-XSS-Protection` is obsolete; do not add it. X-Frame-Options is superseded by `frame-ancestors` but harmless as a fallback.
- Caching CDNs may serve stale headers; check with a cache-busting query string.

## Safety
- Only own sites; no scanning third parties or crawling. Respect rate limits.
- Reloading a shared production proxy is ask-first; validate config before reload.
- Do not put session cookies or auth tokens on the command line; if a logged-in check needs credentials, use a vault label inside a script per SYNUS.md section 5.
- This is a configuration check, not a penetration test or professional security audit.
