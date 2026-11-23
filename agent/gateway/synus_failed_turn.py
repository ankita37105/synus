"""SYNUS: a hub run that failed before any model output leaves no trace in its session.

Upstream (#7100) keeps the user row of a transiently failed turn (and closes it with a failure notice) so
the agent remembers what was asked. Runs from the Synus app (API server, started by synus-link for the
hub) are different: the hub keeps the conversation itself and re-sends the prompt on the next cycle or
retry, so a kept row only duplicates it. On a live mission every failed cycle left its prompt (+ notice)
in the session and the context grew by one prompt per failure. For such runs the agent's turn-start
user row is taken back out (the same soft-delete ``/undo`` uses) and no notice is written.

Only when the turn produced nothing: no assistant row and no tool row in the turn. A turn that ran tools
keeps upstream behaviour (its side effects must stay visible to the next turn).
"""

from __future__ import annotations

import logging
from typing import Any

from gateway.config import Platform

logger = logging.getLogger(__name__)


def is_hub_run(source: Any) -> bool:
    """True for a turn from the API server (on a Synus server only synus-link talks to it)."""
    return getattr(source, "platform", None) == Platform.API_SERVER


def turn_has_output(agent_result: dict) -> bool:
    """Did the failed turn produce any assistant text, tool call or tool result?"""
    from gateway.media_repair import _current_turn_messages
    turn = _current_turn_messages(agent_result.get("messages", []) or [], agent_result.get("history_offset", 0))
    for message in turn:
        role = message.get("role")
        if role == "tool":
            return True
        if role == "assistant" and (message.get("tool_calls") or str(message.get("content") or "").strip()):
            return True
    return False


def should_drop_failed_prompt(source: Any, agent_result: dict) -> bool:
    return is_hub_run(source) and bool(agent_result.get("failed")) and not turn_has_output(agent_result)


async def drop_failed_prompt(store: Any, session_id: str) -> bool:
    """Soft-delete the unanswered user row the agent flushed at turn start. Only when the transcript tail is
    that user row, so an earlier answered turn is never touched. Best effort; True when a row was dropped."""
    try:
        if await store.transcript_tail_role(session_id) != "user":
            return False
        outcome = await store.rewind_session(session_id, 1)
    except Exception:  # health: allow BLE001 -- best effort; a failed turn's teardown must not crash
        logger.debug("could not drop the failed hub prompt in session %s", session_id, exc_info=True)
        return False
    if outcome:
        logger.info("Failed hub run in session %s produced no output: its prompt was not kept "
                    "(the hub re-sends it).", session_id)
        return True
    return False
