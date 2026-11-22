"""SYNUS: a helper's ``subagent.complete`` event lists the files it wrote and read.

Regression: ``files_written`` came from ``writes_since("", wall_start, [])``, which filters on an
empty path list, so it was always empty.
"""

from __future__ import annotations

import json
import time
from types import SimpleNamespace

import pytest

from tools import file_state
from tools.delegate_tool_child_run import _ChildRun
from tools.file_tools import clear_file_ops_cache, read_file_tool, write_file_tool


@pytest.fixture(autouse=True)
def _fresh_registry(monkeypatch):
    monkeypatch.delenv("HERMES_DISABLE_FILE_STATE_GUARD", raising=False)
    file_state.get_registry().clear()
    yield
    file_state.get_registry().clear()


def _emit(child_task_id: str, wall_start: float) -> dict:
    events: list = []
    run = _ChildRun(
        child=SimpleNamespace(), parent_agent=None, task_index=0, goal="g", subagent_id=None,
        child_progress_cb=lambda event, **kw: events.append((event, kw)),
        child_task_id=child_task_id, wall_start=wall_start,
    )
    entry = {"summary": "done", "status": "completed", "api_calls": 1}
    run.emit_complete({}, entry, 1.0)
    complete = [kw for ev, kw in events if ev == "subagent.complete"]
    assert complete, events
    return complete[-1]


def _write(path, content, task_id):
    out = json.loads(write_file_tool(path=str(path), content=content, task_id=task_id))
    assert "error" not in out, out


def test_helper_write_file_shows_in_files_written(tmp_path):
    start = time.time()
    created = tmp_path / "report.md"
    _write(created, "hello\n", "helper-1")
    try:
        ev = _emit("helper-1", start)
    finally:
        clear_file_ops_cache("helper-1")
    assert len(ev["files_written"]) == 1
    assert ev["files_written"][0].endswith("report.md")
    # A file the helper only wrote is not reported as read.
    assert ev["files_read"] == []


def test_files_written_survives_a_later_write_by_someone_else(tmp_path):
    start = time.time()
    shared = tmp_path / "shared.txt"
    _write(shared, "helper\n", "helper-2")
    # Another agent writes the same path afterwards (becomes the global last writer).
    resolved = file_state.writes_for_task("helper-2")[0]
    file_state.note_write("parent", resolved)
    try:
        ev = _emit("helper-2", start)
    finally:
        clear_file_ops_cache("helper-2")
    assert [p.endswith("shared.txt") for p in ev["files_written"]] == [True]


def test_files_read_and_other_tasks_and_time_window(tmp_path):
    before = tmp_path / "old.txt"
    _write(before, "old\n", "helper-3")
    time.sleep(0.01)
    start = time.time()
    src = tmp_path / "input.txt"
    src.write_text("data\n", encoding="utf-8")
    assert "error" not in json.loads(read_file_tool(path=str(src), task_id="helper-3"))
    _write(tmp_path / "out.txt", "x\n", "helper-3")
    _write(tmp_path / "sibling.txt", "y\n", "helper-other")
    try:
        ev = _emit("helper-3", start)
    finally:
        for tid in ("helper-3", "helper-other"):
            clear_file_ops_cache(tid)
    assert [p.rsplit("\\", 1)[-1].rsplit("/", 1)[-1] for p in ev["files_written"]] == ["out.txt"]
    assert [p.rsplit("\\", 1)[-1].rsplit("/", 1)[-1] for p in ev["files_read"]] == ["input.txt"]


def test_write_log_kept_with_guard_off_and_dropped_on_discard(monkeypatch):
    monkeypatch.setenv("HERMES_DISABLE_FILE_STATE_GUARD", "1")
    reg = file_state.get_registry()
    reg.note_write("t", "/x/a.txt", mtime=1.0)
    assert file_state.writes_for_task("t") == ["/x/a.txt"]
    # SYNUS: forget_task (turn-end cleanup) parks the log until the completion is reported.
    reg.forget_task("t")
    assert file_state.writes_for_task("t") == ["/x/a.txt"]
    file_state.discard_task_activity("t")
    assert file_state.writes_for_task("t") == []
