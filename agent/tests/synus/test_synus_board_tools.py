"""Board tools of the synus plugin (docs/design/BOARD-API.md "Node routes") against a fake hub on loopback."""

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

PLUGIN_DIR = Path(__file__).resolve().parents[2] / "overlay" / "plugins" / "synus"
TOKEN = "snl_s.task-scoped-token"


class FakeHub:
    def __init__(self):
        self.requests: list[dict] = []
        self.refuse: tuple[int, dict] | None = None
        hub = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def _reply(self, body, status=200):
                raw = json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def _handle(self, method):
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length)) if length else None
                hub.requests.append({"method": method, "path": self.path, "body": body,
                                     "auth": self.headers.get("Authorization"),
                                     "task": self.headers.get("X-Synus-Task-Id")})
                if hub.refuse:
                    return self._reply(hub.refuse[1], hub.refuse[0])
                if method == "GET" and self.path.startswith("/api/node/board"):
                    return self._reply({"board_id": "bot_1", "items": [
                        {"id": "it1", "status": "todo", "title": "Write spec", "assignee": "bot_1"},
                        {"id": "it2", "status": "blocked", "title": "Deploy", "blocked_reason": "need API key"}]})
                if method == "POST" and self.path == "/api/node/board":
                    return self._reply({"item": {"id": "it3", "status": body.get("status", "todo"),
                                                 "title": body["title"]}}, 201)
                if method == "POST" and self.path.endswith("/move"):
                    return self._reply({"item": {"id": self.path.split("/")[-2], "status": body["status"],
                                                 "title": "Deploy", "blocked_reason": body.get("reason", "")}})
                return self._reply({"error": "not found"}, 404)

            def do_GET(self):
                self._handle("GET")

            def do_POST(self):
                self._handle("POST")

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.base_url = "http://127.0.0.1:%d/api/node/llm/openai/v1" % self.server.server_address[1]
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


@pytest.fixture
def plugin():
    spec = importlib.util.spec_from_file_location("synus_board_plugin_under_test", PLUGIN_DIR / "__init__.py")
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


def _agent(hub):
    return SimpleNamespace(base_url=hub.base_url, api_key=TOKEN, ephemeral_system_prompt="Thread id: thr_1\nTask id: task_1",
                           _delegate_parent_ref=None, _gateway_session_key=None)


def test_board_list_add_move(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        listing = plugin._handle_board_list({"status": "todo"})
        assert "Board bot_1 (2 items)" in listing
        assert "- it1 [todo] Write spec (assignee: bot_1)" in listing
        assert "BLOCKED: need API key" in listing
        added = plugin._handle_board_add({"title": "Ship it", "status": "in_progress", "ref": "task_9"})
        assert "it3 [in_progress] Ship it" in added
        moved = plugin._handle_board_move({"id": "it2", "status": "blocked", "reason": "need API key"})
        assert "it2 [blocked]" in moved
    get, post, move = hub.requests
    assert get["path"] == "/api/node/board?status=todo" and get["auth"] == "Bearer " + TOKEN and get["task"] == "task_1"
    assert post["body"] == {"title": "Ship it", "status": "in_progress", "ref": "task_9"}
    assert move["path"] == "/api/node/board/it2/move"
    assert move["body"] == {"status": "blocked", "reason": "need API key"}


def test_blocked_needs_reason_and_status_validated(hub, plugin):
    with bind_subagent_parent(_agent(hub)):
        assert "reason is required" in json.loads(plugin._handle_board_move({"id": "it2", "status": "blocked"}))["error"]
        assert "status must be one of" in json.loads(plugin._handle_board_move({"id": "it2", "status": "x"}))["error"]
        assert "status must be one of" in json.loads(plugin._handle_board_list({"status": "x"}))["error"]
        assert "title is required" in json.loads(plugin._handle_board_add({}))["error"]
    assert hub.requests == []


def test_hub_refusal_is_readable_text(hub, plugin):
    hub.refuse = (400, {"message": "unknown status"})
    with bind_subagent_parent(_agent(hub)):
        out = json.loads(plugin._handle_board_move({"id": "it2", "status": "done"}))
    assert "400" in out["error"] and "unknown status" in out["error"]


def test_no_route_does_not_raise(plugin):
    assert "not reachable" in json.loads(plugin._handle_board_list({}))["error"]


def test_register_adds_tools(plugin):
    seen = {}
    ctx = SimpleNamespace(register_memory_provider=lambda p: seen.setdefault("p", p),
                          register_tool=lambda **kw: seen.setdefault("tools", []).append(kw["name"]))
    plugin.register(ctx)
    # register() also adds the bot messaging tools (Phase 3); the board tools come in this order
    assert [t for t in seen["tools"] if t.startswith("board_")] == ["board_list", "board_add", "board_move"]
