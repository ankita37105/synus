"""steer.delivered events (message_id tickets) and the abort-and-reissue of a silent model call."""
from __future__ import annotations

import time
from types import SimpleNamespace

import pytest

import agent.steer_abort as steer_abort
from agent.agent_runtime_helpers import apply_pending_steer_to_tool_results
from agent.interrupt_control import MessageTicket
from agent.turn_iteration_prep import _inject_steer_after_newest_tool_result
from tests.agent.test_steer import _STEER_SURVIVAL_TOOL, TestSteerSurvivesRedirectRebuild, _bare_agent


def _recording(agent):
    events = []
    agent.tool_progress_callback = lambda event, name=None, preview=None, args=None, **kw: events.append((event, kw))
    return events


def _tool_tail():
    return [{"role": "user", "content": "go"},
            {"role": "assistant", "content": None, "tool_calls": [{"id": "t1", "function": {"name": "x", "arguments": "{}"}}]},
            {"role": "tool", "content": "out", "tool_call_id": "t1"}]


@pytest.fixture(autouse=True)
def _no_watcher_by_default(monkeypatch):
    monkeypatch.setattr(steer_abort, "steer_abort_threshold", lambda: 0.0)


class TestSteerDeliveredEvent:
    def test_post_batch_delivery_names_only_ticketed_messages(self):
        agent = _bare_agent()
        events = _recording(agent)
        agent.steer("first", ticket=MessageTicket("m-1"))
        agent.steer("no id")
        agent.steer("second", ticket=MessageTicket("m_2"))
        messages = _tool_tail()

        apply_pending_steer_to_tool_results(agent, messages, 1)

        assert messages[-1]["role"] == "user" and "first" in messages[-1]["content"]
        [(name, fields)] = events
        assert name == "steer.delivered"
        assert fields["message_ids"] == ["m-1", "m_2"]
        assert abs(fields["at"] - time.time() * 1000) < 5000

    def test_pre_api_delivery_emits_the_same_event(self):
        agent = _bare_agent()
        events = _recording(agent)
        agent.steer("hello", ticket=MessageTicket("m3"))
        _inject_steer_after_newest_tool_result(agent, _tool_tail(), agent._drain_pending_steer())
        assert [(e, f["message_ids"]) for e, f in events] == [("steer.delivered", ["m3"])]

    def test_no_event_without_a_message_id_or_when_nothing_was_delivered(self):
        agent = _bare_agent()
        events = _recording(agent)
        agent.steer("anonymous")
        apply_pending_steer_to_tool_results(agent, _tool_tail(), 1)
        agent.steer("needs a tool row", ticket=MessageTicket("m4"))
        _inject_steer_after_newest_tool_result(agent, [{"role": "user", "content": "go"}], agent._drain_pending_steer())
        assert events == []
        assert agent._pending_steer == "needs a tool row"  # requeued, not lost

    def test_leftover_message_id_steer_becomes_the_follow_up_but_a_transfer_stays(self):
        agent = _bare_agent()
        events = _recording(agent)
        agent.steer("by message id", ticket=MessageTicket("m5"))
        agent.steer("queued transfer", ticket="transfer-1")
        assert agent._drain_leftover_steer() == "by message id"
        assert agent._pending_steer == "queued transfer"
        assert events == []


class TestStaleStrike:
    def test_own_abort_is_not_a_stale_strike(self):
        from agent.chat_completion_helpers import _record_interrupted_provider_wait

        agent = _bare_agent()
        agent._consecutive_stale_streams = 0
        agent._steer_abort_in_flight = True
        assert _record_interrupted_provider_wait(agent, 120.0, response_started=False) is False
        assert agent._consecutive_stale_streams == 0
        agent._steer_abort_in_flight = False
        assert _record_interrupted_provider_wait(agent, 120.0, response_started=False) is True


class TestAbortAndReissue:
    @pytest.fixture
    def fast_watcher(self, monkeypatch):
        monkeypatch.setattr(steer_abort, "steer_abort_threshold", lambda: 0.05)
        monkeypatch.setattr(steer_abort, "_POLL_SECONDS", 0.01)

    def _run(self, on_second_call):
        from unittest.mock import patch

        from tests.agent.test_run_agent import _mock_response

        agent = TestSteerSurvivesRedirectRebuild()._loop_agent()
        events = _recording(agent)
        payloads = []

        def model_call(api_kwargs):
            payloads.append([dict(m) for m in api_kwargs["messages"]])
            if len(payloads) == 1:
                tool_call = SimpleNamespace(id="call_1", type="function",
                                            function=SimpleNamespace(name=_STEER_SURVIVAL_TOOL, arguments="{}"))
                return _mock_response(content=None, finish_reason="tool_calls", tool_calls=[tool_call])
            if len(payloads) == 2:
                return on_second_call(agent)
            return _mock_response(content="answered", finish_reason="stop")

        agent._interruptible_api_call = model_call
        with (patch.object(agent, "_flush_messages_to_session_db"), patch.object(agent, "_persist_session"),
              patch.object(agent, "_save_trajectory"), patch.object(agent, "_cleanup_task_resources")):
            result = agent.run_conversation("start something")
        return agent, result, payloads, events

    @staticmethod
    def _wait_for(predicate, seconds=3.0):
        deadline = time.time() + seconds
        while not predicate() and time.time() < deadline:
            time.sleep(0.01)

    def test_silent_call_is_aborted_and_reissued_with_the_steer(self, fast_watcher):
        def hang_until_aborted(agent):
            assert agent.steer("STEER_ME", ticket=MessageTicket("msg-9")) is True
            self._wait_for(lambda: agent._interrupt_requested)
            assert agent._interrupt_requested, "watcher never aborted the silent call"
            raise InterruptedError("aborted for steer")

        agent, result, payloads, events = self._run(hang_until_aborted)

        assert len(payloads) == 3  # first call, aborted call, re-issued call
        assert "STEER_ME" not in str(payloads[1])
        reissued = payloads[2]
        assert reissued[-1]["role"] == "user" and "STEER_ME" in reissued[-1]["content"]
        assert reissued[-2]["role"] == "tool"
        assert not any("steer-abort" in str(m) for m in reissued)  # sentinel never reaches the model
        assert result["completed"] is True and result["final_response"] == "answered"
        assert result.get("pending_steer") is None
        assert not result.get("interrupted")
        assert getattr(agent, "_consecutive_stale_streams", 0) == 0
        assert agent._steer_abort_in_flight is False and agent._interrupt_requested is False
        assert [(e, f["message_ids"]) for e, f in events if e == "steer.delivered"] == [("steer.delivered", ["msg-9"])]

    def test_threshold_zero_never_aborts(self):
        seen = {}

        def slow_but_untouched(agent):
            from tests.agent.test_run_agent import _mock_response
            agent.steer("LATE", ticket=MessageTicket("msg-0"))
            time.sleep(0.3)
            seen["interrupted"] = agent._interrupt_requested
            return _mock_response(content="done", finish_reason="stop")

        agent, result, payloads, events = self._run(slow_but_untouched)
        assert seen["interrupted"] is False
        assert len(payloads) == 2
        assert result["pending_steer"] == "LATE"  # finalizer hands it back as the follow-up turn
        assert not [e for e in events if e[0] == "steer.delivered"]

    def test_output_in_flight_is_never_aborted(self, fast_watcher):
        seen = {}

        def streaming(agent):
            from tests.agent.test_run_agent import _mock_response
            agent.steer("DURING STREAM", ticket=MessageTicket("msg-1"))
            agent._model_chunk_seen = True  # a chunk (token or tool call) arrived
            time.sleep(0.3)
            seen["interrupted"] = agent._interrupt_requested
            return _mock_response(content="done", finish_reason="stop")

        _, result, payloads, _ = self._run(streaming)
        assert seen["interrupted"] is False and len(payloads) == 2

    def test_a_real_redirect_arriving_with_the_abort_keeps_its_text(self):
        agent = _bare_agent()
        agent._steer_abort_in_flight = True
        agent._pending_redirect = steer_abort.STEER_ABORT_SENTINEL
        agent._model_request_active.set()
        agent._interrupt_requested = False
        assert agent.redirect("use Postgres") is True
        assert agent._drain_pending_redirect() == "use Postgres"
        assert agent._steer_abort_in_flight is False
