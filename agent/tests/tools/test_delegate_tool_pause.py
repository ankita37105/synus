"""Pause gate + run side channel for delegated children (tools/delegate_tool_pause.py)."""

from __future__ import annotations

import threading
import time
import weakref

import pytest

from tools import delegate_tool_pause as pause
from tools.delegate_tool_progress import _ChildProgressRelay
from tools.delegate_tool_registry import _active_subagents, _active_subagents_lock, _register_subagent


class _Agent:
    def __init__(self, parent=None, callback=None):
        self._delegate_parent_ref = weakref.ref(parent) if parent is not None else None
        self.tool_progress_callback = callback
        self._interrupt_requested = False
        self.touches = 0
        self.session_id = "child-session"

    def _touch_activity(self, _desc):
        self.touches += 1


class _Sink:
    accepts_subagent_extras = True

    def __init__(self):
        self.events = []

    def __call__(self, event_type, tool_name=None, preview=None, args=None, **kwargs):
        self.events.append((event_type, tool_name, preview, kwargs))

    def statuses(self):
        return [kw.get("status") for ev, _, _, kw in self.events if ev == "subagent.update"]


@pytest.fixture
def tree():
    sink = _Sink()
    root = _Agent(callback=sink)
    child = _Agent(parent=root)
    sid = f"sa-0-{id(child):x}"
    _register_subagent({"subagent_id": sid, "goal": "crawl", "model": "m", "depth": 0, "tool_count": 0,
                        "agent": child})
    yield root, child, sid, sink
    with _active_subagents_lock:
        _active_subagents.pop(sid, None)
    pause.clear(sid)


def _run_gate(child, sid):
    t = threading.Thread(target=pause.wait_if_paused, args=(child, sid), daemon=True)
    t.start()
    return t


def _wait_for(predicate, timeout=5.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return True
        time.sleep(0.02)
    return False


def test_gate_is_a_noop_for_unknown_and_unpaused_ids(tree):
    root, child, sid, sink = tree
    pause.wait_if_paused(root, "not-a-subagent")
    pause.wait_if_paused(child, sid)
    pause.wait_if_paused(root, sid)  # the root never blocks under a child's id
    assert sink.events == []


def test_paused_child_holds_until_resumed_and_reports_transitions(tree):
    _root, child, sid, sink = tree
    pause.set_paused(sid, True)
    assert pause.is_paused(sid)
    t = _run_gate(child, sid)
    assert _wait_for(lambda: sink.statuses() == ["paused"])
    time.sleep(0.2)
    assert t.is_alive()
    pause.set_paused(sid, False)
    t.join(timeout=3)
    assert not t.is_alive()
    assert sink.statuses() == ["paused", "running"]
    _, _, _, kw = sink.events[0]
    assert kw["subagent_id"] == sid and kw["goal"] == "crawl" and kw["child_session_id"] == "child-session"
    assert child.touches >= 1  # liveness clock kept moving while held


def test_interrupt_releases_a_paused_child(tree):
    _root, child, sid, _sink = tree
    pause.set_paused(sid, True)
    t = _run_gate(child, sid)
    time.sleep(0.1)
    child._interrupt_requested = True
    t.join(timeout=3)
    assert not t.is_alive()


def test_run_pause_holds_children_as_queued_and_explicit_resume_wins(tree):
    root, child, sid, sink = tree
    pause.set_run_paused(root, True)
    try:
        assert pause.pause_state(sid) == "queued"
        pause.set_paused(sid, False)  # explicitly resumed: overrides the run-wide hold
        assert pause.pause_state(sid) is None
        pause.clear(sid)
        t = _run_gate(child, sid)
        assert _wait_for(lambda: sink.statuses() == ["queued"])
        pause.set_run_paused(root, False)
        t.join(timeout=3)
        assert sink.statuses() == ["queued", "running"]
    finally:
        pause.set_run_paused(root, False)


def test_side_channel_requires_an_opted_in_root_callback(tree):
    root, _child, sid, sink = tree
    root.tool_progress_callback = lambda *a, **k: sink.events.append(a)  # no accepts_subagent_extras
    assert pause.emit_extra(sid, "subagent.update", status="paused") is False
    assert sink.events == []


def test_relay_gates_tool_start_and_pairs_completion_ids(tree):
    root, child, sid, sink = tree
    relayed = []
    relay = _ChildProgressRelay(0, "crawl", None, lambda *a, **k: relayed.append((a, k)), 1, sid, None, 0, "m",
                                None, {})
    relay.parent_scope = root
    pause.set_paused(sid, True)
    t = threading.Thread(target=relay, args=("tool.started", "web_fetch", "https://abc.com", {}), daemon=True)
    t.start()
    assert _wait_for(lambda: sink.statuses() == ["paused"])
    assert relayed == []  # held before the tool started
    pause.set_paused(sid, False)
    t.join(timeout=3)
    (args, kwargs), = relayed
    assert args[0] == "subagent.tool" and kwargs["state"] == "started"
    step_id = kwargs["tool_call_id"]
    relay("tool.completed", "web_fetch", None, None, duration=1.5, is_error=False, result="ok")
    done = [kw for ev, _, _, kw in sink.events if ev == "subagent.tool"]
    assert done and done[-1]["state"] == "completed" and done[-1]["tool_call_id"] == step_id
    assert done[-1]["duration"] == 1.5 and done[-1]["error"] is False
