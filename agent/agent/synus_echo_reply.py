"""SYNUS: guard against final replies that only echo tool results.

Live 2026-11-22 (claude-opus-5.5 via an OpenAI-compatible gateway): the model's final reply was
byte-for-byte the tool-result JSON (``{"output": ..., "exit_code": 0, "error": null, ...}``, once or
several concatenated). Stored in history, the next turn copied it again and it doubled every mission
cycle. Three pieces:

* ``is_tool_echo`` — the reply is nothing but tool-result JSON objects and/or text identical to a
  tool result from the same turn (same shape rules as link/internal/link/runner.go).
* ``fallback_reply`` — a short plain final message used when a retry still echoes.
* ``scrub_echo_history`` — wire-copy pass replacing stored pure-echo assistant rows, so sessions
  that were already polluted stop feeding the loop.
"""

from __future__ import annotations

import json
import re
from typing import Any, Iterable, Optional

ECHO_NUDGE_FLAG = "_synus_echo_nudge"
ECHO_NUDGE_TEXT = "Write your answer in plain words; do not repeat tool output."
# Replaces a stored echo row on the wire: short, so even a model that copies it cannot grow it.
ECHO_HISTORY_PLACEHOLDER = "(Earlier reply omitted: it only repeated tool output.)"

_TOOL_RESULT_KEYS = frozenset({
    "output", "exit_code", "error", "approval", "status", "success", "stdout", "stderr",
    "truncated", "duration", "returncode", "note", "warning",
})
_OBJECT_START = re.compile(r"\{")
_COMMAND_TOOLS = frozenset({"terminal", "shell", "bash", "execute_code", "process"})
# A tool result shorter than this only counts as echoed when the whole reply equals it.
_MIN_SUBSTRING_ECHO = 24


def _is_tool_result_obj(obj: Any) -> bool:
    if not isinstance(obj, dict) or not obj or not set(obj) <= _TOOL_RESULT_KEYS:
        return False
    return ("exit_code" in obj or "returncode" in obj or "stdout" in obj
            or ("output" in obj and "error" in obj))


def _only_tool_result_json(text: str) -> bool:
    """True when ``text`` is one or more tool-result JSON objects separated only by whitespace."""
    decoder = json.JSONDecoder()
    pos, n, end = 0, 0, len(text)
    while True:
        while pos < end and text[pos].isspace():
            pos += 1
        if pos >= end:
            return n > 0
        if text[pos] != "{":
            return False
        try:
            obj, pos = decoder.raw_decode(text, pos)
        except ValueError:
            return False
        if not _is_tool_result_obj(obj):
            return False
        n += 1


def _text_of(content: Any) -> Optional[str]:
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = [p.get("text") for p in content if isinstance(p, dict) and p.get("type") in ("text", None)]
        if parts and all(isinstance(p, str) for p in parts):
            return "".join(parts)
    return None


def is_tool_echo(text: Any, tool_texts: Iterable[str] = ()) -> bool:
    """The reply holds no prose: only tool-result JSON and/or verbatim tool results of this turn."""
    body = _text_of(text)
    if not body or not body.strip():
        return False
    body = body.strip()
    if "{" in body and _only_tool_result_json(body):
        return True
    tools = sorted({t.strip() for t in tool_texts if isinstance(t, str) and t.strip()}, key=len, reverse=True)
    if not tools:
        return False
    if body in tools:
        return True
    rest = body
    for t in tools:
        if len(t) >= _MIN_SUBSTRING_ECHO:
            rest = rest.replace(t, " ")
    if rest == body:
        return False
    rest = rest.strip()
    return not rest or ("{" in rest and _only_tool_result_json(rest))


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
    as echo when it is tool-result JSON only, or repeats tool results given since the last user row.
    """
    replaced = 0
    tool_texts: list[str] = []
    for msg in api_messages:
        if not isinstance(msg, dict):
            continue
        role = msg.get("role")
        if role == "user":
            tool_texts = []
        elif role == "tool":
            t = _text_of(msg.get("content"))
            if t:
                tool_texts.append(t)
        elif role == "assistant" and not msg.get("tool_calls"):
            if is_tool_echo(msg.get("content"), tool_texts):
                msg["content"] = ECHO_HISTORY_PLACEHOLDER
                replaced += 1
    return replaced
