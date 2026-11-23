"""SYNUS: ``browser_vault`` actions ``create_login`` and ``fill_new_password`` (docs/specs/AGENT-SIGNUP.md 1-2).

``create_login`` signs up on the page the agent is on with a password the tool generates: the model never sees it.
Order is fixed: origin check, snapshot + classify the form (no password field: nothing is saved), generate,
register redaction, save to the server vault (``broker.save_login``), fill the page, cache the password in memory
for ``fill_new_password``. Every result is secret-free JSON.
"""

from __future__ import annotations

import json
import logging
import secrets
import threading
import time
from typing import Any, Optional

from agent.vault_backend import VaultBackendError

logger = logging.getLogger(__name__)

CACHE_TTL_S = 30 * 60
_MAX_PURPOSE = 200

# task_id -> {handle: (password, origin, expires_at_monotonic)}; memory only, never written anywhere.
_cache: dict[str, dict[str, tuple[str, str, float]]] = {}
_signup_ids: dict[str, dict[str, str]] = {}   # task_id -> {handle: signup_id}
_lock = threading.Lock()


def _out(**kw: Any) -> str:
    return json.dumps(kw, ensure_ascii=False)


def _fail(error: str, error_type: str = "", **extra: Any) -> str:
    return _out(success=False, **({"error_type": error_type} if error_type else {}), error=error, **extra)


def _now() -> float:
    return time.monotonic()


# ---------------------------------------------------------------------------
# Cache
# ---------------------------------------------------------------------------

def _remember(task_id: str, handle: str, password: str, origin: str, signup_id: str) -> None:
    now = _now()
    with _lock:
        for tid in list(_cache):  # drop every expired entry, any task
            for h in [h for h, (_, _, exp) in _cache[tid].items() if exp <= now]:
                _cache[tid].pop(h, None)
                _signup_ids.get(tid, {}).pop(h, None)
            if not _cache[tid]:
                _cache.pop(tid, None)
        _cache.setdefault(task_id, {})[handle] = (password, origin, now + CACHE_TTL_S)
        _signup_ids.setdefault(task_id, {})[handle] = signup_id


def _recall(task_id: str, handle: str) -> Optional[tuple[str, str]]:
    """``(password, origin)`` while unexpired, else None (an expired entry is dropped)."""
    with _lock:
        entry = _cache.get(task_id, {}).get(handle)
        if entry is None:
            return None
        if entry[2] <= _now():
            _cache[task_id].pop(handle, None)
            _signup_ids.get(task_id, {}).pop(handle, None)
            return None
        return entry[0], entry[1]


def _signup_id_of(task_id: str, handle: str) -> str:
    with _lock:
        return _signup_ids.get(task_id, {}).get(handle, "")


# ---------------------------------------------------------------------------
# Page access (reuses the vault tool's CDP helpers)
# ---------------------------------------------------------------------------

def _page_origin(task_id: str, url: str) -> tuple[str, Optional[str]]:
    """``(origin, None)`` for the page the agent is on, or ``("", failure_json)``. Same checks as
    ``_save_generated_login``: a signup is only done for the site the browser is on."""
    from tools.browser_vault_broker import _url_origin
    from tools.browser_vault_tool import _current_page_origin, _focus_bound_origin

    _focus_bound_origin(task_id, "", "login")
    origin = _current_page_origin(task_id)
    if not origin:
        return "", _fail("Open the signup page in the browser first; the login is saved for the page's origin.",
                         "origin_mismatch")
    if url and _url_origin(url) != origin:
        return "", _fail(f"The current page is {origin}, not {_url_origin(url) or url}. A generated password is saved "
                         "only for the site the browser is on.", "origin_mismatch")
    return origin, None


def _snapshot_form(task_id: str):
    """``(SignupForm | None, nonce)``: the signup form on the current page. The nonce stamps this snapshot's
    controls; the fill that follows must use the same one."""
    from agent.vault_signup_classifier import build_signup_snapshot_js, classify_signup_form
    from tools.browser_vault_tool import _eval_js, _parse_json_result

    nonce = secrets.token_hex(8)
    res = _eval_js(task_id, build_signup_snapshot_js(nonce))
    if not isinstance(res, dict) or not res.get("success"):
        logger.debug("signup snapshot failed (details withheld)")
        return None, nonce
    raw = _parse_json_result(res.get("result"))
    if isinstance(raw, str):
        raw = _parse_json_result(raw)
    if not isinstance(raw, list):
        return None, nonce
    try:
        return classify_signup_form(raw), nonce
    except Exception:  # page-shaped input; never let its content reach the result
        logger.debug("signup snapshot not classifiable (details withheld)")
        return None, nonce


def _write_fills(task_id: str, fills: list[dict[str, Any]], origin: str, nonce: str) -> tuple[int, str]:
    """Run the fill over the supervisor socket (the script asserts ``origin`` before writing). ``(filled_count,
    error_text)``; the text is fixed, never a value."""
    from agent.vault_signup_classifier import build_signup_fill_js
    from tools.browser_vault_tool import _eval_js_secret, _parse_json_result

    res = _eval_js_secret(task_id, build_signup_fill_js(fills, origin, nonce))
    if not isinstance(res, dict) or not res.get("success"):
        logger.debug("signup fill failed (details withheld)")
        return 0, "The browser could not run the fill."
    parsed = _parse_json_result(res.get("result"))
    if isinstance(parsed, str):
        parsed = _parse_json_result(parsed)
    if not isinstance(parsed, dict):
        return 0, "The page returned no fill result."
    if parsed.get("refused") == "origin_changed":
        return 0, "The page navigated before the form could be filled. Nothing was written."
    filled = parsed.get("filled")
    if isinstance(filled, bool) or not isinstance(filled, int) or filled < 0:
        return 0, "The page returned no fill result."
    return min(filled, len(fills)), ""


def _password_fills(form, password: str, username: str) -> list[dict[str, Any]]:
    from agent.vault_signup_classifier import build_signup_fills

    return [f for f in build_signup_fills(form, password, username) if f.get("value") not in (None, "")]


def _count_filled(total: int, n_pw: int, has_user: bool) -> tuple[int, bool]:
    pw = min(n_pw, total)
    return pw, bool(has_user and total - pw >= 1)


# ---------------------------------------------------------------------------
# create_login
# ---------------------------------------------------------------------------

def _default_label(broker, origin: str, username: str) -> str:
    host = origin.split("://", 1)[-1]
    try:
        items = broker.list_items()
    except VaultBackendError:
        return host
    for it in items:
        if it.get("type", "login") == "login" and origin in [str(o) for o in (it.get("origins") or [])]:
            return f"{host} - {username}"
    return host


def _clean_length(length: Any) -> Optional[int]:
    try:
        n = int(length)
    except (TypeError, ValueError):
        return None
    return min(64, max(8, n))


def create_login(broker, task_id: str, url: str = "", username: str = "", label: str = "", purpose: str = "",
                 length: Any = None, symbols: Optional[bool] = None, replaces: str = "",
                 fill_username: bool = True) -> str:
    """Sign up on the current page with a vault-generated password. Never returns the password."""
    from agent.password_rules import describe, generate_password
    from agent.redact import register_vault_redaction_value

    identifier = (username or "").strip()
    if not identifier:
        return _fail("create_login needs username = the email or username to sign up with.", "username_required")
    origin, failure = _page_origin(task_id, (url or "").strip())
    if failure:
        return failure
    form, nonce = _snapshot_form(task_id)
    if form is None or not form.passwords:
        return _fail("No new-password field on the current page. Open the signup form (or its password step) first; "
                     "nothing was saved.", "no_password_field")

    password, policy = generate_password(
        origin,
        passwordrules=next((f.passwordrules for f in form.passwords if f.passwordrules), None),
        minlength=max([f.minlength for f in form.passwords if f.minlength] or [0]) or None,
        maxlength=min([f.maxlength for f in form.passwords if f.maxlength] or [0]) or None,
        pattern=next((f.pattern for f in form.passwords if f.pattern), None),
        length=_clean_length(length), symbols=symbols)
    # Redaction first: from here on the password must never survive in any tool output or log. The username is
    # not secret, so it is not registered (it would evict passwords from the bounded list).
    register_vault_redaction_value(password)

    replaces = (replaces or "").strip()
    notes = (purpose or "").strip()[:_MAX_PURPOSE]
    chosen_label = (label or "").strip() or _default_label(broker, origin, identifier)
    try:
        saved = broker.save_login(origin, identifier, password, chosen_label,
                                  replaces=replaces, signup=True, notes=notes)
    except VaultBackendError as exc:
        from tools.browser_vault_broker import _backend_failure
        return _backend_failure(exc)
    handle = str(saved.get("pending_id") or "")
    if handle:
        _remember(task_id, handle, password, origin, str(saved.get("signup_id") or _signup_id_of(task_id, replaces)))

    fills = _password_fills(form, password, identifier if fill_username else "")
    total, fill_error = _write_fills(task_id, fills, origin, nonce) if fills else (0, "nothing to fill")
    n_pw = sum(1 for f in fills if f.get("value") == password)
    pw_n, user_ok = _count_filled(total, n_pw, bool(fill_username and len(fills) > n_pw))
    del password
    out: dict[str, Any] = {
        "success": True, "saved": True, "handle": handle, "origin": origin, "username": identifier,
        "label": chosen_label, "filled": {"passwords": pw_n, "username": user_ok}, "rules_used": describe(policy)}
    if getattr(policy, "weak", False):
        out["warning"] = f"the site limits passwords to {policy.max_length} characters"
    if fill_error:
        out["fill_error"] = fill_error
        out["next"] = ("The new login is saved but the form was not filled. Call browser_vault action=fill_new_password "
                       f"handle={handle} on the signup page. Never type or echo the password.")
    else:
        out["next"] = ("The password is typed into the form and saved to the vault; submit the form and continue. If the "
                       f"site rejects the password, call create_login again with replaces={handle}. If the site wants an "
                       "emailed code or link, read it from the mailbox. Never echo the password.")
    return _out(**out)


# ---------------------------------------------------------------------------
# fill_new_password
# ---------------------------------------------------------------------------

def fill_new_password(task_id: str, handle: str = "") -> str:
    """Refill the password ``create_login`` generated for ``handle`` into the current page (same origin only)."""
    from agent.redact import register_vault_redaction_value

    handle = (handle or "").strip()
    cached = _recall(task_id, handle) if handle else None
    if cached is None:
        return _fail("That password is no longer held in memory (30 minutes passed or the agent restarted). Use "
                     "browser_vault action=login with this handle instead.", "expired")
    password, saved_origin = cached
    origin, failure = _page_origin(task_id, "")
    if failure:
        return failure
    if origin != saved_origin:
        return _fail(f"The current page is {origin}, but this login was created for {saved_origin}. Nothing was written.",
                     "origin_mismatch")
    form, nonce = _snapshot_form(task_id)
    if form is None or not form.passwords:
        return _fail("No new-password field on the current page.", "no_password_field")
    register_vault_redaction_value(password)
    fills = _password_fills(form, password, "")
    total, fill_error = _write_fills(task_id, fills, origin, nonce) if fills else (0, "nothing to fill")
    del password
    if fill_error:
        return _fail(fill_error, "fill_failed")
    return _out(success=True, handle=handle, origin=origin, filled={"passwords": total},
                next="The password is typed into the form. Submit it and continue. Never echo the password.")
