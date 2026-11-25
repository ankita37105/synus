"""Phase 7: the bot the user chose for Telegram / Discord / Slack answers as itself."""

from __future__ import annotations

import pytest
import json

from gateway import synus_gateway_bot as gb
from hermes_constants import reset_hermes_home_override, set_hermes_home_override

PROMPT = ("You are Ada (Engineer). Speak as this bot in this conversation.\n"
          "Your job, written by the user:\n  Review pull requests.")


@pytest.fixture
def home(tmp_path):
    token = set_hermes_home_override(tmp_path)
    try:
        yield tmp_path
    finally:
        reset_hermes_home_override(token)


def write_config(home, bots):
    (home / "config.yaml").write_text(json.dumps({"synus": {"gateway_bots": bots}}), encoding="utf-8")


def test_bot_prompt_for_chosen_platform(home):
    write_config(home, {"telegram": {"bot_id": "b1", "name": "Ada", "prompt": PROMPT}})
    text = gb.bot_prompt("telegram")
    assert text.startswith("You are Ada (Engineer).")
    assert "Review pull requests." in text and "telegram" in text
    assert gb.bot_id("telegram") == "b1"
    # a platform with no entry keeps the default agent
    assert gb.bot_prompt("discord") == "" and gb.bot_id("discord") == ""


def test_platform_enum_value_and_case(home):
    from gateway.config import Platform
    write_config(home, {"slack": {"bot_id": "b2", "name": "Bo", "prompt": "You are Bo."}})
    assert gb.bot_id(Platform.SLACK) == "b2"
    assert gb.bot_id("SLACK") == "b2"


def test_non_chat_platforms_are_untouched(home):
    write_config(home, {"api_server": {"bot_id": "b1", "name": "x", "prompt": "You are x."}})
    assert gb.bot_prompt("api_server") == "" and gb.bot_id("local") == ""


@pytest.mark.parametrize("entry", [
    "text", None, {"bot_id": "b1"}, {"prompt": "x"}, {"bot_id": "bad id!", "prompt": "You are x."},
    {"bot_id": "b1", "prompt": "   "}, {"bot_id": 5, "prompt": "You are x."},
])
def test_bad_entries_fall_back_to_default_agent(home, entry):
    write_config(home, {"telegram": entry})
    assert gb.bot_prompt("telegram") == "" and gb.bot_id("telegram") == ""


def test_missing_or_broken_config_is_soft(home):
    assert gb.bot_prompt("telegram") == ""
    (home / "config.yaml").write_text("synus: [not, a, mapping", encoding="utf-8")
    assert gb.bot_prompt("telegram") == "" and gb.bot_id("telegram") == ""


def test_with_bot_prompt_puts_identity_first(home):
    write_config(home, {"discord": {"bot_id": "b1", "name": "Ada", "prompt": PROMPT}})
    out = gb.with_bot_prompt("discord", "Platform notes.")
    assert out.startswith("You are Ada") and out.endswith("Platform notes.")
    assert gb.with_bot_prompt("telegram", "Platform notes.") == "Platform notes."
    assert gb.with_bot_prompt("discord", "").startswith("You are Ada")


def test_config_change_is_picked_up_without_restart(home):
    write_config(home, {"telegram": {"bot_id": "b1", "name": "Ada", "prompt": PROMPT}})
    assert gb.bot_id("telegram") == "b1"
    import os
    import time
    write_config(home, {"telegram": {"bot_id": "b9", "name": "Bo", "prompt": "You are Bo."}})
    later = time.time() + 5
    os.utime(home / "config.yaml", (later, later))
    assert gb.bot_id("telegram") == "b9" and gb.bot_prompt("telegram").startswith("You are Bo.")
    write_config(home, {})
    os.utime(home / "config.yaml", (later + 5, later + 5))
    assert gb.bot_id("telegram") == ""


def test_memory_header_follows_the_session_platform(home, monkeypatch):
    from tools import synus_memory
    write_config(home, {"telegram": {"bot_id": "b1", "name": "Ada", "prompt": PROMPT}})
    monkeypatch.setattr("tools.approval_context._get_session_platform", lambda: "telegram")
    assert synus_memory._gateway_bot_header() == {"X-Synus-Bot": "b1"}
    monkeypatch.setattr("tools.approval_context._get_session_platform", lambda: "discord")
    assert synus_memory._gateway_bot_header() == {}
    monkeypatch.setattr("tools.approval_context._get_session_platform", lambda: "api_server")
    assert synus_memory._gateway_bot_header() == {}
    monkeypatch.setattr("tools.approval_context._get_session_platform", lambda: "")
    assert synus_memory._gateway_bot_header() == {}


def test_combined_ephemeral_prompt_carries_the_bot(home, monkeypatch):
    """The gateway turn path (_combined_ephemeral_prompt) appends the identity for a chat app only."""
    from types import SimpleNamespace
    from gateway.config import Platform
    from gateway.run_turn_runner import TurnRunner  # noqa: F401  (import guard: the hook lives here)
    write_config(home, {"telegram": {"bot_id": "b1", "name": "Ada", "prompt": PROMPT}})

    def combined(platform):
        ctx = SimpleNamespace(context_prompt="Context.", channel_prompt="", source=SimpleNamespace(
            platform=platform, chat_id="1", thread_id=None, parent_chat_id=None))
        runner = SimpleNamespace(_get_system_prompt_for_channel=lambda *a, **k: "")
        return TurnRunner._combined_ephemeral_prompt(SimpleNamespace(_ctx=ctx, _runner=runner))

    assert combined(Platform.TELEGRAM).startswith("You are Ada (Engineer).")
    assert combined(Platform.TELEGRAM).endswith("Context.")
    assert combined(Platform.DISCORD) == "Context."
