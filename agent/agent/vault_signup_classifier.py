"""Signup form classifier for agent-created accounts (``browser_vault`` ``create_login``).

Reuses the login classifier's ``LoginControl`` and fill script. The snapshot is the login inspection
script plus the attributes password managers use to pick and shape a new password: ``minlength``,
``maxlength``, ``pattern`` and Apple's ``passwordrules``. Detection follows the common password-manager
heuristics (Chromium/Bitwarden/KeePassXC): ``autocomplete=new-password`` is authoritative, then two
password inputs in one form, then confirm/repeat naming, then ordinary labels. Values are never read.

Usage::

    nonce = "abc"
    raw = <evaluate build_signup_snapshot_js(nonce) in the page>
    form = classify_signup_form(raw)
    fills = build_signup_fills(form, password, username)
    <evaluate build_signup_fill_js(fills, origin, nonce)>   # same nonce as the snapshot
"""

from __future__ import annotations

import json
import re
from dataclasses import dataclass
from typing import Any, Optional

from agent.vault_login_classifier import (
    _FILL_JS_TEMPLATE,
    _LOGIN_CONTROL_INSPECTION_JS_TEMPLATE,
    LoginControl,
    _normalize_text,
    build_fill_js,
)

_JS_ANCHOR = "      maxLength: element.maxLength > 0 ? element.maxLength : null,\n"
_JS_EXTRA = (
    _JS_ANCHOR
    + "      minLength: element.minLength > 0 ? element.minLength : null,\n"
    + '      pattern: element.getAttribute("pattern"),\n'
    + '      passwordrules: element.getAttribute("passwordrules"),\n'
)
if _JS_ANCHOR not in _LOGIN_CONTROL_INSPECTION_JS_TEMPLATE:  # guards against upstream drift
    raise ImportError("vault_login_classifier inspection script changed; update vault_signup_classifier")

# JS expression template (contains ``__NONCE__``); evaluates to a JSON string of the controls list. Use
# ``build_signup_snapshot_js(nonce)``. Stamps each input ``data-hermes-vault-slot=<nonce>:<index>``,
# which ``build_signup_fill_js`` resolves.
SIGNUP_SNAPSHOT_JS: str = _LOGIN_CONTROL_INSPECTION_JS_TEMPLATE.replace(_JS_ANCHOR, _JS_EXTRA)

# The login fill script already writes with the native setter plus input/change events and only
# touches controls stamped by the matching snapshot. Re-exported unchanged (template; use
# ``build_signup_fill_js``).
SIGNUP_FILL_JS: str = _FILL_JS_TEMPLATE


def build_signup_snapshot_js(nonce: str) -> str:
    return SIGNUP_SNAPSHOT_JS.replace("__NONCE__", json.dumps(nonce))


def build_signup_fill_js(fills: list[dict[str, Any]], expected_origin: str, nonce: str) -> str:
    """JS expression applying ``build_signup_fills`` output; reports only ``{"filled": n}``."""
    return build_fill_js(fills, expected_origin, nonce)


@dataclass(frozen=True)
class SignupField:
    control: LoginControl
    minlength: Optional[int]
    maxlength: Optional[int]
    pattern: Optional[str]
    passwordrules: Optional[str]


@dataclass(frozen=True)
class SignupForm:
    username: Optional[SignupField]
    passwords: list[SignupField]  # new-password field first, then confirm/repeat fields
    form_index: Optional[int]


def _int_or_none(value: Any) -> Optional[int]:
    try:
        n = int(value)
    except (TypeError, ValueError):
        return None
    return n if n > 0 else None


def parse_signup_snapshot(raw: Any) -> list[tuple[LoginControl, dict[str, Any]]]:
    """Parse the snapshot (JSON string or already-decoded list) into ``(control, extras)`` pairs.

    ``extras`` has ``minlength``, ``maxlength``, ``pattern``, ``passwordrules`` (None when absent).
    Malformed input yields an empty list.
    """
    if isinstance(raw, (str, bytes)):
        try:
            raw = json.loads(raw)
        except ValueError:
            return []
    if not isinstance(raw, list):
        return []
    out: list[tuple[LoginControl, dict[str, Any]]] = []
    for item in raw:
        if not isinstance(item, dict):
            continue
        try:
            control = LoginControl.from_dict(item)
        except (TypeError, ValueError):
            continue
        rules = str(item.get("passwordrules") or "").strip()
        extras = {
            "minlength": _int_or_none(item.get("minLength", item.get("minlength"))),
            "maxlength": _int_or_none(item.get("maxLength", item.get("maxlength"))),
            "pattern": str(item["pattern"]) if item.get("pattern") else None,
            "passwordrules": rules or None,
        }
        out.append((control, extras))
    return out


_RE_CONFIRM = re.compile(
    r"confirm|repeat|retype|reenter|again|verify|password2|passwd2|pwd2|pass2|cpassword|cpass|cpwd|"
    r"rpassword|passwordcheck|checkpassword"
)
_RE_OLD = re.compile(r"\b(?:current|old|existing|previous)\b")
_RE_NEWISH = re.compile(r"\b(?:new|create|choose|set|register|sign\s*up|signup)\b")
_RE_NOT_ID = re.compile(
    r"first\s*name|last\s*name|full\s*name|surname|given\s*name|family\s*name|company|organi[sz]ation|"
    r"address|city|zip|postal|state|country|search|coupon|promo|captcha|birth|\bage\b|\bcode\b|otp|\bpin\b"
)


def _text(c: LoginControl) -> str:
    return _normalize_text(" ".join(p for p in (c.name, c.label) if p))


def _squashed(c: LoginControl) -> str:
    return _text(c).replace(" ", "")


def _ac(c: LoginControl) -> list[str]:
    return c.autocomplete.lower().split()


def _is_password_like(c: LoginControl) -> bool:
    if "one-time-code" in _ac(c):
        return False
    return c.type == "password" or "new-password" in _ac(c)


def _is_confirm(c: LoginControl) -> bool:
    return bool(_RE_CONFIRM.search(_squashed(c)))


def _username_score(c: LoginControl) -> int:
    ac = _ac(c)
    if "one-time-code" in ac or "new-password" in ac or "current-password" in ac:
        return 0
    if c.type not in ("text", "email", "tel", ""):
        return 0
    if _is_confirm(c):
        return 0
    if "email" in ac:
        return 101
    if "username" in ac:
        return 100
    if c.type == "email":
        return 90
    text = _text(c)
    if re.search(r"\be[\s-]?mail\b", text) or "email" in _squashed(c):
        return 80
    if re.search(r"user\s*name|username|\blogin\b|\buser\s*id\b|\bhandle\b|\bnickname\b", text):
        return 75
    if c.type == "tel" or "tel" in ac or _RE_NOT_ID.search(text):
        return 0
    if any(t.startswith(("cc-", "address", "given-name", "family-name", "name", "postal", "bday")) for t in ac):
        return 0
    return 5  # plain unlabeled text input: weak fallback


def _group_score(controls: list[LoginControl]) -> int:
    """How signup-like a form's password fields are; 0 means not a signup form."""
    if not controls or all("current-password" in _ac(c) for c in controls):
        return 0
    score = 1
    if any("new-password" in _ac(c) for c in controls):
        score += 100
    if len(controls) >= 2:
        score += 50
    if any(_is_confirm(c) for c in controls):
        score += 20
    if any(_RE_NEWISH.search(_text(c)) for c in controls):
        score += 10
    return score


def _field(pair: tuple[LoginControl, dict[str, Any]]) -> SignupField:
    c, x = pair
    return SignupField(
        control=c,
        minlength=x.get("minlength"),
        maxlength=x.get("maxlength") if x.get("maxlength") is not None else c.max_length,
        pattern=x.get("pattern"),
        passwordrules=x.get("passwordrules"),
    )


def classify_signup_form(snapshot_raw: Any) -> Optional[SignupForm]:
    """Pick the signup form in a snapshot, or None when the page has no usable password field.

    The form with the strongest signup signals wins (``new-password`` autocomplete, two password
    inputs, confirm naming); ties go to the earlier form. Current-password fields are dropped from a
    signup/change-password form, and a form containing only ``current-password`` fields (a plain
    login) is not a signup form.
    """
    parsed = parse_signup_snapshot(snapshot_raw)
    groups: dict[Optional[int], list[tuple[LoginControl, dict[str, Any]]]] = {}
    for pair in parsed:
        groups.setdefault(pair[0].form_index, []).append(pair)

    best_score = 0
    best_key: Optional[int] = None
    best_pw: list[tuple[LoginControl, dict[str, Any]]] = []
    for key, members in groups.items():
        pw = [p for p in members if _is_password_like(p[0])]
        if len(pw) > 1:  # a "current/old password" box beside new-password boxes = change-password form
            kept = [p for p in pw if "current-password" not in _ac(p[0]) and not _RE_OLD.search(_text(p[0]))]
            pw = kept or pw
        score = _group_score([p[0] for p in pw])
        if score > best_score:
            best_score, best_key, best_pw = score, key, pw
    if not best_score:
        return None

    pw = sorted(best_pw, key=lambda p: p[0].index)
    primary = next((p for p in pw if not _is_confirm(p[0])), pw[0])
    ordered = [primary] + [p for p in pw if p is not primary]

    first_pw = pw[0][0].index
    scored = [(_username_score(p[0]), p) for p in groups[best_key]]
    scored = [(s, p) for s, p in scored if s > 0]
    username: Optional[SignupField] = None
    if scored:
        # best score; among equals prefer the field nearest before the first password input
        def rank(sp: tuple[int, tuple[LoginControl, dict[str, Any]]]) -> tuple[int, int]:
            i = sp[1][0].index
            return (sp[0], -(first_pw - i) if i < first_pw else -10_000 - i)

        username = _field(max(scored, key=rank)[1])
    return SignupForm(username=username, passwords=[_field(p) for p in ordered], form_index=best_key)


def build_signup_fills(form: SignupForm, password: str, username: Optional[str]) -> list[dict[str, Any]]:
    """Fill dicts (``{"index", "token", "value"}``) for ``build_signup_fill_js``.

    Every password field (new + confirm) gets ``password`` under token ``new-password``; the username
    field gets ``username`` (token ``email`` or ``username``) when both exist. Empty password -> [].
    """
    if not password or not form.passwords:
        return []
    fills: list[dict[str, Any]] = [
        {"index": f.control.index, "token": "new-password", "value": password} for f in form.passwords
    ]
    if username and form.username is not None:
        c = form.username.control
        token = "email" if (c.type == "email" or "email" in _ac(c)) else "username"
        fills.insert(0, {"index": c.index, "token": token, "value": username})
    return fills
