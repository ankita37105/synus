"""SYNUS: guard against final replies that only echo tool results.

Live 2026-11-22 (claude-opus-5.5 via an OpenAI-compatible gateway): the model's final reply was
byte-for-byte the tool-result JSON (``{"output": ..., "exit_code": 0, "error": null, ...}``, once or
several concatenated). Stored in history, the next turn copied it again and it doubled every mission
cycle. Three pieces:

* ``is_tool_echo`` — the reply is nothing but tool-result JSON objects (the last possibly cut off)
  and/or text equal to a tool result from anywhere in the session (same shape rules as
  link/internal/link/runner.go).
* ``fallback_reply`` — a short plain final message used when a retry still echoes.
* ``scrub_echo_history`` — wire-copy pass replacing stored pure-echo assistant rows, so sessions
  that were already polluted stop feeding the loop.
"""

from __future__ import annotations

import json
from typing import Any, Iterable, Optional

ECHO_NUDGE_FLAG = "_synus_echo_nudge"
ECHO_NUDGE_TEXT = ("Write your answer in plain words; do not repeat tool output. "
                   "If a step is still open (such as a report command), run it first.")
# Replaces a stored echo row on the wire: short, so even a model that copies it cannot grow it.
ECHO_HISTORY_PLACEHOLDER = "(Earlier reply omitted: it only repeated tool output.)"

# Tool-result echo rule (kept identical to link/internal/link/runner.go): an object with
# "exit_code", or "output" with one of _TOOL_RESULT_MARKERS, or (older shape) only
# _TOOL_RESULT_KEYS plus "returncode"/"stdout". An object cut off by the end of the text counts
# when the keys it got to already match. Live 2026-11-22: a gateway returned an EARLIER turn's
# execute_code result ({"status": "success", "output": ..., "kernel": {...}, ...}) as the reply.
_TOOL_RESULT_KEYS = frozenset({
    "output", "exit_code", "error", "approval", "status", "success", "stdout", "stderr",
    "truncated", "duration", "returncode", "note", "warning",
})
_TOOL_RESULT_MARKERS = frozenset({
    "status", "error", "approval", "duration_seconds", "tool_calls_made", "kernel", "stdout_truncated",
})
_COMMAND_TOOLS = frozenset({"terminal", "shell", "bash", "execute_code", "process"})
# A tool result shorter than this only counts as echoed when the whole reply equals it.
_MIN_SUBSTRING_ECHO = 24


def _is_tool_result_keys(keys: Iterable[str]) -> bool:
    keys = set(keys)
    if not keys:
        return False
    if "exit_code" in keys or ("output" in keys and keys & _TOOL_RESULT_MARKERS):
        return True
    return keys <= _TOOL_RESULT_KEYS and ("returncode" in keys or "stdout" in keys)


def _scan_object(text: str, start: int) -> tuple[int, set]:
    """Walk the object at ``text[start] == "{"``: (index past its ``}`` or -1 if cut off, top-level keys)."""
    keys: set = set()
    depth, in_str, esc, str_start, pending = 0, False, False, 0, None
    for i in range(start, len(text)):
        c = text[i]
        if in_str:
            if esc:
                esc = False
            elif c == "\\":
                esc = True
            elif c == '"':
                in_str = False
                if depth == 1:
                    pending = text[str_start:i]
            continue
        if c == '"':
            in_str, str_start = True, i + 1
            continue
        if c == ":" and depth == 1 and pending:
            keys.add(pending)
        elif c in "{[":
            depth += 1
        elif c in "}]":
            depth -= 1
            if depth == 0:
                return i + 1, keys
        if not c.isspace():
            pending = None
    return -1, keys


def _only_tool_result_json(text: str) -> bool:
    """True when ``text`` is one or more tool-result JSON objects (the last may be cut off)
    separated only by whitespace."""
    pos, n, end = 0, 0, len(text)
    while True:
        while pos < end and text[pos].isspace():
            pos += 1
        if pos >= end:
            return n > 0
        if text[pos] != "{":
            return False
        stop, keys = _scan_object(text, pos)
        if stop < 0:
            return _is_tool_result_keys(keys)
        try:
            obj = json.loads(text[pos:stop])
        except ValueError:
            return False
        if not isinstance(obj, dict) or not _is_tool_result_keys(obj):
            return False
        pos, n = stop, n + 1


def _norm(text: str) -> str:
    return " ".join(text.split())


def _text_of(content: Any) -> Optional[str]:
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = [p.get("text") for p in content if isinstance(p, dict) and p.get("type") in ("text", None)]
        if parts and all(isinstance(p, str) for p in parts):
            return "".join(parts)
    return None


class _ToolIndex:
    """Tool results of the session, whitespace-normalised, for echo lookups in linear time."""

    def __init__(self, tool_texts: Iterable[str] = ()):
        self.exact: set = set()
        self.by_prefix: dict = {}
        for t in tool_texts:
            if not isinstance(t, str) or not (n := _norm(t)):
                continue
            self.exact.add(n)
            if len(n) >= _MIN_SUBSTRING_ECHO:
                self.by_prefix.setdefault(n[:_MIN_SUBSTRING_ECHO], set()).add(n)
        self.by_prefix = {k: sorted(v, key=len, reverse=True) for k, v in self.by_prefix.items()}

    def covers(self, body: str) -> bool:
        """``body`` is only tool results of the session and/or tool-result JSON, back to back."""
        if not self.exact:
            return False
        body = _norm(body)
        if body in self.exact:
            return True
        pos, end, hits = 0, len(body), 0
        while pos < end:
            if body[pos] == " ":
                pos += 1
                continue
            nxt = next((pos + len(t) for t in self.by_prefix.get(body[pos:pos + _MIN_SUBSTRING_ECHO], ())
                        if body.startswith(t, pos)), -1)
            if nxt >= 0:
                hits += 1
            elif body[pos] == "{":
                stop, keys = _scan_object(body, pos)
                if stop < 0:
                    return hits > 0 and _is_tool_result_keys(keys)
                try:
                    obj = json.loads(body[pos:stop])
                except ValueError:
                    return False
                if not isinstance(obj, dict) or not _is_tool_result_keys(obj):
                    return False
                nxt = stop
            else:
                return False
            pos = nxt
        return hits > 0


def is_tool_echo(text: Any, tool_texts: Any = ()) -> bool:
    """The reply holds no prose: only tool-result JSON and/or tool results from anywhere in the
    session (whitespace-normalised). ``tool_texts`` is a list of tool result texts or a _ToolIndex."""
    body = _text_of(text)
    if not body or not body.strip():
        return False
    body = body.strip()
    if "{" in body and _only_tool_result_json(body):
        return True
    index = tool_texts if isinstance(tool_texts, _ToolIndex) else _ToolIndex(tool_texts)
    return index.covers(body)


def _is_real_user_row(msg: dict) -> bool:
    if msg.get("role") != "user" or msg.get(ECHO_NUDGE_FLAG):
        return False
    try:
        from agent.conversation_compression_scaffolding import is_user_role_scaffolding
        return not is_user_role_scaffolding(msg)
    except Exception:  # pragma: no cover - defensive: helper moved upstream
        return True


def current_turn_rows(messages: Any) -> list:
    """Rows after the most recent real (non-scaffolding) user message."""
    rows = [m for m in (messages or ()) if isinstance(m, dict)]
    for i in range(len(rows) - 1, -1, -1):
        if _is_real_user_row(rows[i]):
            return rows[i + 1:]
    return rows


def tool_texts_of(rows: Iterable[dict]) -> list[str]:
    return [t for m in rows if m.get("role") == "tool" and (t := _text_of(m.get("content")))]


def echo_retry_used(rows: Iterable[dict]) -> bool:
    return any(m.get(ECHO_NUDGE_FLAG) for m in rows)


def fallback_reply(rows: Iterable[dict]) -> str:
    """Plain stand-in for an echoed reply: what ran this turn, pointing at the step output."""
    commands = other = 0
    for m in rows:
        if m.get("role") != "assistant":
            continue
        for tc in m.get("tool_calls") or ():
            fn = tc.get("function") if isinstance(tc, dict) else getattr(tc, "function", None)
            name = (fn.get("name") if isinstance(fn, dict) else getattr(fn, "name", "")) or ""
            if name in _COMMAND_TOOLS:
                commands += 1
            else:
                other += 1
    if not commands and not other:
        return "Done."
    parts = []
    if commands:
        parts.append(f"Ran {commands} command{'s' if commands != 1 else ''}")
    if other:
        noun = "step" if other == 1 else "steps"
        parts.append(f"{'finished' if commands else 'Finished'} {other} {'other ' if commands else ''}{noun}")
    return " and ".join(parts) + "; see the steps for output."


def scrub_echo_history(api_messages: list) -> int:
    """Replace stored pure-echo assistant replies in a wire copy (in place); returns how many.

    Only plain assistant rows (no tool calls) are touched; tool results stay intact. A row counts
    as echo when it is tool-result JSON only, or repeats tool results from anywhere in the session
    (a gateway may hand back a result from an earlier turn).
    """
    rows = [m for m in api_messages if isinstance(m, dict)]
    index = _ToolIndex(tool_texts_of(rows))
    replaced = 0
    for msg in rows:
        if msg.get("role") == "assistant" and not msg.get("tool_calls"):
            if is_tool_echo(msg.get("content"), index):
                msg["content"] = ECHO_HISTORY_PLACEHOLDER
                replaced += 1
    return replaced
