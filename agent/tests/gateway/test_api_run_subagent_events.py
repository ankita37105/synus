"""SYNUS: a gateway-routed /v1/runs turn streams its delegated children's subagent.* events.

The root agent's ``tool_progress_callback`` on that path is ``wire_api_observers``' wrapper (the
gateway's own progress sink behind it); children relay through it, so the run's observer must be
fed from there, not only tool.started/completed."""
import asyncio
import threading

import pytest

from gateway.platforms import api_server as _api_server
from gateway.platforms import api_server_subagents as subagents
from gateway.platforms.api_server_runs import _execute_run
from gateway.session_api_turn import admit_api_turn
from tests.gateway.test_api_canonical_projection import _events, _launch, _turn_runner, _wired_agent


def _drive_children(agent):
    """Three parallel children relaying through the real _ChildProgressRelay, one thread each."""
    from tools.delegate_tool_progress import _build_child_progress_callback

    def child(i):
        relay = _build_child_progress_callback(
            i, f"goal {i}", agent, 3, subagent_id=f"sa-{i}-t", parent_id=None, depth=0, model="m")
        relay("subagent.spawn_requested", preview=f"goal {i}")
        relay("subagent.start", preview=f"goal {i}")
        relay("tool.started", "web_search", "query", {"q": "x"}, tool_call_id=f"c{i}")
        relay("subagent.text", preview=f"thinking {i}")
        relay("subagent.complete", preview="done", status="completed", summary="ok", duration_seconds=1.0)

    threads = [threading.Thread(target=child, args=(i,)) for i in range(3)]
    [t.start() for t in threads]
    [t.join() for t in threads]




@pytest.mark.asyncio
async def test_run_stream_and_book_carry_children_of_a_gateway_routed_run(api, owner):
    admitted = admit_api_turn(api, session_id='kids', user_message='delegate', conversation_history=[])
    _, ref, _row = admitted
    launch, queue = _launch(api, admitted, run_id='run_kids')

    async def handle(event):
        from gateway.session_results import execution_result
        turn = _turn_runner(owner, ref)
        agent = _wired_agent(turn)
        agent.tool_progress_callback('tool.started', 'delegate_task', 'preview', {}, tool_call_id='root-1')
        await asyncio.get_running_loop().run_in_executor(None, _drive_children, agent)
        agent.tool_progress_callback('tool.completed', 'delegate_task', None, None, tool_call_id='root-1', is_error=False)
        execution_result.get()['result'] = {'final_response': 'ok'}
        return 'ok'
    owner.runner._handle_message = handle
    try:
        await _execute_run(api, launch, _api_server=_api_server)
        await asyncio.sleep(0)
        events = _events(queue)
        sub = [e for e in events if e['event'].startswith('subagent.')]
        kinds = {e['event'] for e in sub}
        assert {'subagent.spawn_requested', 'subagent.start', 'subagent.tool', 'subagent.text',
                'subagent.complete'} <= kinds, [e['event'] for e in events]
        assert {e['subagent_id'] for e in sub} == {'sa-0-t', 'sa-1-t', 'sa-2-t'}
        book = subagents._books.get('run_kids') or {}
        assert set(book) == {'sa-0-t', 'sa-1-t', 'sa-2-t'}
        assert all(row['status'] == 'completed' for row in book.values())
    finally:
        subagents._books.pop('run_kids', None)


@pytest.mark.asyncio
async def test_gateway_routed_run_streams_steer_delivered(api, owner):
    """steer.delivered (which mid-run messages the model read) reaches /v1/runs events on the
    gateway-routed path too; the wrapper used to forward only tool.* and subagent.*."""
    admitted = admit_api_turn(api, session_id='steer', user_message='work', conversation_history=[])
    _, ref, _row = admitted
    launch, queue = _launch(api, admitted, run_id='run_steer_read')

    async def handle(event):
        from gateway.session_results import execution_result
        agent = _wired_agent(_turn_runner(owner, ref))
        agent.tool_progress_callback('steer.delivered', None, None, message_ids=['m1'], at=1700000000000)
        execution_result.get()['result'] = {'final_response': 'ok'}
        return 'ok'
    owner.runner._handle_message = handle
    await _execute_run(api, launch, _api_server=_api_server)
    await asyncio.sleep(0)
    read = [e for e in _events(queue) if e['event'] == 'steer.delivered']
    assert read and read[0]['message_ids'] == ['m1'] and read[0]['at'] == 1700000000000
