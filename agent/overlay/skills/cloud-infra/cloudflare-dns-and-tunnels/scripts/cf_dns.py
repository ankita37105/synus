#!/usr/bin/env python3
"""List or upsert Cloudflare DNS records using an API token from the Synus vault.

The token is read from ~/.synus/secrets/env.json (entry with the given label,
field api_key/password/token) or from the env var CF_API_TOKEN. It is never
printed. upsert is a dry run unless --yes is given.

  cf_dns.py --label cloudflare list example.com
  cf_dns.py --label cloudflare upsert example.com app.example.com CNAME x.cfargotunnel.com --proxied [--yes]
"""
import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

API = "https://api.cloudflare.com/client/v4"


def load_token(label):
    tok = os.environ.get("CF_API_TOKEN")
    if tok:
        return tok
    path = os.path.expanduser("~/.synus/secrets/env.json")
    try:
        entries = json.load(open(path))
    except (OSError, ValueError) as e:
        sys.exit(f"cannot read vault {path}: {type(e).__name__}")
    for e in entries:
        if e.get("label") == label:
            for k in ("api_key", "token", "password"):
                if e.get(k):
                    return e[k]
    sys.exit(f"no token found for vault label '{label}' (add it in Synus Settings -> Env)")


def call(token, method, path, params=None, body=None):
    url = API + path
    if params:
        url += "?" + urllib.parse.urlencode(params)
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers={
        "Authorization": "Bearer " + token, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            out = json.load(r)
    except urllib.error.HTTPError as e:
        try:
            out = json.load(e)
        except ValueError:
            sys.exit(f"HTTP {e.code} from Cloudflare")
    if not out.get("success"):
        errs = "; ".join(f"{x.get('code')}: {x.get('message')}" for x in out.get("errors", []))
        sys.exit(f"Cloudflare API error: {errs}")
    return out


def zone_id(token, zone):
    res = call(token, "GET", "/zones", {"name": zone})["result"]
    if not res:
        sys.exit(f"zone {zone} not found or token lacks access")
    return res[0]["id"]


def list_records(token, zid, name=None):
    recs, page = [], 1
    while True:
        params = {"per_page": 100, "page": page}
        if name:
            params["name"] = name
        out = call(token, "GET", f"/zones/{zid}/dns_records", params)
        recs += out["result"]
        info = out.get("result_info") or {}
        if page >= info.get("total_pages", 1):
            return recs
        page += 1


def fmt(r):
    px = "proxied" if r.get("proxied") else "dns-only"
    return f"{r['type']:6} {r['name']:40} {r['content']:45} ttl={r.get('ttl')} {px}"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--label", default="cloudflare", help="vault label holding the API token")
    sub = ap.add_subparsers(dest="cmd", required=True)
    lp = sub.add_parser("list")
    lp.add_argument("zone")
    up = sub.add_parser("upsert")
    up.add_argument("zone")
    up.add_argument("name")
    up.add_argument("type", choices=["A", "AAAA", "CNAME", "TXT", "MX", "CAA"])
    up.add_argument("content")
    up.add_argument("--proxied", action="store_true")
    up.add_argument("--ttl", type=int, default=1, help="1 = automatic")
    up.add_argument("--priority", type=int, help="MX priority")
    up.add_argument("--yes", action="store_true", help="apply (otherwise dry run)")
    up.add_argument("--dry-run", action="store_true", help="explicit dry run (default)")
    a = ap.parse_args()

    token = load_token(a.label)
    zid = zone_id(token, a.zone)

    if a.cmd == "list":
        for r in sorted(list_records(token, zid), key=lambda r: (r["name"], r["type"])):
            print(fmt(r))
        return

    body = {"type": a.type, "name": a.name, "content": a.content, "ttl": a.ttl,
            "proxied": a.proxied if a.type in ("A", "AAAA", "CNAME") else False}
    if a.type == "MX":
        body["priority"] = a.priority if a.priority is not None else 10
    existing = [r for r in list_records(token, zid, a.name)]
    same_type = [r for r in existing if r["type"] == a.type]
    conflicts = [r for r in existing if r["type"] != a.type and
                 (a.type == "CNAME" or r["type"] == "CNAME")]
    for r in conflicts:
        print("CONFLICT (must be removed manually after approval):", fmt(r))
    if same_type:
        print("OLD:", fmt(same_type[0]))
    print("NEW:", fmt(body))
    if conflicts:
        sys.exit("refusing to apply while conflicting records exist")
    if not a.yes or a.dry_run:
        print("dry run: nothing changed (pass --yes after the user approves)")
        return
    if same_type:
        call(token, "PUT", f"/zones/{zid}/dns_records/{same_type[0]['id']}", body=body)
        print("updated")
    else:
        call(token, "POST", f"/zones/{zid}/dns_records", body=body)
        print("created")


if __name__ == "__main__":
    main()
