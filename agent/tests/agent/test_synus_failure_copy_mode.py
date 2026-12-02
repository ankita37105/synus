"""Failed-turn chat copy: Synus web-chat wording under a Synus deployment, CLI hints everywhere else."""
from __future__ import annotations

import re

import pytest

from agent.error_classifier import FailoverReason
from agent.turn_failure_copy import (
    SITE_FAILURE_CODES,
    content_policy_copy,
    exhausted_copy,
    nonretryable_copy,
    site_copy,
    synus_chat_copy,
    synus_mode,
)

CLI_HINT = re.compile(r"/retry|/model|/new\b|/compress|/reasoning|hermes (?:doctor|fallback|setup|model|auth)|`hermes|max_tokens|max_iterations|extra_headers|agent\.log")


class _Classified:
    def __init__(self, reason, is_auth=False):
        self.reason = reason
        self.is_auth = is_auth


@pytest.fixture
def synus(monkeypatch):
    monkeypatch.delenv("SYNUS_BRAND", raising=False)
    monkeypatch.setenv("SYNUS_HOME", "/home/synus/.synus")
    monkeypatch.setenv("SYNUS_TASK_ID", "tk_fixture")
    for k in ("HERMES_PLATFORM", "HERMES_SESSION_PLATFORM", "HERMES_SESSION_SOURCE"):
        monkeypatch.delenv(k, raising=False)


@pytest.fixture
def cli(monkeypatch):
    monkeypatch.delenv("SYNUS_HOME", raising=False)
    monkeypatch.delenv("SYNUS_TASK_ID", raising=False)
    for k in ("HERMES_PLATFORM", "HERMES_SESSION_PLATFORM", "HERMES_SESSION_SOURCE"):
        monkeypatch.delenv(k, raising=False)


def _all_synus_copy():
    from agent import turn_failure_copy as m

    texts = list(m._SYNUS_SITE_COPY.values()) + list(m._SYNUS_NONRETRYABLE_COPY.values())
    texts += list(m._SYNUS_AUTH_COPY.values()) + [m._SYNUS_NONRETRYABLE_DEFAULT_COPY, m._SYNUS_CONTENT_POLICY_NEXT_STEPS]
    return texts


def test_mode_needs_synus_launch_env(cli, monkeypatch):
    assert not synus_mode()
    monkeypatch.setenv("SYNUS_TASK_ID", "tk_1")
    assert synus_mode()
    monkeypatch.setenv("SYNUS_BRAND", "0")
    assert not synus_mode()


def test_synus_copy_has_no_cli_wording():
    for text in _all_synus_copy():
        assert not CLI_HINT.search(text), text


def test_cli_run_keeps_cli_hints(cli):
    assert "/retry" in site_copy("invalid_response", label="X", attempts=3, detail="d")
    assert "/model" in exhausted_copy("rate_limit", label="X", attempts=3, summary="429")
    assert "hermes fallback add" in exhausted_copy("rate_limit", label="X", attempts=3, summary="429")
    assert "/model" in nonretryable_copy(_Classified(FailoverReason.model_not_found), provider="openrouter", model="m", summary="s")
    assert "/new" in content_policy_copy(label="X", summary="s")
    assert synus_chat_copy("truncated", "cli text") == "cli text"


@pytest.mark.parametrize("code", sorted(set(SITE_FAILURE_CODES) & {"context_overflow", "truncated", "invalid_response", "loop_error", "interpreter_shutdown"}))
def test_site_codes_plain_under_synus(synus, code):
    text = site_copy(code, model="m", label="L", attempts=3, detail="d", resume=" (CLI: `hermes --resume x`)")
    assert not CLI_HINT.search(text) and "hermes" not in text.lower()


@pytest.mark.parametrize("code", ["payload_too_large", "compression_disabled", "server_context_rejection", "truncated_unreported",
                                  "stream_dropped_tool_call", "stream_closed_tool_call", "local_processing_error",
                                  "max_iterations_no_summary", "nous_rate_limit"])
def test_one_off_copy_plain_under_synus(synus, code):
    text = site_copy(code, model="m", label="L", detail="d", tokens=10, window=100, limit=5)
    assert text and not CLI_HINT.search(text)


def test_exhausted_copy_points_at_web_controls(synus):
    for reset in (None, 3 * 3600):
        text = exhausted_copy("rate_limit", label="L", attempts=3, summary="429", reset_seconds=reset)
        assert "Retry" in text and "chat options" in text and "Provider said: 429" in text
        assert not CLI_HINT.search(text)


@pytest.mark.parametrize("reason", [r for r in FailoverReason if r != FailoverReason.unknown])
def test_nonretryable_copy_plain_under_synus(synus, reason):
    text = nonretryable_copy(_Classified(reason), provider="custom:synus-hub", model="m", summary="s")
    assert not CLI_HINT.search(text)
    assert "your model keys via Synus" in text


def test_auth_copy_plain_under_synus(synus):
    for provider in ("openrouter", "nous"):
        text = nonretryable_copy(_Classified(FailoverReason.auth, is_auth=True), provider=provider, model="m", summary="s")
        assert "hermes" not in text.lower()


def test_content_policy_copy_under_synus(synus):
    text = content_policy_copy(label="L", summary="s")
    assert "new chat" in text and not CLI_HINT.search(text)


def test_repetition_and_truncation_wording_follow_mode(cli, monkeypatch):
    from agent.turn_truncation import repetition_copy

    assert "/model" in repetition_copy("x", "y", "z")[1]
    monkeypatch.setenv("SYNUS_TASK_ID", "tk_1")
    assert "/model" not in repetition_copy("x", "y", "z")[1]


def test_synus_home_alone_keeps_cli_wording(cli, monkeypatch):
    monkeypatch.setenv("SYNUS_HOME", "/home/dev/.synus")
    assert not synus_mode()
    assert "/retry" in site_copy("invalid_response", label="X", attempts=3, detail="d")


@pytest.mark.parametrize("platform", ["telegram", "discord"])
def test_gateway_surface_keeps_normal_wording_even_with_task_env(synus, monkeypatch, platform):
    monkeypatch.setenv("HERMES_SESSION_PLATFORM", platform)
    assert not synus_mode()
    assert "/retry" in site_copy("invalid_response", label="X", attempts=3, detail="d")


def test_cli_surface_with_synus_home_keeps_cli_wording(cli, monkeypatch):
    monkeypatch.setenv("SYNUS_HOME", "/h")
    monkeypatch.setenv("HERMES_SESSION_SOURCE", "cli")
    assert not synus_mode()


def test_link_run_api_server_surface_is_web_chat(cli, monkeypatch):
    monkeypatch.setenv("SYNUS_HOME", "/h")
    monkeypatch.setenv("HERMES_SESSION_SOURCE", "api_server")
    assert synus_mode()
