#!/usr/bin/env python3
"""Log in to a site with a login saved in the Synus vault, without ever holding the password.

This script contains no secret and reads no file of secrets. It opens a headless Chromium (Playwright)
with a loopback debugging port, and asks the vault daemon (``synus-vaultd``, socket
/run/synus/vault.sock) to type the saved username/password into the form fields. It prints only
SUCCESS/FAILED, the final URL and the page title.

Deps: pip install playwright && playwright install chromium
"""
import argparse
import json
import os
import socket
import struct
import sys
import urllib.request

SOCK = os.environ.get("SYNUS_VAULT_SOCK") or "/run/synus/vault.sock"
CDP_PORT = int(os.environ.get("SYNUS_VAULT_CDP_PORT") or 9222)  # must be listed in the daemon's cdp_ports


def vault(op, args):
    """One request/response over the daemon socket (4-byte big-endian length + JSON)."""
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(30)
    s.connect(SOCK)
    body = json.dumps({"v": 1, "id": "vl", "op": op, "args": args}).encode()
    s.sendall(struct.pack(">I", len(body)) + body)

    def need(n):
        buf = b""
        while len(buf) < n:
            chunk = s.recv(n - len(buf))
            if not chunk:
                raise SystemExit("vault unavailable")
            buf += chunk
        return buf

    resp = json.loads(need(struct.unpack(">I", need(4))[0]))
    s.close()
    if not resp.get("ok"):
        raise SystemExit("vault: " + str((resp.get("error") or {}).get("code", "error")))
    return resp.get("result") or {}


def origin_of(url):
    parts = url.split("/", 3)
    return parts[0] + "//" + parts[2]


def target_id(origin):
    with urllib.request.urlopen(f"http://127.0.0.1:{CDP_PORT}/json/list", timeout=5) as r:
        for t in json.load(r):
            if t.get("type") == "page" and t.get("url", "").startswith(origin):
                return t["id"]
    raise SystemExit("could not find the login page target")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--label", required=True)
    ap.add_argument("--login-url", required=True)
    ap.add_argument("--user-sel", default='input[type=email], input[name*=user i], input[name*=login i], input[name*=email i], input[id*=user i], input[id*=email i], input[type=text]')
    ap.add_argument("--pass-sel", default="input[type=password]")
    ap.add_argument("--submit-sel", default='button[type=submit], input[type=submit], button:has-text("Log in"), button:has-text("Sign in")')
    ap.add_argument("--success-url-contains", default="")
    ap.add_argument("--timeout", type=int, default=30000)
    args = ap.parse_args()

    items = [i for i in vault("list", {"type": "login"})["items"] if i["label"].lower() == args.label.lower()]
    if len(items) != 1:
        sys.exit(f"no single saved login with label '{args.label}'")
    item = items[0]["item_id"]

    from playwright.sync_api import sync_playwright

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True, args=[f"--remote-debugging-port={CDP_PORT}"])
        page = browser.new_context().new_page()
        page.set_default_timeout(args.timeout)
        page.goto(args.login_url, wait_until="domcontentloaded")
        cdp, tid = f"http://127.0.0.1:{CDP_PORT}", target_id(origin_of(args.login_url))

        def fill(*names):
            sels = {"username": args.user_sel, "password": args.pass_sel}
            return vault("fill", {"item": item, "cdp_url": cdp, "target_id": tid, "submit": None,
                                  "fields": [{"field": n, "selector": sels[n], "clear": True} for n in names]})

        # Two-step forms: username, next, then password.
        if page.locator(args.pass_sel).count() == 0 or not page.locator(args.pass_sel).first.is_visible():
            fill("username")
            page.locator(args.submit_sel).first.click()
            page.wait_for_selector(args.pass_sel)
            res = fill("password")
        else:
            res = fill("username", "password")
        if not all(f.get("ok") for f in res.get("filled", [])):
            print("FAILED a field was not found on the page")
            browser.close()
            sys.exit(1)
        page.locator(args.submit_sel).first.click()
        page.wait_for_load_state("networkidle")
        body = page.content().lower()
        if any(w in body for w in ("captcha", "verification code", "two-factor", "2-step", "one-time code")):
            print("BLOCKED: CAPTCHA or second factor requested; use browser_vault enter_code or ask the user to hand off")
            browser.close()
            sys.exit(3)
        still_login = page.locator(args.pass_sel).count() > 0 and page.locator(args.pass_sel).first.is_visible()
        ok = not still_login and (args.success_url_contains in page.url)
        if ok:
            try:
                vault("session_capture", {"cdp_url": cdp, "target_id": tid, "origin": origin_of(page.url)})
            except SystemExit:
                pass  # saving the session is a convenience
        print(("SUCCESS" if ok else "FAILED") + f" url={page.url} title={page.title()!r}")
        browser.close()
        sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
