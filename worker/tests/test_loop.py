from __future__ import annotations

import asyncio

from nx_worker import tools as nx_tools
from nx_worker.client import Task
from nx_worker.loop import Worker
from nx_worker.tools import cron as nx_cron


class FakeClient:
    def __init__(self, scripts):
        self.scripts = list(scripts)
        self.events = []
        self.calls = []

    async def stream_chat_events(self, messages, model, tools=None):
        self.calls.append([dict(m) for m in messages])
        for ev in self.scripts.pop(0):
            yield ev

    async def post_event(self, task, kind, payload):
        self.events.append((kind, payload))

    async def aclose(self):
        pass


@nx_tools.register("loop_echo", "echo", {"type": "object", "properties": {}})
async def _echo(args):
    return {"echoed": args.get("v")}


def _task():
    return Task(id="t1", thread_id="th", goal="go")


def test_execute_dispatches_tools(cfg, run):
    client = FakeClient([
        [("text", "thinking "), ("tool_calls", [{"id": "c1", "name": "loop_echo", "arguments": '{"v": 7}'}])],
        [("text", "done")],
    ])
    w = Worker(cfg, client)
    run(w._execute(_task()))
    tool_msg = client.calls[1][-1]
    assert tool_msg["role"] == "tool" and '"echoed": 7' in tool_msg["content"]
    assert ("tool_call", {"name": "loop_echo", "ok": True, "error": None}) in client.events
    assert client.events[-1] == ("status", {"state": "done", "result": "thinking done"})


def test_execute_bad_args_and_unknown_tool(cfg, run):
    client = FakeClient([
        [("tool_calls", [{"id": "a", "name": "loop_echo", "arguments": "{oops"},
                         {"id": "b", "name": "nope", "arguments": ""}])],
        [("text", "ok")],
    ])
    run(Worker(cfg, client)._execute(_task()))
    msgs = client.calls[1][-2:]
    assert "bad tool arguments" in msgs[0]["content"]
    assert "unknown tool" in msgs[1]["content"]


def test_cron_runner_executes_job(cfg, run):
    client = FakeClient([[("text", "hi")]])
    w = Worker(cfg, client)
    run(w._run_cron_job({"job_id": "j", "name": "n", "task": {"goal": "do it"}}))
    assert client.calls[0][-1] == {"role": "user", "content": "do it"}
    assert client.events[-1][1]["state"] == "done"


def test_run_wires_cron(cfg, run, monkeypatch):
    seen = []

    async def start():
        seen.append("start")

    async def shutdown():
        seen.append("shutdown")

    monkeypatch.setattr(nx_cron, "start", start)
    monkeypatch.setattr(nx_cron, "shutdown", shutdown)

    class Idle(FakeClient):
        async def claim_task(self):
            return None

        async def heartbeat(self, n):
            pass

    w = Worker(cfg, Idle([]))

    async def go():
        t = asyncio.create_task(w.run())
        await asyncio.sleep(0.1)
        w.request_stop()
        return await asyncio.wait_for(t, 5)

    assert run(go()) == 0
    assert seen == ["start", "shutdown"]
    assert nx_cron._runner == w._run_cron_job
