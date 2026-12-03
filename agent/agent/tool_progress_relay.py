"""Live progress from inside a running tool call (MCP ``notifications/progress``) onto the agent's
``tool_progress_callback`` as ``tool.progress`` events.

The executor binds a relay for each dispatched call (``bound_tool_progress``); a tool reads it on its
own thread with ``current_tool_progress()`` and may invoke the result from any thread (the MCP client
fires it on the MCP event loop). Emission is throttled per call so a chatty server cannot flood the
UI; the first update and the one reaching ``total`` always pass.
"""

from __future__ import annotations

import contextlib
import contextvars
import logging
import threading
import time
from typing import Callable, Iterator, Optional

logger = logging.getLogger(__name__)

TOOL_PROGRESS_EVENT = "tool.progress"
_MIN_INTERVAL_S = 0.5

ProgressReporter = Callable[[float, Optional[float], Optional[str]], None]
_current: contextvars.ContextVar[Optional[ProgressReporter]] = contextvars.ContextVar("tool_progress_reporter", default=None)


def _reporter(callback, tool_name: str, tool_call_id: str) -> ProgressReporter:
    lock = threading.Lock()
    last = [0.0]

    def report(progress: float, total: Optional[float] = None, message: Optional[str] = None) -> None:
        done = total is not None and total > 0 and progress >= total
        now = time.monotonic()
        with lock:
            if last[0] and not done and now - last[0] < _MIN_INTERVAL_S:
                return
            last[0] = now
        percent = round(min(max(progress / total, 0.0), 1.0) * 100) if total else None
        try:
            callback(TOOL_PROGRESS_EVENT, tool_name, message or None, None, tool_call_id=tool_call_id,
                     progress=float(progress), total=None if total is None else float(total), percent=percent)
        except Exception:  # health: allow BLE001 -- a UI sink failing must never fail the tool call
            logger.debug("tool.progress callback failed for %s", tool_name, exc_info=True)
    return report


@contextlib.contextmanager
def bound_tool_progress(callback, tool_name: str, tool_call_id: str) -> Iterator[None]:
    """Bind this call's relay for the block (no-op when the agent has no progress callback)."""
    token = _current.set(_reporter(callback, tool_name, tool_call_id or "") if callback else None)
    try:
        yield
    finally:
        _current.reset(token)


def current_tool_progress() -> Optional[ProgressReporter]:
    """The running call's reporter, or None outside a dispatched tool call."""
    return _current.get()


def tool_progress_payload(name: Optional[str], message: Optional[str], kwargs: dict) -> dict:
    """The ``tool.progress`` wire payload every viewer surface publishes (gateway event stream and
    the legacy TUI gateway): ``percent`` is 0-100 when the server sent a ``total``, else None."""
    return {"tool_id": str(kwargs.get("tool_call_id") or ""), "name": str(name or ""),
            "progress": float(kwargs.get("progress") or 0.0), "total": kwargs.get("total"),
            "percent": kwargs.get("percent"), "message": str(message) if message else None}


# ---- live command output (``tool.output``) ----
# SYNUS: the foreground terminal tool tees what its command prints into the bound streamer, which
# coalesces it into at most one ``tool.output`` event per ``_OUTPUT_INTERVAL_S`` per call, each at
# most ``OUTPUT_CHUNK_MAX`` chars (a burst bigger than that keeps its newest part). Only a callback
# that sets ``accepts_tool_output`` gets these events (the ``/v1/runs`` stream does; the CLI/TUI/ACP
# callbacks never see a new event type). The final tool result still arrives as ``tool.completed``;
# whatever is still buffered when the call ends is dropped because that result replaces it.

TOOL_OUTPUT_EVENT = "tool.output"
OUTPUT_CHUNK_MAX = 4096
_OUTPUT_INTERVAL_S = 0.5

_current_output: contextvars.ContextVar[Optional["ToolOutputStreamer"]] = contextvars.ContextVar(
    "tool_output_streamer", default=None)


class ToolOutputStreamer:
    """Coalesces one tool call's live output. ``feed`` may be called from any thread."""

    def __init__(self, callback, tool_name: str, tool_call_id: str, *, interval: float = _OUTPUT_INTERVAL_S,
                 chunk_max: int = OUTPUT_CHUNK_MAX, timer_factory=threading.Timer) -> None:
        self._callback = callback
        self._tool_name = tool_name
        self._tool_call_id = tool_call_id
        self._interval = interval
        self._chunk_max = chunk_max
        self._timer_factory = timer_factory
        self._lock = threading.Lock()
        self._buf: list[str] = []
        self._buf_len = 0
        self._last = 0.0
        self._timer = None
        self._closed = False

    def feed(self, text: str) -> None:
        if not text:
            return
        with self._lock:
            if self._closed:
                return
            self._buf.append(text)
            self._buf_len += len(text)
            if self._buf_len > 4 * self._chunk_max:  # only the newest part is ever sent
                joined = "".join(self._buf)[-self._chunk_max * 2:]
                self._buf, self._buf_len = [joined], len(joined)
            if self._timer is None:
                wait = max(0.0, self._interval - (time.monotonic() - self._last)) if self._last else 0.0
                if wait <= 0:
                    self._emit_locked()
                else:
                    self._arm_locked(wait)

    def _arm_locked(self, wait: float) -> None:
        t = self._timer_factory(wait, self._on_timer)
        t.daemon = True
        self._timer = t
        t.start()

    def _on_timer(self) -> None:
        with self._lock:
            self._timer = None
            if not self._closed:
                self._emit_locked()

    def _emit_locked(self) -> None:
        if not self._buf:
            return
        text = "".join(self._buf)
        rest = ""
        # Hold a trailing partial line for one more interval so a line (and any secret on it) is
        # redacted whole; a line that never ends (progress bars) still goes out on the next tick.
        cut = max(text.rfind("\n"), text.rfind("\r"))
        if 0 <= cut < len(text) - 1 and len(text) - cut - 1 < self._chunk_max:
            text, rest = text[:cut + 1], text[cut + 1:]
        if len(text) > self._chunk_max:
            text = text[-self._chunk_max:]
            nl = text.find("\n")
            if 0 <= nl < len(text) - 1:
                text = text[nl + 1:]
        self._buf, self._buf_len = ([rest], len(rest)) if rest else ([], 0)
        self._last = time.monotonic()
        try:
            self._callback(TOOL_OUTPUT_EVENT, self._tool_name, None, None,
                           tool_call_id=self._tool_call_id, delta=text)
        except Exception:  # health: allow BLE001 -- a UI sink failing must never fail the tool call
            logger.debug("tool.output callback failed for %s", self._tool_name, exc_info=True)
        if rest and self._timer is None:
            self._arm_locked(self._interval)

    def close(self) -> None:
        """Stop for good: nothing is emitted after this returns (the final result follows)."""
        with self._lock:
            self._closed = True
            self._buf, self._buf_len = [], 0
            if self._timer is not None:
                self._timer.cancel()
                self._timer = None


@contextlib.contextmanager
def bound_tool_output(callback, tool_name: str, tool_call_id: str) -> Iterator[None]:
    """Bind this call's live-output streamer (only for callbacks that opt in with
    ``accepts_tool_output``); closed before the block exits so no chunk trails the result."""
    streamer = None
    if callable(callback) and getattr(callback, "accepts_tool_output", False):
        streamer = ToolOutputStreamer(callback, tool_name, tool_call_id or "")
    token = _current_output.set(streamer)
    try:
        yield
    finally:
        _current_output.reset(token)
        if streamer is not None:
            streamer.close()


def current_tool_output() -> Optional[ToolOutputStreamer]:
    """The running call's live-output streamer, or None (not bound, or the sink did not opt in)."""
    return _current_output.get()
