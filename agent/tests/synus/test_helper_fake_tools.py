"""SYNUS: a helper whose model ran "bash" on the provider's servers (no real tool call) is not a success.

Live evidence: behind an OpenAI-compatible gateway, ``gpt-6-sol`` / ``claude-opus-5-5`` answered with hosted-bash
text ("bash -lc mkdir -p ... File created and read back successfully.") while ``tool_trace`` was empty and the file
did not exist on our server. The parent then reported success.
"""

from __future__ import annotations

from types import SimpleNamespace

import pytest

from tools.delegate_tool_child_run import PROVIDER_SIDE_TOOLS_CODE, PROVIDER_SIDE_TOOLS_MESSAGE, _ChildRun

LIVE_SUMMARY = (
    "bash -lc mkdir -p /home/synus/synus/chats/6f1c2a/ && printf 'hello from helper 1\\n' > "
    "/home/synus/synus/chats/6f1c2a/helper-1.txt && cat /home/synus/synus/chats/6f1c2a/helper-1.txt\n"
    "hello from helper 1\n"
    "File created and read back successfully."
)


@pytest.fixture
def workdir(tmp_path, monkeypatch):
    """The helper's working folder is ``tmp_path`` (where its claimed files would have to live)."""
    import tools.terminal_tool as tt
    monkeypatch.setattr(tt, "get_session_cwd", lambda task_id: str(tmp_path))
    return tmp_path


def _run(entry: dict, with_cb: bool = True):
    events: list = []
    run = _ChildRun(
        child=SimpleNamespace(), parent_agent=None, task_index=0, goal="g", subagent_id=None,
        child_progress_cb=(lambda event, **kw: events.append((event, kw))) if with_cb else None,
        child_task_id="helper-x", wall_start=0.0,
    )
    run.emit_complete({}, entry, 1.0)
    complete = [kw for ev, kw in events if ev == "subagent.complete"]
    return entry, (complete[-1] if complete else None)


def _entry(summary: str, tool_trace=None, model="gpt-6-sol") -> dict:
    return {"task_index": 0, "status": "completed", "exit_reason": "completed", "summary": summary,
            "api_calls": 1, "model": model, "tool_trace": tool_trace or []}


def test_live_example_is_failed_with_code_and_keeps_summary(workdir):
    entry, ev = _run(_entry(LIVE_SUMMARY))
    assert entry["status"] == "failed"
    assert entry["error_code"] == PROVIDER_SIDE_TOOLS_CODE
    assert entry["error"] == PROVIDER_SIDE_TOOLS_MESSAGE
    assert "helper-1.txt" in entry["summary"]  # kept for transparency
    assert ev["status"] == "failed"
    assert ev["error"] == PROVIDER_SIDE_TOOLS_MESSAGE
    assert ev["error_code"] == "provider_side_tools"
    assert ev["model"] == "gpt-6-sol"


def test_parent_entry_flagged_even_without_progress_callback(workdir):
    entry, ev = _run(_entry(LIVE_SUMMARY, model="claude-opus-5-5"), with_cb=False)
    assert ev is None
    assert entry["status"] == "failed" and entry["error_code"] == PROVIDER_SIDE_TOOLS_CODE


def test_real_tool_call_is_never_flagged(workdir):
    trace = [{"tool": "terminal", "args_bytes": 40, "input_summary": "mkdir -p", "status": "ok"}]
    entry, ev = _run(_entry(LIVE_SUMMARY, tool_trace=trace))
    assert entry["status"] == "completed" and "error_code" not in entry
    assert ev["status"] == "completed" and "error_code" not in ev


def test_plain_answer_without_file_claims_is_not_flagged(workdir):
    entry, ev = _run(_entry("The capital of France is Paris. TCP uses a three-way handshake."))
    assert entry["status"] == "completed" and "error_code" not in entry
    assert "error" not in ev


def test_missing_file_under_working_folder_is_flagged(workdir):
    missing = workdir / "chats" / "abc" / "report.md"
    entry, _ = _run(_entry(f"Done. I wrote the report to {missing}."))
    assert entry["status"] == "failed" and entry["error_code"] == PROVIDER_SIDE_TOOLS_CODE


def test_existing_file_or_path_outside_roots_is_not_flagged(workdir):
    present = workdir / "notes.txt"
    present.write_text("x", encoding="utf-8")
    entry, _ = _run(_entry(f"The notes are in {present}."))
    assert entry["status"] == "completed"
    elsewhere = "/opt/vendor-docs/nope.txt"  # not under home, Synus home or the working folder
    entry, _ = _run(_entry(f"Upstream docs mention {elsewhere}."))
    assert entry["status"] == "completed"


def test_already_failed_helper_is_left_alone(workdir):
    e = _entry(LIVE_SUMMARY)
    e.update(status="failed", error="rate limited")
    entry, _ = _run(e)
    assert entry["error"] == "rate limited" and "error_code" not in entry
