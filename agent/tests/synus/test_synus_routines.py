"""Phase 2 routines on the agent side: overlay/bin/synus-routine (quiet file synus-link picks up) and the
synus provider's routine_create / routine_list / routine_update tools against a fake hub (loopback HTTP)."""

from __future__ import annotations

import importlib.util
import json
import os
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from types import SimpleNamespace

import pytest

from agent.subagent_lifecycle import bind_subagent_parent
from tests.synus.conftest import REPO_ROOT
from tools import synus_memory as sm

CLI = REPO_ROOT / "overlay" / "bin" / "synus-routine"
PLUGIN_DIR = REPO_ROOT / "overlay" / "plugins" / "synus"
TOKEN = "snl_s.task-scoped-token"


# --------------------------------------------------------------------------- CLI

def _run(tmp_path, *args, task_env=None):
    env = {k: v for k, v in os.environ.items() if k != "SYNUS_TASK_ID"}
    env["SYNUS_ROUTINES_DIR"] = str(tmp_path / "routines")
    if task_env:
        env["SYNUS_TASK_ID"] = task_env
    return subprocess.run([sys.executable, str(CLI), *args], env=env, capture_output=True, text=True, encoding="utf-8")


def _read(tmp_path, key):
    return json.loads((tmp_path / "routines" / (key + ".json")).read_text(encoding="utf-8"))


def test_quiet_writes_file(tmp_path):
    assert _run(tmp_path, "quiet", "--task", "t-1.9f3e", "no new", "issues").returncode == 0
    assert _read(tmp_path, "t-1.9f3e") == {"task_id": "t-1.9f3e", "kind": "quiet", "reason": "no new issues"}
    assert not [p for p in (tmp_path / "routines").iterdir() if p.name.startswith(".routine-")]
    # Reason optional; the last call wins.
    assert _run(tmp_path, "quiet", "--task", "t-1.9f3e").returncode == 0
    assert _read(tmp_path, "t-1.9f3e")["reason"] == ""


def test_quiet_task_from_env_and_validation(tmp_path):
    assert _run(tmp_path, "quiet", "nothing", task_env="abc-1.2_x.9f3e").returncode == 0
    assert _read(tmp_path, "abc-1.2_x.9f3e")["reason"] == "nothing"
    assert _run(tmp_path, "quiet", "--task", "../evil", "x").returncode == 2
    assert _run(tmp_path, "quiet", "--task", "..", "x").returncode == 2
    assert _run(tmp_path, "quiet", "--task", "a" * 129, "x").returncode == 2
    assert _run(tmp_path, "quiet", "x").returncode == 2  # no task
    assert _run(tmp_path, "report", "--task", "t", "x").returncode == 2  # unknown kind
    assert _run(tmp_path).returncode == 2


def test_reason_is_capped(tmp_path):
    p = _run(tmp_path, "quiet", "--task", "t", "y" * 900)
    assert p.returncode == 0 and "shortened" in p.stderr
    assert len(_read(tmp_path, "t")["reason"]) == 500


def test_guide_documents_routines():
    doc = (REPO_ROOT / "overlay" / "SYNUS.md").read_text(encoding="utf-8")
    for needle in ("routine_create", "synus-routine quiet --task", "[quiet]", "disabled"):
        assert needle in doc


# --------------------------------------------------------------------------- tools

class FakeHub:
    def __init__(self):
        self.requests: list[dict] = []
        self.routines: list[dict] = []
        hub = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def _reply(self, body: dict, status: int = 200):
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
                    return self._reply({"error": "forbidden"}, 403)
                if self.path == "/api/node/routines" and method == "GET":
                    return self._reply({"routines": hub.routines})
                if self.path == "/api/node/routines" and method == "POST":
                    r = {"id": "rt_%d" % (len(hub.routines) + 1), "enabled": False, "created_by": "bot", **body}
                    hub.routines.append(r)
                    return self._reply(r, 201)
                if self.path.startswith("/api/node/routines/") and method == "PATCH":
                    rid = self.path.rsplit("/", 1)[1]
                    for r in hub.routines:
                        if r["id"] == rid:
                            r.update(body)
                            return self._reply(r)
                    return self._reply({"error": "routine not found"}, 404)
                return self._reply({"error": "not found"}, 404)

            def do_GET(self):
                self._handle("GET")

            def do_POST(self):
                self._handle("POST")

            def do_PATCH(self):
                self._handle("PATCH")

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


def _agent(base_url, key=TOKEN):
    return SimpleNamespace(base_url=base_url, api_key=key, ephemeral_system_prompt="Task id: task_1",
                           _delegate_parent_ref=None, _gateway_session_key=None)


def _provider(agent_context="primary"):
    spec = importlib.util.spec_from_file_location("synus_routines_plugin_under_test", PLUGIN_DIR / "__init__.py")
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    p = mod.SynusMemoryProvider(config=dict(mod.DEFAULTS))
    p.initialize("s1", platform="api_server", agent_context=agent_context)
    return p


def _call(p, agent, name, args):
    with bind_subagent_parent(agent):
        return json.loads(p.handle_tool_call(name, args))


def test_schemas_primary_only():
    assert [s["name"] for s in _provider().get_tool_schemas()] == ["routine_create", "routine_list", "routine_update"]
    assert _provider("subagent").get_tool_schemas() == []


def test_create_list_update(hub):
    p, a = _provider(), _agent(hub.base_url)
    out = _call(p, a, "routine_create", {"name": "Inbox check", "instruction": "Check the inbox, report new mail.",
                                         "schedules": [{"cron": "0  8 * * 1-5", "tz": "Europe/Berlin"}, "30 17 * * *"]})
    assert out["routine"]["enabled"] is False and out["routine"]["id"] == "rt_1"
    assert "DISABLED" in out["note"] and "Enable" in out["note"]
    sent = hub.requests[-1]
    assert sent["method"] == "POST" and sent["auth"] == "Bearer " + TOKEN
    assert sent["body"]["schedules"] == [{"cron": "0 8 * * 1-5", "tz": "Europe/Berlin"}, {"cron": "30 17 * * *", "tz": "UTC"}]

    out = _call(p, a, "routine_list", {})
    assert [r["name"] for r in out["routines"]] == ["Inbox check"]

    out = _call(p, a, "routine_update", {"id": "rt_1", "name": "Mail check", "enabled": False})
    assert hub.requests[-1]["method"] == "PATCH" and hub.requests[-1]["path"] == "/api/node/routines/rt_1"
    assert hub.requests[-1]["body"] == {"name": "Mail check", "enabled": False}
    assert out["routine"]["name"] == "Mail check" and "paused" in out["result"]

    out = _call(p, a, "routine_update", {"id": "rt_9", "name": "x"})
    assert "routine not found" in out["error"]


def test_validation_never_reaches_hub(hub):
    p, a = _provider(), _agent(hub.base_url)
    base = {"name": "n", "instruction": "do it"}
    for scheds in ([{"cron": "0 8 * *"}], [{"cron": "@daily"}], [{"cron": "0 8 * * * *"}], [],
                   [{"cron": "0 8 * * *", "tz": "Bad Zone;"}], [{"cron": "0 8 * * $(x)"}]):
        assert "error" in _call(p, a, "routine_create", {**base, "schedules": scheds}), scheds
    assert "error" in _call(p, a, "routine_create", {"instruction": "x", "schedules": ["0 8 * * *"]})
    assert "only pause" in _call(p, a, "routine_update", {"id": "rt_1", "enabled": True})["error"]
    assert "error" in _call(p, a, "routine_update", {"id": "rt_1"})
    assert "error" in _call(p, a, "routine_update", {"id": "../x", "name": "y"})
    assert hub.requests == []


def test_fails_soft_and_never_sends_foreign_key(hub):
    p = _provider()
    dead = _agent("http://127.0.0.1:9/api/node/llm/openai/v1")
    out = _call(p, dead, "routine_list", {})
    assert "could not be reached" in out["error"]
    # A user's own provider key (no hub token prefix) is never sent anywhere.
    out = _call(p, _agent(hub.base_url, key="sk-user-own-key"), "routine_create",
                {"name": "n", "instruction": "i", "schedules": ["0 8 * * *"]})
    assert "could not be reached" in out["error"] and hub.requests == []
