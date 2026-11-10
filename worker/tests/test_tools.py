"""Tool registry: registration rules, specs, dispatch and the error envelope."""
from __future__ import annotations

import pytest

import nx_worker.skills  # noqa: F401  (registers skill_* tools)
from nx_worker import tools
from nx_worker.tools import ToolError, dispatch, get_tool, register, tool_names, tool_specs


@pytest.fixture
def scratch_tools():
    """Register temporary tools and remove them afterwards."""
    added: list[str] = []

    def add(name, fn, params=None):
        register(name, f"desc {name}", params or {"type": "object", "properties": {}})(fn)
        added.append(name)

    yield add
    for n in added:
        tools._REGISTRY.pop(n, None)


def test_builtin_tools_registered():
    names = set(tool_names())
    assert {"browser_navigate", "browser_scrape", "browser_screenshot", "exec_shell",
            "exec_python", "cron_schedule", "cron_list", "cron_cancel", "cron_run_now",
            "skill_list", "skill_load", "skill_create"} <= names
    assert tool_names() == sorted(tool_names())


def test_specs_are_openai_function_format():
    specs = tool_specs()
    assert len(specs) == len(tool_names())
    for s in specs:
        assert s["type"] == "function"
        fn = s["function"]
        assert fn["name"] and fn["description"]
        assert fn["parameters"]["type"] == "object"


def test_spec_defaults_empty_parameters(scratch_tools):
    async def f(args):
        return {}

    scratch_tools("t_noparams", f, {})
    assert get_tool("t_noparams").spec()["function"]["parameters"] == {
        "type": "object", "properties": {}}


def test_register_rejects_sync_function():
    with pytest.raises(TypeError):
        register("t_sync", "d", {})(lambda a: {})
    assert get_tool("t_sync") is None


def test_register_rejects_duplicates(scratch_tools):
    async def f(args):
        return {}

    scratch_tools("t_dup", f)
    with pytest.raises(ValueError, match="duplicate"):
        register("t_dup", "d", {})(f)


def test_dispatch_success_sets_ok(run, scratch_tools):
    async def f(args):
        return {"echo": args}

    scratch_tools("t_echo", f)
    assert run(dispatch("t_echo", {"a": 1})) == {"echo": {"a": 1}, "ok": True}


def test_dispatch_preserves_explicit_ok_false(run, scratch_tools):
    async def f(args):
        return {"ok": False, "why": "nope"}

    scratch_tools("t_okfalse", f)
    assert run(dispatch("t_okfalse")) == {"ok": False, "why": "nope"}


def test_dispatch_none_args_become_empty_dict(run, scratch_tools):
    async def f(args):
        return {"args": args}

    scratch_tools("t_none", f)
    assert run(dispatch("t_none", None))["args"] == {}


def test_dispatch_unknown_tool(run):
    assert run(dispatch("does_not_exist")) == {"ok": False, "error": "unknown tool: does_not_exist"}


def test_dispatch_tool_error_envelope(run, scratch_tools):
    async def f(args):
        raise ToolError("bad input")

    scratch_tools("t_toolerr", f)
    assert run(dispatch("t_toolerr")) == {"ok": False, "error": "bad input"}


def test_dispatch_unexpected_exception_envelope(run, scratch_tools):
    async def f(args):
        raise KeyError("boom")

    scratch_tools("t_crash", f)
    out = run(dispatch("t_crash"))
    assert out["ok"] is False
    assert out["error"].startswith("KeyError:")


def test_browser_rejects_bad_urls_without_a_browser(run):
    for url in (None, "ftp://example.com/x", "not a url", "file:///etc/passwd"):
        out = run(dispatch("browser_navigate", {"url": url}))
        assert out["ok"] is False
        assert out["error"]


def test_browser_refuses_loopback(run):
    out = run(dispatch("browser_navigate", {"url": "http://127.0.0.1:1/"}))
    assert out["ok"] is False
    assert "private or loopback" in out["error"]


@pytest.mark.integration
def test_browser_navigate_real_page(run):
    from nx_worker.tools import browser

    async def go():
        try:
            return await dispatch("browser_navigate", {"url": "https://example.com"})
        finally:
            await browser.close_browser()

    out = run(go())
    assert out["ok"] is True
    assert "Example Domain" in out["title"]
