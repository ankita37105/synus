"""SYNUS: ``browser_vault`` actions routed to the server's vault daemon (``synus-vaultd``).

On a Synus server the daemon owns every secret and does the typing itself: this module finds the
login fields on the page (non-secret inspection), then hands the daemon the CDP endpoint, the page's
target id and the selectors. Nothing returned here carries a secret, and error text is fixed text
(``agent.vault_backend``). The model-facing tool schema is unchanged; ``tools/browser_vault_tool.py``
calls ``handle()`` first when a broker is configured and falls back to its own Fernet flow otherwise.

Also holds the saved-session hooks ``browser_exec`` calls (best effort, never raising).
"""

from __future__ import annotations

import json
import logging
import re
import secrets
import threading
import time
from typing import Any, Optional
from urllib.parse import urlsplit

from agent.vault_backend import VaultBackendError, get_broker

logger = logging.getLogger(__name__)

_STAMP_SEL = '[data-hermes-vault-slot="{nonce}:{index}"]'
_STAMP_CLEANUP_JS = ("(() => { const r = []; (function w(x){ r.push(x); for (const e of x.querySelectorAll('*')) "
                     "if (e.shadowRoot) w(e.shadowRoot); })(document); "
                     "r.forEach(x => x.querySelectorAll('[data-hermes-vault-slot]').forEach(n => "
                     "n.removeAttribute('data-hermes-vault-slot'))); return 1; })()")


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


def _page_context(task_id: str, origins: list[str], kind: str) -> Optional[tuple[str, str, str]]:
    """``(cdp_http_url, target_id, page_origin)`` for the tab the daemon should fill, or None.
    Prefers an open tab on one of ``origins`` holding the ``kind`` form, else the current page."""
    from tools.browser_vault_tool import _current_page_origin, _ensure_supervisor, _focus_bound_origin

    for origin in origins:
        _focus_bound_origin(task_id, origin, kind)
    supervisor = _ensure_supervisor(task_id)
    if supervisor is None:
        return None
    page_origin = _current_page_origin(task_id)
    tid = _target_id(supervisor)
    if not page_origin or not tid:
        return None
    return _cdp_http_url(str(supervisor.cdp_url)), tid, page_origin


def _inspect(task_id: str, probe_nonce: str) -> list:
    from agent.vault_login_classifier import LoginControl, build_inspection_js
    from tools.browser_vault_tool import _eval_js, _parse_json_result

    res = _eval_js(task_id, build_inspection_js(probe_nonce))
    raw = _parse_json_result(res.get("result")) if res.get("success") else None
    if isinstance(raw, str):
        raw = _parse_json_result(raw)
    return [LoginControl.from_dict(r) for r in (raw or []) if isinstance(r, dict)]


def _cleanup_stamps(task_id: str) -> None:
    from tools.browser_vault_tool import _eval_js
    try:
        _eval_js(task_id, _STAMP_CLEANUP_JS)
    except Exception:  # health: allow BLE001 -- stamps are inert attributes; cleanup is best effort
        pass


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


def broker_fill(broker, handle: str, task_id: str) -> str:
    from agent.vault_login_classifier import classify_login_control, select_password_fill
    from tools.browser_vault_tool import _identifier_fill

    try:
        item = _find_item(broker, handle)
    except VaultBackendError as exc:
        return _backend_failure(exc)
    if item is None:
        return _fail(f"No vault item with handle {handle!r}. Use browser_vault action=list.")
    if item.get("type") != "login":
        return _fail("Only saved logins can be filled into a page. For an API key or env secret use "
                     "`synus-secrets run --label \"<label>\" -- <command>`.", "unsupported_kind")
    origins = [str(o) for o in (item.get("origins") or [])]
    ctx = _page_context(task_id, origins, "login")
    if ctx is None:
        return _fail("Could not reach the browser page. Open the site's login page with browser_exec first.",
                     "supervisor_required")
    cdp_url, target_id, page_origin = ctx
    if origins and page_origin not in origins:
        return _fail(f"origin mismatch: saved login is for {', '.join(origins)}", "origin_mismatch")

    nonce = secrets.token_hex(8)
    classified = [c for c in (classify_login_control(ctl) for ctl in _inspect(task_id, nonce)) if c is not None]
    if not classified:
        _cleanup_stamps(task_id)
        return _fail("No login form fields were found on the current page.")
    fields_present = set(item.get("fields") or [])
    pw = select_password_fill(classified, "x") if "password" in fields_present else []
    ident = _identifier_fill(classified, pw, "x") if "username" in fields_present else []
    fields = [{"field": "username", "selector": _STAMP_SEL.format(nonce=nonce, index=f["index"]), "clear": True} for f in ident]
    fields += [{"field": "password", "selector": _STAMP_SEL.format(nonce=nonce, index=f["index"]), "clear": True} for f in pw]
    if not fields:
        _cleanup_stamps(task_id)
        return _fail("No fillable field on this page matched the saved login.")
    try:
        res = broker.fill(str(item["item_id"]), cdp_url, target_id, fields)
    except VaultBackendError as exc:
        return _backend_failure(exc, origins)
    finally:
        _cleanup_stamps(task_id)
    _note_filled(task_id, page_origin)
    return fill_tool_result(res, page_origin, fields_present)


def fill_tool_result(res: dict, page_origin: str, fields_present: set) -> str:
    """The model-facing result of one ``fill``. The daemon answers ``{origin, filled:[{field, selector, ok,
    code?}], submitted}`` (PVAULT-NODE 3); this keeps names and flags only and never a value."""
    filled = [f for f in (res.get("filled") or []) if isinstance(f, dict)]
    ok_names = [str(f.get("field")) for f in filled if f.get("ok")]
    failed = [{"field": str(f.get("field")), "reason": str(f.get("code") or "failed")} for f in filled if not f.get("ok")]
    out: dict[str, Any] = {"success": bool(ok_names) and not failed, "filled_fields": len(ok_names), "fields": ok_names,
                           "backend": "synus", "kind": "login", "origin": str(res.get("origin") or page_origin),
                           "submitted": bool(res.get("submitted"))}
    if failed:
        out["failed_fields"] = failed
        out["partial"] = bool(ok_names)
    out["next"] = ("Submit. If the site then asks for a verification code, call browser_vault action=enter_code "
                   "with this handle" + (" (a code will be generated automatically)." if "totp" in fields_present else "."))
    return _out(**out)


def broker_enter_code(broker, handle: str, task_id: str) -> str:
    from agent.vault_login_classifier import classify_otp_controls

    item = None
    if handle:
        try:
            item = _find_item(broker, handle)
        except VaultBackendError as exc:
            return _backend_failure(exc)
    if item is None or "totp" not in (item.get("fields") or []):
        return ""  # caller falls back to asking the user for the code (their own code, not a vault secret)
    origins = [str(o) for o in (item.get("origins") or [])]
    ctx = _page_context(task_id, origins, "otp")
    if ctx is None:
        return _fail("Could not reach the browser page. Open the page with the code field first.", "supervisor_required")
    cdp_url, target_id, page_origin = ctx
    if origins and page_origin not in origins:
        return _fail(f"origin mismatch: saved login is for {', '.join(origins)}", "origin_mismatch")
    nonce = secrets.token_hex(8)
    otp = classify_otp_controls(_inspect(task_id, nonce))
    if not otp:
        _cleanup_stamps(task_id)
        return _fail("No one-time-code field on the current page. If the site wants a passkey, hardware key or an "
                     "approval tap in an app, tell the user to complete it on their device and wait for the page "
                     "to move on.", "no_code_field")
    best = max(otp, key=lambda c: c.score)
    try:
        res = broker.totp_fill(str(item["item_id"]), cdp_url, target_id,
                               _STAMP_SEL.format(nonce=nonce, index=best.control.index))
    except VaultBackendError as exc:
        return _backend_failure(exc, origins)
    finally:
        _cleanup_stamps(task_id)
    return _out(success=bool(res.get("filled")), filled_fields=1 if res.get("filled") else 0, origin=page_origin,
                source="synus", next="Submit the form (many sites auto-submit when the last digit lands).")


def broker_save_login(broker, label: str, task_id: str) -> str:
    from agent.redact import register_vault_redaction_value
    from agent.vault_backends.unlock import can_prompt_here, get_save_login_prompt_callback
    from tools.browser_vault_tool import _current_page_origin, _focus_bound_origin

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
        out["fill"] = json.loads(broker_fill(broker, pending, task_id))
        out["next"] = "Submit the form once the fill succeeded."
    return json.dumps(out, ensure_ascii=False)


def handle(action: str, handle_: str, label: str, task_id: Optional[str]) -> Optional[str]:
    """Run ``action`` on the broker. None when this action is not broker-routed (caller continues as before)."""
    broker = get_broker()
    if broker is None:
        return None
    tid = task_id or "default"
    if action == "list":
        return broker_list(broker)
    if action == "unlock":
        return _fail("This server's vault needs no unlock.", "unlock_unavailable")
    if action == "fill":
        return broker_fill(broker, handle_, tid)
    if action == "save_login":
        return broker_save_login(broker, label, tid)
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
_pending_capture: dict[str, list] = {}        # task -> [origin, checks_left]
_session_cache: dict[str, Any] = {"at": 0.0, "origins": set()}
_SESSION_CACHE_TTL_S = 60.0
_CAPTURE_CHECKS = 6


def _note_filled(task_id: str, origin: str) -> None:
    with _state_lock:
        _pending_capture[task_id] = [origin, _CAPTURE_CHECKS]


def _saved_session_origins(broker) -> set[str]:
    now = time.monotonic()
    if now - _session_cache["at"] > _SESSION_CACHE_TTL_S:
        res = broker.session_status()
        _session_cache["origins"] = {str(s.get("origin")) for s in (res.get("sessions") or []) if isinstance(s, dict)}
        _session_cache["at"] = now
    return _session_cache["origins"]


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
            res = broker.session_apply(_cdp_http_url(str(supervisor.cdp_url)), tid, origin)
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
        origin, left = entry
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
    broker.session_capture(_cdp_http_url(str(supervisor.cdp_url)), tid, origin)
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
