"""Synus admin API for the api_server platform.

Hermes has no HTTP surface for memory, doctor, skill install, messaging-platform status or cron
output. These routes fill that gap for the Synus panel/link (reached through the hub proxy):

    GET    /synus/memory                 PUT /synus/memory
    GET    /synus/doctor
    GET    /synus/skills                 POST /synus/skills/install     DELETE /synus/skills/{name}
    GET    /synus/platforms
    GET    /synus/cron/outputs?job_id=&since=&limit=

Every route uses the adapter's own ``_check_auth`` (the API_SERVER_KEY bearer). ``routes(adapter)``
returns ``(method, path, handler)`` rows for ``APIServerAdapter._http_route_table``.
"""

from __future__ import annotations

import asyncio
import contextlib
import io
import logging
import os
import re
import shutil
import socket
import sys
import time
from datetime import datetime, timezone
from functools import wraps
from pathlib import Path
from typing import Any, Callable, Optional
from urllib.parse import urlparse

from aiohttp import web

logger = logging.getLogger(__name__)

MEMORY_FILES = {"memory": "MEMORY.md", "user": "USER.md"}
_SKILL_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._\-/]{0,127}$")
_JOB_ID_RE = re.compile(r"^[A-Za-z0-9._\-]{1,128}$")
MAX_OUTPUT_CHARS = 20000
MIN_FREE_BYTES = 500 * 1024 * 1024


def _err(message: str, status: int, code: str = "synus_admin_error") -> web.Response:
    return web.json_response({"error": {"message": message, "type": "synus_admin_error", "code": code}},
                             status=status)


def _authed(adapter: Any, fn: Callable) -> Callable:
    @wraps(fn)
    async def handler(request: web.Request) -> web.Response:
        auth_err = adapter._check_auth(request)
        if auth_err:
            return auth_err
        try:
            return await fn(request)
        except web.HTTPException:
            raise
        except Exception:
            logger.exception("synus admin %s %s failed", request.method, request.path)
            return _err("internal error", 500, "internal_error")
    return handler


async def _json_body(request: web.Request) -> dict:
    try:
        body = await request.json()
    except Exception:
        raise web.HTTPBadRequest(text="invalid JSON body")
    if not isinstance(body, dict):
        raise web.HTTPBadRequest(text="JSON object expected")
    return body


# --------------------------------------------------------------------------- memory

def _memory_dir() -> Path:
    from tools.memory_tool import get_memory_dir
    return get_memory_dir()


def _split_entries(text: str) -> list[str]:
    from tools.memory_tool_store import ENTRY_DELIMITER
    return [e.strip() for e in text.split(ENTRY_DELIMITER) if e.strip()]


def _read_memory() -> dict:
    d = _memory_dir()
    out: dict[str, Any] = {"dir": str(d), "files": {}}
    for target, fname in MEMORY_FILES.items():
        p = d / fname
        text = p.read_text(encoding="utf-8") if p.is_file() else ""
        out["files"][target] = {"name": fname, "exists": p.is_file(), "chars": len(text)}
        out[target] = {"content": text, "entries": _split_entries(text)}
    # flat aliases for the main store (what the panel shows by default)
    out["content"] = out["memory"]["content"]
    out["entries"] = out["memory"]["entries"]
    out["limits"] = _memory_limits()
    return out


def _memory_limits() -> dict:
    limits = {"memory": 2200, "user": 1375}
    try:
        from hermes_cli.config import load_config
        mem = (load_config() or {}).get("memory") or {}
        limits["memory"] = int(mem.get("memory_char_limit", limits["memory"]))
        limits["user"] = int(mem.get("user_char_limit", limits["user"]))
    except Exception:
        pass
    return limits


def _write_memory(target: str, text: str) -> dict:
    from tools.memory_tool_store import _scan_memory_content
    limits = _memory_limits()
    if len(text) > limits[target]:
        raise ValueError(f"{target} memory is {len(text)} characters; the limit is {limits[target]}")
    threat = _scan_memory_content(text)
    if threat:
        raise ValueError(threat)
    d = _memory_dir()
    d.mkdir(parents=True, exist_ok=True)
    path = d / MEMORY_FILES[target]
    if path.is_file():
        with contextlib.suppress(OSError):
            shutil.copy2(path, path.with_suffix(path.suffix + ".bak"))
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(text, encoding="utf-8")
    os.replace(tmp, path)
    return {"target": target, "chars": len(text), "entries": _split_entries(text)}


async def _memory_get(request: web.Request) -> web.Response:
    return web.json_response(await asyncio.to_thread(_read_memory))


async def _memory_put(request: web.Request) -> web.Response:
    body = await _json_body(request)
    target = str(body.get("target") or "memory").lower()
    if target not in MEMORY_FILES:
        return _err("target must be 'memory' or 'user'", 400, "invalid_target")
    if "entries" in body:
        entries = body["entries"]
        if not isinstance(entries, list) or not all(isinstance(e, str) for e in entries):
            return _err("entries must be a list of strings", 400, "invalid_entries")
        from tools.memory_tool_store import ENTRY_DELIMITER
        text = ENTRY_DELIMITER.join(e.strip() for e in entries if e.strip())
    elif isinstance(body.get("content"), str):
        text = body["content"]
    else:
        return _err("content (string) or entries (list) required", 400, "missing_content")
    try:
        result = await asyncio.to_thread(_write_memory, target, text)
    except ValueError as exc:
        return _err(str(exc), 422, "memory_rejected")
    return web.json_response({"ok": True, **result})


# --------------------------------------------------------------------------- doctor

def _check(name: str, ok: bool, detail: str, warn: bool = False) -> dict:
    row: dict[str, Any] = {"name": name, "ok": bool(ok), "detail": detail}
    if warn and not ok:
        row["ok"] = True
        row["status"] = "warn"
    return row


def _tcp_reachable(url: str, timeout: float = 3.0) -> tuple[bool, str]:
    u = urlparse(url)
    host = u.hostname
    if not host:
        return False, "no host in base_url"
    port = u.port or (443 if u.scheme == "https" else 80)
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return True, f"{host}:{port} reachable"
    except OSError as exc:
        return False, f"{host}:{port} unreachable ({exc.__class__.__name__})"


def _env(key: str) -> str:
    val = os.environ.get(key)
    if val:
        return val
    try:
        from hermes_cli.config import get_env_value
        return get_env_value(key) or ""
    except Exception:
        return ""


def _model_check() -> dict:
    try:
        from hermes_cli.config import load_config
        model = (load_config() or {}).get("model") or {}
    except Exception as exc:
        return _check("model provider", False, f"config unreadable: {exc}")
    if isinstance(model, str):
        model = {"default": model}
    provider = str(model.get("provider") or "").strip()
    name = str(model.get("default") or "").strip()
    if not provider and not name:
        return _check("model provider", False, "no model/provider configured")
    base_url = str(model.get("base_url") or "").strip()
    has_key = any(_env(k) for k in (
        "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY",
        "GOOGLE_API_KEY", "SYNUS_LLM_API_KEY", "SYNUS_NODE_TOKEN"))
    detail = f"{provider or '?'} / {name or '?'}"
    if not has_key:
        return _check("model provider", False, detail + "; no API key in the environment", warn=True)
    if base_url.startswith("http"):
        ok, why = _tcp_reachable(base_url)
        return _check("model provider", ok, f"{detail}; {why}", warn=True)
    return _check("model provider", True, detail + "; key present")


def _gateway_check() -> list[dict]:
    rows: list[dict] = []
    try:
        from gateway.status import read_runtime_status, runtime_status_is_stale
        rec = read_runtime_status()
    except Exception as exc:
        return [_check("gateway", False, f"status unreadable: {exc}")]
    if not rec:
        rows.append(_check("gateway", False, "no runtime status file", warn=True))
        rows.append(_check("cron scheduler", False, "gateway status unknown", warn=True))
        return rows
    stale = runtime_status_is_stale(rec)
    state = rec.get("gateway_state") or "unknown"
    rows.append(_check("gateway", state == "running" and not stale,
                       f"state={state}" + (" (status file stale)" if stale else "")))
    plats = [f"{k}={(v or {}).get('state')}" for k, v in (rec.get("platforms") or {}).items()
             if isinstance(k, str) and ":" not in k and isinstance(v, dict)]
    rows.append(_check("gateway platforms", True, ", ".join(plats) or "none connected"))
    # the cron ticker runs inside the gateway process and re-stamps the status file every tick
    rows.append(_check("cron scheduler", state == "running" and not stale,
                       "ticker alive (gateway heartbeat fresh)" if state == "running" and not stale
                       else "gateway heartbeat stale or gateway not running"))
    return rows


def run_doctor() -> dict:
    checks: list[dict] = []
    v = sys.version_info
    checks.append(_check("python", v >= (3, 10), f"{v.major}.{v.minor}.{v.micro}"))
    in_venv = sys.prefix != getattr(sys, "base_prefix", sys.prefix)
    checks.append(_check("virtualenv", in_venv, sys.prefix if in_venv else "not running in a venv", warn=True))
    checks.append(_model_check())
    try:
        import tools.registry as reg  # noqa: F401
        n = len(reg.registry.get_all_entries())
        checks.append(_check("tools registry", n > 0, f"{n} tools registered", warn=n == 0))
    except Exception as exc:
        checks.append(_check("tools registry", False, f"not loaded: {exc}"))
    try:
        from hermes_constants import get_hermes_home
        home = get_hermes_home()
        probe = home if home.exists() else home.parent
        free = shutil.disk_usage(probe).free
        checks.append(_check("disk free", free >= MIN_FREE_BYTES,
                             f"{free // (1024 * 1024)} MiB free at {home}", warn=True))
    except Exception as exc:
        checks.append(_check("disk free", False, str(exc), warn=True))
    checks.extend(_gateway_check())
    return {"ok": all(c["ok"] for c in checks), "checks": checks}


async def _doctor_get(request: web.Request) -> web.Response:
    return web.json_response(await asyncio.to_thread(run_doctor))


# --------------------------------------------------------------------------- skills

def list_skills() -> list[dict]:
    from agent.skill_utils import get_disabled_skill_names
    from tools.skills_hub import HubLockFile
    from tools.skills_sync import _read_manifest
    from tools.skills_tool import _skill_catalog
    hub = {e["name"]: e for e in HubLockFile().list_installed()}
    builtin = set(_read_manifest())
    disabled = get_disabled_skill_names()
    rows = []
    for s in _skill_catalog(skip_disabled=True):
        name = s.get("load_name")
        if not name:
            continue
        if name in hub:
            source = hub[name].get("source", "hub")
        else:
            source = "builtin" if name in builtin else "local"
        rows.append({"name": name, "description": s.get("description", ""), "category": s.get("category", ""),
                     "source": source, "trust": (hub.get(name) or {}).get("trust_level"),
                     "enabled": name not in disabled})
    rows.sort(key=lambda r: (r["category"] or "", r["name"]))
    return rows


def install_skill(identifier: str, force: bool = False) -> dict:
    """Run the hub installer (fetch, quarantine, security scan, install). skip_confirm only skips the
    interactive prompt; the scan verdict still blocks via ``should_allow_install``."""
    from rich.console import Console
    from hermes_cli.skills_hub import do_install
    buf = io.StringIO()
    console = Console(file=buf, force_terminal=False, width=120)
    result = do_install(identifier, force=force, console=console, skip_confirm=True)
    log = buf.getvalue()[-4000:]
    if result is True:
        return {"ok": True, "status": "installed", "name": identifier, "log": log}
    if result is None:
        return {"ok": False, "status": "noop", "name": identifier, "log": log,
                "message": "already installed or not confirmed"}
    return {"ok": False, "status": "failed", "name": identifier, "log": log,
            "message": "install failed (not found, fetch error, or blocked by the security scan)"}


async def _skills_get(request: web.Request) -> web.Response:
    rows = await asyncio.to_thread(list_skills)
    return web.json_response({"object": "list", "data": rows, "skills": rows})


async def _skills_install(request: web.Request) -> web.Response:
    body = await _json_body(request)
    ident = str(body.get("name") or body.get("url") or body.get("identifier") or "").strip()
    if not ident or len(ident) > 2048 or any(ch in ident for ch in "\n\r\x00"):
        return _err("name or url required", 400, "missing_identifier")
    if ident.startswith(("http://", "https://")):
        pass  # url source; the hub's SSRF-guarded client and the scan apply
    elif not _SKILL_NAME_RE.match(ident):
        return _err("invalid skill name", 400, "invalid_name")
    try:
        res = await asyncio.to_thread(install_skill, ident, bool(body.get("force")))
    except Exception as exc:
        logger.warning("skill install %s failed: %s", ident, exc)
        return _err(f"install failed: {exc}", 502, "install_failed")
    status = 200 if res["ok"] else (409 if res["status"] == "noop" else 422)
    return web.json_response(res, status=status)


async def _skills_delete(request: web.Request) -> web.Response:
    name = request.match_info.get("name", "").strip()
    if not name or not _SKILL_NAME_RE.match(name):
        return _err("invalid skill name", 400, "invalid_name")
    from tools.skills_hub_install import uninstall_skill
    ok, message = await asyncio.to_thread(uninstall_skill, name)
    if not ok:
        return web.json_response({"ok": False, "message": message}, status=404 if "not a hub" in message else 422)
    return web.json_response({"ok": True, "name": name, "message": message})


# --------------------------------------------------------------------------- platforms

_ALWAYS_ON = {"api_server", "local"}

# Platforms that need more than the one token _token_env names (Slack Socket Mode: app-level token).
_EXTRA_TOKEN_ENVS = {"slack": ("SLACK_APP_TOKEN",)}


def _platform_names(runtime: dict) -> list[str]:
    names = ["telegram", "discord", "slack"]
    try:
        from gateway.config import PLATFORM_TOKEN_ENV_NAMES
        for p in PLATFORM_TOKEN_ENV_NAMES:
            v = str(getattr(p, "value", p)).lower()
            if v not in names:
                names.append(v)
    except Exception:
        pass
    for k in (runtime.get("platforms") or {}):
        if isinstance(k, str) and ":" not in k and k not in _ALWAYS_ON and k not in names:
            names.append(k)
    return names


def _token_env(name: str) -> Optional[str]:
    try:
        from gateway.config import PLATFORM_TOKEN_ENV_NAMES
        for p, env in PLATFORM_TOKEN_ENV_NAMES.items():
            if str(getattr(p, "value", p)).lower() == name:
                return env
    except Exception:
        pass
    return f"{name.upper()}_BOT_TOKEN"


def platforms_state() -> list[dict]:
    try:
        from gateway.status import read_runtime_status, runtime_status_is_stale
        runtime = read_runtime_status() or {}
        stale = runtime_status_is_stale(runtime)
    except Exception:
        runtime, stale = {}, True
    gateway_up = runtime.get("gateway_state") == "running" and not stale
    try:
        from gateway.run import synus_platform_allowlist
        allow = synus_platform_allowlist()
    except Exception:
        allow = None
    pairing = None
    try:
        from gateway.pairing import PairingStore
        pairing = PairingStore()
    except Exception:
        pass
    out = []
    for name in _platform_names(runtime):
        env = _token_env(name)
        configured = bool(env and _env(env))
        extra_tokens: dict[str, bool] = {}
        for extra_env in _EXTRA_TOKEN_ENVS.get(name, ()):
            # Slack Socket Mode needs the app token next to the bot token; both must be present.
            extra_tokens[extra_env] = bool(_env(extra_env))
        parts = [configured, *extra_tokens.values()]
        partial = len(parts) > 1 and any(parts) and not all(parts)
        configured = all(parts)
        enabled = configured and (allow is None or name in allow)
        info = (runtime.get("platforms") or {}).get(name)
        info = info if isinstance(info, dict) else {}
        if not configured:
            state = "not_configured"
        elif not enabled:
            state = "disabled"
        elif not gateway_up:
            state = "stopped"
        else:
            state = str(info.get("state") or "starting")
        row: dict[str, Any] = {
            "name": name, "configured": configured, "enabled": enabled, "state": state,
            "error": info.get("error_message") or info.get("error_code") or None}
        if partial:
            # Names of the token variables that are set (never values): the panel says which one is missing.
            row["tokens_set"] = {k: v for k, v in sorted({env: bool(_env(env)), **extra_tokens}.items())}
        bot = info.get("bot_name") or info.get("bot_username") or (info.get("metrics") or {}).get("bot_name")
        if bot:
            row["bot_name"] = str(bot)
        if pairing is not None and configured:
            try:
                row["pending_pairings"] = len(pairing.list_pending(name))
            except Exception:
                row["pending_pairings"] = 0
        out.append(row)
    return out


async def _platforms_get(request: web.Request) -> web.Response:
    return web.json_response(await asyncio.to_thread(platforms_state))


# --------------------------------------------------------------------------- cron outputs

def _parse_since(raw: str) -> Optional[float]:
    raw = (raw or "").strip()
    if not raw:
        return None
    try:
        return float(raw)
    except ValueError:
        pass
    try:
        dt = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        raise ValueError("since must be epoch seconds or ISO-8601")
    if dt.tzinfo is None:
        dt = dt.astimezone()
    return dt.timestamp()


def cron_outputs(job_id: str = "", since: Optional[float] = None, limit: int = 20) -> list[dict]:
    from cron.jobs import get_cron_output_dir
    root = Path(get_cron_output_dir())
    if not root.is_dir():
        return []
    dirs = [root / job_id] if job_id else [d for d in root.iterdir() if d.is_dir()]
    names: dict[str, str] = {}
    try:
        from cron.jobs import list_jobs
        names = {str(j.get("id")): str(j.get("name") or "") for j in list_jobs(include_disabled=True)}
    except Exception:
        pass
    rows = []
    for d in dirs:
        if not d.is_dir():
            continue
        for f in d.glob("*.md"):
            try:
                mtime = f.stat().st_mtime
            except OSError:
                continue
            if since is not None and mtime <= since:
                continue
            rows.append((mtime, d.name, f))
    rows.sort(key=lambda r: r[0], reverse=True)
    out = []
    for mtime, jid, f in rows[:limit]:
        try:
            text = f.read_text(encoding="utf-8", errors="replace")
        except OSError:
            continue
        truncated = len(text) > MAX_OUTPUT_CHARS
        out.append({
            "job_id": jid, "job_name": names.get(jid, ""), "run_id": f.stem,
            "finished_at": datetime.fromtimestamp(mtime, tz=timezone.utc).isoformat(),
            "ts": mtime, "output": text[:MAX_OUTPUT_CHARS], "truncated": truncated})
    out.sort(key=lambda r: r["ts"])  # oldest first so a forwarder can replay in order
    return out


async def _cron_outputs_get(request: web.Request) -> web.Response:
    job_id = request.query.get("job_id", "").strip()
    if job_id and not _JOB_ID_RE.match(job_id):
        return _err("invalid job_id", 400, "invalid_job_id")
    try:
        since = _parse_since(request.query.get("since", ""))
    except ValueError as exc:
        return _err(str(exc), 400, "invalid_since")
    try:
        limit = max(1, min(100, int(request.query.get("limit", "20"))))
    except ValueError:
        return _err("limit must be an integer", 400, "invalid_limit")
    rows = await asyncio.to_thread(cron_outputs, job_id, since, limit)
    return web.json_response({"object": "list", "data": rows, "outputs": rows,
                              "now": time.time()})


# --------------------------------------------------------------------------- local MCP servers

_MCP_NAME_RE = re.compile(r"^synus-[a-z0-9][a-z0-9_.-]{0,80}$")
_BAD_LINE_RE = re.compile("[" + chr(13) + chr(10) + chr(0) + "]")
_MCP_ENV_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]{0,63}$")


def _mcp_env_var(name: str, key: str) -> str:
    return "SYNUS_MCP_" + re.sub(r"[^A-Za-z0-9]", "_", name[len("synus-"):]).upper() + "_" + key.upper()


def _reload_mcp_servers() -> bool:
    """Bring live MCP servers in step with config.yaml; False when the reconcile could not run."""
    try:
        from tools import mcp_tool_discovery as discovery
        discovery.reconcile_mcp_servers_with_config()
        return True
    except Exception:
        logger.exception("synus admin: MCP reload failed")
        return False


def mcp_put(name: str, command: str, args: list, env: dict) -> dict:
    """Add or replace a hub-managed stdio MCP server. Secrets go to ~/.hermes/.env; config.yaml
    only carries ${VAR} references."""
    from hermes_cli.config import read_user_config_raw, save_config, save_env_value
    cfg = read_user_config_raw()
    servers = cfg.get("mcp_servers")
    if not isinstance(servers, dict):
        servers = {}
    entry_env = {}
    for key, value in env.items():
        var = _mcp_env_var(name, key)
        save_env_value(var, value)
        entry_env[key] = "${" + var + "}"
    entry: dict[str, Any] = {"command": command, "args": list(args), "enabled": True}
    if entry_env:
        entry["env"] = entry_env
    servers[name] = entry
    cfg["mcp_servers"] = servers
    save_config(cfg)
    return {"name": name, "reloaded": _reload_mcp_servers()}


def mcp_delete(name: str) -> dict:
    from hermes_cli.config import read_user_config_raw, remove_env_value, save_config
    cfg = read_user_config_raw()
    servers = cfg.get("mcp_servers")
    entry = servers.get(name) if isinstance(servers, dict) else None
    if entry is None:
        return {"name": name, "removed": False, "reloaded": True}
    for key in (entry.get("env") or {}) if isinstance(entry, dict) else ():
        with contextlib.suppress(Exception):
            remove_env_value(_mcp_env_var(name, str(key)))
    del servers[name]
    cfg["mcp_servers"] = servers
    save_config(cfg)
    return {"name": name, "removed": True, "reloaded": _reload_mcp_servers()}


async def _mcp_put(request: web.Request) -> web.Response:
    name = request.match_info["name"]
    if not _MCP_NAME_RE.match(name):
        return _err("invalid server name", 400, "invalid_name")
    body = await _json_body(request)
    command, args, env = body.get("command"), body.get("args") or [], body.get("env") or {}
    if not isinstance(command, str) or not command.strip() or len(command) > 512 or _BAD_LINE_RE.search(command):
        return _err("command is required", 400, "invalid_command")
    if (not isinstance(args, list) or len(args) > 64
            or any(not isinstance(a, str) or len(a) > 1024 or "\x00" in a for a in args)):
        return _err("args must be a list of strings", 400, "invalid_args")
    if (not isinstance(env, dict) or len(env) > 32
            or any(not isinstance(k, str) or not _MCP_ENV_RE.match(k) or not isinstance(v, str)
                   or len(v) > 8192 or _BAD_LINE_RE.search(v) for k, v in env.items())):
        return _err("env must map names to single-line strings", 400, "invalid_env")
    return web.json_response(await asyncio.to_thread(mcp_put, name, command.strip(), args, env))


async def _mcp_delete(request: web.Request) -> web.Response:
    name = request.match_info["name"]
    if not _MCP_NAME_RE.match(name):  # only hub-managed (synus-*) entries can be removed here
        return _err("invalid server name", 400, "invalid_name")
    return web.json_response(await asyncio.to_thread(mcp_delete, name))


# --------------------------------------------------------------------------- registration

def routes(adapter: Any) -> list[tuple]:
    """(method, path, handler) rows; handlers enforce the adapter's API-key auth."""
    def a(fn):
        return _authed(adapter, fn)
    return [
        ("GET", "/synus/memory", a(_memory_get)),
        ("PUT", "/synus/memory", a(_memory_put)),
        ("GET", "/synus/doctor", a(_doctor_get)),
        ("GET", "/synus/skills", a(_skills_get)),
        ("POST", "/synus/skills/install", a(_skills_install)),
        ("DELETE", "/synus/skills/{name:.+}", a(_skills_delete)),
        ("GET", "/synus/platforms", a(_platforms_get)),
        ("GET", "/synus/cron/outputs", a(_cron_outputs_get)),
        ("PUT", "/synus/mcp/{name}", a(_mcp_put)),
        ("DELETE", "/synus/mcp/{name}", a(_mcp_delete)),
    ]
