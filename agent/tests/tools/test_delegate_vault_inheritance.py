"""Subagents (Synus helpers) can create and reuse vault logins: they keep browser_vault, can find it through
tool_search when it is deferred, and see the SYNUS.md capability guide even without a workspace hint."""

from types import SimpleNamespace

from toolsets import resolve_toolset
from tools.delegate_tool_progress import _build_child_system_prompt
from tools.delegate_tool_toolsets import DELEGATE_BLOCKED_TOOLS, _resolve_child_toolsets


def _child_tools(parent, role="leaf"):
    enabled, disabled = _resolve_child_toolsets(parent, None, role)
    tools = {t for ts in enabled for t in resolve_toolset(ts, include_registry=False)}
    blocked = {t for ts in disabled for t in resolve_toolset(ts, include_registry=False)}
    return tools - blocked


def test_api_server_helper_keeps_browser_and_vault():
    # Synus runs come in on api_server: platform_toolsets in overlay/config/config.yaml.tmpl.
    parent = SimpleNamespace(enabled_toolsets=["hermes-api-server", "clarify", "synus_memory"], disabled_toolsets=[])
    for role in ("leaf", "orchestrator"):
        tools = _child_tools(parent, role)
        assert {"browser_vault", "browser_exec"} <= tools
        assert "clarify" not in tools and "memory" not in tools


def test_vault_is_never_on_the_child_blocklist():
    assert "browser_vault" not in DELEGATE_BLOCKED_TOOLS
    assert not any("vault" in t for t in DELEGATE_BLOCKED_TOOLS)


def test_deferred_browser_vault_is_findable_by_a_child():
    from tools.browser_vault_tool import BROWSER_VAULT_SCHEMA
    from tools.tool_search import ToolSearchConfig, classify_tools, dispatch_tool_search
    import json

    defs = [{"type": "function", "function": BROWSER_VAULT_SCHEMA},
            {"type": "function", "function": {"name": "terminal", "description": "Run a shell command.",
                                              "parameters": {"type": "object", "properties": {}}}}]
    cfg = ToolSearchConfig.from_raw({"defer": ["browser_vault"]})
    _visible, deferred = classify_tools(defs, cfg.effective_defer_tools)
    assert [d["function"]["name"] for d in deferred] == ["browser_vault"]
    out = json.loads(dispatch_tool_search({"queries": ["vault login"]}, current_tool_defs=defs, config=cfg))
    assert "browser_vault" in out["tools"]


def test_child_prompt_carries_synus_guide_without_workspace(tmp_path, monkeypatch):
    monkeypatch.setenv("HERMES_HOME", str(tmp_path))
    monkeypatch.setenv("SYNUS_BRAND", "1")
    (tmp_path / "SYNUS.md").write_text("Use browser_vault create_login for signups.", encoding="utf-8")
    prompt = _build_child_system_prompt("sign up on example.com", workspace_path=None)
    assert "create_login for signups" in prompt
    monkeypatch.setenv("SYNUS_BRAND", "0")
    assert "create_login" not in _build_child_system_prompt("x", workspace_path=None)
