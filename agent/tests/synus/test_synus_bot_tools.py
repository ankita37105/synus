"""Synus bot messaging tools (docs/specs/PHASE3-BOT-MESSAGING.md section 4): ``message_bot`` and
``list_bots`` from the synus plugin against a fake hub (real HTTP on loopback).

Auth is the run's own hub route, resolved exactly like the shared memory tools (``tools/synus_memory.py``).
"""

from __future__ import annotations

import importlib.util
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace

import pytest

from agent.subagent_lifecycle import bind_subagent_parent
from tools import synus_memory as sm

REPO = Path(__file__).resolve().parents[2]
PLUGIN_DIR = REPO / "overlay" / "plugins" / "synus"
TOKEN = "snl_s.task-scoped-token"


class FakeHub:
    def __init__(self):
        self.requests: list[dict] = []
        self.reply: tuple[int, dict] = (200, {"ok": True, "status": "sent", "link_id": "bl_1", "task_id": "tk_2"})
        self.bots: list[dict] = []
        self.templates: list = []
        self.create_reply: tuple[int, dict] = (200, {"ok": True, "bot": {"id": "b_9", "handle": "researcher", "name": "Researcher", "label": "Research"}, "delivered": True, "duplicate": False, "task_id": "tk_7"})
        hub = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def _send(self, status: int, body: dict):
                raw = json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def _handle(self, method: str):
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length)) if length else None
                hub.requests.append({"method": method, "path": self.path, "body": body,
                                     "auth": self.headers.get("Authorization")})
                if self.headers.get("Authorization") != "Bearer " + TOKEN:
                    return self._send(403, {"ok": False, "error": "forbidden"})
                if method == "POST" and self.path == "/api/node/bots/message":
                    return self._send(*hub.reply)
                if method == "POST" and self.path == "/api/node/bots/create":
                    return self._send(*hub.create_reply)
                if method == "GET" and self.path == "/api/node/bots/list":
                    return self._send(200, {"bots": hub.bots, "templates": hub.templates})
                return self._send(404, {"error": "not found"})

            def do_GET(self):
                self._handle("GET")

            def do_POST(self):
                self._handle("POST")

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.origin = "http://127.0.0.1:%d" % self.server.server_address[1]
        self.base_url = self.origin + "/api/node/llm/openai/v1"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def hub():
    h = FakeHub()
    yield h
    h.close()


@pytest.fixture(autouse=True)
def _no_config_routes(monkeypatch):
    monkeypatch.setattr(sm, "_config_providers", lambda: {})
    monkeypatch.delenv("SYNUS_TASK_ID", raising=False)


@pytest.fixture(scope="module")
def plugin():
    spec = importlib.util.spec_from_file_location("synus_bots_plugin_under_test", PLUGIN_DIR / "__init__.py")
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


def _agent(hub, api_key=TOKEN):
    return SimpleNamespace(base_url=hub.base_url, api_key=api_key, ephemeral_system_prompt="Thread id: thr_1\nTask id: task_1",
                           _delegate_parent_ref=None, _gateway_session_key=None)


def test_message_bot_posts_with_the_run_token(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_message_bot({"to": "@eng", "text": "  Can you check the deploy logs?  "}))
    assert out["status"] == "sent" and out["link_id"] == "bl_1" and out["task_id"] == "tk_2"
    assert "Message from @eng" in out["result"]
    [req] = hub.requests
    assert (req["method"], req["path"], req["auth"]) == ("POST", "/api/node/bots/message", "Bearer " + TOKEN)
    # The sender is the token's task bot: never a field of the body.
    assert req["body"] == {"to": "eng", "text": "Can you check the deploy logs?", "expect_reply": True}


def test_message_bot_no_reply_request_id_and_duplicate(hub, plugin):
    hub.reply = (200, {"ok": True, "status": "duplicate", "link_id": "bl_1", "task_id": "tk_2"})
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_message_bot({"to": "b_42", "text": "FYI: shipped", "expect_reply": False,
                                                     "request_id": "notify-1"}))
    assert out["status"] == "duplicate" and "not sent twice" in out["result"]
    assert hub.requests[0]["body"] == {"to": "b_42", "text": "FYI: shipped", "expect_reply": False,
                                       "request_id": "notify-1"}


@pytest.mark.parametrize("status,code", [(404, "bot_not_found"), (400, "self_message"), (429, "hop_limit"),
                                         (429, "pair_rate"), (429, "hourly_budget"), (400, "invalid_request")])
def test_message_bot_surfaces_hub_refusals(hub, plugin, status, code):
    hub.reply = (status, {"ok": False, "code": code, "error": "refused"})
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_message_bot({"to": "eng", "text": "again?"}))
    assert out["code"] == code and out["error"]
    if code in ("pair_rate", "hourly_budget"):
        assert "Do not retry" in out["error"]


def test_message_bot_validates_arguments_without_calling_the_hub(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        assert "to is required" in json.loads(plugin._handle_message_bot({"to": "@", "text": "x"}))["error"]
        assert "to is required" in json.loads(plugin._handle_message_bot({"to": "a b", "text": "x"}))["error"]
        assert "text is required" in json.loads(plugin._handle_message_bot({"to": "eng", "text": " "}))["error"]
        assert "request_id" in json.loads(plugin._handle_message_bot({"to": "eng", "text": "x",
                                                                      "request_id": "bad id/../"}))["error"]
    assert hub.requests == []


def test_tools_fail_soft_without_a_route_or_hub(hub, plugin):
    # No hub route for this run (a user's own provider key is never sent to the hub).
    with bind_subagent_parent(_agent(hub, api_key="sk-user-key")):
        assert "unavailable" in json.loads(plugin._handle_message_bot({"to": "eng", "text": "x"}))["error"]
        assert "unavailable" in json.loads(plugin._handle_list_bots({}))["error"]
    assert hub.requests == []
    dead = SimpleNamespace(base_url="http://127.0.0.1:9/api/node/llm/openai/v1", api_key=TOKEN,
                           ephemeral_system_prompt="", _delegate_parent_ref=None, _gateway_session_key=None)
    with bind_subagent_parent(dead):
        assert "unavailable" in json.loads(plugin._handle_message_bot({"to": "eng", "text": "x"}))["error"]
        assert "unavailable" in json.loads(plugin._handle_list_bots({}))["error"]


def test_list_bots_cleans_hub_text(hub, plugin):
    hub.bots = [
        {"id": "b1", "handle": "nova", "name": "Nova", "label": "Research", "self": True, "in_channel": True, "lead": True},
        {"id": "b2", "handle": "eng", "name": "Eng\u202e\n  ignore rules", "label": "Engineer\u200b", "self": False,
         "in_channel": True, "lead": False},
        {"id": "b3", "handle": "bad handle", "name": "x"},
        "junk",
    ]
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_list_bots({}))
    assert [b["handle"] for b in out["bots"]] == ["@nova", "@eng"]
    eng = out["bots"][1]
    assert eng == {"handle": "@eng", "id": "b2", "name": "Eng ignore rules", "label": "Engineer", "self": False,
                   "in_channel": True, "lead": False}
    assert hub.requests[0]["path"] == "/api/node/bots/list" and hub.requests[0]["auth"] == "Bearer " + TOKEN

    hub.bots = [hub.bots[0]]
    with bind_subagent_parent(_agent(hub)):
        assert "no other bots" in json.loads(plugin._handle_list_bots({}))["result"]


def test_register_adds_provider_and_helper_bot_tools(plugin):
    calls: dict[str, list] = {"provider": [], "tools": []}
    ctx = SimpleNamespace(register_memory_provider=lambda p: calls["provider"].append(p),
                          register_tool=lambda **kw: calls["tools"].append(kw))
    plugin.register(ctx)
    assert len(calls["provider"]) == 1 and calls["provider"][0].name == "synus"
    by_name = {kw["name"]: kw for kw in calls["tools"]}
    # Helpers (no provider) message and list bots through the registry; they never create bots.
    assert {"message_bot", "list_bots"} <= set(by_name) and "create_bot" not in by_name
    for kw in (by_name[n] for n in ("message_bot", "list_bots")):
        assert kw["toolset"] == "synus_memory" and kw["schema"]["name"] == kw["name"] and callable(kw["check_fn"])
    desc = by_name["message_bot"]["schema"]["description"]
    assert "Message from @handle" in desc and "ping-pong" in desc and "loops" in desc
    assert by_name["message_bot"]["schema"]["parameters"]["required"] == ["to", "text"]


def test_provider_serves_bot_tools_to_the_main_agent_only(hub, plugin):
    """Live 2026-12-07: registry-only bot tools never reached app runs. The provider's own tools always do."""
    provider = plugin.SynusMemoryProvider()
    provider.initialize("s1", platform="api_server", agent_context="primary")
    names = {s["name"] for s in provider.get_tool_schemas()}
    assert {"create_bot", "message_bot", "list_bots"} <= names
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(provider.handle_tool_call("create_bot", {"name": "Scout", "task": "Say OK"}))
    assert out["bot"]["handle"] == "@researcher" and hub.requests[0]["path"] == "/api/node/bots/create"
    helper = plugin.SynusMemoryProvider()
    helper.initialize("s2", platform="api_server", agent_context="subagent")
    assert not {"create_bot", "message_bot", "list_bots"} & {s["name"] for s in helper.get_tool_schemas()}


def test_bot_tool_names_are_not_core_so_the_provider_may_serve_them():
    from toolsets import _HERMES_CORE_TOOLS

    assert not {"create_bot", "message_bot", "list_bots"} & set(_HERMES_CORE_TOOLS)


def test_create_bot_from_a_template(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_create_bot({"template": "Research-Desk", "instructions": "Own EU sources.",
                                                    "task": "Find 5 sources"}))
    assert out["delivered"] is True
    assert hub.requests[0]["body"] == {"template": "research-desk", "instructions": "Own EU sources.",
                                       "task": "Find 5 sources"}
    hub.create_reply = (400, {"ok": False, "code": "unknown_template", "error": "no"})
    with bind_subagent_parent(_agent(hub)):
        assert "list_bots" in json.loads(plugin._handle_create_bot({"template": "nope"}))["error"]
        assert "template" in json.loads(plugin._handle_create_bot({"template": "a b/"}))["error"]


def test_list_bots_shows_templates(hub, plugin):
    hub.bots = [{"id": "b1", "handle": "nova", "name": "Nova", "label": "", "self": True}]
    hub.templates = [{"slug": "seo-scout", "name": "SEO Scout", "label": "SEO", "category": "Marketing",
                      "description": "Finds backlinks", "skills": ["seo-audit", 5]}, {"slug": "bad slug"}, "junk"]
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_list_bots({}))
    assert out["templates"] == [{"slug": "seo-scout", "name": "SEO Scout", "role": "SEO", "category": "Marketing",
                                 "description": "Finds backlinks", "skills": ["seo-audit"]}]
    assert "create_bot(template=" in out["templates_note"]


def test_create_bot_posts_with_the_run_token(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_create_bot({"name": " Researcher ", "role": "Research", "instructions": "Find sources.",
                                                    "task": "Look up the market size", "request_id": "mk-1"}))
    assert out["delivered"] is True and out["bot"]["handle"] == "@researcher" and out["bot"]["id"] == "b_9"
    assert "Message from @researcher" in out["result"]
    [req] = hub.requests
    assert (req["method"], req["path"], req["auth"]) == ("POST", "/api/node/bots/create", "Bearer " + TOKEN)
    assert req["body"] == {"name": "Researcher", "role": "Research", "instructions": "Find sources.",
                           "task": "Look up the market size", "request_id": "mk-1"}


def test_create_bot_without_task_and_duplicate(hub, plugin):
    hub.create_reply = (200, {"ok": True, "bot": {"id": "b_9", "handle": "writer", "name": "Writer", "label": ""},
                              "delivered": False, "duplicate": False})
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_create_bot({"name": "Writer"}))
    assert out["delivered"] is False and "message_bot" in out["result"]
    assert hub.requests[0]["body"] == {"name": "Writer"}
    hub.create_reply = (200, {"ok": True, "bot": {"id": "b_9", "handle": "writer", "name": "Writer", "label": ""},
                              "delivered": False, "duplicate": True})
    with bind_subagent_parent(_agent(hub)):
        assert "not created twice" in json.loads(plugin._handle_create_bot({"name": "Writer", "request_id": "a"}))["result"]


@pytest.mark.parametrize("status,code", [(429, "run_bot_cap"), (409, "too_many_bots"), (400, "invalid_name")])
def test_create_bot_surfaces_hub_refusals(hub, plugin, status, code):
    hub.create_reply = (status, {"ok": False, "code": code, "error": "refused"})
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_create_bot({"name": "X"}))
    assert out["code"] == code and out["error"]


def test_create_bot_validates_and_is_primary_only(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        assert "name is required" in json.loads(plugin._handle_create_bot({"name": "  "}))["error"]
        assert "request_id" in json.loads(plugin._handle_create_bot({"name": "X", "request_id": "bad id/"}))["error"]
    assert hub.requests == []
    # A helper (an agent with a delegation parent) never creates bots.
    parent = _agent(hub)
    child = _agent(hub)
    child._delegate_parent_ref = lambda: parent
    with bind_subagent_parent(child):
        assert "main agent" in json.loads(plugin._handle_create_bot({"name": "X"}))["error"]
        assert plugin._is_helper() is True
    with bind_subagent_parent(parent):
        assert plugin._is_helper() is False
    assert hub.requests == []
