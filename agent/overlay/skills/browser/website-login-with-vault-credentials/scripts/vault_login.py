#!/usr/bin/env python3
"""Log in to a site with a credential from the Synus Env vault via Playwright.

The secret is read inside this process only and is never printed.
Vault: ~/.synus/secrets/env.json  (array of {label, site_url, username, password})
Fallback env vars: SYNUS_SECRET_<LABEL>_USERNAME / _PASSWORD  (LABEL upper-snake-case)

Deps: pip install playwright && playwright install chromium
"""
import argparse
import json
import os
import re
import sys
from urllib.parse import urlparse

VAULT = os.path.expanduser("~/.synus/secrets/env.json")
STATE_DIR = os.path.expanduser("~/.synus/browser")


def load_entry(label):
    entry = None
    if os.path.exists(VAULT):
        mode = os.stat(VAULT).st_mode & 0o077
        if mode:
            sys.exit("vault file is group/world accessible; refusing to read (chmod 600)")
        with open(VAULT, encoding="utf-8") as f:
            for e in json.load(f):
                if e.get("label") == label:
                    entry = e
                    break
    if entry is None:
        key = re.sub(r"[^A-Z0-9]+", "_", label.upper())
        user, pw = os.environ.get(f"SYNUS_SECRET_{key}_USERNAME"), os.environ.get(f"SYNUS_SECRET_{key}_PASSWORD")
        if user and pw:
            entry = {"label": label, "site_url": "", "username": user, "password": pw}
    if entry is None:
        sys.exit(f"no vault entry with label '{label}'")
    return entry


def registrable(host):
    parts = (host or "").lower().split(".")
    return ".".join(parts[-2:]) if len(parts) >= 2 else host  # naive eTLD+1; adequate for a safety check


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

    entry = load_entry(args.label)
    site_host = urlparse(entry.get("site_url", "")).hostname
    login_host = urlparse(args.login_url).hostname
    if site_host and registrable(site_host) != registrable(login_host):
        sys.exit(f"domain mismatch: vault entry is for {registrable(site_host)}, login page is {registrable(login_host)}; aborting")

    from playwright.sync_api import sync_playwright

    os.makedirs(STATE_DIR, mode=0o700, exist_ok=True)
    state_path = os.path.join(STATE_DIR, re.sub(r"[^A-Za-z0-9_.-]", "_", args.label) + ".json")
    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        ctx = browser.new_context()
        page = ctx.new_page()
        page.set_default_timeout(args.timeout)
        page.goto(args.login_url, wait_until="domcontentloaded")
        # re-check the page we actually landed on before typing anything
        landed = urlparse(page.url).hostname
        if registrable(landed) != registrable(login_host) and site_host and registrable(landed) != registrable(site_host):
            sys.exit(f"redirected to unexpected domain {landed}; aborting without typing credentials")
        # Two-step forms: username, next, then password
        page.locator(args.user_sel).first.fill(entry["username"])
        if page.locator(args.pass_sel).count() == 0 or not page.locator(args.pass_sel).first.is_visible():
            page.locator(args.submit_sel).first.click()
            page.wait_for_selector(args.pass_sel)
        page.locator(args.pass_sel).first.fill(entry["password"])
        page.locator(args.submit_sel).first.click()
        page.wait_for_load_state("networkidle")
        body = page.content().lower()
        if any(w in body for w in ("captcha", "verification code", "two-factor", "2-step", "one-time code")):
            print("BLOCKED: CAPTCHA or second factor requested; ask the user to hand off or provide a one-time code")
            browser.close()
            sys.exit(3)
        still_login = page.locator(args.pass_sel).count() > 0 and page.locator(args.pass_sel).first.is_visible()
        ok = not still_login and (args.success_url_contains in page.url)
        if ok:
            ctx.storage_state(path=state_path)
            os.chmod(state_path, 0o600)
        print(("SUCCESS" if ok else "FAILED") + f" url={page.url} title={page.title()!r}")
        browser.close()
        sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
