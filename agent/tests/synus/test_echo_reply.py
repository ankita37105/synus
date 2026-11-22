"""Final replies that only echo tool-result JSON never become stored history (live 2026-11-22)."""

from __future__ import annotations

import json

from agent.synus_echo_reply import (
    ECHO_HISTORY_PLACEHOLDER, ECHO_NUDGE_TEXT, fallback_reply, is_tool_echo, scrub_echo_history,
)
from tests.agent import test_empty_response_recovery_persistence as _recovery

real_loop = _recovery.real_loop
_call, _response = _recovery._call, _recovery._response

ONE = ('{"output": "BYPASS-OK 999", "exit_code": 0, "error": null, "approval": "Command was flagged '
       '(script execution via -e/-c flag) and auto-approved by smart approval."}')
TWO = '{"output": "total 8\\ndrwx", "exit_code": 0, "error": null}'


def test_detection_rules():
    assert is_tool_echo(ONE)
    assert is_tool_echo("\n\n" + ONE + TWO + "\n" + ONE)
    assert not is_tool_echo(ONE + "\n\nThe command printed BYPASS-OK 999.")
    assert not is_tool_echo("Output: BYPASS-2 999\n\nYes. It was auto-approved.")
    assert not is_tool_echo("Here is the raw result:\n```json\n" + ONE + "\n```")
    assert not is_tool_echo('Config: {"output": "a.txt", "mode": "fast"}')
    assert not is_tool_echo('{"output": "a.txt", "mode": "fast"}')
    assert not is_tool_echo("")
    # Verbatim repeat of a non-JSON-shaped tool result from the same turn.
    tool = '{"content": "line one of the file\\nline two", "total_lines": 2}'
    assert is_tool_echo(tool, [tool])
    assert is_tool_echo(tool + "\n" + tool, [tool])
    assert not is_tool_echo("ok", ["ok, but longer"])
    assert not is_tool_echo("The file has two lines.", [tool])


def _rows(*names):
    return [{"role": "assistant", "tool_calls": [
        {"id": f"c{i}", "type": "function", "function": {"name": n, "arguments": "{}"}}]}
        for i, n in enumerate(names)]


def test_fallback_reply_wording():
    assert fallback_reply(_rows("terminal", "terminal")) == "Ran 2 commands; see the steps for output."
    assert fallback_reply(_rows("terminal")) == "Ran 1 command; see the steps for output."
    assert fallback_reply(_rows("read_file")) == "Finished 1 step; see the steps for output."
    assert fallback_reply(_rows("terminal", "read_file", "web_search")) == (
        "Ran 1 command and finished 2 other steps; see the steps for output.")
    assert fallback_reply([]) == "Done."


def test_scrub_replaces_polluted_history_only():
    wire = [
        {"role": "user", "content": "run it"},
        {"role": "assistant", "content": None, "tool_calls": [{"id": "a", "type": "function",
                                                               "function": {"name": "terminal", "arguments": "{}"}}]},
        {"role": "tool", "tool_call_id": "a", "content": ONE},
        {"role": "assistant", "content": ONE + ONE},
        {"role": "user", "content": "again"},
        {"role": "assistant", "content": "It printed BYPASS-OK 999."},
    ]
    assert scrub_echo_history(wire) == 1
    assert wire[2]["content"] == ONE  # tool results stay intact
    assert wire[3]["content"] == ECHO_HISTORY_PLACEHOLDER
    assert wire[5]["content"] == "It printed BYPASS-OK 999."


def _stored(real_loop):
    return real_loop.db.get_messages_as_conversation(real_loop.sid)


def _final(rows):
    return [m for m in rows if m.get("role") == "assistant" and not m.get("tool_calls")][-1]["content"]


def _read_then(path, *replies):
    return [_response("", finish_reason="tool_calls", tool_calls=[_call("read_file", {"path": str(path)}, "c1")]),
            *[_response(r) for r in replies]]


def _sent(agent):
    return [kw["messages"] for _a, kw in agent.client.chat.completions.create.call_args_list]


def test_echo_retried_once_then_plain_answer_stored(real_loop, tmp_path):
    f = tmp_path / "a.txt"
    f.write_text("hello\n", encoding="utf-8")
    result = real_loop.run(_read_then(f, ONE, "The file says hello."), "what is in a.txt?")

    assert result["final_response"] == "The file says hello."
    sent = _sent(real_loop.agent)
    assert len(sent) == 3
    assert sent[2][-1]["content"] == ECHO_NUDGE_TEXT
    rows = _stored(real_loop)
    assert _final(rows) == "The file says hello."
    assert not any(ECHO_NUDGE_TEXT == m.get("content") for m in rows)
    assert not any(m.get("content") == ONE for m in rows if m.get("role") == "assistant")


def test_echo_twice_stores_short_summary(real_loop, tmp_path):
    f = tmp_path / "a.txt"
    f.write_text("hello\n", encoding="utf-8")
    result = real_loop.run(_read_then(f, ONE, ONE + TWO), "what is in a.txt?")

    assert result["final_response"] == "Finished 1 step; see the steps for output."
    assert len(_sent(real_loop.agent)) == 3
    rows = _stored(real_loop)
    assert _final(rows) == "Finished 1 step; see the steps for output."
    assert not any(ECHO_NUDGE_TEXT == m.get("content") for m in rows)


def test_verbatim_tool_result_echo_is_caught(real_loop, tmp_path):
    f = tmp_path / "a.txt"
    f.write_text("some longer file content here\n", encoding="utf-8")

    def tool_text():
        return [m for m in real_loop.agent._session_messages if m.get("role") == "tool"][-1]["content"]

    script = _read_then(f)
    pending = list(script)
    from unittest.mock import MagicMock
    agent = real_loop.agent
    agent.client = MagicMock()

    def create(**_kw):
        if pending:
            return pending.pop(0)
        return _response(tool_text())

    agent.client.chat.completions.create.side_effect = create
    result = agent.run_conversation("show a.txt")
    assert result["final_response"] == "Finished 1 step; see the steps for output."


def test_polluted_history_is_scrubbed_on_the_wire(real_loop):
    history = [
        {"role": "user", "content": "check"},
        {"role": "assistant", "content": ONE + ONE + ONE},
    ]
    agent = real_loop.agent
    from unittest.mock import MagicMock
    agent.client = MagicMock()
    agent.client.chat.completions.create.side_effect = lambda **_kw: _response("All good.")
    result = agent.run_conversation("next cycle", conversation_history=history)

    assert result["final_response"] == "All good."
    wire = _sent(agent)[0]
    contents = [m.get("content") for m in wire if m.get("role") == "assistant"]
    assert ECHO_HISTORY_PLACEHOLDER in contents
    assert not any(isinstance(c, str) and "BYPASS-OK" in c for c in contents)
    assert json.loads(ONE)["exit_code"] == 0
