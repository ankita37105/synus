"""SYNUS: ``browser_vault`` actions routed to the server's vault daemon (``synus-vaultd``).

On a Synus server the daemon owns every secret and does the typing itself, in ITS OWN headless browser:
``login`` asks it to log in to the site (optionally from a start URL) and it then hands the session cookies,
for the saved origins only, to this agent's browser over its CDP endpoint. The password and the TOTP seed never
reach the agent or its browser; the session cookies do (the agent needs them to act logged in). Nothing returned
here carries a secret, and error text is fixed text (``agent.vault_backend``). ``tools/browser_vault_tool.py``
calls ``handle()`` first when a broker is configured and falls back to its own Fernet flow otherwise.

Also holds the saved-session hooks ``browser_exec`` calls (best effort, never raising).
"""

from __future__ import annotations

import json
import logging
import re
import threading
import time
from typing import Any, Optional
from urllib.parse import urlsplit

from agent.vault_backend import VaultBackendError, get_broker

logger = logging.getLogger(__name__)



def _out(**kw: Any) -> str:
    return json.dumps(kw, ensure_ascii=False)


def _fail(error: str, error_type: str = "") -> str:
    return _out(success=False, **({"error_type": error_type} if error_type else {}), error=error)


def _backend_failure(exc: VaultBackendError, origins: Optional[list[str]] = None) -> str:
    msg = exc.message
    if exc.code == "origin_mismatch" and origins:
        msg = f"origin mismatch: saved login is for {', '.join(origins)}"
    return _fail(msg, exc.code)


# ---------------------------------------------------------------------------
# Page context: which browser tab does the daemon fill?
# ---------------------------------------------------------------------------

def _cdp_http_url(ws_or_http: str) -> str:
    """``ws://127.0.0.1:9222/devtools/browser/x`` -> ``http://127.0.0.1:9222`` (what the daemon wants)."""
    parts = urlsplit(ws_or_http)
    host = parts.hostname or ""
    if ":" in host:
        host = f"[{host}]"
    return f"http://{host}:{parts.port}" if parts.port else f"http://{host}"


def _target_id(supervisor) -> Optional[str]:
    """The CDP targetId of the page the supervisor is attached to (flattened session -> its own target)."""
    from tools.browser_supervisor import _schedule

    loop = getattr(supervisor, "_loop", None)
    with supervisor._state_lock:
        sid = supervisor._page_session_id
    if loop is None or not sid:
        return None
    try:
        res = _schedule(supervisor._cdp("Target.getTargetInfo", None, session_id=sid, timeout=8.0), loop, timeout=10.0)
    except Exception as exc:  # health: allow BLE001 -- no target: the op refuses with no_target text
        logger.debug("vault broker: target lookup failed (%s)", type(exc).__name__)
        return None
    tid = (res.get("result") or {}).get("targetInfo", {}).get("targetId")
    return str(tid) if tid else None


def _agent_page(task_id: str, origins: list[str]) -> Optional[tuple[str, str, str]]:
    """``(cdp_http_url, target_id, page_origin)`` of the agent's own tab that will receive the session. The tab may
    be blank (page_origin ""): the vault injects cookies into a blank tab or one already on a saved origin."""
    from tools.browser_vault_tool import _current_page_origin, _ensure_supervisor, _focus_bound_origin

    for origin in origins:
        if _focus_bound_origin(task_id, origin, "login"):
            break
    supervisor = _ensure_supervisor(task_id)
    if supervisor is None:
        return None
    tid = _target_id(supervisor)
    if not tid:
        return None
    return _cdp_http_url(str(supervisor.cdp_url)), tid, (_current_page_origin(task_id) or "")


def _find_item(broker, handle: str) -> Optional[dict]:
    wanted = (handle or "").strip().lower()
    if not wanted:
        return None
    items = broker.list_items()
    for it in items:
        if str(it.get("item_id", "")).lower() == wanted:
            return it
    matches = [it for it in items if str(it.get("label", "")).strip().lower() == wanted]
    return matches[0] if len(matches) == 1 else None


def _username(it: dict) -> str:
    return str(it.get("username") or "").strip()


def _candidates_result(items: list[dict], why: str) -> str:
    cands = [{"handle": str(it.get("item_id", "")), "label": str(it.get("label", "")), "username": _username(it)}
             for it in items]
    labels = ", ".join(repr(c["label"]) for c in cands)
    return _out(success=False, error_type="ambiguous_login", candidates=cands,
                error=(f"{why} Ask the user which account to use with a clarify (choices = the labels: {labels}), "
                       "then call login again with handle = the chosen label or handle. Never guess."))


def _select_login(broker, handle: str, url: str, username: str) -> tuple[Optional[dict], Optional[str]]:
    """Pick the login item: exact id / unique label (``handle``), else the login whose origins contain ``url``'s
    origin and whose username matches. ``(item, None)``, ``(None, result_json)`` for a ready failure/candidate
    answer, or ``(None, None)`` when nothing matched (caller says "no such handle")."""
    if (handle or "").strip():
        item = _find_item(broker, handle)
        if item is not None:
            return item, None
        same = [it for it in broker.list_items()
                if str(it.get("label", "")).strip().lower() == handle.strip().lower() and it.get("type") == "login"]
        if len(same) > 1:
            return None, _candidates_result(same, f"Several saved logins are named {handle!r}.")
        return None, None
    origin = _url_origin(url or "")
    if not origin:
        return None, None
    logins = [it for it in broker.list_items()
              if it.get("type") == "login" and (origin in [str(o) for o in (it.get("origins") or [])] or _host_allowed(url, it))]
    if username.strip():
        want = username.strip().lower()
        logins = [it for it in logins if _username(it).lower() == want]
        if not logins:
            return None, _fail(f"No saved login for {origin} with username {username!r}. Use browser_vault action=list, or "
                               "request_login if the user has none.", "no_match")
    if len(logins) == 1:
        return logins[0], None
    if len(logins) > 1:
        return None, _candidates_result(logins, f"{len(logins)} saved logins match {origin}.")
    return None, _fail(f"No saved login for {origin}. Use request_login to ask the user for one.", "no_match")


# ---------------------------------------------------------------------------
# Actions
# ---------------------------------------------------------------------------

def broker_list(broker) -> str:
    try:
        items = broker.list_items()
    except VaultBackendError as exc:
        return _backend_failure(exc)
    entries = []
    for it in items:
        fields = [str(f) for f in (it.get("fields") or [])]
        entry = {"handle": str(it.get("item_id", "")), "backend": "synus", "label": str(it.get("label", "")),
                 "kind": str(it.get("type", "")), "fields": fields,
                 "origin": (it.get("origins") or [None])[0],
                 "available": it.get("type") == "login" and bool(it.get("origins"))}
        if len(it.get("origins") or []) > 1:
            entry["allowed_origins"] = list(it["origins"])
        if it.get("allowed_hosts"):
            entry["allowed_hosts"] = list(it["allowed_hosts"])
        if "totp" in fields:
            entry["two_factor"] = "automatic"
        if it.get("type") == "login" and _username(it):
            entry["username"] = _username(it)
        if it.get("node_pending"):
            entry["pending_user_confirmation"] = True
        if it.get("has_session"):
            entry["saved_session"] = True
        entries.append(entry)
    out: dict[str, Any] = {"success": True, "items": entries}
    if not entries:
        out["hint"] = ("No saved logins. On a login page, call browser_vault action=save_login to ask the user to save one. "
                       "Never type a password yourself or ask for one in chat, even if it is shown on the page.")
    return json.dumps(out, ensure_ascii=False)


def broker_login(broker, handle: str, task_id: str, url: str = "", username: str = "") -> str:
    """Log in with a saved login: the vault does it in its own browser and gives this agent's browser the session."""
    try:
        item, ready = _select_login(broker, handle, url, username)
    except VaultBackendError as exc:
        return _backend_failure(exc)
    if ready is not None:
        return ready
    if item is None:
        return _fail(f"No vault item with handle {handle!r}. Use browser_vault action=list.")
    if item.get("type") != "login":
        return _fail("Only saved logins can be used to log in to a site. For an API key or env secret use "
                     "`synus-secrets run --label \"<label>\" -- <command>`.", "unsupported_kind")
    origins = [str(o) for o in (item.get("origins") or [])]
    start_url = (url or "").strip()
    if start_url and origins:
        if _url_origin(start_url) not in origins and not _host_allowed(start_url, item):
            return _fail(f"origin mismatch: saved login is for {', '.join(origins)}", "origin_mismatch")
    ctx = _agent_page(task_id, origins)
    if ctx is None:
        return _fail("Could not reach the browser page. Open any page with browser_exec first.", "supervisor_required")
    cdp_url, target_id, page_origin = ctx
    if page_origin and origins and page_origin not in origins:
        # The session is only handed to a blank tab or one already on a saved origin.
        return _fail(f"The current page is {page_origin}. Open a blank tab or the login page of {', '.join(origins)} "
                     "first, then call login again.", "origin_mismatch")
    try:
        res = broker.login(str(item["item_id"]), cdp_url, target_id, start_url or None)
    except VaultBackendError as exc:
        return _backend_failure(exc, origins)
    origin = str(res.get("origin") or page_origin or (origins[0] if origins else ""))
    _note_filled(task_id, origin, str(item["item_id"]))
    return login_tool_result(res, origin)


def broker_fill(broker, handle: str, task_id: str) -> str:
    """Old action name: a login."""
    return broker_login(broker, handle, task_id)


def _url_origin(url: str) -> str:
    parts = urlsplit(url)
    if not parts.scheme or not parts.hostname:
        return ""
    host = f"[{parts.hostname}]" if ":" in parts.hostname else parts.hostname
    default = {"https": 443, "http": 80}.get(parts.scheme.lower())
    port = f":{parts.port}" if parts.port and parts.port != default else ""
    return f"{parts.scheme.lower()}://{host.lower()}{port}"


def _host_allowed(url: str, item: dict) -> bool:
    host = (urlsplit(url).hostname or "").lower()
    return bool(host) and host in {str(h).lower() for h in (item.get("allowed_hosts") or [])}


def login_tool_result(res: dict, origin: str) -> str:
    """The model-facing result of one ``login``. The daemon answers ``{origin, logged_in, cookies_applied,
    second_factor}`` (PVAULT-NODE 3.8); this keeps names and flags only and never a value."""
    ok = bool(res.get("logged_in"))
    out: dict[str, Any] = {"success": ok, "backend": "synus", "kind": "login", "origin": str(res.get("origin") or origin),
                           "logged_in": ok, "session_cookies": int(res.get("cookies_applied") or 0)}
    if res.get("second_factor"):
        out["two_factor"] = "entered by the vault"
    if ok:
        out["next"] = ("You are now logged in in your browser: the vault logged in in its own browser and gave your "
                       "browser the session. You never see the password or the code. Reload or navigate to the site "
                       "(goto_url) and continue; do not type credentials.")
    return _out(**out)


def broker_enter_code(broker, handle: str, task_id: str) -> str:
    """The vault enters a saved authenticator code itself while it logs in (login). It can no longer type one into
    this agent's browser, so for a login with an authenticator key this only tells the model what to do; for any
    other case it returns "" and the caller asks the user for their own code."""
    item = None
    if handle:
        try:
            item = _find_item(broker, handle)
        except VaultBackendError as exc:
            return _backend_failure(exc)
    if item is None or "totp" not in (item.get("fields") or []):
        return ""  # caller falls back to asking the user for the code (their own code, not a vault secret)
    return _out(success=False, error_type="handled_by_login",
                error=("The vault enters this login's one-time code itself while it logs in; it never types a code into "
                       "your browser. Call browser_vault action=login with this handle. If the site still asks for a "
                       "code afterwards, ask the user to complete it on their device."))


def _save_generated_login(broker, label: str, task_id: str, url: str, username: str, password: str) -> str:
    """Signup path: the agent generated ``password`` itself, so there is nothing to ask the user. The password is
    registered for redaction before anything else touches it."""
    from agent.redact import register_vault_redaction_value
    from tools.browser_vault_tool import _current_page_origin, _focus_bound_origin

    register_vault_redaction_value(password)
    identifier = username.strip()
    if identifier:
        register_vault_redaction_value(identifier)
    if not identifier:
        return _fail("save_login with a password needs the username (or email) you signed up with.", "username_required")
    # An agent-supplied password is only saved for the site the agent's own browser page is on, so a prompt-injected
    # save for an unrelated site is refused.
    _focus_bound_origin(task_id, "", "login")
    origin = _current_page_origin(task_id)
    if not origin:
        return _fail("Open the signup page in the browser first; the login is saved for the page's origin.", "origin_mismatch")
    if url and _url_origin(url) != origin:
        return _fail(f"The current page is {origin}, not {_url_origin(url) or url}. A generated password is saved only "
                     "for the site the browser is on.", "origin_mismatch")
    host = origin.split("://", 1)[-1]
    try:
        saved = broker.save_login(origin, identifier, password, label.strip() or host, signup=True)
    except VaultBackendError as exc:
        return _backend_failure(exc)
    pending = str(saved.get("pending_id") or "")
    return _out(success=True, saved=True, origin=origin, handle=pending,
                message="Saved to the vault; it will be available on the user's servers. Do not repeat the password anywhere.",
                next="You are already signed in on the site; continue the task. Never echo the password.")


def broker_save_login(broker, label: str, task_id: str, url: str = "", username: str = "", password: str = "") -> str:
    from agent.redact import register_vault_redaction_value
    from agent.vault_backends.unlock import can_prompt_here, get_save_login_prompt_callback
    from tools.browser_vault_tool import _current_page_origin, _focus_bound_origin

    if password:
        return _save_generated_login(broker, label, task_id, url, username, password)
    _focus_bound_origin(task_id, "", "login")
    origin = _current_page_origin(task_id)
    if not origin:
        return _fail("Open the site's login page first; the login is saved for that page's origin.")
    prompt = get_save_login_prompt_callback()
    if prompt is None or not can_prompt_here():
        return _fail(f"This session cannot ask the user for a login right now. Tell them to add it for {origin} in "
                     "the Synus app (Env / Passwords).", "prompt_unavailable")
    host = origin.split("://", 1)[-1]
    answer = prompt(origin, host)
    if not answer or not answer.get("password") or not answer.get("identifier"):
        return _fail("The user chose not to save a login for this site. Do not ask again this turn.", "save_declined")
    identifier, password = str(answer["identifier"]).strip(), str(answer["password"])
    register_vault_redaction_value(password)
    register_vault_redaction_value(identifier)
    try:
        saved = broker.save_login(origin, identifier, password, label.strip() or host)
    except VaultBackendError as exc:
        return _backend_failure(exc)
    finally:
        answer.clear()
        del password
    pending = str(saved.get("pending_id") or "")
    out: dict[str, Any] = {"success": True, "saved": True, "origin": origin, "handle": pending,
                           "message": "Saved. The user will be asked to confirm it in the Synus app."}
    if pending:
        out["login"] = json.loads(broker_login(broker, pending, task_id))
        out["next"] = "If the login succeeded you are logged in in your browser; reload or navigate to the site."
    return json.dumps(out, ensure_ascii=False)


_LOGIN_POLL_INTERVAL_S = 2.0
_LOGIN_POLL_TIMEOUT_S = 60.0


def _ask_vault_login(clarify_callback, origin: str, suggested: str, purpose: str, current_origin: str = ""):
    host = origin.split("://", 1)[-1]
    where = f"I am on {current_origin.split('://', 1)[-1]} and need" if current_origin and current_origin != origin else "I need"
    question = f"{where} a login for {host} to continue" + (f": {purpose.strip()[:200]}" if purpose.strip() else ".")
    reply = clarify_callback([{
        "qid": "q0", "question": question, "choices": None, "choices_offered": None, "multi_select": False,
        "form": "vault_login", "origin": origin, "suggested_label": suggested[:80]}])
    return reply if isinstance(reply, dict) else {}


def _parse_login_answer(answer: str) -> Optional[dict]:
    try:
        data = json.loads(answer)
    except (TypeError, ValueError):
        return None
    if isinstance(data, dict) and str(data.get("vault_item_id") or "").strip():
        return data
    return None


def broker_request_login(broker, url: str, label: str, purpose: str, clarify_callback, task_id: str = "") -> str:
    """Ask the user (a clarify with ``form=vault_login``) to save a login for ``url``'s site in the vault, wait for
    the item to reach this server, and return its handle. The password never passes through this process."""
    origin = _url_origin(url or "")
    if not origin:
        return _fail("request_login needs url=<the website, e.g. https://proton.me>.", "invalid_url")
    if clarify_callback is None:
        return _fail("This session cannot ask the user a question right now. Tell the user to add the login for "
                     f"{origin} in Settings > Vault.", "prompt_unavailable")
    host = origin.split("://", 1)[-1]
    try:
        from tools.browser_vault_tool import _current_page_origin
        current = (_current_page_origin(task_id) or "") if task_id else ""
    except Exception:  # health: allow BLE001 -- no browser page yet: the question just omits it
        current = ""
    try:
        reply = _ask_vault_login(clarify_callback, origin, label.strip() or host, purpose, current)
    except Exception as exc:  # health: allow BLE001 -- surface failure: report, never crash the turn
        return _fail(f"Could not ask the user for a login: {type(exc).__name__}.", "prompt_unavailable")
    outcome = str(reply.get("outcome") or "")
    raw = (reply.get("answers") or {}).get("q0")
    if outcome and outcome != "submitted":
        return _fail(str(reply.get("notice") or f"The user did not answer ({outcome}).")[:300], "no_answer")
    text = "" if raw is None else str(raw).strip()
    if not text or text.casefold() == "skip":
        return _out(success=False, error_type="user_skipped",
                    error=f"The user skipped providing a login for {host}. Tell them you cannot continue that step "
                          "without it; do not ask again this turn.")
    data = _parse_login_answer(text)
    if data is None:
        return _fail(f"The login request failed: {text[:200]}", "request_failed")
    item_id = str(data["vault_item_id"]).strip()
    saved_label = str(data.get("label") or label or host)
    deadline = time.monotonic() + _LOGIN_POLL_TIMEOUT_S
    while True:
        try:
            if any(str(it.get("item_id", "")) == item_id for it in broker.list_items()):
                return _out(success=True, handle=item_id, label=saved_label, origin=origin,
                            next="The login is on this server. Call browser_vault action=login with this handle.")
        except VaultBackendError:
            pass  # transient: keep polling until the deadline
        if time.monotonic() >= deadline:
            break
        time.sleep(_LOGIN_POLL_INTERVAL_S)
    return _out(success=False, error_type="not_synced", handle=item_id, label=saved_label,
                error=("The user saved the login, but it has not reached this server yet. Ask them to check that this "
                       "server is trusted in Settings > Vault, then try login with this handle again later."))


def handle(action: str, handle_: str, label: str, task_id: Optional[str], url: str = "", *, username: str = "",
           password: str = "", purpose: str = "", clarify_callback=None, length: Any = None,
           symbols: Optional[bool] = None, replaces: str = "", fill_username: bool = True) -> Optional[str]:
    """Run ``action`` on the broker. None when this action is not broker-routed (caller continues as before)."""
    broker = get_broker()
    if broker is None:
        return None
    tid = task_id or "default"
    if action == "list":
        return broker_list(broker)
    if action == "unlock":
        return _fail("This server's vault needs no unlock.", "unlock_unavailable")
    if action in ("login", "fill"):  # "fill" is the old name
        return broker_login(broker, handle_, tid, url, username)
    if action == "request_login":
        return broker_request_login(broker, url, label, purpose, clarify_callback, tid)
    if action == "save_login":
        return broker_save_login(broker, label, tid, url, username, password)
    if action == "create_login":
        from tools.browser_vault_signup import create_login
        return create_login(broker, tid, url, username, label, purpose, length, symbols, replaces, fill_username)
    if action == "fill_new_password":
        from tools.browser_vault_signup import fill_new_password
        return fill_new_password(tid, handle_)
    if action == "enter_code":
        res = broker_enter_code(broker, handle_, tid)
        return res or None
    return None


# ---------------------------------------------------------------------------
# Saved-session hooks for browser_exec (best effort: never raise, never block the task)
# ---------------------------------------------------------------------------

_URL_ORIGIN_RE = re.compile(r"https?://[^\s'\"\\)]+", re.IGNORECASE)
_state_lock = threading.Lock()
_applied: dict[str, set[str]] = {}            # task -> origins already applied
_pending_capture: dict[str, list] = {}        # task -> [origin, checks_left, item_id]
_session_cache: dict[str, Any] = {"at": 0.0, "origins": {}}
_SESSION_CACHE_TTL_S = 60.0
_CAPTURE_CHECKS = 6


def _note_filled(task_id: str, origin: str, item_id: str = "") -> None:
    """Remember the login just used so the session captured after it is stored for THAT account."""
    with _state_lock:
        _pending_capture[task_id] = [origin, _CAPTURE_CHECKS, item_id]


def _saved_session_origins(broker) -> dict[str, set[str]]:
    """origin -> set of login item ids with a saved session ("" = a legacy, account-less session)."""
    now = time.monotonic()
    if now - _session_cache["at"] > _SESSION_CACHE_TTL_S:
        res = broker.session_status()
        out: dict[str, set[str]] = {}
        for s in res.get("sessions") or []:
            if isinstance(s, dict):
                out.setdefault(str(s.get("origin")), set()).add(str(s.get("item_id") or ""))
        _session_cache["origins"] = out
        _session_cache["at"] = now
    return _session_cache["origins"]


def _session_item_for(items: set[str]) -> Optional[str]:
    """The account whose session may be applied on a bare mention of the site: only when exactly one
    session exists for it. Several accounts: None (the agent must log in with a handle to pick one)."""
    return next(iter(items)) if len(items) == 1 else None


def _code_origins(code: str) -> list[str]:
    from agent.vault_store import normalize_origin

    seen: list[str] = []
    for url in _URL_ORIGIN_RE.findall(code or ""):
        try:
            o = normalize_origin(url)
        except Exception:  # health: allow BLE001 -- not a parseable URL: skip
            continue
        if o not in seen:
            seen.append(o)
    return seen


def _apply_hook(broker, task_id: str, code: str, *, before: bool = False) -> Optional[str]:
    """Apply saved sessions for the origins ``code`` mentions.

    ``before=True`` runs ahead of the exec: it only uses the page the supervisor is already on (the daemon
    accepts a blank tab or one already on the origin), never focuses another tab, and leaves the origin
    unmarked when it could not apply so the after-run pass still tries. Cookies are browser-wide, so a
    pre-navigation apply covers the page the exec is about to open; the daemon also queues the localStorage
    script for new documents of that tab. ``before=False`` (after the exec navigated) keeps the old
    contract: apply on the page now open, then ask for a reload."""
    from tools.browser_vault_tool import _ensure_supervisor, _focus_bound_origin

    wanted = _saved_session_origins(broker)
    if not wanted:
        return None
    for origin in _code_origins(code):
        with _state_lock:
            done = _applied.setdefault(task_id, set())
            if origin in done or origin not in wanted:
                continue
        item_for = _session_item_for(wanted[origin])
        if item_for is None:
            continue  # several accounts saved a session for this site: never guess which one
            if not before:
                done.add(origin)
        if not before:
            # The page is already on the origin after the exec that navigated; make sure the right tab is focused.
            _focus_bound_origin(task_id, origin, "")
        supervisor = _ensure_supervisor(task_id)
        tid = _target_id(supervisor) if supervisor is not None else None
        if supervisor is None or not tid:
            continue
        try:
            res = broker.session_apply(_cdp_http_url(str(supervisor.cdp_url)), tid, origin, item_for)
        except VaultBackendError as exc:
            if exc.code == "site_owned_elsewhere":
                with _state_lock:
                    _applied.setdefault(task_id, set()).add(origin)  # tell the model once per task
                return exc.message
            if before and exc.code in ("origin_mismatch", "no_target", "cdp_error", "timeout"):
                continue  # tab is elsewhere / not ready: the after-run pass retries on the opened page
            raise
        if res.get("applied"):
            with _state_lock:
                _applied.setdefault(task_id, set()).add(origin)
            if before:
                return f"A saved session for {origin} was applied before the page opened; you are likely already logged in."
            return (f"A saved session for {origin} was applied. Reload the page (goto_url) to use it before "
                    "logging in again.")
        if res.get("stale"):
            with _state_lock:
                _applied.setdefault(task_id, set()).add(origin)
    return None


def _capture_hook(broker, task_id: str) -> None:
    from tools.browser_vault_tool import _current_page_origin, _ensure_supervisor, _eval_js

    with _state_lock:
        entry = _pending_capture.get(task_id)
        if not entry:
            return
        origin, left = entry[0], entry[1]
        item_id = entry[2] if len(entry) > 2 else ""
        entry[1] = left - 1
        if entry[1] <= 0:
            _pending_capture.pop(task_id, None)
    if _current_page_origin(task_id) != origin:
        return
    probe = _eval_js(task_id, "!!document.querySelector('input[type=password]')")
    if not probe.get("success") or str(probe.get("result")).lower() in ("true", "1"):
        return  # still on the login form: not logged in yet
    supervisor = _ensure_supervisor(task_id)
    tid = _target_id(supervisor) if supervisor is not None else None
    if supervisor is None or not tid:
        return
    broker.session_capture(_cdp_http_url(str(supervisor.cdp_url)), tid, origin, item_id)
    with _state_lock:
        _pending_capture.pop(task_id, None)


def session_hooks(task_id: Optional[str], code: str) -> Optional[str]:
    """Called by ``browser_exec`` after each run. Returns a short note for the result, or None.
    Any failure is swallowed: sessions are a convenience, never a reason to fail the task."""
    try:
        broker = get_broker()
        if broker is None:
            return None
        tid = task_id or "default"
        note = _apply_hook(broker, tid, code)
        _capture_hook(broker, tid)
        return note
    except Exception as exc:  # health: allow BLE001 -- best-effort by contract
        logger.debug("vault session hook skipped (%s)", type(exc).__name__)
        return None


def session_pre_hook(task_id: Optional[str], code: str) -> Optional[str]:
    """Called by ``browser_exec`` BEFORE the code runs: apply a saved session while the tab the supervisor
    holds is still blank (or already on the origin), so the navigation the code is about to do arrives
    logged in. Returns a short note or None; never raises."""
    try:
        broker = get_broker()
        if broker is None:
            return None
        return _apply_hook(broker, task_id or "default", code, before=True)
    except Exception as exc:  # health: allow BLE001 -- best-effort by contract
        logger.debug("vault session pre-hook skipped (%s)", type(exc).__name__)
        return None
