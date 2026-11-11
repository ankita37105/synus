#!/usr/bin/env python3
"""Polite competitor price tracker (stdlib only; uses BeautifulSoup for CSS selectors if installed).

watchlist CSV columns: sku,competitor,url[,selector]
  - selector is optional: a CSS selector for the price element (needs beautifulsoup4).
  - without a selector, the price is read from JSON-LD Product offers, then itemprop/og price meta tags.

Usage:
  price_watch.py --watchlist watchlist.csv --db prices.sqlite [--delay 5] [--report changes.csv] [--threshold 0]
Prints one line per URL and a summary; writes every observation to SQLite.
"""
import argparse
import csv
import json
import re
import sqlite3
import sys
import time
import urllib.parse
import urllib.request
import urllib.robotparser
from datetime import datetime, timezone

UA = "SynusPriceWatch/1.0 (personal price monitoring, low rate)"


def allowed(url, cache):
    p = urllib.parse.urlsplit(url)
    base = f"{p.scheme}://{p.netloc}"
    if base not in cache:
        rp = urllib.robotparser.RobotFileParser(base + "/robots.txt")
        try:
            rp.read()
        except Exception:
            rp = None  # robots.txt unreachable: treat as allowed, stay polite
        cache[base] = rp
    rp = cache[base]
    return True if rp is None else rp.can_fetch(UA, url)


def fetch(url):
    req = urllib.request.Request(url, headers={"User-Agent": UA, "Accept-Language": "en"})
    with urllib.request.urlopen(req, timeout=30) as r:
        return r.read(3_000_000).decode(r.headers.get_content_charset() or "utf-8", "replace")


def to_num(s):
    s = re.sub(r"[^\d.,]", "", str(s))
    if not s:
        return None
    if "," in s and "." in s:
        # whichever separator comes last is the decimal separator
        s = s.replace(",", "") if s.rfind(".") > s.rfind(",") else s.replace(".", "").replace(",", ".")
    elif "," in s:
        s = s.replace(",", ".") if len(s.split(",")[-1]) == 2 else s.replace(",", "")
    try:
        return float(s)
    except ValueError:
        return None


def walk_jsonld(obj):
    if isinstance(obj, list):
        for o in obj:
            yield from walk_jsonld(o)
    elif isinstance(obj, dict):
        if "offers" in obj:
            offers = obj["offers"]
            for o in offers if isinstance(offers, list) else [offers]:
                if isinstance(o, dict):
                    price = o.get("price") or o.get("lowPrice")
                    if price is not None:
                        yield price, o.get("priceCurrency"), o.get("availability")
        for v in obj.values():
            if isinstance(v, (dict, list)):
                yield from walk_jsonld(v)


def extract(html, selector=None):
    if selector:
        try:
            from bs4 import BeautifulSoup
        except ImportError:
            sys.exit("a selector was given but beautifulsoup4 is not installed: uv pip install beautifulsoup4")
        el = BeautifulSoup(html, "html.parser").select_one(selector)
        if not el:
            return None, None, None
        return to_num(el.get("content") or el.get_text()), None, None
    for block in re.findall(r"<script[^>]+application/ld\+json[^>]*>(.*?)</script>", html, re.S | re.I):
        try:
            data = json.loads(block.strip())
        except json.JSONDecodeError:
            continue
        for price, cur, avail in walk_jsonld(data):
            n = to_num(price)
            if n is not None:
                return n, cur, (str(avail or "").rsplit("/", 1)[-1] or None)
    for pat in (r"itemprop=[\"']price[\"'][^>]*content=[\"']([^\"']+)",
                r"property=[\"'](?:og|product):price:amount[\"'][^>]*content=[\"']([^\"']+)"):
        m = re.search(pat, html, re.I)
        if m:
            return to_num(m.group(1)), None, None
    return None, None, None


def main():
    ap = argparse.ArgumentParser(description="Polite competitor price tracker")
    ap.add_argument("--watchlist", required=True, help="CSV: sku,competitor,url[,selector]")
    ap.add_argument("--db", required=True, help="SQLite file for price history")
    ap.add_argument("--delay", type=float, default=5.0, help="seconds between requests to one host (min 2)")
    ap.add_argument("--report", help="write changed prices to this CSV")
    ap.add_argument("--threshold", type=float, default=0.0, help="minimum absolute percent change to report")
    a = ap.parse_args()

    db = sqlite3.connect(a.db)
    db.execute("CREATE TABLE IF NOT EXISTS prices(ts TEXT, sku TEXT, competitor TEXT, url TEXT,"
               " price REAL, currency TEXT, availability TEXT, status TEXT)")
    robots, last_host, changes = {}, {}, []
    with open(a.watchlist, newline="", encoding="utf-8") as f:
        rows = list(csv.DictReader(f))

    for r in rows:
        url = r["url"].strip()
        host = urllib.parse.urlsplit(url).netloc
        wait = max(a.delay, 2.0) - (time.time() - last_host.get(host, 0))
        if wait > 0:
            time.sleep(wait)
        ts = datetime.now(timezone.utc).isoformat(timespec="seconds")
        price = cur = avail = None
        if not allowed(url, robots):
            status = "robots-disallowed"
        else:
            try:
                price, cur, avail = extract(fetch(url), (r.get("selector") or "").strip() or None)
                status = "ok" if price is not None else "no-price-found"
            except Exception as e:
                status = f"error:{type(e).__name__}"
            last_host[host] = time.time()
        prev = db.execute("SELECT price FROM prices WHERE url=? AND price IS NOT NULL ORDER BY ts DESC LIMIT 1",
                          (url,)).fetchone()
        db.execute("INSERT INTO prices VALUES(?,?,?,?,?,?,?,?)",
                   (ts, r["sku"], r["competitor"], url, price, cur, avail, status))
        db.commit()
        line = f"{r['sku']}\t{r['competitor']}\t{price}\t{cur or ''}\t{status}"
        if prev and prev[0] and price is not None and price != prev[0]:
            pct = (price - prev[0]) / prev[0] * 100
            if abs(pct) >= a.threshold:
                changes.append({"ts": ts, "sku": r["sku"], "competitor": r["competitor"], "url": url,
                                "old": prev[0], "new": price, "pct": round(pct, 2)})
                line += f"\tCHANGED {prev[0]} -> {price} ({pct:+.1f}%)"
        print(line)

    if a.report:
        with open(a.report, "w", newline="", encoding="utf-8") as f:
            w = csv.DictWriter(f, fieldnames=["ts", "sku", "competitor", "url", "old", "new", "pct"])
            w.writeheader()
            w.writerows(changes)
    print(f"checked={len(rows)} changes={len(changes)}")


if __name__ == "__main__":
    main()
