"""Fast pickup of a mid-turn steer while a model call is stuck waiting for its first output.

A steer is delivered before the next API call (``turn_iteration_prep``), so a call that sits for minutes
without a single streamed chunk keeps the user's message waiting for all of it. While a steer is buffered,
a small watcher aborts such a call once it has been silent for ``agent.steer_abort_after_seconds`` and
lets the loop re-issue it: the abort rides the active-turn redirect restart (request cancelled, iteration
budget refunded, restart cap applied, turn not ended) with a sentinel instead of correction text, so the
pre-API drain injects the steer into the re-issued call. Never aborts once any chunk arrived (tokens or a
tool call being emitted), never in the middle of tool execution, never when the steer could not be injected
(no tool result at the tail), and never counts toward the stale-stream strikes.
"""
from __future__ import annotations

import logging
import threading
import time
from typing import Optional

from tools.interrupt import set_interrupt as _set_interrupt

logger = logging.getLogger("run_agent")

STEER_ABORT_SENTINEL = "\x00steer-abort\x00"
_REDIRECT_HEADER = "[Additional user correction]\n"
# Only transports whose stream path stamps ``agent._model_chunk_seen`` per chunk: elsewhere silence is
# unobservable and an abort could cut a live stream.
_ABORTABLE_API_MODES = frozenset({"chat_completions", "anthropic_messages", "codex_responses"})
_POLL_SECONDS = 1.0
_WATCH_MAX_SECONDS = 900.0
DEFAULT_STEER_ABORT_SECONDS = 20.0


def steer_abort_threshold() -> float:
    """``agent.steer_abort_after_seconds`` (seconds of silence; 0 or invalid = off)."""
    from hermes_cli.config import load_config_readonly
    cfg = load_config_readonly()
    section = cfg.get("agent") if isinstance(cfg, dict) else None
    value = section.get("steer_abort_after_seconds", DEFAULT_STEER_ABORT_SECONDS) if isinstance(section, dict) \
        else DEFAULT_STEER_ABORT_SECONDS
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return 0.0
    return max(float(value), 0.0)


def strip_steer_abort(text: Optional[str]) -> Optional[str]:
    """The pending-redirect text without the abort sentinel (and the header ``redirect()`` joins a real
    correction with), ``None`` when only the sentinel was pending."""
    if not text or STEER_ABORT_SENTINEL not in text:
        return text
    rest = text.replace(STEER_ABORT_SENTINEL, "", 1).strip()
    if rest.startswith(_REDIRECT_HEADER):
        rest = rest[len(_REDIRECT_HEADER):]
    return rest.strip() or None


def note_model_request_start(agent) -> None:
    """A model request begins (caller holds the redirect bracket): silence is measured from here."""
    agent._model_request_started_at = time.time()
    agent._model_chunk_seen = False


def arm_steer_abort(agent) -> None:
    """Start the watcher for the steer just buffered (one per agent; it ends when the buffer drains)."""
    from agent.interrupt_control import _ic_lock

    seconds = steer_abort_threshold()
    if seconds <= 0 or getattr(agent, "api_mode", None) not in _ABORTABLE_API_MODES:
        return
    with _ic_lock(agent, "_pending_steer_lock"):
        if vars(agent).get("_steer_abort_armed"):
            return
        agent._steer_abort_armed = True
    threading.Thread(target=_watch, args=(agent, seconds), daemon=True, name="steer-abort").start()


def _watch(agent, seconds: float) -> None:
    from agent.interrupt_control import _ic_lock, _steer_parts

    deadline = time.monotonic() + _WATCH_MAX_SECONDS
    while True:
        time.sleep(_POLL_SECONDS)
        with _ic_lock(agent, "_pending_steer_lock"):
            done = not _steer_parts(agent) or time.monotonic() > deadline
            if done:
                agent._steer_abort_armed = False
                return
        if abort_silent_model_wait(agent, seconds):
            with _ic_lock(agent, "_pending_steer_lock"):
                agent._steer_abort_armed = False
            return


def _tail_is_tool_result(agent) -> bool:
    messages = vars(agent).get("_live_messages")
    return bool(messages) and isinstance(messages[-1], dict) and messages[-1].get("role") == "tool"


def abort_silent_model_wait(agent, seconds: float) -> bool:
    """Cancel the in-flight model request when it has produced nothing for ``seconds``; True when armed."""
    from agent.interrupt_control import _ic_abort_active_request, _ic_codex_method, _ic_lock

    active = getattr(agent, "_model_request_active", None)
    with _ic_lock(agent, "_pending_redirect_lock"):
        started = vars(agent).get("_model_request_started_at")
        if (active is None or not active.is_set() or started is None or getattr(agent, "_model_chunk_seen", False)
                or time.time() - started < seconds or agent._interrupt_requested
                or agent._pending_redirect or getattr(agent, "_executing_tools", False)
                or _ic_codex_method(agent, "request_steer") is not None or not _tail_is_tool_result(agent)):
            return False
        agent._steer_abort_in_flight = True
        agent._pending_redirect = STEER_ABORT_SENTINEL
        agent._interrupt_requested = True
        agent._interrupt_message = None
    logger.info("Steer waiting: aborting model request silent for %.0fs to re-issue it with the message",
                time.time() - started)
    thread_id = getattr(agent, "_execution_thread_id", None)
    if thread_id is not None:
        _set_interrupt(True, thread_id)
        agent._interrupt_thread_signal_pending = False
    else:
        agent._interrupt_thread_signal_pending = True
    _ic_abort_active_request(agent, "steer_abort", "Failed to abort request for steer")
    return True
