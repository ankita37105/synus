#!/usr/bin/env python3
"""Check HTTPS, TLS expiry, security headers and cookie flags for your own URLs.

Stdlib only. One GET per URL (plus one HTTP request to test the redirect).
Usage: check_headers.py URL [URL ...] [--json out.json] [--timeout 10]
Exit 1 if any FAIL.
"""
import argparse
import http.client
import json
import socket
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

UA = "synus-headers-check/1.0"


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


def fetch(url, timeout, follow=True):
    handlers = [] if follow else [NoRedirect()]
    opener = urllib.request.build_opener(*handlers)
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    try:
        resp = opener.open(req, timeout=timeout)
    except urllib.error.HTTPError as e:
        resp = e  # still has headers/status
    return resp.status if hasattr(resp, "status") else resp.code, resp.geturl(), resp.headers


def cert_days_left(host, port, timeout):
    ctx = ssl.create_default_context()
    with socket.create_connection((host, port), timeout=timeout) as s:
        with ctx.wrap_socket(s, server_hostname=host) as ss:
            cert = ss.getpeercert()
    exp = ssl.cert_time_to_seconds(cert["notAfter"])
    return int((exp - time.time()) // 86400)


def check(url, timeout):
    res = []

    def add(level, name, msg):
        res.append({"level": level, "check": name, "detail": msg})

    u = urllib.parse.urlparse(url)
    host = u.hostname
    if u.scheme != "https":
        add("FAIL", "https", "URL is not https")
    else:
        # HTTP -> HTTPS redirect
        try:
            http_url = urllib.parse.urlunparse(("http",) + tuple(u)[1:])
            st, _, hd = fetch(http_url, timeout, follow=False)
            loc = hd.get("Location", "")
            if st in (301, 302, 307, 308) and loc.startswith("https://"):
                add("PASS", "http-redirect", f"{st} -> {loc[:80]}")
            else:
                add("WARN", "http-redirect", f"http:// returned {st} without https redirect")
        except (OSError, http.client.HTTPException) as e:
            add("WARN", "http-redirect", f"http:// not reachable ({e.__class__.__name__})")
        try:
            days = cert_days_left(host, u.port or 443, timeout)
            add("PASS" if days > 14 else ("WARN" if days > 0 else "FAIL"), "tls-expiry", f"{days} days left")
        except ssl.SSLError as e:
            add("FAIL", "tls", f"TLS error: {e.reason if hasattr(e, 'reason') else e}")
        except OSError as e:
            add("FAIL", "tls", f"connect failed: {e}")

    try:
        status, final, h = fetch(url, timeout)
    except (OSError, http.client.HTTPException, ssl.SSLError) as e:
        add("FAIL", "fetch", f"request failed: {e}")
        return res
    add("PASS" if status < 400 else "WARN", "status", f"{status} {final}")

    def hv(name):
        return (h.get(name) or "").strip()

    hsts = hv("Strict-Transport-Security")
    if u.scheme == "https":
        if not hsts:
            add("FAIL", "hsts", "missing Strict-Transport-Security")
        else:
            try:
                age = int(hsts.lower().split("max-age=")[1].split(";")[0].strip().strip('"'))
            except (IndexError, ValueError):
                age = 0
            add("PASS" if age >= 15552000 else "WARN", "hsts", hsts)

    csp = hv("Content-Security-Policy")
    csp_ro = hv("Content-Security-Policy-Report-Only")
    if csp:
        weak = [t for t in ("'unsafe-inline'", "'unsafe-eval'", " * ", "*;") if t in f" {csp} "]
        add("WARN" if weak else "PASS", "csp", ("weak: " + ", ".join(w.strip() for w in weak) + " | " if weak else "") + csp[:120])
    elif csp_ro:
        add("WARN", "csp", "report-only, not enforced: " + csp_ro[:100])
    else:
        add("WARN", "csp", "missing Content-Security-Policy")

    xcto = hv("X-Content-Type-Options").lower()
    add("PASS" if xcto == "nosniff" else "FAIL", "x-content-type-options", xcto or "missing")

    xfo = hv("X-Frame-Options")
    if "frame-ancestors" in csp:
        add("PASS", "clickjacking", "CSP frame-ancestors set")
    elif xfo.upper() in ("DENY", "SAMEORIGIN"):
        add("PASS", "clickjacking", f"X-Frame-Options {xfo}")
    else:
        add("FAIL", "clickjacking", "no frame-ancestors or X-Frame-Options")

    rp = hv("Referrer-Policy")
    add("PASS" if rp and rp.lower() not in ("unsafe-url", "no-referrer-when-downgrade") else "WARN", "referrer-policy", rp or "missing")
    pp = hv("Permissions-Policy")
    add("PASS" if pp else "WARN", "permissions-policy", pp[:100] or "missing")
    coop = hv("Cross-Origin-Opener-Policy")
    add("PASS" if coop else "WARN", "coop", coop or "missing")

    for leak in ("Server", "X-Powered-By", "X-AspNet-Version"):
        v = hv(leak)
        if v and any(c.isdigit() for c in v) or (leak == "X-Powered-By" and v):
            add("WARN", "info-leak", f"{leak}: {v}")

    acao = hv("Access-Control-Allow-Origin")
    if acao == "*" and hv("Access-Control-Allow-Credentials").lower() == "true":
        add("FAIL", "cors", "ACAO * with credentials")
    elif acao == "*":
        add("WARN", "cors", "Access-Control-Allow-Origin: * (fine only for public, non-credentialed APIs)")

    for c in h.get_all("Set-Cookie") or []:
        name = c.split("=", 1)[0].strip()
        low = c.lower()
        missing = [f for f in ("secure", "httponly", "samesite") if f not in low]
        add("WARN" if missing else "PASS", f"cookie:{name}", "missing " + ", ".join(missing) if missing else "Secure; HttpOnly; SameSite")
    return res


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("urls", nargs="+")
    ap.add_argument("--json", help="write results to this JSON file")
    ap.add_argument("--timeout", type=float, default=10)
    a = ap.parse_args()
    out, any_fail = {}, False
    for url in a.urls:
        r = check(url, a.timeout)
        out[url] = r
        n = {lvl: sum(1 for x in r if x["level"] == lvl) for lvl in ("PASS", "WARN", "FAIL")}
        print(f"\n== {url}  pass={n['PASS']} warn={n['WARN']} fail={n['FAIL']}")
        for x in r:
            print(f"  {x['level']:4} {x['check']:24} {x['detail']}")
        any_fail |= n["FAIL"] > 0
    if a.json:
        with open(a.json, "w", encoding="utf-8") as f:
            json.dump(out, f, indent=2)
        print(f"\nwrote {a.json}")
    return 1 if any_fail else 0


if __name__ == "__main__":
    sys.exit(main())
