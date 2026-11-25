"""Which Synus bot answers on a chat app (Phase 7).

Telegram, Discord and Slack run inside this gateway; their messages never go through the hub's
``/v1/runs`` path, so they carry no ``run.bot``. The hub pushes the bot the user chose for each
chat app as the config key ``synus.gateway_bots`` (synus-link renders it; contract in
``link/internal/link/gatewaybots.go``)::

    synus:
      gateway_bots:
        telegram: {bot_id: "<hub bot id>", name: "Ada", prompt: "You are Ada. ..."}

``prompt`` is the same identity block a hub run gets (name, the user's job text and rules, each
fenced as user policy). The gateway appends it to the session's ephemeral system prompt
(``gateway/run_turn_runner.py::_combined_ephemeral_prompt``); the memory tools send ``bot_id`` as
``X-Synus-Bot`` so the hub scopes memory to that bot (``tools/synus_memory.py``).

A chat app without an entry answers as the server's own default agent, as before. Every function
fails soft: a bad config never breaks a chat turn.
"""
from __future__ import annotations

import logging
import re
from typing import Any, Optional

logger = logging.getLogger(__name__)

# The chat apps the hub can choose a bot for (engine-go contracts.GatewayPlatforms).
PLATFORMS = frozenset({"telegram", "discord", "slack"})
_BOT_ID = re.compile(r"^[A-Za-z0-9_.:-]{1,128}$")
_MAX_PROMPT = 64 * 1024


def _entry(platform: Any) -> Optional[dict]:
    name = str(getattr(platform, "value", platform) or "").strip().lower()
    if name not in PLATFORMS:
        return None
    try:
        from hermes_cli.config import load_config_readonly
        synus = (load_config_readonly() or {}).get("synus")
        bots = synus.get("gateway_bots") if isinstance(synus, dict) else None
        entry = bots.get(name) if isinstance(bots, dict) else None
    except Exception:
        logger.debug("synus gateway bot: could not read config", exc_info=True)
        return None
    if not isinstance(entry, dict):
        return None
    bot_id = entry.get("bot_id")
    prompt = entry.get("prompt")
    if not isinstance(bot_id, str) or not _BOT_ID.match(bot_id) or not isinstance(prompt, str) or not prompt.strip():
        return None
    return {"bot_id": bot_id, "name": str(entry.get("name") or ""), "prompt": prompt[:_MAX_PROMPT]}


def bot_prompt(platform: Any) -> str:
    """The identity block of the bot that answers on ``platform`` ('' = the default agent)."""
    entry = _entry(platform)
    if not entry:
        return ""
    return (entry["prompt"].strip() + "\n\nThis conversation happens in a chat app ("
            + str(getattr(platform, "value", platform)).strip().lower() + "); answer as this bot.")


def bot_id(platform: Any) -> str:
    """The hub id of the bot that answers on ``platform`` ('' = the default agent)."""
    entry = _entry(platform)
    return entry["bot_id"] if entry else ""


def with_bot_prompt(platform: Any, combined: str) -> str:
    """``combined`` (the turn's ephemeral system prompt) with the chat app's bot identity first."""
    block = bot_prompt(platform)
    if not block:
        return combined
    return (block + "\n\n" + combined).strip() if combined else block
