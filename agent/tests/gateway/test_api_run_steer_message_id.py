"""POST /v1/runs/{id}/steer ``message_id`` -> steer ticket -> ``steer.delivered`` on the run's event stream."""
import asyncio
from unittest.mock import MagicMock

import pytest
from aiohttp.test_utils import TestClient, TestServer

import agent.steer_abort as steer_abort
from agent.agent_runtime_helpers import apply_pending_steer_to_tool_results
from agent.interrupt_control import MessageTicket
from gateway.platforms.api_server_runs import _RunStream
from tests.agent.test_steer import _bare_agent
from tests.gateway.test_api_server_runs import _claim_run, _create_runs_app, _make_adapter


@pytest.fixture
def adapter():
    return _make_adapter()


def _live_run(adapter, agent, run_id="run_1"):
    stream = _RunStream()
    adapter._active_run_agents[run_id] = agent
    adapter._run_streams[run_id] = stream
    adapter._set_run_status(run_id, "running")
    _claim_run(adapter, run_id)
    return stream


@pytest.mark.asyncio
async def test_message_id_rides_to_the_run_stream_when_the_model_receives_it(adapter, monkeypatch):
    monkeypatch.setattr(steer_abort, "steer_abort_threshold", lambda: 0.0)
    agent = _bare_agent()
    stream = _live_run(adapter, agent)
    agent.tool_progress_callback = adapter._make_run_event_callback("run_1", asyncio.get_running_loop())

    async with TestClient(TestServer(_create_runs_app(adapter))) as cli:
        resp = await cli.post("/v1/runs/run_1/steer", json={"input": "stop, use sqlite", "message_id": "web-123_a"})
        assert resp.status == 200
    assert isinstance(agent._pending_steer_parts[0][0], MessageTicket)

    messages = [{"role": "assistant", "tool_calls": [{"id": "t"}]}, {"role": "tool", "content": "x", "tool_call_id": "t"}]
    apply_pending_steer_to_tool_results(agent, messages, 1)
    await asyncio.sleep(0.05)

    delivered = [e for _, e in stream.backlog if e["event"] == "steer.delivered"]
    assert len(delivered) == 1
    assert delivered[0]["run_id"] == "run_1"
    assert delivered[0]["message_ids"] == ["web-123_a"]
    assert isinstance(delivered[0]["at"], int)


@pytest.mark.asyncio
@pytest.mark.parametrize("bad", ["", "a b", "x" * 65, "café", 7, ["a"]])
async def test_invalid_message_id_is_rejected_before_anything_is_buffered(adapter, bad):
    agent = MagicMock()
    _live_run(adapter, agent)
    async with TestClient(TestServer(_create_runs_app(adapter))) as cli:
        resp = await cli.post("/v1/runs/run_1/steer", json={"input": "hi", "message_id": bad})
        payload = await resp.json()
    assert resp.status == 400 and payload["error"]["code"] == "invalid_steer_message_id"
    agent.steer.assert_not_called()


@pytest.mark.asyncio
async def test_without_message_id_the_steer_call_is_unchanged(adapter):
    agent = MagicMock()
    agent.steer.return_value = True
    _live_run(adapter, agent)
    async with TestClient(TestServer(_create_runs_app(adapter))) as cli:
        resp = await cli.post("/v1/runs/run_1/steer", json={"input": "hi"})
    assert resp.status == 200
    agent.steer.assert_called_once_with("hi")
