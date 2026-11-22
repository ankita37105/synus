"""The overlay persona (SOUL.md) must reach the model as written, with one consistent identity.

The system prompt is passed through ``synus_brand.rebrand_text`` once. An earlier SOUL.md said
"You are not Hermes and you were not built by Nous Research", which branding turned into
"You are the Synus agent. You are not Synus and you were not built by Synus" -- a contradiction
that Claude-class models answered with "I'm Claude ..., made by Anthropic. Was that line a test?".
"""

from __future__ import annotations

from pathlib import Path

import synus_brand

SOUL = Path(__file__).resolve().parents[2] / "overlay" / "SOUL.md"


def _rendered(name: str = "maya") -> str:
    return SOUL.read_text(encoding="utf-8").replace("{{AGENT_NAME}}", name)


def test_branding_leaves_the_persona_unchanged(monkeypatch):
    monkeypatch.setenv("SYNUS_BRAND", "1")
    text = _rendered()
    assert synus_brand.rebrand_text(text) == text


def test_persona_never_denies_its_own_name_or_names_a_model(monkeypatch):
    monkeypatch.setenv("SYNUS_BRAND", "1")
    text = synus_brand.rebrand_text(_rendered()).lower()
    assert "you are not" not in text
    for word in ("claude", "anthropic", "qwen", "gpt", "openai", "alibaba"):
        assert word not in text, word
