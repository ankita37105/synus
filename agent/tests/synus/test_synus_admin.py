"""Synus admin API (/synus/*) on the api_server platform."""

from __future__ import annotations

import asyncio
import os
import time
from pathlib import Path

import pytest
from aiohttp import web
from aiohttp.test_utils import TestClient, TestServer

from gateway.platforms import synus_admin
from hermes_constants import reset_hermes_home_override, set_hermes_home_override

KEY = "test-key-123"
AUTH = {"Authorization": f"Bearer {KEY}"}


class FakeAdapter:
    def _check_auth(self, request):
        if request.headers.get("Authorization") == f"Bearer {KEY}":
            return None
        return web.json_response({"error": {"code": "gateway_auth_failed"}}, status=401)


@pytest.fixture
def home(tmp_path):
    token = set_hermes_home_override(tmp_path)
    try:
        yield tmp_path
    finally:
        reset_hermes_home_override(token)


def call(method, path, **kw):
    async def go():
        app = web.Application()
        for m, p, h in synus_admin.routes(FakeAdapter()):
            app.router.add_route(m, p, h)
        async with TestClient(TestServer(app)) as client:
            resp = await client.request(method, path, **kw)
            try:
                body = await resp.json()
            except Exception:
                body = None
            return resp.status, body
    return asyncio.run(go())


ROUTES = [("GET", "/synus/memory"), ("PUT", "/synus/memory"), ("GET", "/synus/doctor"),
          ("GET", "/synus/skills"), ("POST", "/synus/skills/install"), ("DELETE", "/synus/skills/x"),
          ("GET", "/synus/platforms"), ("GET", "/synus/cron/outputs")]


@pytest.mark.parametrize("method,path", ROUTES)
def test_requires_api_key(method, path):
    status, _ = call(method, path)
    assert status == 401
    status, _ = call(method, path, headers={"Authorization": "Bearer wrong"})
    assert status == 401


def test_routes_registered_in_api_server():
    from gateway.platforms.api_server import APIServerAdapter
    src = Path(APIServerAdapter.__module__.replace(".", "/") + ".py")
    text = (Path(__file__).resolve().parents[2] / src).read_text(encoding="utf-8")
    assert "synus_admin.routes(self)" in text
    assert "include_editorial" not in text


# ---- memory

def test_memory_roundtrip_content_and_entries(home):
    status, body = call("GET", "/synus/memory", headers=AUTH)
    assert status == 200 and body["content"] == "" and body["entries"] == []
    status, body = call("PUT", "/synus/memory", headers=AUTH, json={"entries": ["likes tea", "uses vim"]})
    assert status == 200 and body["ok"] and body["entries"] == ["likes tea", "uses vim"]
    status, body = call("GET", "/synus/memory", headers=AUTH)
    assert body["memory"]["entries"] == ["likes tea", "uses vim"]
    assert (home / "memories" / "MEMORY.md").is_file()
    status, body = call("PUT", "/synus/memory", headers=AUTH, json={"content": "one fact", "target": "user"})
    assert status == 200
    status, body = call("GET", "/synus/memory", headers=AUTH)
    assert body["user"]["content"] == "one fact"
    assert body["memory"]["entries"] == ["likes tea", "uses vim"]


def test_memory_put_validation(home):
    assert call("PUT", "/synus/memory", headers=AUTH, json={})[0] == 400
    assert call("PUT", "/synus/memory", headers=AUTH, json={"content": "x", "target": "nope"})[0] == 400
    assert call("PUT", "/synus/memory", headers=AUTH, json={"entries": "str"})[0] == 400
    status, body = call("PUT", "/synus/memory", headers=AUTH, json={"content": "a" * 100000})
    assert status == 422 and body["error"]["code"] == "memory_rejected"


# ---- doctor

def test_doctor_shape(home):
    status, body = call("GET", "/synus/doctor", headers=AUTH)
    assert status == 200
    assert isinstance(body["ok"], bool)
    names = {c["name"] for c in body["checks"]}
    assert {"python", "virtualenv", "model provider", "tools registry", "disk free", "gateway",
            "cron scheduler"} <= names
    for c in body["checks"]:
        assert isinstance(c["ok"], bool) and isinstance(c["detail"], str)
        assert c.get("status", "warn") == "warn"
    assert next(c for c in body["checks"] if c["name"] == "python")["ok"]


# ---- skills

def test_skills_list_shape(monkeypatch, home):
    monkeypatch.setattr(synus_admin, "list_skills", lambda: [
        {"name": "a", "description": "d", "category": "c", "source": "builtin", "trust": None, "enabled": True}])
    status, body = call("GET", "/synus/skills", headers=AUTH)
    assert status == 200 and body["data"][0]["name"] == "a" and body["skills"] == body["data"]


def test_skills_list_real_catalog(home):
    rows = synus_admin.list_skills()
    assert isinstance(rows, list)
    for r in rows:
        assert {"name", "description", "source", "enabled"} <= set(r)


def test_skill_install_paths(monkeypatch, home):
    calls = []

    def fake(ident, force=False):
        calls.append((ident, force))
        return {"ok": True, "status": "installed", "name": ident, "log": ""}
    monkeypatch.setattr(synus_admin, "install_skill", fake)
    status, body = call("POST", "/synus/skills/install", headers=AUTH, json={"name": "official/x/y"})
    assert status == 200 and body["ok"] and calls == [("official/x/y", False)]
    status, _ = call("POST", "/synus/skills/install", headers=AUTH, json={"url": "https://e.com/SKILL.md"})
    assert status == 200 and calls[-1][0] == "https://e.com/SKILL.md"
    assert call("POST", "/synus/skills/install", headers=AUTH, json={})[0] == 400
    assert call("POST", "/synus/skills/install", headers=AUTH, json={"name": "../../etc"})[0] == 400
    monkeypatch.setattr(synus_admin, "install_skill", lambda i, f=False: {
        "ok": False, "status": "failed", "name": i, "log": "blocked"})
    assert call("POST", "/synus/skills/install", headers=AUTH, json={"name": "bad"})[0] == 422
    monkeypatch.setattr(synus_admin, "install_skill", lambda i, f=False: {
        "ok": False, "status": "noop", "name": i, "log": ""})
    assert call("POST", "/synus/skills/install", headers=AUTH, json={"name": "dup"})[0] == 409


def test_install_skill_uses_hub_installer_with_scan(monkeypatch):
    import hermes_cli.skills_hub as hub
    seen = {}

    def fake_do_install(identifier, force=False, console=None, skip_confirm=False, **kw):
        seen.update(identifier=identifier, force=force, skip_confirm=skip_confirm)
        console.print("Not installed: scan blocked")
        return False
    monkeypatch.setattr(hub, "do_install", fake_do_install)
    res = synus_admin.install_skill("evil")
    assert res["ok"] is False and res["status"] == "failed" and "scan blocked" in res["log"]
    assert seen == {"identifier": "evil", "force": False, "skip_confirm": True}


def test_skill_delete(monkeypatch, home):
    import tools.skills_hub_install as inst
    monkeypatch.setattr(inst, "uninstall_skill", lambda n: (True, f"Uninstalled '{n}'"))
    status, body = call("DELETE", "/synus/skills/my-skill", headers=AUTH)
    assert status == 200 and body["ok"] and body["name"] == "my-skill"
    monkeypatch.setattr(inst, "uninstall_skill", lambda n: (False, f"'{n}' is not a hub-installed skill"))
    assert call("DELETE", "/synus/skills/builtin", headers=AUTH)[0] == 404
    assert call("DELETE", "/synus/skills/..%2Fx", headers=AUTH)[0] in (400, 404)


# ---- platforms

def test_platforms_state(monkeypatch, home):
    from gateway import status as gstatus
    monkeypatch.setattr(gstatus, "read_runtime_status", lambda *a, **k: {
        "gateway_state": "running", "updated_at": "x",
        "platforms": {"telegram": {"state": "connected", "bot_name": "synus_bot"},
                      "discord": {"state": "fatal", "error_message": "bad token"},
                      "api_server": {"state": "connected"}}})
    monkeypatch.setattr(gstatus, "runtime_status_is_stale", lambda rec, *a, **k: False)
    monkeypatch.setenv("SYNUS_GATEWAY_PLATFORMS", "telegram,discord")
    monkeypatch.setenv("TELEGRAM_BOT_TOKEN", "t")
    monkeypatch.setenv("DISCORD_BOT_TOKEN", "d")
    monkeypatch.setenv("SLACK_BOT_TOKEN", "s")  # configured but not in the allowlist
    monkeypatch.setenv("SLACK_APP_TOKEN", "a")  # Socket Mode needs both
    status, body = call("GET", "/synus/platforms", headers=AUTH)
    assert status == 200
    rows = {r["name"]: r for r in body}
    assert "api_server" not in rows
    assert rows["telegram"] == {**rows["telegram"], "configured": True, "enabled": True,
                                "state": "connected", "error": None, "bot_name": "synus_bot"}
    assert rows["discord"]["state"] == "fatal" and rows["discord"]["error"] == "bad token"
    assert rows["slack"]["configured"] is True and rows["slack"]["enabled"] is False
    assert rows["slack"]["state"] == "disabled"
    assert isinstance(rows["telegram"]["pending_pairings"], int)


def test_platforms_slack_needs_both_tokens(monkeypatch, home):
    from gateway import status as gstatus
    monkeypatch.setattr(gstatus, "read_runtime_status", lambda *a, **k: None)
    monkeypatch.setenv("SYNUS_GATEWAY_PLATFORMS", "slack")
    monkeypatch.delenv("SLACK_APP_TOKEN", raising=False)
    monkeypatch.setattr(synus_admin, "_env", lambda k: "xoxb-secret" if k == "SLACK_BOT_TOKEN" else "")
    _, body = call("GET", "/synus/platforms", headers=AUTH)
    row = {r["name"]: r for r in body}["slack"]
    assert row["configured"] is False and row["state"] == "not_configured"
    # only variable names and whether they are set, never a value
    assert row["tokens_set"] == {"SLACK_APP_TOKEN": False, "SLACK_BOT_TOKEN": True}
    assert "xoxb-secret" not in str(body)
    monkeypatch.setattr(synus_admin, "_env", lambda k: "tok" if k.startswith("SLACK_") else "")
    _, body = call("GET", "/synus/platforms", headers=AUTH)
    row = {r["name"]: r for r in body}["slack"]
    assert row["configured"] is True and row["enabled"] is True and row["state"] == "stopped"
    assert "tokens_set" not in row


def test_platforms_unconfigured_and_gateway_down(monkeypatch, home):
    from gateway import status as gstatus
    monkeypatch.setattr(gstatus, "read_runtime_status", lambda *a, **k: None)
    for k in ("TELEGRAM_BOT_TOKEN", "DISCORD_BOT_TOKEN", "SLACK_BOT_TOKEN"):
        monkeypatch.delenv(k, raising=False)
    monkeypatch.setattr(synus_admin, "_env", lambda k: "tok" if k == "TELEGRAM_BOT_TOKEN" else "")
    monkeypatch.setenv("SYNUS_GATEWAY_PLATFORMS", "telegram")
    _, body = call("GET", "/synus/platforms", headers=AUTH)
    rows = {r["name"]: r for r in body}
    assert rows["discord"]["state"] == "not_configured" and rows["discord"]["enabled"] is False
    assert rows["telegram"]["state"] == "stopped"


# ---- cron outputs

def _seed_outputs(root: Path):
    (root / "job1").mkdir(parents=True)
    (root / "job2").mkdir(parents=True)
    old = root / "job1" / "2026-01-01_00-00-00.md"
    new = root / "job1" / "2026-01-02_00-00-00.md"
    other = root / "job2" / "2026-01-03_00-00-00.md"
    for f, text, t in ((old, "old run", 1000.0), (new, "new run", 2000.0), (other, "other", 3000.0)):
        f.write_text(text, encoding="utf-8")
        os.utime(f, (t, t))


def test_cron_outputs(monkeypatch, home, tmp_path):
    import cron.jobs as jobs
    root = tmp_path / "cronout"
    _seed_outputs(root)
    monkeypatch.setattr(jobs, "get_cron_output_dir", lambda: root)
    monkeypatch.setattr(jobs, "list_jobs", lambda include_disabled=False: [{"id": "job1", "name": "Daily"}])
    status, body = call("GET", "/synus/cron/outputs", headers=AUTH)
    assert status == 200
    assert [r["output"] for r in body["data"]] == ["old run", "new run", "other"]  # oldest first
    assert body["data"][0]["job_name"] == "Daily" and body["data"][0]["run_id"] == "2026-01-01_00-00-00"
    _, body = call("GET", "/synus/cron/outputs?job_id=job1&since=1500", headers=AUTH)
    assert [r["output"] for r in body["data"]] == ["new run"]
    _, body = call("GET", "/synus/cron/outputs?since=1970-01-01T00:40:00Z", headers=AUTH)  # 2400s
    assert [r["output"] for r in body["data"]] == ["other"]
    _, body = call("GET", "/synus/cron/outputs?job_id=job2", headers=AUTH)
    assert len(body["data"]) == 1


def test_cron_outputs_validation(monkeypatch, home, tmp_path):
    import cron.jobs as jobs
    monkeypatch.setattr(jobs, "get_cron_output_dir", lambda: tmp_path / "nope")
    assert call("GET", "/synus/cron/outputs?job_id=../x", headers=AUTH)[0] == 400
    assert call("GET", "/synus/cron/outputs?since=garbage", headers=AUTH)[0] == 400
    assert call("GET", "/synus/cron/outputs?limit=zz", headers=AUTH)[0] == 400
    status, body = call("GET", "/synus/cron/outputs", headers=AUTH)
    assert status == 200 and body["data"] == []


# ---- hub-managed local MCP servers

def test_mcp_put_and_delete(home, monkeypatch):
    reloads = []
    monkeypatch.setattr(synus_admin, "_reload_mcp_servers", lambda: reloads.append(1) or True)
    saved = {}
    import hermes_cli.config as cfgmod
    monkeypatch.setattr(cfgmod, "read_user_config_raw", lambda *a, **k: dict(saved))
    monkeypatch.setattr(cfgmod, "save_config", lambda c, **k: (saved.clear(), saved.update(c)))
    envs = {}
    monkeypatch.setattr(cfgmod, "save_env_value", lambda k, v: envs.__setitem__(k, v))
    monkeypatch.setattr(cfgmod, "remove_env_value", lambda k: envs.pop(k, None) is not None)

    body = {"command": "npx", "args": ["-y", "n8n-mcp"], "env": {"N8N_API_KEY": "s3cret"}}
    status, out = call("PUT", "/synus/mcp/synus-n8n-mcp-local", headers=AUTH, json=body)
    assert status == 200 and out["reloaded"] is True
    entry = saved["mcp_servers"]["synus-n8n-mcp-local"]
    assert entry["command"] == "npx" and entry["args"] == ["-y", "n8n-mcp"]
    assert "s3cret" not in str(saved)  # config only carries a ${VAR} reference
    assert list(envs.values()) == ["s3cret"]

    status, out = call("DELETE", "/synus/mcp/synus-n8n-mcp-local", headers=AUTH)
    assert status == 200 and out["removed"] is True
    assert saved["mcp_servers"] == {} and envs == {}


def test_mcp_put_validation(home):
    assert call("PUT", "/synus/mcp/evil", headers=AUTH, json={"command": "x"})[0] == 400
    assert call("PUT", "/synus/mcp/synus-a", headers=AUTH, json={})[0] == 400
    assert call("PUT", "/synus/mcp/synus-a", headers=AUTH, json={"command": "x", "env": {"bad key": "v"}})[0] == 400
    assert call("DELETE", "/synus/mcp/notmine", headers=AUTH)[0] == 400
    assert call("PUT", "/synus/mcp/synus-a", json={"command": "x"})[0] == 401
