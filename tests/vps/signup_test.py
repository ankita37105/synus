#!/usr/bin/env python3
"""Live test of agent signup (docs/specs/AGENT-SIGNUP.md) on a Synus VPS. No LLM, no internet.

Run ON the test VPS as the `synus` user, with the agent's own python (its venv has the agent's dependencies):

    /home/synus/.synus/current/.venv/bin/python /tmp/signup_test/signup_test.py

It starts a local signup site (fixtures/signup_site.py, 127.0.0.1), launches the agent's Chromium with remote
debugging, attaches the agent's CDP supervisor to it and then drives the agent's `browser_vault` tool
dispatcher directly (`tools.browser_vault_tool._handle_vault`) against the real synus-vaultd socket:

  1. create_login on /signup   -> success, handle p_..., no password in the output
  2. submit the form via CDP   -> the site got a password that meets the rules and equals the confirm field
  3. vaultd list               -> the login with that username appears exactly once
  4. vaultd login (handle)     -> logged_in on /login, /me shows the account
  5. create_login replaces=... -> same handle, login works with the NEW password, still listed once

Prints a PASS/FAIL table, exits 1 on any failure. It leaves two pending test logins (e2e+<ts>@example.test) in
vaultd's inbox on that VPS; throw-away host only. Never prints a password.
"""

from __future__ import annotations

import argparse
import glob
import json
import os
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import time
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
try:
    from fixtures.signup_site import SignupSite, rules_ok
except ImportError:  # signup_site.py copied next to this script
    from signup_site import SignupSite, rules_ok  # type: ignore

DEFAULT_AGENT_DIRS = ["/home/synus/.synus/current", "/opt/synus-agent", os.path.expanduser("~/.synus/current"),
                      os.path.expanduser("~/.synus/agent")]
TASK = "signup-live-test"
RESULTS: list[tuple[str, bool, str]] = []


def check(name: str, ok: bool, detail: str = "") -> bool:
    RESULTS.append((name, bool(ok), detail))
    print(f"  [{'PASS' if ok else 'FAIL'}] {name}" + (f"  ({detail})" if detail and not ok else ""), flush=True)
    return bool(ok)


def table() -> int:
    print("\n" + "=" * 78)
    print(f"{'CHECK':<62}{'RESULT':>8}")
    print("-" * 78)
    for name, ok, _ in RESULTS:
        print(f"{name:<62}{'PASS' if ok else 'FAIL':>8}")
    failed = [r for r in RESULTS if not r[1]]
    print("-" * 78)
    print(f"{len(RESULTS) - len(failed)} passed, {len(failed)} failed")
    for name, _, detail in failed:
        if detail:
            print(f"  FAIL {name}: {detail}")
    return 1 if failed else 0


# ---------------------------------------------------------------------------
# vaultd client (same frame protocol as agent/vault_backend.py, no secrets logged)
# ---------------------------------------------------------------------------

def vault(sock_path: str, op: str, args: dict, timeout: float = 120.0) -> dict:
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(timeout)
    s.connect(sock_path)
    body = json.dumps({"v": 1, "id": "t", "op": op, "args": args}).encode()
    s.sendall(struct.pack(">I", len(body)) + body)

    def need(n: int) -> bytes:
        buf = b""
        while len(buf) < n:
            chunk = s.recv(n - len(buf))
            if not chunk:
                raise RuntimeError("vaultd closed the connection")
            buf += chunk
        return buf

    try:
        return json.loads(need(struct.unpack(">I", need(4))[0]))
    finally:
        s.close()


# ---------------------------------------------------------------------------
# Browser
# ---------------------------------------------------------------------------

def find_chrome(explicit: str) -> str:
    if explicit:
        return explicit
    hits = sorted(glob.glob("/home/synus/.synus/tools/chromium-*/chrome-linux64/chrome")
                  + glob.glob(os.path.expanduser("~/.synus/tools/chromium-*/chrome-linux64/chrome")))
    if not hits:
        raise SystemExit("no agent Chromium found under ~/.synus/tools/chromium-*/ (use --chrome)")
    return hits[-1]


def launch_chrome(chrome: str, url: str):
    prof = tempfile.mkdtemp(prefix="signup-test-")
    proc = subprocess.Popen([chrome, "--headless=new", "--no-sandbox", "--remote-debugging-port=0", "--no-first-run",
                             f"--user-data-dir={prof}", url], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    port = None
    for _ in range(80):
        try:
            port = int(open(os.path.join(prof, "DevToolsActivePort")).read().split()[0])
            break
        except Exception:
            time.sleep(0.25)
    if port is None:
        proc.terminate()
        raise SystemExit("Chromium did not publish DevToolsActivePort")
    return proc, prof, port


def page_target(port: int) -> str:
    pages = [t for t in json.load(urllib.request.urlopen(f"http://127.0.0.1:{port}/json/list")) if t["type"] == "page"]
    return pages[0]["id"]


class Page:
    """Plain (non-secret) evaluation on the supervisor's page."""

    def __init__(self, supervisor):
        self.sup = supervisor

    def js(self, expr: str):
        r = self.sup.evaluate_runtime(expr)
        if not r.get("ok"):
            raise RuntimeError(f"evaluate failed: {str(r.get('error'))[:200]}")
        return r.get("result")

    def wait(self, expr: str, timeout: float = 15.0) -> bool:
        end = time.time() + timeout
        while time.time() < end:
            try:
                if self.js(expr):
                    return True
            except RuntimeError:
                pass
            time.sleep(0.25)
        return False

    def goto(self, url: str) -> bool:
        self.js(f"(location.href = {json.dumps(url)}, true)")
        return self.wait(f"location.href === {json.dumps(url)} && document.readyState === 'complete'")


def call_tool(args: dict) -> tuple[dict, str]:
    """Run the agent's browser_vault dispatcher; (parsed json, raw text)."""
    from tools.browser_vault_tool import _handle_vault
    raw = _handle_vault(args, task_id=TASK) or ""
    try:
        return json.loads(raw), raw
    except ValueError:
        return {"success": False, "error": f"non-JSON tool output: {raw[:200]}"}, raw


# ---------------------------------------------------------------------------

def run(a: argparse.Namespace) -> None:
    from tools.browser_session_cdp import resolve_cdp_override
    from tools.browser_supervisor import SUPERVISOR_REGISTRY

    site = SignupSite().start()
    username = f"e2e+{int(time.time())}@example.test"
    check_site = site.origin + "/signup"
    proc = prof = None
    try:
        proc, prof, port = launch_chrome(find_chrome(a.chrome), check_site)
        cdp = f"http://127.0.0.1:{port}"
        print(f"site {site.origin}  chrome cdp {cdp}  agent {a.agent_dir}  user {username}")
        sup = SUPERVISOR_REGISTRY.get_or_start(task_id=TASK, cdp_url=resolve_cdp_override(cdp))
        page = Page(sup)
        if not check("signup page loaded in the agent's browser",
                     page.wait("location.pathname === '/signup' && document.readyState === 'complete'")):
            return

        # 1. create_login ----------------------------------------------------------------------------------
        print("\n1. create_login")
        out, raw = call_tool({"action": "create_login", "username": username, "purpose": "vps signup test"})
        handle = str(out.get("handle") or "")
        check("create_login success + saved", out.get("success") is True and out.get("saved") is True, raw[:300])
        check("handle starts with p_", handle.startswith("p_"), f"handle={handle!r}")
        check("origin is the fixture site", out.get("origin") == site.origin, f"origin={out.get('origin')!r}")
        check("filled both password fields + username",
              (out.get("filled") or {}).get("passwords") == 2 and (out.get("filled") or {}).get("username") is True,
              json.dumps(out.get("filled")))
        check("rules_used reported (text)", isinstance(out.get("rules_used"), str) and bool(out.get("rules_used")))
        check("tool output has no password key", not any("password" == k.lower() for k in out))

        # 2. submit via CDP --------------------------------------------------------------------------------
        print("\n2. submit the form")
        page.js("(document.getElementById('submit').click(), true)")
        end = time.time() + 15
        while time.time() < end and not site.submissions:
            time.sleep(0.2)
        sub = site.submissions[-1] if site.submissions else {}
        pw1 = sub.get("password", "")
        check("site received the submission", bool(sub))
        check("submitted email is the username", sub.get("email") == username, f"email={sub.get('email')!r}")
        check("submitted password satisfies the rules", rules_ok(pw1), f"len={len(pw1)}")
        check("password equals the confirm field", bool(pw1) and pw1 == sub.get("confirm"))
        check("password not in tool output", bool(pw1) and pw1 not in raw)
        check("site accepted the signup (account exists)", username in site.accounts)
        if username not in site.accounts:
            return
        urllib.request.urlopen(f"{site.origin}/verify?code={site.code_for(username)}").read()
        check("verify code accepted", site.accounts[username]["verified"] is True)

        # 3. vaultd list -----------------------------------------------------------------------------------
        print("\n3. vaultd list")
        listed = vault(a.socket, "list", {"type": "login"})
        items = (listed.get("result") or {}).get("items", [])
        mine = [i for i in items if i.get("username") == username]
        check("vaultd list ok", listed.get("ok") is True, json.dumps(listed.get("error")))
        check("login listed exactly once", len(mine) == 1, f"count={len(mine)}")
        check("listed item id is the handle", len(mine) == 1 and mine[0].get("item_id") == handle,
              f"item_id={(mine[0].get('item_id') if mine else None)!r}")
        check("list carries no password", pw1 not in json.dumps(listed))

        # 4. vaultd login with the handle ---------------------------------------------------------------------
        print("\n4. vaultd login")
        n_sessions = len(site.sessions)
        page.goto(site.origin + "/login")
        res = vault(a.socket, "login", {"item": handle, "start_url": site.origin + "/login", "cdp_url": cdp,
                                        "target_id": page_target(port)})
        check("vaultd login logged_in", (res.get("result") or {}).get("logged_in") is True,
              f"ok={res.get('ok')} result={json.dumps(res.get('result'))[:150]} error={json.dumps(res.get('error'))[:200]}")
        check("site opened a session", len(site.sessions) == n_sessions + 1)
        check("/me shows the account",
              page.wait(f"document.body.innerText.indexOf({json.dumps('logged in as ' + username)}) >= 0", 10))
        check("login result has no password", pw1 not in json.dumps(res))

        # 5. replaces ------------------------------------------------------------------------------------
        print("\n5. replaces")
        page.goto(site.origin + "/signup")
        n_sub = len(site.submissions)
        out2, raw2 = call_tool({"action": "create_login", "username": username, "replaces": handle,
                                "purpose": "vps signup test (retry)"})
        check("create_login replaces success", out2.get("success") is True, raw2[:300])
        check("same handle returned", out2.get("handle") == handle, f"handle={out2.get('handle')!r}")
        page.js("(document.getElementById('submit').click(), true)")
        end = time.time() + 15
        while time.time() < end and len(site.submissions) == n_sub:
            time.sleep(0.2)
        sub2 = site.submissions[-1] if len(site.submissions) > n_sub else {}
        pw2 = sub2.get("password", "")
        check("second submission rules + confirm", rules_ok(pw2) and pw2 == sub2.get("confirm"))
        check("new password differs from the first", bool(pw2) and pw2 != pw1)
        check("password not in replaces output", bool(pw2) and pw2 not in raw2)
        if username in site.accounts:
            urllib.request.urlopen(f"{site.origin}/verify?code={site.code_for(username)}").read()
        items2 = (vault(a.socket, "list", {"type": "login"}).get("result") or {}).get("items", [])
        check("still listed exactly once after replace",
              len([i for i in items2 if i.get("username") == username]) == 1,
              f"count={len([i for i in items2 if i.get('username') == username])}")
        n_sessions = len(site.sessions)
        page.goto(site.origin + "/login")
        res2 = vault(a.socket, "login", {"item": handle, "start_url": site.origin + "/login", "cdp_url": cdp,
                                         "target_id": page_target(port)})
        check("login with the NEW password works", (res2.get("result") or {}).get("logged_in") is True,
              f"ok={res2.get('ok')} error={json.dumps(res2.get('error'))[:200]}")
        check("site session used the new password",
              len(site.sessions) == n_sessions + 1 and site.accounts.get(username, {}).get("password") == pw2)
    finally:
        SUPERVISOR_REGISTRY.stop(TASK)
        if proc:
            proc.terminate()
            time.sleep(1)
        if prof:
            shutil.rmtree(prof, ignore_errors=True)
        site.stop()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--agent-dir", default="", help="agent source dir holding tools/ and agent/ "
                    "(default: first of %s)" % ", ".join(DEFAULT_AGENT_DIRS))
    ap.add_argument("--socket", default=os.environ.get("SYNUS_VAULT_SOCK") or "/run/synus/vault.sock")
    ap.add_argument("--chrome", default="", help="Chromium binary (default: newest ~/.synus/tools/chromium-*)")
    a = ap.parse_args()

    a.agent_dir = a.agent_dir or next((d for d in DEFAULT_AGENT_DIRS
                                       if os.path.isfile(os.path.join(d, "tools", "browser_vault_tool.py"))), "")
    if not a.agent_dir or not os.path.isfile(os.path.join(a.agent_dir, "tools", "browser_vault_tool.py")):
        print("agent dir not found; pass --agent-dir (the dir containing tools/browser_vault_tool.py)")
        return 2
    if not os.path.exists(a.socket):
        print(f"vault socket {a.socket} not found; is synus-vaultd running (run as the synus user)?")
        return 2
    os.environ.setdefault("HERMES_HOME", os.path.expanduser("~/.synus"))
    os.environ.setdefault("SYNUS_VAULT_SOCK", a.socket)
    sys.path.insert(0, a.agent_dir)
    os.chdir(a.agent_dir)
    try:
        run(a)
    except Exception as exc:  # report, then still print the table
        check("test run completed without an exception", False, f"{type(exc).__name__}: {str(exc)[:300]}")
    return table()


if __name__ == "__main__":
    sys.exit(main())
