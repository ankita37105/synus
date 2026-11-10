"""HubClient request shaping and error mapping, using httpx.MockTransport (no network)."""
from __future__ import annotations

import json

import httpx
import pytest

from nx_worker.client import AuthError, HubClient, HubError, Task


class Hub:
    """Records requests and replies via a per-path handler map."""

    def __init__(self, **routes):
        self.requests: list[httpx.Request] = []
        self.routes = routes
        self.logins = 0

    def __call__(self, req: httpx.Request) -> httpx.Response:
        self.requests.append(req)
        if req.url.path == "/api/worker/login":
            self.logins += 1
            if "login" in self.routes:
                return self.routes["login"](req)
            return httpx.Response(200, json={"access_token": f"at{self.logins}", "user_id": "u1",
                                             "expires_in": 3600})
        h = self.routes.get(req.url.path)
        return h(req) if h else httpx.Response(200, json={})

    def client(self, cfg) -> HubClient:
        return HubClient(cfg, transport=httpx.MockTransport(self))


def route(path, handler):
    return {path: handler}


def test_login_request_shape(run, cfg):
    hub = Hub()

    async def go():
        async with hub.client(cfg) as c:
            await c.login()
            return c.user_id

    assert run(go()) == "u1"
    req = hub.requests[0]
    assert req.method == "POST" and str(req.url) == "http://hub.test/api/worker/login"
    assert json.loads(req.content) == {"token": "tok-secret", "name": "w1"}
    assert req.headers["user-agent"] == "nx-worker/1.0"


@pytest.mark.parametrize("status", [401, 403])
def test_login_rejected_raises_auth_error(run, cfg, status):
    hub = Hub(login=lambda r: httpx.Response(status))

    async def go():
        async with hub.client(cfg) as c:
            await c.login()

    with pytest.raises(AuthError) as ei:
        run(go())
    assert ei.value.retryable is False and ei.value.status == status


def test_login_missing_token_and_server_error(run, cfg):
    async def go(handler):
        async with Hub(login=handler).client(cfg) as c:
            await c.login()

    with pytest.raises(HubError, match="access_token") as ei:
        run(go(lambda r: httpx.Response(200, json={})))
    assert ei.value.retryable is False
    with pytest.raises(HubError) as ei:
        run(go(lambda r: httpx.Response(503, text="down")))
    assert ei.value.retryable is True and ei.value.status == 503


def test_transport_error_wrapped(run, cfg):
    def boom(req):
        raise httpx.ConnectError("refused")

    async def go():
        async with HubClient(cfg, transport=httpx.MockTransport(boom)) as c:
            await c.login()

    with pytest.raises(HubError, match="transport error"):
        run(go())


def test_claim_task_shape_and_parse(run, cfg):
    payload = {"id": 7, "thread_id": "th", "goal": "do it", "model": "m", "node_id": "n",
               "context": [{"role": "user", "content": "hi"}, "junk", {"content": "x"}]}
    hub = Hub(**route("/api/worker/tasks/next", lambda r: httpx.Response(200, json=payload)))

    async def go():
        async with hub.client(cfg) as c:
            return await c.claim_task()

    t = run(go())
    assert isinstance(t, Task)
    assert (t.id, t.thread_id, t.goal, t.model, t.node_id) == ("7", "th", "do it", "m", "n")
    assert t.context == [{"role": "user", "content": "hi"}, {"role": "user", "content": "x"}]
    req = hub.requests[-1]
    assert req.method == "GET" and req.url.params["wait"] == "5"
    assert req.headers["authorization"] == "Bearer at1"


@pytest.mark.parametrize("status", [204, 404])
def test_claim_task_none_when_no_work(run, cfg, status):
    hub = Hub(**route("/api/worker/tasks/next", lambda r: httpx.Response(status)))

    async def go():
        async with hub.client(cfg) as c:
            return await c.claim_task()

    assert run(go()) is None


def test_claim_task_missing_id(run, cfg):
    hub = Hub(**route("/api/worker/tasks/next", lambda r: httpx.Response(200, json={"goal": "x"})))

    async def go():
        async with hub.client(cfg) as c:
            await c.claim_task()

    with pytest.raises(HubError, match="missing 'id'"):
        run(go())


def test_relogin_once_on_401(run, cfg):
    calls = {"n": 0}

    def tasks(req):
        calls["n"] += 1
        return httpx.Response(401) if calls["n"] == 1 else httpx.Response(204)

    hub = Hub(**route("/api/worker/tasks/next", tasks))

    async def go():
        async with hub.client(cfg) as c:
            return await c.claim_task()

    assert run(go()) is None
    assert hub.logins == 2
    auth = [r.headers["authorization"] for r in hub.requests if r.url.path.endswith("next")]
    assert auth == ["Bearer at1", "Bearer at2"]


def test_persistent_401_raises_auth_error(run, cfg):
    hub = Hub(**route("/api/worker/heartbeat", lambda r: httpx.Response(401)))

    async def go():
        async with hub.client(cfg) as c:
            await c.heartbeat(1)

    with pytest.raises(AuthError):
        run(go())
    assert hub.logins == 2


def test_post_event_shape(run, cfg):
    hub = Hub()
    task = Task(id="t1", thread_id="th", goal="g", node_id="nd")

    async def go():
        async with hub.client(cfg) as c:
            await c.post_event(task, "status", {"state": "running"})

    run(go())
    req = hub.requests[-1]
    assert req.method == "POST" and req.url.path == "/api/worker/events"
    assert json.loads(req.content) == {"task_id": "t1", "thread_id": "th", "node_id": "nd",
                                       "kind": "status", "payload": {"state": "running"}}


def test_heartbeat_shape(run, cfg):
    hub = Hub()

    async def go():
        async with hub.client(cfg) as c:
            await c.heartbeat(3)

    run(go())
    assert json.loads(hub.requests[-1].content) == {"name": "w1", "running": 3}


@pytest.mark.parametrize("status,retryable", [(500, True), (429, True), (408, True),
                                              (400, False), (404, False)])
def test_error_status_retryability(run, cfg, status, retryable):
    hub = Hub(**route("/api/worker/heartbeat", lambda r: httpx.Response(status, text="err")))

    async def go():
        async with hub.client(cfg) as c:
            await c.heartbeat(0)

    with pytest.raises(HubError) as ei:
        run(go())
    assert ei.value.status == status and ei.value.retryable is retryable


def sse(*events: str) -> bytes:
    return "".join(f"data: {e}\n\n" for e in events).encode()


def chunk(text: str) -> str:
    return json.dumps({"choices": [{"delta": {"content": text}}]})


def test_stream_chat_shape_and_deltas(run, cfg):
    body = sse(chunk("Hel"), "not json", json.dumps({"choices": [{"delta": {}}]}), chunk("lo"),
               "[DONE]", chunk("ignored"))
    hub = Hub(**route("/v1/chat/completions", lambda r: httpx.Response(
        200, content=body, headers={"content-type": "text/event-stream"})))
    msgs = [{"role": "user", "content": "hi"}]

    async def go():
        async with hub.client(cfg) as c:
            return [d async for d in c.stream_chat(msgs, "")]

    assert run(go()) == ["Hel", "lo"]
    req = hub.requests[-1]
    assert req.headers["authorization"] == "Bearer at1"
    assert json.loads(req.content) == {"model": "def-model", "messages": msgs, "stream": True}


def test_stream_chat_explicit_model(run, cfg):
    hub = Hub(**route("/v1/chat/completions",
                      lambda r: httpx.Response(200, content=sse("[DONE]"))))

    async def go():
        async with hub.client(cfg) as c:
            return [d async for d in c.stream_chat([], "gpt-x")]

    assert run(go()) == []
    assert json.loads(hub.requests[-1].content)["model"] == "gpt-x"


@pytest.mark.parametrize("status,retryable", [(402, False), (429, True), (502, True), (400, False)])
def test_stream_chat_errors(run, cfg, status, retryable):
    hub = Hub(**route("/v1/chat/completions", lambda r: httpx.Response(status, text="no credits")))

    async def go():
        async with hub.client(cfg) as c:
            return [d async for d in c.stream_chat([], "m")]

    with pytest.raises(HubError) as ei:
        run(go())
    assert ei.value.status == status and ei.value.retryable is retryable
    assert "no credits" in str(ei.value)


def test_stream_chat_401_is_auth_error(run, cfg):
    hub = Hub(**route("/v1/chat/completions", lambda r: httpx.Response(401)))

    async def go():
        async with hub.client(cfg) as c:
            return [d async for d in c.stream_chat([], "m")]

    with pytest.raises(AuthError):
        run(go())
