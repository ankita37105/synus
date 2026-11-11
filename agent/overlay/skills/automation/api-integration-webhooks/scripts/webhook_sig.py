#!/usr/bin/env python3
"""Sign, verify or send test webhooks with HMAC-SHA256 (stdlib only).

The secret is read from the WEBHOOK_SECRET environment variable, never from argv.

  webhook_sig.py sign FILE                      print "sha256=<hex>" for FILE's raw bytes
  webhook_sig.py verify FILE SIGNATURE          exit 0 if SIGNATURE matches, 1 if not
  webhook_sig.py send URL FILE [--header NAME]  POST FILE as JSON with the signature header
                                                (default header X-Signature-256), print status

Use test secrets only; do not point `send` at third-party endpoints.
"""
import argparse
import hashlib
import hmac
import os
import sys
import urllib.error
import urllib.request


def secret() -> bytes:
    s = os.environ.get("WEBHOOK_SECRET")
    if not s:
        sys.exit("WEBHOOK_SECRET is not set")
    return s.encode()


def sign(body: bytes) -> str:
    return "sha256=" + hmac.new(secret(), body, hashlib.sha256).hexdigest()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("sign"); p.add_argument("file")
    p = sub.add_parser("verify"); p.add_argument("file"); p.add_argument("signature")
    p = sub.add_parser("send"); p.add_argument("url"); p.add_argument("file")
    p.add_argument("--header", default="X-Signature-256")
    a = ap.parse_args()

    body = open(a.file, "rb").read()
    if a.cmd == "sign":
        print(sign(body))
        return 0
    if a.cmd == "verify":
        given = a.signature if a.signature.startswith("sha256=") else "sha256=" + a.signature
        ok = hmac.compare_digest(given, sign(body))
        print("valid" if ok else "INVALID")
        return 0 if ok else 1
    req = urllib.request.Request(a.url, data=body, method="POST",
                                 headers={"Content-Type": "application/json", a.header: sign(body)})
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            print(r.status, r.read(500).decode("utf-8", "replace"))
            return 0
    except urllib.error.HTTPError as e:
        print(e.code, e.read(500).decode("utf-8", "replace"))
        return 1
    except urllib.error.URLError as e:
        print("request failed:", e.reason, file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
