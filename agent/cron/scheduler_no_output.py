"""No-output watchdog for cron runs.

The inactivity watchdog (``scheduler_liveness``) measures time since ANY agent activity, and every API
attempt, retry and stream-stall heartbeat counts as activity. A run whose provider never answers
usefully (a live Synus server ran 29 min / 13 API calls with no text and no tool call) therefore never
looked idle. This watchdog measures time since the last PRODUCTIVE signal instead: a tool starting or
finishing (a reply ends the run, so text alone never needs a clock). A tool that is still running counts as productive (the inactivity
watchdog bounds a hung tool), so a long build never trips it.

``cron.no_output_timeout_seconds`` (config.yaml): default 600, ``0`` disables.
"""

from __future__ import annotations

import logging
import threading
import time
from typing import Any, Callable

logger = logging.getLogger(__name__)

DEFAULT_NO_OUTPUT_SECONDS = 600.0


class OutputClock:
    """Monotonic stamp of the run's last productive signal."""

    def __init__(self) -> None:
        self._last = time.monotonic()

    def touch(self, *_args: Any, **_kwargs: Any) -> None:
        self._last = time.monotonic()

    def silent_seconds(self) -> float:
        return time.monotonic() - self._last


def no_output_limit_seconds() -> float:
    """``cron.no_output_timeout_seconds`` from the bound home's config; bad input = default, 0 = off."""
    try:
        from hermes_cli.config import load_config_readonly
        cron_cfg = (load_config_readonly() or {}).get("cron")
        raw = cron_cfg.get("no_output_timeout_seconds") if isinstance(cron_cfg, dict) else None
    except Exception:
        return DEFAULT_NO_OUTPUT_SECONDS
    if raw is None or isinstance(raw, bool):
        return DEFAULT_NO_OUTPUT_SECONDS
    try:
        return max(0.0, float(raw))
    except (TypeError, ValueError):
        logger.warning("Invalid cron.no_output_timeout_seconds=%r; using default %.0fs", raw, DEFAULT_NO_OUTPUT_SECONDS)
        return DEFAULT_NO_OUTPUT_SECONDS


def attach_output_clock(agent: Any) -> OutputClock:
    """Hook the clock onto the agent's tool start/complete callbacks, keeping any callback already set."""
    clock = OutputClock()
    for name in ("tool_start_callback", "tool_complete_callback"):
        existing = getattr(agent, name, None)
        setattr(agent, name, _chained(clock, existing))
    return clock


def _chained(clock: OutputClock, existing: Callable[..., Any] | None) -> Callable[..., Any]:
    def callback(*args: Any, **kwargs: Any) -> Any:
        clock.touch()
        return existing(*args, **kwargs) if existing is not None else None
    return callback


def no_output_watchdog_loop(
    *, silent_seconds: Callable[[], float], tool_running: Callable[[], bool], limit_s: float,
    poll_s: float, stop: threading.Event, future_done: Callable[[], bool],
) -> bool:
    """Poll until the run has been silent for ``limit_s`` (-> True), stop, or the future ends (-> False)."""
    while not stop.wait(poll_s):
        if future_done():
            return False
        try:
            if not tool_running() and silent_seconds() >= limit_s:
                return True
        except Exception:
            continue
    return False
