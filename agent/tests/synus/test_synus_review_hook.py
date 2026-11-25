"""Synus bot rules on the node (Phase 4): the best-effort ``pre_tool_call`` review hook of the ``synus``
plugin (overlay/plugins/synus/review_hook.py) against a fake hub on loopback."""

from __future__ import annotations

import importlib.util
import json
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace

import pytest

from agent.subagent_lifecycle import bind_subagent_parent
from tools import synus_memory as sm

REPO = Path(__file__).resolve().parents[2]
PLUGIN_DIR = REPO / "overlay" / "plugins" / "synus"
TOKEN = "snl_s.task-scoped-token"


def _load(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


rh = _load("synus_review_hook_under_test", PLUGIN_DIR / "review_hook.py")


class FakeHub:
    def __init__(self):
        self.requests: list[dict] = []
        self.reply: dict = {"action": "allow"}
        self.status = 200
        self.delay = 0.0
        hub = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_POST(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length) or b"{}")
                hub.requests.append({"path": self.path, "body": body, "auth": self.headers.get("Authorization")})
                if hub.delay:
                    time.sleep(hub.delay)
                raw = json.dumps(hub.reply if hub.status == 200 else {"error": "x"}).encode()
                try:
                    self.send_response(hub.status)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(raw)))
                    self.end_headers()
                    self.wfile.write(raw)
                except OSError:
                    pass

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
def _clean(monkeypatch):
    monkeypatch.setattr(sm, "_config_providers", lambda: {})
    monkeypatch.delenv("SYNUS_TASK_ID", raising=False)
    rh._reset_cache_for_tests()
    yield
    rh._reset_cache_for_tests()


def _agent(hub):
    return SimpleNamespace(base_url=hub.base_url, api_key=TOKEN, ephemeral_system_prompt="Thread id: thr_1\nTask id: task_1",
                           _delegate_parent_ref=None, _gateway_session_key=None)


def _call(hub, tool, args):
    with bind_subagent_parent(_agent(hub)):
        return rh.pre_tool_call(tool_name=tool, args=args, task_id="hermes-internal")


# --------------------------------------------------------------------------- classifier

@pytest.mark.parametrize("tool,args,want", [
    ("terminal", {"command": "ls"}, True),
    ("execute_code", {"code": "print(1)"}, True),
    ("send_message", {"target": "telegram", "message": "hi"}, True),
    ("browser_exec", {"code": "page.click('#buy')"}, True),
    ("browser_exec", {"code": "print(page.title())"}, False),
    ("browser_cdp", {"method": "Input.dispatchMouseEvent", "params": {}}, True),
    ("browser_cdp", {"method": "Target.getTargets"}, False),
    ("mcp__github__create_pull_request", {}, True),
    ("mcp__stripe__createRefund", {}, True),
    ("mcp__notion__deletePage", {}, True),
    ("mcp__github__list_issues", {}, False),
    ("mcp__drive__search_files", {}, False),
    ("mcp__synus_connectors__gmail_send", {}, False),  # decided on the hub already
    ("read_file", {"path": "/etc/passwd"}, False),
    ("web_search", {"query": "send money"}, False),
    ("write_file", {"path": "/tmp/x", "content": "y"}, False),
    ("synus_memory_search", {"query": "x"}, False),
])
def test_classifier(tool, args, want):
    assert rh.is_side_effect(tool, args) is want


# --------------------------------------------------------------------------- hook

def test_block_returns_directive(hub):
    hub.reply = {"action": "block", "message": "rule: never force-push‮"}
    out = _call(hub, "terminal", {"command": "git push --force origin main"})
    assert out == {"action": "block", "message": "Blocked by your Synus rules for this bot: rule: never force-push"}
    req = hub.requests[-1]
    assert req["path"] == "/api/node/review" and req["auth"] == "Bearer " + TOKEN
    assert req["body"]["tool"] == "terminal" and req["body"]["task_id"] == "task_1"
    assert req["body"]["summary"] == "git push --force origin main"
    assert req["body"]["args"] == {"command": "git push --force origin main"}


@pytest.mark.parametrize("action", ["allow", "ask", "weird", ""])
def test_allow_and_ask_continue(hub, action):
    hub.reply = {"action": action, "message": "fine"}
    assert _call(hub, "send_message", {"target": "slack", "message": "hello"}) is None
    assert len(hub.requests) == 1


def test_timeout_fails_open_within_budget(hub):
    hub.delay = 1.0
    hub.reply = {"action": "block", "message": "late"}
    start = time.monotonic()
    with bind_subagent_parent(_agent(hub)):
        out = rh.review("terminal", {"command": "rm -rf /tmp/x"}, sm.resolve_auth(), "task_1", budget=0.3)
    assert out is None
    assert time.monotonic() - start < 0.9


def test_404_fails_open_and_is_cached(hub):
    hub.status = 404
    assert _call(hub, "terminal", {"command": "ls"}) is None
    assert _call(hub, "terminal", {"command": "ls -la"}) is None
    assert len(hub.requests) == 1  # an older hub is asked once per process


def test_other_errors_fail_open_and_are_not_cached(hub):
    hub.status = 500
    assert _call(hub, "terminal", {"command": "ls"}) is None
    hub.status = 200
    hub.reply = {"action": "block", "message": "no"}
    assert _call(hub, "terminal", {"command": "ls"})["action"] == "block"
    assert len(hub.requests) == 2


def test_unreachable_hub_fails_open():
    dead = SimpleNamespace(base_url="http://127.0.0.1:9/api/node/llm/openai/v1", api_key=TOKEN,
                           ephemeral_system_prompt="", _delegate_parent_ref=None, _gateway_session_key=None)
    with bind_subagent_parent(dead):
        assert rh.pre_tool_call(tool_name="terminal", args={"command": "ls"}) is None


def test_read_only_tool_never_calls(hub):
    for tool, args in (("read_file", {"path": "x"}), ("web_search", {"query": "q"}), ("mcp__github__get_issue", {})):
        assert _call(hub, tool, args) is None
    assert hub.requests == []


def test_no_hub_route_no_call(hub):
    assert rh.pre_tool_call(tool_name="terminal", args={"command": "ls"}) is None  # no agent bound, no config route
    assert hub.requests == []


def test_large_args_are_clipped(hub):
    _call(hub, "execute_code", {"code": "x = 1\n" + "y" * 50_000})
    body = hub.requests[-1]["body"]
    assert len(json.dumps(body)) < rh.MAX_BODY_BYTES
    assert body["summary"] == "x = 1"


def test_plugin_register_adds_the_hook():
    plugin = _load("synus_plugin_register_under_test", PLUGIN_DIR / "__init__.py")
    calls = []
    ctx = SimpleNamespace(register_memory_provider=lambda p: calls.append(("provider", p.name)),
                          register_tool=lambda **kw: None,
                          register_hook=lambda name, cb, **kw: calls.append(("hook", name, cb.__name__)))
    plugin.register(ctx)
    assert ("provider", "synus") in calls and ("hook", "pre_tool_call", "pre_tool_call") in calls
    # A context without register_hook still gets the provider.
    calls.clear()
    plugin.register(SimpleNamespace(register_memory_provider=lambda p: calls.append(("provider", p.name)),
                                    register_tool=lambda **kw: None))
    assert calls == [("provider", "synus")]
