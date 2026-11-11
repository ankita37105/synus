#!/usr/bin/env python3
"""Fetch pages and print one JSON line of on-page SEO facts per URL.

Usage: audit_page.py URL [URL ...]
Deps:  pip install requests beautifulsoup4
"""
import json
import sys
import time
from urllib.parse import urlparse

import requests
from bs4 import BeautifulSoup

UA = "SynusSEOAudit/1.0 (+site owner audit)"


def audit(url: str) -> dict:
    t0 = time.time()
    try:
        r = requests.get(url, headers={"User-Agent": UA}, timeout=15, allow_redirects=True)
    except requests.RequestException as exc:
        return {"url": url, "error": str(exc)}
    ms = int((time.time() - t0) * 1000)
    out = {
        "url": url,
        "final_url": r.url,
        "redirects": len(r.history),
        "status": r.status_code,
        "time_ms": ms,
        "x_robots_tag": r.headers.get("X-Robots-Tag"),
    }
    if "html" not in r.headers.get("Content-Type", ""):
        return out
    soup = BeautifulSoup(r.text, "html.parser")

    def meta(name=None, prop=None):
        tag = soup.find("meta", attrs={"name": name}) if name else soup.find("meta", attrs={"property": prop})
        return tag.get("content", "").strip() if tag else None

    title = soup.title.get_text(strip=True) if soup.title else None
    desc = meta("description")
    canon = soup.find("link", rel="canonical")
    ld_types = []
    for s in soup.find_all("script", type="application/ld+json"):
        try:
            data = json.loads(s.string or "")
            for d in data if isinstance(data, list) else [data]:
                ld_types.append(d.get("@type") if isinstance(d, dict) else None)
        except ValueError:
            ld_types.append("INVALID_JSON")
    imgs = soup.find_all("img")
    text = soup.get_text(" ", strip=True)
    out.update(
        {
            "title": title,
            "title_len": len(title) if title else 0,
            "description": desc,
            "description_len": len(desc) if desc else 0,
            "canonical": canon.get("href") if canon else None,
            "robots_meta": meta("robots"),
            "viewport": bool(meta("viewport")),
            "h1_count": len(soup.find_all("h1")),
            "h2_count": len(soup.find_all("h2")),
            "word_count": len(text.split()),
            "images": len(imgs),
            "images_missing_alt": sum(1 for i in imgs if not (i.get("alt") or "").strip()),
            "hreflang": [l.get("hreflang") for l in soup.find_all("link", rel="alternate") if l.get("hreflang")],
            "og_title": meta(prop="og:title"),
            "og_image": meta(prop="og:image"),
            "jsonld_types": ld_types,
            "internal_links": sum(
                1
                for a in soup.find_all("a", href=True)
                if a["href"].startswith("/") or urlparse(a["href"]).netloc == urlparse(r.url).netloc
            ),
        }
    )
    return out


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    for u in sys.argv[1:]:
        print(json.dumps(audit(u), ensure_ascii=False))
        time.sleep(0.7)
