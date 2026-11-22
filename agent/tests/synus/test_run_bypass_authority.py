"""SYNUS: a grant-backed Bypass reaches the turn when POST /v1/runs goes through session authority.

Live bug (test VPS, 2026-11-22): under session authority the run handler only ADMITS the turn to the
session FIFO; the gateway drain (gateway/session_ingress.py) executes it later on a gateway executor
thread, so the contextvar ``_run_agent_sync`` binds was never set there and a flagged terminal command
under Bypass still went to smart approval. This drives the real path (real GatewayRunner, session
authority, API adapter over HTTP, drain, TurnRunner executor thread) and observes the approval mode
on the turn's thread and on a tool-style worker thread, for a Bypass run and for the next normal run.
"""
import json
import os
import subprocess
import sys
from pathlib import Path


def test_bypass_reaches_the_authority_turn_and_does_not_leak(tmp_path):
    result = subprocess.run([sys.executable, __file__], cwd=Path(__file__).resolve().parents[2],
        env=dict(os.environ, HERMES_HOME=str(tmp_path)), capture_output=True, text=True, timeout=120, check=False)
    assert result.returncode == 0, result.stdout + result.stderr
    seen = json.loads((tmp_path / 'bypass-receipt.json').read_text(encoding='utf-8'))
    assert seen['bypass'] == {'turn': ['off', True, True], 'worker': ['off', True, True]}, seen
    assert seen['normal'] == {'turn': ['manual', False, False], 'worker': ['manual', False, False]}, seen


def test_parked_bypass_is_single_use_and_api_admissions_only():
    from gateway.platforms.api_server_bypass_grant import bind_admitted_run_bypass
    from tools import approval_context as ac
    ac.hold_run_approval_bypass('run_a', approvals_off=True, subagent_auto_approve=False)
    # Another principal's admission with the same request id never picks it up.
    assert bind_admitted_run_bypass({'principal_id': 'desktop', 'request_id': 'run_a'}) is None
    tokens = bind_admitted_run_bypass({'principal_id': 'api', 'request_id': 'run_a'})
    try:
        assert ac._get_approval_mode() == 'off' and ac.run_approvals_off()
    finally:
        ac.reset_run_approval_bypass(tokens)
    assert not ac.run_bypass_active()
    assert bind_admitted_run_bypass({'principal_id': 'api', 'request_id': 'run_a'}) is None  # used
    ac.hold_run_approval_bypass('run_b', approvals_off=False, subagent_auto_approve=True)
    ac.drop_run_approval_bypass('run_b')
    assert ac.take_run_approval_bypass('run_b') == (False, False)


async def probe():
    import asyncio
    import threading
    import time

    import aiohttp
    from gateway.config import Platform, PlatformConfig
    from gateway.platforms import api_server_bypass_grant
    from gateway.platforms.api_server import APIServerAdapter
    from gateway.run import GatewayRunner
    from gateway.run_turn_runner import TurnRunner
    from gateway.session_authority import initialize_session_authority
    from tools import approval_context
    from tools.thread_context import propagate_context_to_thread

    # Grant-file validation has its own tests (test_bypass_grant.py, POSIX only); accept the token.
    api_server_bypass_grant.verify_bypass_grant = lambda token, session_key: None
    observed = {}

    def state():
        return [approval_context._get_approval_mode(), approval_context.run_subagent_auto_approve(),
                approval_context.run_bypass_active()]

    def fake_turn(self):
        # The executor-thread body of the turn; a tool worker gets the context the way
        # agent/tool_executor.py hands it over.
        worker = {}
        thread = threading.Thread(target=propagate_context_to_thread(lambda: worker.update(s=state())))
        thread.start()
        thread.join()
        observed[self._ctx.message] = {'turn': state(), 'worker': worker['s']}
        return {'final_response': 'ok', 'messages': []}

    TurnRunner._run_sync_scoped = fake_turn

    runner = GatewayRunner()
    await initialize_session_authority(runner, profile_id='default', instance_id='bypass-test')
    adapter = APIServerAdapter(PlatformConfig(enabled=True, extra={'key': 'bypass-probe-secret', 'port': 0}))
    adapter.gateway_runner = runner
    adapter.set_message_handler(runner._handle_message)
    runner.adapters[Platform.API_SERVER] = adapter
    assert await adapter.connect()
    port = adapter._site._server.sockets[0].getsockname()[1]
    headers = {'Authorization': 'Bearer bypass-probe-secret', 'X-Hermes-Session-Key': 'chat-bypass'}

    async def run(client, text, extra):
        async with client.post(f'http://127.0.0.1:{port}/v1/runs', json={'input': text, **extra},
                               headers=headers) as response:
            body = await response.json()
            assert response.status == 202, body
        deadline = time.monotonic() + 30
        while text not in observed:
            assert time.monotonic() < deadline, f'turn {text!r} never executed'
            await asyncio.sleep(0.05)
        while body['run_id'] in adapter._active_run_tasks:
            assert time.monotonic() < deadline, f'run {text!r} never finished'
            await asyncio.sleep(0.05)

    try:
        async with aiohttp.ClientSession(timeout=aiohttp.ClientTimeout(total=40)) as client:
            await run(client, 'BYPASS_TURN', {'approval_mode': 'off', 'subagent_auto_approve': True,
                                              'bypass_grant': 'ab' * 32})
            await run(client, 'NORMAL_TURN', {})
        assert not approval_context._pending_run_bypass, approval_context._pending_run_bypass
        Path(os.environ['HERMES_HOME'], 'bypass-receipt.json').write_text(encoding='utf-8', data=json.dumps(
            {'bypass': observed['BYPASS_TURN'], 'normal': observed['NORMAL_TURN']}))
    finally:
        await adapter.disconnect()


if __name__ == '__main__':
    import asyncio
    sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
    os.environ.update(OPENAI_API_KEY='loopback-only', OPENAI_BASE_URL='http://127.0.0.1:9/v1')
    Path(os.environ['HERMES_HOME'], 'config.yaml').write_text(
        'model:\n  default: local-wire-stub\n  provider: custom\n  base_url: http://127.0.0.1:9/v1\n'
        'approvals:\n  mode: manual\n'
        'auxiliary:\n  title_generation:\n    enabled: false\n')
    asyncio.run(probe())
