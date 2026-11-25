"""X-Synus-Run-Token: the run's scoped hub token rides connector (MCP) calls, per call, to the hub only."""
import asyncio
import contextvars

import httpx
import pytest

from tools import synus_run_token as rt

HUB = "https://hub.example/api/mcp"


def _send(hook, url):
    req = httpx.Request("POST", url)
    asyncio.run(hook(req))
    return req.headers.get(rt.HEADER)


def test_token_from_body_accepts_only_scoped_tokens():
    assert rt.token_from_body({"connector_run_token": "snl_s.a.b"}) == "snl_s.a.b"
    for bad in (None, "", "nt_x", "snl_a b", "snl_\n", 5, "snl_" + "x" * 600):
        assert rt.token_from_body({"connector_run_token": bad}) == ""
    assert rt.token_from_body({}) == "" and rt.token_from_body(None) == ""


def test_other_servers_get_no_hook():
    assert rt.make_request_hook("github", HUB) is None


def test_header_only_while_a_call_is_in_flight():
    hook = rt.make_request_hook(rt.CONNECTORS_SERVER_NAME, HUB)
    assert _send(hook, HUB) is None  # list_tools / keepalive: no token
    rt.publish_call_token(rt.CONNECTORS_SERVER_NAME, "snl_s.run1")
    try:
        assert _send(hook, HUB) == "snl_s.run1"
    finally:
        rt.clear_call_token(rt.CONNECTORS_SERVER_NAME)
    assert _send(hook, HUB) is None


def test_second_call_replaces_first_and_cross_origin_never_gets_it():
    hook = rt.make_request_hook(rt.CONNECTORS_SERVER_NAME, HUB)
    rt.publish_call_token(rt.CONNECTORS_SERVER_NAME, "snl_s.run1")
    rt.clear_call_token(rt.CONNECTORS_SERVER_NAME)
    rt.publish_call_token(rt.CONNECTORS_SERVER_NAME, "snl_s.run2")
    try:
        assert _send(hook, HUB) == "snl_s.run2"
        assert _send(hook, "https://evil.example/api/mcp") is None  # redirect off the hub origin
        assert _send(hook, "http://hub.example/api/mcp") is None
    finally:
        rt.clear_call_token(rt.CONNECTORS_SERVER_NAME)


def test_publish_ignores_other_servers_and_empty_token():
    rt.publish_call_token("github", "snl_s.x")
    rt.publish_call_token(rt.CONNECTORS_SERVER_NAME, "")
    assert rt._inflight == {}


def test_contextvar_is_per_run():
    def run(tok):
        reset = rt.set_run_token(tok)
        try:
            return rt.current_run_token()
        finally:
            rt.reset_run_token(reset)

    a = contextvars.copy_context().run(run, "snl_s.a")
    b = contextvars.copy_context().run(run, "snl_s.b")
    assert (a, b) == ("snl_s.a", "snl_s.b")
    assert rt.current_run_token() == ""
    assert rt.set_run_token("") is None


def test_parked_token_is_single_use():
    rt.hold_run_token("run_1", "snl_s.p")
    assert rt.take_run_token("run_1") == "snl_s.p"
    assert rt.take_run_token("run_1") == ""
    rt.hold_run_token("run_2", "snl_s.q")
    rt.drop_run_token("run_2")
    assert rt.take_run_token("run_2") == ""
