"""Site-aware, cryptographically secure password generation.

Precedence for the rules a password must satisfy:

1. the page's ``passwordrules`` attribute,
2. a vendored per-site quirk (Apple password-manager-resources, matched on the
   host and its parent domains),
3. the page's ``minlength`` / ``maxlength`` attributes,
4. caller hints (``length``, ``symbols``),
5. the default (24 characters, upper + lower + digit + symbol).

Only the ``secrets`` module is used for randomness. Passwords are never logged.

The ``passwordrules`` parser is a Python port of
``tools/PasswordRulesParser/PasswordRulesParser.js`` from
https://github.com/apple/password-manager-resources

    Copyright (c) 2019 - 2026 Apple Inc. Licensed under MIT License.

    Permission is hereby granted, free of charge, to any person obtaining a copy
    of this software and associated documentation files (the "Software"), to deal
    in the Software without restriction, including without limitation the rights
    to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
    copies of the Software, and to permit persons to whom the Software is
    furnished to do so, subject to the following conditions: The above copyright
    notice and this permission notice shall be included in all copies or
    substantial portions of the Software. THE SOFTWARE IS PROVIDED "AS IS",
    WITHOUT WARRANTY OF ANY KIND.

The vendored data file ``data/password_rules.json`` is Apple's
``quirks/password-rules.json`` (same licence); see
``data/PASSWORD_RULES_README.md``.
"""

from __future__ import annotations

import json
import logging
import re
import secrets
import string
from dataclasses import dataclass
from functools import lru_cache
from pathlib import Path
from typing import Any
from urllib.parse import urlparse

logger = logging.getLogger(__name__)

__all__ = [
    "PasswordPolicy",
    "ParsedRules",
    "parse_password_rules",
    "policy_for",
    "generate_password",
    "describe",
]

DEFAULT_LENGTH = 24
ABS_MIN_LENGTH = 8
ABS_MAX_LENGTH = 64
SAFE_SYMBOLS = "-_.!#%@*+="
PATTERN_ATTEMPTS = 200
MIN_STRONG_LENGTH = 8
MIN_ALPHABET = 10
MAX_PATTERN_LEN = 128
_GEN_ATTEMPTS = 500

_UPPER = string.ascii_uppercase
_LOWER = string.ascii_lowercase
_DIGIT = string.digits
# Apple's "special": the printable ASCII punctuation (and space, which we never emit).
_SPECIAL_FULL = " !\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
_SPECIAL = _SPECIAL_FULL.replace(" ", "")
_ASCII_PRINTABLE = _UPPER + _LOWER + _DIGIT + _SPECIAL

_NAMED = {
    "upper": _UPPER,
    "lower": _LOWER,
    "digit": _DIGIT,
    "special": _SPECIAL,
    "ascii-printable": _ASCII_PRINTABLE,
    "unicode": _ASCII_PRINTABLE,  # we only ever emit ASCII
}

# Built-in subset used only if the vendored JSON is missing or unreadable.
_BUILTIN_QUIRKS: dict[str, dict[str, str]] = {
    "163.com": {"password-rules": "minlength: 6; maxlength: 16;"},
    "1800flowers.com": {
        "password-rules": "minlength: 6; required: lower, upper; required: digit;"
    },
    "access.service.gov.uk": {
        "password-rules": "minlength: 10; required: lower; required: upper; required: digit; required: special;"
    },
    "amazon.com": {
        "password-rules": "minlength: 6; maxlength: 128; required: lower, upper; required: digit; allowed: special;"
    },
}

_DATA_FILE = Path(__file__).resolve().parent / "data" / "password_rules.json"


# --------------------------------------------------------------------------
# Public data type
# --------------------------------------------------------------------------


@dataclass(frozen=True)
class PasswordPolicy:
    """Resolved rules for one password.

    ``required`` holds char-set strings; the password must contain at least one
    character from each. ``allowed`` is every character that may appear.
    ``length`` is the chosen password length (within ``min_length..max_length``).
    """

    min_length: int
    max_length: int
    required: tuple[str, ...]
    allowed: str
    max_consecutive: int | None
    source: str
    length: int = DEFAULT_LENGTH
    weak: bool = False  # page rules forced < MIN_STRONG_LENGTH chars or a < MIN_ALPHABET alphabet


# --------------------------------------------------------------------------
# passwordrules parser (port of Apple's PasswordRulesParser.js)
# --------------------------------------------------------------------------


@dataclass(frozen=True)
class ParsedRules:
    """Canonical result of parsing a ``passwordrules`` string.

    ``required``: one char-set string per ``required:`` rule (at least one char
    from each). ``allowed``: union of allowed + required sets (ascii-printable
    when empty, as in Apple's parser). Sets exclude the space character.
    """

    required: tuple[str, ...] = ()
    allowed: str = ""
    explicit_allowed: bool = False
    max_consecutive: int | None = None
    min_length: int | None = None
    max_length: int | None = None


def _is_ident(c: str) -> bool:
    return ("a" <= c <= "z") or ("A" <= c <= "Z") or c == "-"


def _is_ws(c: str) -> bool:
    return c in " \f\n\r\t"


def _skip_ws(s: str, pos: int) -> int:
    while pos < len(s) and _is_ws(s[pos]):
        pos += 1
    return pos


def _parse_identifier(s: str, pos: int) -> tuple[str, int]:
    start = pos
    while pos < len(s) and _is_ident(s[pos]):
        pos += 1
    return s[start:pos], pos


def _parse_custom_class(s: str, pos: int) -> tuple[list[str] | None, int]:
    """Parse ``[...]``. Returns (chars or None, new position)."""
    n = len(s)
    pos += 1
    if pos >= n:
        return None, pos
    initial = pos
    result: list[str] = []
    while True:
        c = s[pos]
        if not (" " <= c <= "~"):
            pos += 1
        elif c == "-" and pos - initial > 0:
            pos += 1  # '-' only valid as first char
        else:
            result.append(c)
            pos += 1
            if c == "]":
                break
        if pos >= n:
            break

    if (pos < n and s[pos] != "]") or (pos == n and s[pos - 1] == "]"):
        # Over-consumed (as in the reference): drop the last char.
        if result:
            result.pop()
        return result, pos
    if pos < n and s[pos] == "]":
        return result, pos + 1
    return None, pos


def _parse_required_or_allowed(s: str, pos: int) -> tuple[list[str] | None, int]:
    """Parse the value list of required/allowed into one merged char list."""
    n = len(s)
    chars: list[str] = []
    while True:
        if pos < n and _is_ident(s[pos]):
            start = pos
            name, pos = _parse_identifier(s, pos)
            if name.lower() not in _NAMED:
                return None, start
            chars.extend(_NAMED[name.lower()])
        elif pos < n and s[pos] == "[":
            cls, pos = _parse_custom_class(s, pos)
            if cls:
                chars.extend(cls)
        else:
            return None, pos
        pos = _skip_ws(s, pos)
        if pos >= n or s[pos] == ";":
            break
        if s[pos] == ",":
            pos = _skip_ws(s, pos + 1)
            if pos >= n:
                return None, pos
            continue
        return None, pos
    return chars, pos


def _parse_integer(s: str, pos: int) -> tuple[int | None, int]:
    if pos >= len(s) or not ("0" <= s[pos] <= "9"):
        return None, pos
    n = len(s)
    result = 0
    while True:
        result = result * 10 + int(s[pos])
        if result > 2**53 - 1:
            while pos < n and "0" <= s[pos] <= "9":
                pos += 1
            return None, pos
        pos += 1
        if not (pos < n and s[pos] != ";" and "0" <= s[pos] <= "9"):
            break
    pos = _skip_ws(s, pos)
    if pos >= n or s[pos] == ";":
        return result, pos
    return None, pos


_RULE_NAMES = {
    "allowed",
    "max-consecutive",
    "max-repeating",
    "max-sequential",
    "required",
    "minlength",
    "maxlength",
}


def _parse_rules_internal(s: str) -> list[tuple[str, Any]]:
    out: list[tuple[str, Any]] = []
    n = len(s)
    pos = _skip_ws(s, 0)
    while pos < n:
        if not _is_ident(s[pos]):
            return out
        # one rule
        start = pos
        name, pos = _parse_identifier(s, pos)
        value: Any = None
        if name not in _RULE_NAMES:
            pos = start
        elif pos >= n or s[pos] != ":":
            pass
        else:
            pos = _skip_ws(s, pos + 1)
            if pos < n and s[pos] != ";":
                if name in ("allowed", "required"):
                    value, pos = _parse_required_or_allowed(s, pos)
                else:
                    value, pos = _parse_integer(s, pos)
        if name in _RULE_NAMES and value:
            out.append((name, value))

        pos = _skip_ws(s, pos)
        if pos >= n:
            break
        if s[pos] == ";":
            pos = _skip_ws(s, pos + 1)
            continue
        return []  # reference returns null -> treated as no rules
    return out


def _dedupe(chars: Any) -> str:
    seen: dict[str, None] = {}
    for c in chars:
        if c != " ":
            seen.setdefault(c, None)
    return "".join(seen)


def parse_password_rules(text: str | None) -> ParsedRules:
    """Parse an HTML ``passwordrules`` attribute value (Apple's syntax).

    Unrecognised or malformed parts are skipped, as in the reference parser.
    ``max-repeating`` and ``max-sequential`` are parsed but not enforced.
    """
    if not text or not isinstance(text, str):
        return ParsedRules()
    rules = _parse_rules_internal(text)
    required: list[str] = []
    allowed_chars: list[str] = []
    explicit_allowed = False
    max_consec: int | None = None
    min_len = 0
    max_len: int | None = None
    for name, value in rules:
        if name == "max-consecutive":
            max_consec = value if not max_consec else min(value, max_consec)
        elif name == "minlength":
            min_len = max(min_len, value)
        elif name == "maxlength":
            max_len = value if not max_len else min(value, max_len)
        elif name == "required":
            req = _dedupe(value)
            if req:
                required.append(req)
                allowed_chars.extend(req)
        elif name == "allowed":
            explicit_allowed = True
            allowed_chars.extend(value)
    allowed = _dedupe(allowed_chars) or _dedupe(_ASCII_PRINTABLE)
    return ParsedRules(
        required=tuple(required),
        allowed=allowed,
        explicit_allowed=explicit_allowed,
        max_consecutive=max_consec,
        min_length=min_len or None,
        max_length=max_len,
    )


# --------------------------------------------------------------------------
# Site quirks lookup
# --------------------------------------------------------------------------


@lru_cache(maxsize=1)
def _load_quirks() -> dict[str, dict[str, str]]:
    try:
        with open(_DATA_FILE, encoding="utf-8") as fh:
            data = json.load(fh)
        if isinstance(data, dict) and data:
            return {str(k).lower(): v for k, v in data.items() if isinstance(v, dict)}
    except (OSError, ValueError):
        logger.warning("password_rules: vendored data unavailable, using built-in subset")
    return dict(_BUILTIN_QUIRKS)


def _host_of(origin: str) -> str:
    origin = (origin or "").strip()
    if not origin:
        return ""
    try:
        parsed = urlparse(origin if "://" in origin else f"//{origin}")
        return (parsed.hostname or "").lower().rstrip(".")
    except ValueError:
        return ""


def _site_rules(origin: str) -> str | None:
    host = _host_of(origin)
    if not host:
        return None
    quirks = _load_quirks()
    labels = host.split(".")
    for i in range(len(labels) - 1):  # never match a bare TLD
        entry = quirks.get(".".join(labels[i:]))
        if entry:
            rules = entry.get("password-rules")
            if isinstance(rules, str) and rules.strip():
                return rules
    return None


# --------------------------------------------------------------------------
# Policy resolution
# --------------------------------------------------------------------------


def _preferred(chars: str) -> str:
    """Subset of ``chars`` that is alphanumeric or a safe symbol (else all)."""
    pref = "".join(c for c in chars if c.isalnum() and c.isascii() or c in SAFE_SYMBOLS)
    return pref or chars


def _int_or_none(v: Any) -> int | None:
    if isinstance(v, bool):
        return None
    try:
        i = int(v)
    except (TypeError, ValueError):
        return None
    return i if i > 0 else None


def policy_for(
    origin: str,
    passwordrules: str | None = None,
    minlength: int | None = None,
    maxlength: int | None = None,
    pattern: str | None = None,
    length: int | None = None,
    symbols: bool | None = None,
) -> PasswordPolicy:
    """Resolve the policy for ``origin`` (see module docstring for precedence).

    ``pattern`` does not influence the policy; it is applied by
    :func:`generate_password`.
    """
    del pattern  # applied at generation time
    page_min = _int_or_none(minlength)
    page_max = _int_or_none(maxlength)

    parsed = parse_password_rules(passwordrules)
    source = "default"
    if passwordrules and (parsed.required or parsed.explicit_allowed or parsed.min_length
                          or parsed.max_length or parsed.max_consecutive):
        source = "page passwordrules"
    else:
        parsed = ParsedRules()
        site = _site_rules(origin)
        if site:
            parsed = parse_password_rules(site)
            if parsed.required or parsed.explicit_allowed or parsed.min_length \
                    or parsed.max_length or parsed.max_consecutive:
                source = "site rules (apple quirks)"
            else:
                parsed = ParsedRules()
        if source == "default" and (page_min or page_max):
            source = "page minlength/maxlength"
        elif source == "default" and (_int_or_none(length) or symbols is not None):
            source = "caller hints"

    want_symbols = symbols is not False
    has_rule_chars = bool(parsed.required or parsed.explicit_allowed)

    # Character sets
    if has_rule_chars:
        allowed = parsed.allowed
        required = list(parsed.required)
        if symbols is False:
            keep = set("".join(required))
            allowed = "".join(c for c in allowed if c.isalnum() or c in keep)
    else:
        allowed = _UPPER + _LOWER + _DIGIT + (SAFE_SYMBOLS if want_symbols else "")
        required = []
    if not required:
        # No explicit requirement: ask for each default class the alphabet offers.
        classes = [_UPPER, _LOWER, _DIGIT]
        if want_symbols:
            classes.append(_SPECIAL)
        for cls in classes:
            inter = "".join(c for c in allowed if c in cls)
            if inter:
                required.append(inter)

    # Length bounds
    lo = parsed.min_length or 0
    hi = parsed.max_length or ABS_MAX_LENGTH
    if page_min:
        lo = max(lo, page_min)
    if page_max:
        hi = min(hi, page_max)
    hi = max(1, min(hi, ABS_MAX_LENGTH))
    lo = min(max(lo, ABS_MIN_LENGTH), hi)
    hi = max(hi, lo)
    target = _int_or_none(length) or DEFAULT_LENGTH
    target = max(lo, min(target, hi))
    # Room for every required class when the bounds allow it.
    if target < len(required) <= hi:
        target = len(required)

    weak = hi < MIN_STRONG_LENGTH or len(set(allowed)) < MIN_ALPHABET
    return PasswordPolicy(
        weak=weak,
        min_length=lo,
        max_length=hi,
        required=tuple(required),
        allowed=allowed,
        max_consecutive=parsed.max_consecutive,
        source=source,
        length=target,
    )


# --------------------------------------------------------------------------
# Generation
# --------------------------------------------------------------------------


def _shuffle(items: list[str]) -> None:
    for i in range(len(items) - 1, 0, -1):
        j = secrets.randbelow(i + 1)
        items[i], items[j] = items[j], items[i]


def _runs_ok(pw: str, max_consecutive: int | None) -> bool:
    if not max_consecutive:
        return True
    run = 1
    for i in range(1, len(pw)):
        run = run + 1 if pw[i] == pw[i - 1] else 1
        if run > max_consecutive:
            return False
    return True


def _candidate(policy: PasswordPolicy) -> str:
    n = policy.length
    filler = _preferred(policy.allowed)
    chars: list[str] = [secrets.choice(_preferred(req)) for req in policy.required[:n]]
    while len(chars) < n:
        chars.append(secrets.choice(filler))
    _shuffle(chars)
    return "".join(chars)


def _satisfies(pw: str, policy: PasswordPolicy) -> bool:
    return all(any(c in req for c in pw) for req in policy.required) and _runs_ok(
        pw, policy.max_consecutive
    )


def generate_password(origin: str, **kwargs: Any) -> tuple[str, PasswordPolicy]:
    """Generate a password for ``origin``; returns ``(password, policy)``.

    Accepts the same keyword arguments as :func:`policy_for`. If ``pattern`` is
    given the password is regenerated (up to 200 times) until it fully matches;
    an invalid, over-long (>128) or catastrophic-looking regex is ignored. The password is never logged.
    """
    policy = policy_for(origin, **kwargs)
    regex = _safe_pattern(kwargs.get("pattern"))

    attempts = max(_GEN_ATTEMPTS, PATTERN_ATTEMPTS)
    pw = _candidate(policy)
    pattern_tries = 0
    for _ in range(attempts):
        if _satisfies(pw, policy):
            if regex is None:
                return pw, policy
            pattern_tries += 1
            try:
                matched = regex.fullmatch(pw) is not None
            except (re.error, RecursionError):
                matched = True
                regex = None
            if matched:
                return pw, policy
            if pattern_tries >= PATTERN_ATTEMPTS:
                break
        pw = _candidate(policy)
    return pw, policy


def _pattern_is_risky(pattern: str) -> bool:
    """Conservative ReDoS screen: True when a quantified group (``*``, ``+``, ``?``, ``{``) has a body containing
    ``*``, ``+``, ``{``, ``|`` or a backreference. Escapes and ``[...]`` classes are skipped."""
    stack: list[bool] = []  # per open group: body holds a repeat/alternation/backreference
    i, n = 0, len(pattern)
    while i < n:
        c = pattern[i]
        if c == "\\":
            if stack and i + 1 < n and pattern[i + 1].isdigit() and pattern[i + 1] != "0":
                stack[-1] = True
            i += 2
            continue
        if c == "[":
            i += 1
            if i < n and pattern[i] == "^":
                i += 1
            if i < n and pattern[i] == "]":
                i += 1
            while i < n and pattern[i] != "]":
                i += 2 if pattern[i] == "\\" else 1
            i += 1
            continue
        if c == "(":
            stack.append(False)
        elif c == ")":
            if not stack:
                return True  # unbalanced; let nothing odd through
            risky = stack.pop()
            if risky and i + 1 < n and pattern[i + 1] in "*+?{":
                return True
            if stack and risky:
                stack[-1] = True
        elif c in "*+{|" and stack:
            stack[-1] = True
        i += 1
    return False


def _safe_pattern(pattern: Any) -> "re.Pattern[str] | None":
    """Compile the page's ``pattern`` once, or None when it is absent, invalid, too long or catastrophic-looking."""
    if not isinstance(pattern, str) or not pattern or len(pattern) > MAX_PATTERN_LEN:
        return None
    if _pattern_is_risky(pattern):
        logger.debug("ignoring page password pattern: risky shape")
        return None
    try:
        return re.compile(pattern)
    except (re.error, RecursionError):
        return None


def describe(policy: PasswordPolicy) -> str:
    """Human-readable summary of ``policy`` (never includes a password)."""
    if policy.min_length == policy.max_length:
        length = f"{policy.min_length} chars"
    else:
        length = f"{policy.length} chars"
    kinds: list[str] = []
    for req in policy.required:
        if req and set(req) <= set(_UPPER):
            kinds.append("upper")
        elif req and set(req) <= set(_LOWER):
            kinds.append("lower")
        elif req and set(req) <= set(_DIGIT):
            kinds.append("digit")
        elif req and all(c.isalpha() for c in req):
            kinds.append("letter")
        elif req and not any(c.isalnum() for c in req):
            kinds.append("symbol")
        else:
            kinds.append("mixed")
    uniq = list(dict.fromkeys(kinds))
    text = length + (", " + "+".join(uniq) if uniq else "")
    if policy.max_consecutive:
        text += f", max {policy.max_consecutive} repeated in a row"
    return text
