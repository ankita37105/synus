"""SYNUS: a helper's files survive the turn-end cleanup that runs before ``subagent.complete``.

Regression (live VPS): the child's turn ends with cleanup_task_resources -> cleanup_vm ->
file_state.forget_task(child_task_id), and only afterwards does ``_ChildRun.emit_complete`` read
writes_for_task / reads_for_task, so ``files_written`` was always empty on the local backend.
"""

from __future__ import annotations

import json
import time
from types import SimpleNamespace

import pytest

from tools import file_state
from tools.delegate_tool_child_run import _ChildRun
from tools.file_tools import read_file_tool, write_file_tool


@pytest.fixture(autouse=True)
def _fresh_registry(monkeypatch):
    monkeypatch.delenv("HERMES_DISABLE_FILE_STATE_GUARD", raising=False)
    file_state.get_registry().clear()
    yield
    file_state.get_registry().clear()


def _turn_end_cleanup(task_id: str, monkeypatch) -> None:
    """The real per-turn path the child's AIAgent runs (cleanup_vm included; browser stubbed)."""
    import run_agent
    from agent.chat_completion_helpers import cleanup_task_resources
    monkeypatch.setattr(run_agent, "cleanup_browser", lambda _tid: None)
    cleanup_task_resources(SimpleNamespace(verbose_logging=False), task_id)


def _run(task_id: str, wall_start: float, events: list) -> _ChildRun:
    return _ChildRun(
        child=SimpleNamespace(), parent_agent=None, task_index=0, goal="g", subagent_id=None,
        child_progress_cb=lambda event, **kw: events.append((event, kw)),
        child_task_id=task_id, wall_start=wall_start,
    )


def _complete(events: list) -> dict:
    done = [kw for ev, kw in events if ev == "subagent.complete"]
    assert done, events
    return done[-1]


def test_files_written_survive_turn_end_cleanup(tmp_path, monkeypatch):
    start = time.time()
    src = tmp_path / "input.txt"
    src.write_text("data\n", encoding="utf-8")
    assert "error" not in json.loads(read_file_tool(path=str(src), task_id="helper-c1"))
    out = json.loads(write_file_tool(path=str(tmp_path / "report.md"), content="hi\n", task_id="helper-c1"))
    assert "error" not in out, out

    _turn_end_cleanup("helper-c1", monkeypatch)

    events: list = []
    _run("helper-c1", start, events).emit_complete({}, {"summary": "done", "status": "completed", "api_calls": 1}, 1.0)
    ev = _complete(events)
    assert [p.replace("\\", "/").rsplit("/", 1)[-1] for p in ev["files_written"]] == ["report.md"]
    assert [p.replace("\\", "/").rsplit("/", 1)[-1] for p in ev["files_read"]] == ["input.txt"]


def test_forget_keeps_activity_until_discarded_and_drops_stale_guard_state():
    reg = file_state.get_registry()
    reg.note_write("t", "/x/a.txt", mtime=1.0)
    reg.forget_task("t")
    # Stale-guard state is released (the cron fresh-id contract), the activity log is parked.
    assert reg.known_reads("t") == []
    assert reg.writes_since("other", 0.0, ["/x/a.txt"]) == {}
    assert file_state.writes_for_task("t") == ["/x/a.txt"]
    file_state.discard_task_activity("t")
    assert file_state.writes_for_task("t") == []


def test_retired_activity_is_bounded():
    reg = file_state.get_registry()
    for i in range(file_state._MAX_RETIRED_TASKS + 5):
        reg.note_write(f"t{i}", f"/x/{i}.txt", mtime=1.0)
        reg.forget_task(f"t{i}")
    assert file_state.writes_for_task("t0") == []
    last = file_state._MAX_RETIRED_TASKS + 4
    assert file_state.writes_for_task(f"t{last}") == [f"/x/{last}.txt"]
