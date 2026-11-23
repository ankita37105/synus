"""Tests for agent.password_rules (passwordrules parser, site quirks, generator)."""

from __future__ import annotations

import re
import string
import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent.parent.parent))

from agent import password_rules as pr
from agent.password_rules import (
    PasswordPolicy,
    describe,
    generate_password,
    parse_password_rules,
    policy_for,
)

UP, LO, DI = string.ascii_uppercase, string.ascii_lowercase, string.digits


def _has(pw: str, chars: str) -> bool:
    return any(c in chars for c in pw)


# ---- parser (Apple spec examples) ------------------------------------------


def test_parse_apple_example():
    r = parse_password_rules(
        "minlength: 8; maxlength: 32; required: lower, upper; required: digit; max-consecutive: 2;"
    )
    assert r.min_length == 8 and r.max_length == 32 and r.max_consecutive == 2
    assert len(r.required) == 2
    assert set(r.required[0]) == set(LO + UP)
    assert set(r.required[1]) == set(DI)


def test_parse_custom_class_and_special():
    r = parse_password_rules("required: upper; required: [-!#]; allowed: lower, digit")
    assert r.required[1] == "-!#"
    assert set(r.allowed) >= set(UP + LO + DI + "-!#")
    assert r.explicit_allowed


def test_parse_dash_only_valid_first_and_bracket():
    assert parse_password_rules("required: [a-c]").required == ("ac",)
    assert parse_password_rules("allowed: [abc]]").allowed == "abc]"


def test_parse_special_excludes_space():
    r = parse_password_rules("required: special")
    assert " " not in r.required[0] and "!" in r.required[0] and "~" in r.required[0]


def test_parse_ascii_printable_and_default_allowed():
    r = parse_password_rules("minlength: 6;")
    assert r.min_length == 6 and r.required == () and set(string.ascii_letters) <= set(r.allowed)
    assert set(parse_password_rules("allowed: ascii-printable").allowed) >= set(UP + LO + DI + "!")


def test_parse_takes_strictest_values():
    r = parse_password_rules(
        "minlength: 8; minlength: 12; maxlength: 30; maxlength: 20; required: digit"
    )
    assert (r.min_length, r.max_length) == (12, 20)
    assert r.required == (DI,)
    # Like the reference parser, an unknown property name voids the whole string.
    assert parse_password_rules("minlength: 8; bogus: 3").min_length is None


@pytest.mark.parametrize("text", [None, "", "   ", "required:", "required: nonsense", ";;;", "minlength: abc"])
def test_parse_garbage_is_empty(text):
    r = parse_password_rules(text)
    assert r.required == () and r.min_length is None and r.max_length is None


# ---- quirks ----------------------------------------------------------------


def test_vendored_data_loaded():
    assert len(pr._load_quirks()) > 100


def test_quirk_lookup_by_parent_domain():
    rules = pr._site_rules("https://accounts.accor.com")
    assert rules and "maxlength: 20" in rules
    p = policy_for("https://login.accounts.accor.com/signup")
    assert p.source == "site rules (apple quirks)"
    assert p.max_length == 20 and p.min_length == 10


def test_unknown_site_is_default():
    p = policy_for("https://no-such-site.invalid")
    assert p.source == "default" and p.length == 24
    assert p.max_consecutive is None
    assert len(p.required) == 4


def test_page_rules_beat_site_quirk():
    p = policy_for("https://accor.com", passwordrules="minlength: 12; maxlength: 14; required: digit")
    assert p.source == "page passwordrules"
    assert p.max_length == 14


def test_builtin_fallback(monkeypatch):
    monkeypatch.setattr(pr, "_DATA_FILE", Path("/nonexistent/x.json"))
    pr._load_quirks.cache_clear()
    try:
        assert "163.com" in pr._load_quirks()
    finally:
        monkeypatch.undo()
        pr._load_quirks.cache_clear()


# ---- policy ----------------------------------------------------------------


def test_clamps_to_8_64():
    assert policy_for("https://x.invalid", length=3).length == 8
    assert policy_for("https://x.invalid", length=500).length == 64
    assert policy_for("https://x.invalid", length=30).length == 30


def test_page_minlength_maxlength():
    p = policy_for("https://x.invalid", minlength=10, maxlength=12)
    assert p.source == "page minlength/maxlength"
    assert (p.min_length, p.max_length) == (10, 12) and 10 <= p.length <= 12


def test_symbols_false_policy():
    p = policy_for("https://x.invalid", symbols=False)
    assert all(c.isalnum() for c in p.allowed) and len(p.required) == 3


def test_describe_has_no_password():
    pw, p = generate_password("https://x.invalid", length=20)
    text = describe(p)
    assert text.startswith("20 chars") and "symbol" in text and pw not in text


# ---- generation ------------------------------------------------------------


def test_default_generation():
    for _ in range(50):
        pw, p = generate_password("https://x.invalid")
        assert len(pw) == 24
        assert _has(pw, UP) and _has(pw, LO) and _has(pw, DI) and _has(pw, pr.SAFE_SYMBOLS)
        assert all(c.isalnum() or c in pr.SAFE_SYMBOLS for c in pw)


def test_required_classes_and_maxlength():
    rules = "minlength: 8; maxlength: 10; required: upper; required: lower; required: digit; required: [!@]"
    for _ in range(100):
        pw, p = generate_password("https://x.invalid", passwordrules=rules, length=40)
        assert 8 <= len(pw) <= 10
        assert _has(pw, UP) and _has(pw, LO) and _has(pw, DI) and _has(pw, "!@")
        assert set(pw) <= set(UP + LO + DI + "!@")


def test_either_or_required_set():
    for _ in range(50):
        pw, _p = generate_password(
            "https://x.invalid", passwordrules="required: lower, upper; required: digit"
        )
        assert _has(pw, LO + UP) and _has(pw, DI)


def test_max_consecutive():
    for _ in range(50):
        pw, p = generate_password(
            "https://x.invalid", passwordrules="allowed: [ab]; required: digit; max-consecutive: 1; minlength: 8"
        )
        assert p.max_consecutive == 1
        assert all(pw[i] != pw[i + 1] for i in range(len(pw) - 1))


def test_pattern_respected():
    pattern = r"[A-Za-z0-9\-_.!#%@*+=]{20,}[0-9]"
    for _ in range(20):
        pw, _p = generate_password("https://x.invalid", pattern=pattern)
        assert re.fullmatch(pattern, pw)


def test_bad_pattern_ignored():
    pw, _p = generate_password("https://x.invalid", pattern="([unclosed")
    assert len(pw) == 24


def test_unmatchable_pattern_returns_after_cap():
    pw, _p = generate_password("https://x.invalid", pattern="^never$")
    assert len(pw) == 24


def test_symbols_false_generation():
    for _ in range(50):
        pw, _p = generate_password("https://x.invalid", symbols=False)
        assert pw.isalnum() and _has(pw, UP) and _has(pw, LO) and _has(pw, DI)


def test_site_quirk_generation():
    for _ in range(30):
        pw, p = generate_password("https://www.accor.com")
        assert 10 <= len(pw) <= 20
        assert _has(pw, UP) and _has(pw, LO) and _has(pw, DI)


def test_unique_passwords():
    assert len({generate_password("https://x.invalid")[0] for _ in range(50)}) == 50


def test_policy_is_frozen():
    p = policy_for("https://x.invalid")
    assert isinstance(p, PasswordPolicy)
    with pytest.raises(Exception):
        p.min_length = 1  # type: ignore[misc]


@pytest.mark.parametrize("pattern", [r"(\w|\w|\w)*~", r"(a+)+$", "a" * 200])
def test_catastrophic_or_long_pattern_ignored_fast(pattern):
    import time

    from agent.password_rules import generate_password

    t0 = time.monotonic()
    pw, policy = generate_password("https://x.example", pattern=pattern)
    assert time.monotonic() - t0 < 1.0
    assert len(pw) >= 8 and pw


def test_safe_pattern_still_applied():
    from agent.password_rules import generate_password

    pw, _ = generate_password("https://x.example", pattern=r"[A-Za-z0-9]{12,20}", length=14, symbols=False)
    assert re.fullmatch(r"[A-Za-z0-9]{12,20}", pw)


def test_weak_flag_when_page_forces_short_password():
    from agent.password_rules import generate_password, policy_for

    assert not policy_for("https://x.example").weak
    pw, policy = generate_password("https://x.example", maxlength=6)
    assert policy.weak and len(pw) == 6
