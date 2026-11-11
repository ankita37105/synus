#!/usr/bin/env python3
"""Check whether URLs may be fetched under the site's robots.txt (stdlib only).

Usage:
  robots_check.py URL [URL ...] [--ua "SynusBot/1.0 (+contact)"]
Prints one line per URL: ALLOWED|DISALLOWED <url> crawl_delay=<s|none> request_rate=<n/s|none>
Exit code 0 if all allowed, 1 if any disallowed, 2 on usage/network error.
"""
import argparse
import sys
import urllib.error
import urllib.request
from urllib.parse import urlsplit
from urllib.robotparser import RobotFileParser


def load(robots_url: str, ua: str) -> RobotFileParser:
    rp = RobotFileParser()
    req = urllib.request.Request(robots_url, headers={"User-Agent": ua})
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            rp.parse(resp.read().decode("utf-8", "replace").splitlines())
    except urllib.error.HTTPError as e:
        if e.code in (401, 403) or e.code >= 500:
            rp.disallow_all = True       # forbidden or server error (RFC 9309): treat as disallow
        else:
            rp.allow_all = True          # 404 etc: no robots.txt means no restrictions
    return rp


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("urls", nargs="+")
    ap.add_argument("--ua", default="SynusBot/1.0", help="User-Agent string to evaluate rules for")
    a = ap.parse_args()
    cache: dict[str, RobotFileParser] = {}
    worst = 0
    for url in a.urls:
        parts = urlsplit(url)
        if parts.scheme not in ("http", "https") or not parts.netloc:
            print(f"ERROR {url} not an http(s) URL", file=sys.stderr)
            worst = 2
            continue
        base = f"{parts.scheme}://{parts.netloc}"
        try:
            rp = cache.get(base) or cache.setdefault(base, load(base + "/robots.txt", a.ua))
        except (urllib.error.URLError, TimeoutError, OSError) as e:
            print(f"ERROR {url} could not read robots.txt: {e}", file=sys.stderr)
            worst = 2
            continue
        ok = rp.can_fetch(a.ua, url)
        delay = rp.crawl_delay(a.ua)
        rate = rp.request_rate(a.ua)
        rate_s = f"{rate.requests}/{rate.seconds}s" if rate else "none"
        print(f"{'ALLOWED' if ok else 'DISALLOWED'} {url} crawl_delay={delay if delay is not None else 'none'} request_rate={rate_s}")
        if not ok and worst == 0:
            worst = 1
    return worst


if __name__ == "__main__":
    sys.exit(main())
