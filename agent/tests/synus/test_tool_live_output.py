"""SYNUS live command output: the terminal tool's output is coalesced into ``tool.output`` events
(agent/tool_progress_relay.py) and redacted on the /v1/runs stream (api_server_runs)."""

from __future__ import annotations

from agent import tool_progress_relay as relay
from agent.tool_progress_relay import (
    OUTPUT_CHUNK_MAX, TOOL_OUTPUT_EVENT, ToolOutputStreamer, bound_tool_output, current_tool_output)
from tools.environments.base_output import _BoundedOutputCollector


class FakeTimer:
    made: list["FakeTimer"] = []

    def __init__(self, wait, fn):
        self.wait, self.fn, self.cancelled, self.daemon = wait, fn, False, False
        FakeTimer.made.append(self)

    def start(self):
        pass

    def cancel(self):
        self.cancelled = True

    def fire(self):
        if not self.cancelled:
            self.fn()


def _sink():
    got = []

    def cb(event, name, preview, args, **kw):
        got.append((event, name, kw))
    cb.accepts_tool_output = True
    return cb, got


def _streamer(cb, **kw):
    FakeTimer.made = []
    return ToolOutputStreamer(cb, "terminal", "call_1", timer_factory=FakeTimer, **kw)


def test_first_chunk_goes_out_then_coalesces_until_the_timer():
    cb, got = _sink()
    s = _streamer(cb)
    s.feed("line 1\n")
    assert got == [(TOOL_OUTPUT_EVENT, "terminal", {"tool_call_id": "call_1", "delta": "line 1\n"})]
    s.feed("line 2\n")
    s.feed("line 3\n")
    assert len(got) == 1 and len(FakeTimer.made) == 1  # one timer for the burst
    FakeTimer.made[0].fire()
    assert got[1][2]["delta"] == "line 2\nline 3\n"


def test_partial_line_is_held_for_one_interval():
    cb, got = _sink()
    s = _streamer(cb)
    s.feed("a\n")
    s.feed("b\nhalf")
    FakeTimer.made[0].fire()
    assert got[1][2]["delta"] == "b\n"
    FakeTimer.made[-1].fire()  # re-armed for the held part; a line that never ends still goes out
    assert got[2][2]["delta"] == "half"


def test_chunk_is_capped_and_keeps_the_newest_text():
    cb, got = _streamer_and_flood()
    delta = got[-1][2]["delta"]
    assert len(delta) <= OUTPUT_CHUNK_MAX
    assert delta.endswith("row 9999\n")


def _streamer_and_flood():
    cb, got = _sink()
    s = _streamer(cb)
    s.feed("start\n")
    for i in range(10000):
        s.feed(f"row {i}\n")
    FakeTimer.made[0].fire()
    return cb, got


def test_close_drops_pending_and_cancels_the_timer():
    cb, got = _sink()
    s = _streamer(cb)
    s.feed("x\n")
    s.feed("pending\n")
    s.close()
    assert FakeTimer.made[0].cancelled
    FakeTimer.made[0].fn()  # a timer that already fired must not emit after close either
    s.feed("late\n")
    assert [g[2]["delta"] for g in got] == ["x\n"]


def test_bound_only_for_sinks_that_opt_in():
    def plain(*a, **k):
        pass
    with bound_tool_output(plain, "terminal", "c"):
        assert current_tool_output() is None
    cb, _ = _sink()
    with bound_tool_output(cb, "terminal", "c"):
        st = current_tool_output()
        assert isinstance(st, ToolOutputStreamer)
    assert current_tool_output() is None
    assert st._closed


def test_collector_tees_appends_to_the_listener():
    seen = []
    c = _BoundedOutputCollector(100)
    c.listener = seen.append
    c.append("hello ")
    c.append("world")
    assert seen == ["hello ", "world"] and c.render() == "hello world"

    def boom(_):
        raise RuntimeError("viewer broke")
    c2 = _BoundedOutputCollector(100)
    c2.listener = boom
    c2.append("still captured")
    assert c2.render() == "still captured" and c2.listener is None


def test_run_stream_redacts_and_caps_live_output():
    from gateway.platforms import api_server_runs as runs

    def redact(text, force=False):
        assert force
        return text.replace("sk-secret", "[REDACTED]")
    assert runs._tool_output_delta("token sk-secret\n", redact) == "token [REDACTED]\n"
    assert runs._tool_output_delta("", redact) == ""
    big = "x" * 5000 + "END"
    out = runs._tool_output_delta(big, redact)
    assert len(out) == runs._TOOL_OUTPUT_DELTA_MAX_CHARS and out.endswith("END")


def test_interval_constant_allows_at_most_two_per_second():
    assert relay._OUTPUT_INTERVAL_S >= 0.5
