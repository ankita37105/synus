"""/v1/runs/{run_id}/subagents routes and subagent event forwarding (gateway/platforms/api_server_subagents.py)."""

from __future__ import annotations

import asyncio
import uuid
import weakref
from concurrent.futures import Future
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

import pytest
from aiohttp import web
from aiohttp.test_utils import TestClient, TestServer

from gateway.config import PlatformConfig
from gateway.platforms import api_server_subagents as subagents
from gateway.platforms.api_server import APIServerAdapter
from gateway.platforms.api_server_runs import _RunStream
from tools import delegate_tool_pause as pause
from tools.delegate_tool_registry import _active_subagents, _active_subagents_lock, _register_subagent


class _Root:
    def __init__(self):
        self.steered: list[str] = []
        self.tool_progress_callback = None
        self.session_id = "root-session"

    def steer(self, text):
        self.steered.append(text)
        return True


class _Child:
    def __init__(self, root, accepts=True):
        self._delegate_parent_ref = weakref.ref(root)
        self._interrupt_requested = False
        self.steered: list[str] = []
        self.accepts = accepts
        self.session_id = "child-session"

    def steer(self, text):
        self.steered.append(text)
        return self.accepts

    def interrupt(self, message=None):
        self._interrupt_requested = True


@pytest.fixture
def adapter():
    return APIServerAdapter(PlatformConfig(enabled=True, extra={}))


@pytest.fixture
def run(adapter):
    """A live run with one registered child; cleans the process registries afterwards."""
    run_id = f"run_{uuid.uuid4().hex[:8]}"
    root = _Root()
    adapter._active_run_agents[run_id] = root
    adapter._run_streams[run_id] = _RunStream()
    adapter._set_run_status(run_id, "running")
    request = MagicMock()
    request.headers = {}
    adapter._run_owners[run_id] = adapter._run_idempotency_scope(request)
    child = _Child(root)
    sid = f"sa-0-{uuid.uuid4().hex[:8]}"
    _register_subagent({"subagent_id": sid, "goal": "Keyword research", "model": "m1", "depth": 0,
                        "started_at": 100.0, "tool_count": 2, "last_tool": "web_fetch", "agent": child,
                        "parent_id": None})
    created = [sid]
    yield SimpleNamespace(id=run_id, root=root, child=child, sid=sid, created=created)
    with _active_subagents_lock:
        for s in created:
            _active_subagents.pop(s, None)
    for s in created:
        pause.clear(s)
    pause.set_run_paused(root, False)


async def _call(cli, method, url, body=None):
    resp = await cli.request(method, url, json=body)
    try:
        data = await resp.json()
    except Exception:
        data = None
    return resp.status, data


def _app(adapter):
    app = web.Application()
    for method, path, handler in subagents.http_routes(adapter):
        app.router.add_route(method, path, handler)
    return app


def _finished(run_id, sid, goal="Backlink audit", status="timeout"):
    subagents._note(run_id, "subagent.start", None, {"subagent_id": sid, "goal": goal, "model": "m1", "depth": 0})
    subagents._note(run_id, "subagent.complete", None, {"subagent_id": sid, "status": status})


@pytest.mark.asyncio
async def test_unknown_run_answers_a_coded_404_for_the_link_probe(adapter):
    async with TestClient(TestServer(_app(adapter))) as cli:
        resp = await cli.get("/v1/runs/synus-probe-0/subagents")
        body = await resp.json()
    assert resp.status == 404
    assert body["error"]["code"] == "run_not_found"


@pytest.mark.asyncio
async def test_list_merges_live_and_finished_children(adapter, run):
    _finished(run.id, "sa-1-done")
    async with TestClient(TestServer(_app(adapter))) as cli:
        body = await (await cli.get(f"/v1/runs/{run.id}/subagents")).json()
    rows = {r["subagent_id"]: r for r in body["subagents"]}
    assert body["all_paused"] is False
    live = rows[run.sid]
    assert live["status"] == "running" and live["accepting_steer"] is True and live["paused"] is False
    assert live["goal"] == "Keyword research" and live["tool_count"] == 2 and live["last_tool"] == "web_fetch"
    done = rows["sa-1-done"]
    assert done["status"] == "timeout" and done["accepting_steer"] is False


@pytest.mark.asyncio
async def test_steer_queues_into_the_child(adapter, run):
    async with TestClient(TestServer(_app(adapter))) as cli:
        resp = await cli.post(f"/v1/runs/{run.id}/subagents/{run.sid}/steer", json={"input": "focus on EU"})
        body = await resp.json()
        run.child.accepts = False
        rejected = await (await cli.post(f"/v1/runs/{run.id}/subagents/{run.sid}/steer", json={"input": "x"})).json()
        empty = await cli.post(f"/v1/runs/{run.id}/subagents/{run.sid}/steer", json={"input": "  "})
    assert resp.status == 200 and body["status"] == "queued"
    assert run.child.steered[0] == "focus on EU"
    assert rejected["status"] == "rejected"
    assert empty.status == 400


@pytest.mark.asyncio
async def test_controls_on_unknown_and_finished_children(adapter, run):
    _finished(run.id, "sa-1-done", status="completed")
    async with TestClient(TestServer(_app(adapter))) as cli:
        missing = await _call(cli, "POST", f"/v1/runs/{run.id}/subagents/sa-9-nope/pause", {})
        finished = await _call(cli, "POST", f"/v1/runs/{run.id}/subagents/sa-1-done/stop", {})
        bad = await _call(cli, "POST", f"/v1/runs/{run.id}/subagents/bad%20id!/pause", {})
    assert missing[0] == 404 and missing[1]["code"] == "agent_not_found"
    assert finished[0] == 409 and finished[1]["code"] == "agent_finished"
    assert bad[0] == 400 and bad[1]["code"] == "invalid_agent_id"


@pytest.mark.asyncio
async def test_pause_resume_stop_and_all_variants(adapter, run):
    url = f"/v1/runs/{run.id}/subagents"
    async with TestClient(TestServer(_app(adapter))) as cli:
        assert (await cli.post(f"{url}/{run.sid}/pause", json={})).status == 202
        assert pause.pause_state(run.sid) == "paused"
        listed = await (await cli.get(url)).json()
        assert listed["subagents"][0]["status"] == "paused" and listed["subagents"][0]["paused"] is True
        assert (await cli.post(f"{url}/{run.sid}/resume", json={})).status == 202
        assert pause.pause_state(run.sid) is None
        assert (await cli.post(f"{url}/pause-all", json={})).status == 202
        listed = await (await cli.get(url)).json()
        assert listed["all_paused"] is True and listed["subagents"][0]["status"] == "queued"
        assert (await cli.post(f"{url}/resume-all", json={})).status == 202
        assert pause.pause_state(run.sid) is None
        assert (await cli.post(f"{url}/stop-all", json={})).status == 202
    assert run.child._interrupt_requested is True


@pytest.mark.asyncio
async def test_finished_run_is_not_running(adapter, run):
    adapter._set_run_status(run.id, "completed")
    async with TestClient(TestServer(_app(adapter))) as cli:
        status, body = await _call(cli, "GET", f"/v1/runs/{run.id}/subagents")
    assert status == 409 and body["code"] == "not_running"


@pytest.mark.asyncio
async def test_spawn_retry_and_summary_merge(adapter, run):
    _finished(run.id, "sa-1-old", goal="Backlink audit")
    fut: Future = Future()
    record = SimpleNamespace(agent=None, result=None)
    calls = []

    def _fake_launch(root, *, goal, context, role, model):
        calls.append({"goal": goal, "context": context, "role": role, "model": model})
        return "sa-0-new1", model or "default-model", fut, record

    url = f"/v1/runs/{run.id}/subagents"
    with patch.object(subagents, "_launch_child", _fake_launch):
        async with TestClient(TestServer(_app(adapter))) as cli:
            running = await _call(cli, "POST", url, {"retry_of": run.sid})
            unknown = await _call(cli, "POST", url, {"retry_of": "sa-7-gone"})
            bad_model = await _call(cli, "POST", url, {"goal": "x", "model": "bad model"})
            status, body = await _call(cli, "POST", url, {"retry_of": "sa-1-old", "model": "gpt-x"})
            _, listed = await _call(cli, "GET", url)
    run.created.append("sa-0-new1")
    assert running[0] == 409 and running[1]["code"] == "agent_running"
    assert unknown[0] == 404
    assert bad_model[0] == 400 and bad_model[1]["code"] == "invalid_model"
    assert status == 202
    assert body["subagent_id"] == "sa-0-new1" and body["goal"] == "Backlink audit" and body["model"] == "gpt-x"
    assert calls == [{"goal": "Backlink audit", "context": None, "role": "leaf", "model": "gpt-x"}]
    row = {r["subagent_id"]: r for r in listed["subagents"]}["sa-0-new1"]
    assert row["user_spawned"] is True and row["retry_of"] == "sa-1-old"
    record.result = SimpleNamespace(terminal_state=SimpleNamespace(value="SUCCEEDED"), summary="12 toxic links",
                                    error_message=None)
    fut.set_result(None)
    assert run.root.steered == ["[Synus] sa-0-new1 finished: 12 toxic links"]


@pytest.mark.asyncio
async def test_spawn_over_the_concurrency_limit(adapter, run):
    with patch("tools.delegate_tool_config._get_max_concurrent_children", return_value=1):
        async with TestClient(TestServer(_app(adapter))) as cli:
            status, body = await _call(cli, "POST", f"/v1/runs/{run.id}/subagents", {"goal": "more"})
    assert status == 409 and body["code"] == "limit"


def test_run_callback_forwards_tool_steps_and_coalesces_text(adapter):
    run_id = f"run_{uuid.uuid4().hex[:8]}"
    loop = asyncio.new_event_loop()
    pushed = []
    try:
        adapter._run_streams[run_id] = SimpleNamespace(put_nowait=pushed.append)
        cb = adapter._make_run_event_callback(run_id, loop)
        assert cb.accepts_subagent_extras is True
        ident = {"subagent_id": "sa-0-aa", "goal": "Crawl", "depth": 0}
        cb("subagent.start", None, "Crawl", None, **ident)
        cb("subagent.tool", "web_fetch", "https://abc.com", None, **ident, tool_call_id="sa-0-aa:t1", state="started")
        for chunk in ("Found ", "12 ", "pages"):
            cb("subagent.text", None, chunk, None, **ident)
        cb("subagent.tool", "web_fetch", None, None, **ident, tool_call_id="sa-0-aa:t1", state="completed",
           duration=0.4, error=False, result="200 OK")
        cb("subagent.update", None, None, None, **ident, status="paused", paused=True)
        cb("subagent.complete", None, None, None, **ident, status="completed", summary="done")
        loop.run_until_complete(asyncio.sleep(0))
    finally:
        loop.close()
    names = [e["event"] for e in pushed]
    assert names == ["subagent.start", "subagent.tool", "subagent.text", "subagent.tool", "subagent.update",
                     "subagent.complete"]
    started, text, ended, update = pushed[1], pushed[2], pushed[3], pushed[4]
    assert started["tool"] == "web_fetch" and started["state"] == "started" and started["preview"] == "https://abc.com"
    assert text["text"] == "Found 12 pages" and text["subagent_id"] == "sa-0-aa"
    assert ended["state"] == "completed" and ended["duration"] == 0.4 and ended["preview"] == "200 OK"
    assert update["status"] == "paused" and update["paused"] is True


def test_approval_raised_inside_a_child_names_it():
    from agent.subagent_lifecycle import bind_subagent_parent
    child = SimpleNamespace(_subagent_id="sa-3-abcd")
    with bind_subagent_parent(child):
        assert subagents.approval_subagent_id() == "sa-3-abcd"
    with bind_subagent_parent(SimpleNamespace()):
        assert subagents.approval_subagent_id() is None
