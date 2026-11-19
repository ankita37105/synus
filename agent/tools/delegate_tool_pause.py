"""Per-subagent pause gate and the run-scoped side channel for subagent control events.

A paused child blocks before its next tool call (a tool already running finishes first) until it is
resumed, stopped or interrupted. Pause state is per child (``set_paused``) plus one per-run flag kept on
the run's root agent (``set_run_paused``), which also holds children spawned while it is in force.

Control events (``subagent.update`` paused/queued/running, and ``subagent.tool`` completions) do not ride
the normal child progress relay: that relay also feeds the TUI, whose event contract has no such events.
They go straight to the root agent's ``tool_progress_callback`` only when that callback opts in with a
truthy ``accepts_subagent_extras`` attribute (the ``/v1/runs`` event callback does).
"""

from __future__ import annotations

import logging
import threading
import time
from typing import Any, Optional

from tools.delegate_tool_registry import _active_subagents, _active_subagents_lock

logger = logging.getLogger(__name__)

_WAIT_SLICE_SECONDS = 0.5
# A paused child makes no progress; keep its activity clock moving so the delegation heartbeat and the
# child_timeout_seconds inactivity budget do not judge it stale while the user holds it.
_TOUCH_EVERY_SECONDS = 5.0
_MAX_PARENT_HOPS = 8

_cond = threading.Condition()
# subagent_id -> True (paused by the user) / False (explicitly resumed: overrides a run-wide pause).
# Absent = follow the run-wide flag.
_state: dict[str, bool] = {}


def set_paused(subagent_id: str, paused: bool) -> bool:
    """Pause or resume one subagent; returns the new state. Wakes any gate waiting on it."""
    if not subagent_id:
        return False
    with _cond:
        _state[subagent_id] = bool(paused)
        _cond.notify_all()
    return bool(paused)


def clear(subagent_id: str) -> None:
    """Forget a subagent's own pause state (it follows the run-wide flag again)."""
    with _cond:
        _state.pop(subagent_id, None)
        _cond.notify_all()


def root_of(agent: Any) -> Any:
    """Topmost ancestor of a child agent (walks the ``_delegate_parent_ref`` weakref chain)."""
    cur = agent
    for _ in range(_MAX_PARENT_HOPS):
        ref = getattr(cur, "_delegate_parent_ref", None)
        parent = ref() if callable(ref) else None
        if parent is None:
            return cur
        cur = parent
    return cur


def set_run_paused(root_agent: Any, paused: bool) -> None:
    """Run-wide pause: every child below ``root_agent`` without its own explicit state is held, including
    children spawned later. The flag lives on the root agent, so it dies with the run."""
    if root_agent is None:
        return
    with _cond:
        try:
            root_agent._synus_all_paused = bool(paused)
        except Exception:  # health: allow BLE001 -- a slotted/frozen test double cannot carry the flag
            logger.debug("cannot set run pause flag on %r", type(root_agent).__name__)
        _cond.notify_all()


def is_run_paused(root_agent: Any) -> bool:
    return getattr(root_agent, "_synus_all_paused", False) is True


def _record(subagent_id: str) -> Optional[dict[str, Any]]:
    with _active_subagents_lock:
        return _active_subagents.get(subagent_id)


def _pause_reason(subagent_id: str, agent: Any) -> Optional[str]:
    """``"paused"`` (held by its own flag), ``"queued"`` (held only by the run-wide flag), or None."""
    with _cond:
        own = _state.get(subagent_id)
    if own is not None:
        return "paused" if own else None
    return "queued" if agent is not None and is_run_paused(root_of(agent)) else None


def is_paused(subagent_id: str) -> bool:
    """True when this live subagent is held at the gate (its own flag or its run's)."""
    if not subagent_id:
        return False
    record = _record(subagent_id)
    agent = record.get("agent") if record else None
    return _pause_reason(subagent_id, agent) is not None


def pause_state(subagent_id: str, agent: Any = None) -> Optional[str]:
    """Public view of ``_pause_reason`` for listings: ``"paused"``, ``"queued"`` or None."""
    if agent is None:
        record = _record(subagent_id)
        agent = record.get("agent") if record else None
    return _pause_reason(subagent_id, agent)


def _identity(subagent_id: str, record: Optional[dict[str, Any]], agent: Any) -> dict[str, Any]:
    out: dict[str, Any] = {"subagent_id": subagent_id}
    if record:
        for key in ("parent_id", "depth", "goal", "model", "delegation_id", "tool_count"):
            if record.get(key) is not None:
                out[key] = record.get(key)
    session_id = getattr(agent, "session_id", None)
    if session_id:
        out["child_session_id"] = str(session_id)
    return out


def emit_extra(subagent_id: str, event_type: str, *, agent: Any = None, tool_name: Optional[str] = None,
               preview: Optional[str] = None, **fields: Any) -> bool:
    """Send one subagent control event straight to the run that owns this child (see module doc).
    False when the root has no opted-in callback (CLI, TUI, Bot Chat): nothing is emitted there."""
    record = _record(subagent_id)
    if agent is None:
        agent = record.get("agent") if record else None
    if agent is None:
        return False
    callback = getattr(root_of(agent), "tool_progress_callback", None)
    if not callable(callback) or not getattr(callback, "accepts_subagent_extras", False):
        return False
    try:
        callback(event_type, tool_name, preview, None, **{**_identity(subagent_id, record, agent), **fields})
        return True
    except Exception:  # health: allow BLE001 -- a UI sink failing must never fail the child's tool call
        logger.debug("subagent extra event %s failed for %s", event_type, subagent_id, exc_info=True)
        return False


def wait_if_paused(agent: Any, task_id: str) -> None:
    """Block (Event.wait in 0.5 s slices) while task_id is a paused subagent; return early on
    the agent's interrupt flag. Emits subagent.update paused/running once per transition.

    ``agent`` may be None (the registry's live child is used). Never blocks the root agent or any
    task id that is not a registered subagent."""
    if not task_id or not isinstance(task_id, str):
        return
    record = _record(task_id)
    if record is None:
        return
    child = record.get("agent") if agent is None else agent
    if child is None or record.get("agent") is not child:
        return  # not this subagent's own agent (e.g. the root running under a colliding id)
    reason = _pause_reason(task_id, child)
    if reason is None:
        return
    emit_extra(task_id, "subagent.update", agent=child, status=reason, paused=True)
    last_touch = 0.0
    while True:
        if getattr(child, "_interrupt_requested", False):
            return  # stopping: subagent.complete reports the outcome, not a "running" blip
        now = time.monotonic()
        if now - last_touch >= _TOUCH_EVERY_SECONDS:
            last_touch = now
            touch = getattr(child, "_touch_activity", None)
            if callable(touch):
                try:
                    touch("paused by the user")
                except Exception:  # health: allow BLE001 -- liveness bookkeeping only
                    logger.debug("touch_activity failed while paused", exc_info=True)
        with _cond:
            _cond.wait(timeout=_WAIT_SLICE_SECONDS)
        next_reason = _pause_reason(task_id, child)
        if next_reason is None:
            if getattr(child, "_interrupt_requested", False):
                return  # released by a stop: no "running" update on the way out
            break
        if next_reason != reason:
            reason = next_reason
            emit_extra(task_id, "subagent.update", agent=child, status=reason, paused=True)
    emit_extra(task_id, "subagent.update", agent=child, status="running", paused=False)
