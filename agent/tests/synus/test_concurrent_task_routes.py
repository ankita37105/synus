"""Concurrent runs on one Synus node never share or inherit another task's hub route.

synus-link writes one per-task hub route per running task: ``providers.synus-<hex("tk_<task>")>``,
all named ``synus-hub``, all at the same hub proxy URL, each with its own task-scoped token. Live bug
(2026-11-22): task B resolved task A's token (the gateway default was A's route, B kept the default's
``requested_provider``, and the legacy ``custom:synus-hub`` pool shared one row), so B and its helpers
got HTTP 403 "that task is not running" once A finished. Each case runs in a fresh interpreter against
a real HERMES_HOME, with the stale shared pool row the VPS had in auth.json.
"""

from __future__ import annotations

import json
import textwrap
from pathlib import Path

from tests.synus.conftest import run_ok

HUB = "https://hub.example.test/api/node/llm/openai/v1"
TOKEN_A, TOKEN_B = "snl_s.task-a-scoped-token", "snl_s.task-b-scoped-token"
ROUTE_A, ROUTE_B = "synus-" + b"tk_aaaa".hex(), "synus-" + b"tk_bbbb".hex()

PROBE = textwrap.dedent(
    """
    import json, sys
    from types import SimpleNamespace
    from unittest.mock import MagicMock, patch
    from gateway.config import PlatformConfig
    from gateway.platforms.api_server import APIServerAdapter

    req_provider = sys.argv[1]
    adapter = APIServerAdapter(PlatformConfig())
    with patch("run_agent.AIAgent") as agent_cls:
        agent_cls.return_value = MagicMock()
        try:
            adapter._create_agent(requested_provider=req_provider or None, requested_model="claude-x")
        except Exception as exc:
            print(json.dumps({"error": "%s: %s" % (type(exc).__name__, exc)}))
            sys.exit(0)
        kw = agent_cls.call_args.kwargs
    pool = kw.get("credential_pool")
    pool_tokens = [getattr(e, "access_token", None) for e in (pool.entries() if pool is not None else [])]

    # A delegated child of this run, on the parent's own route (no delegation override).
    from tools.delegate_tool_config import _resolve_child_credential_pool, _resolve_child_runtime
    parent = SimpleNamespace(
        model=kw.get("model"), base_url=kw.get("base_url"), api_key=kw.get("api_key"), provider=kw.get("provider"),
        requested_provider=kw.get("requested_provider"), api_mode=kw.get("api_mode"), _credential_pool=pool,
        capabilities={}, acp_command=None, acp_args=[], fallback_model=None, _fallback_chain=[], max_tokens=None,
        reasoning_config=None, request_overrides=None)
    rt = _resolve_child_runtime(
        parent, {}, kw.get("api_key"), model=None, override_provider=None, override_base_url=None,
        override_api_key=None, override_api_mode=None, override_acp_command=None, override_acp_args=None)
    child_pool = _resolve_child_credential_pool(
        rt["provider"], parent, rt["base_url"], effective_requested_provider=rt.get("requested_provider"))
    child_tokens = [getattr(e, "access_token", None) for e in (child_pool.entries() if child_pool is not None else [])]
    print(json.dumps({
        "api_key": kw.get("api_key"), "base_url": kw.get("base_url"), "requested_provider": kw.get("requested_provider"),
        "pool_tokens": pool_tokens, "child_api_key": rt["api_key"], "child_base_url": rt["base_url"],
        "child_requested_provider": rt.get("requested_provider"), "child_pool_tokens": child_tokens}))
    """
)


def _home(tmp_path: Path) -> Path:
    home = tmp_path / "synus-home"
    home.mkdir()
    # Task A's route comes first (written first): the old code made it the gateway default and the
    # owner of the shared ``custom:synus-hub`` pool.
    (home / "config.yaml").write_text(textwrap.dedent(f"""\
        model:
          default: "minimax-m3.1-flash"
          provider: ""
          base_url: ""
        providers:
          {ROUTE_A}:
            name: synus-hub
            api: {HUB}
            api_key: {TOKEN_A}
            model: claude-x
          {ROUTE_B}:
            name: synus-hub
            api: {HUB}
            api_key: {TOKEN_B}
            model: claude-x
        """), encoding="utf-8")
    # The stale shared pool row the live node had persisted (seeded from task A's entry).
    (home / "auth.json").write_text(json.dumps({"version": 1, "credential_pool": {"custom:synus-hub": [{
        "id": "a8d2ec", "label": "synus-hub", "auth_type": "api_key", "priority": 0, "source": "config:synus-hub",
        "access_token": TOKEN_A, "base_url": HUB}]}}), encoding="utf-8")
    return home


def _probe(run_py, tmp_path: Path, provider: str) -> dict:
    home = _home(tmp_path)
    script = tmp_path / "probe.py"
    script.write_text(PROBE, encoding="utf-8")
    code = "import runpy, sys; sys.argv = [%r, %r]; runpy.run_path(%r, run_name='__main__')" % (
        str(script), provider, str(script))
    out = run_ok(run_py(code, {"HERMES_HOME": str(home)}))
    return json.loads(out.strip().splitlines()[-1])


def test_run_and_its_child_use_their_own_task_route(run_py, tmp_path):
    got = _probe(run_py, tmp_path, "custom:" + ROUTE_B)
    assert "error" not in got, got
    assert got["api_key"] == TOKEN_B, got
    assert ROUTE_B in (got["requested_provider"] or ""), got
    assert TOKEN_A not in got["pool_tokens"], got
    # The helper inherits the parent run's route explicitly, never the default or another task's pool.
    assert got["child_api_key"] == TOKEN_B, got
    assert got["child_base_url"].rstrip("/") == HUB, got
    assert ROUTE_B in (got["child_requested_provider"] or ""), got
    assert TOKEN_A not in got["child_pool_tokens"], got


def test_runs_without_provider_still_resolve_a_placeholder(run_py, tmp_path):
    """A node holding only per-task routes still resolves a placeholder default, so API runs reach the
    point where their own provider is applied (skipping task routes made every run fail before that,
    found live 2026-11-22). Isolation between runs is covered by the run-B test above."""
    got = _probe(run_py, tmp_path, "")
    assert "error" not in got, got
