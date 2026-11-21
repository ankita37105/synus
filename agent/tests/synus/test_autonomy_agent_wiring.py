"""Autonomy contract v1, agent layer wiring: child step `args` on the run stream, per-task Auto roster routes,
scale defaults in the overlay template."""

from __future__ import annotations

import pytest
from ruamel.yaml import YAML

from agent.delegation_provider import DelegationRouteError
from tests.synus.conftest import REPO_ROOT


def _redact(text, force=False):
    return text.replace("sk-secret", "***")


def _forward(event_type, kwargs, args=None):
    from gateway.platforms import api_server_subagents as subs
    out = []
    subs.forward_subagent_event("run-1", event_type, "write_file", "notes.md", kwargs, push=out.append,
                                redact=_redact, args=args)
    return out[-1]


def test_started_child_step_carries_redacted_bounded_args():
    ev = _forward("subagent.tool", {"subagent_id": "sa-1", "state": "started", "tool_call_id": "c1"},
                  args={"path": "/home/u/notes.md", "content": "x" * 5000, "token": "sk-secret", "n": 3,
                        "opts": {"a": 1}})
    args = ev["args"]
    assert args["path"] == "/home/u/notes.md" and args["n"] == 3 and args["token"] == "***"
    assert len(args["content"]) <= 1500 and args["opts"] == '{"a": 1}'


def test_grandchild_args_arrive_in_kwargs_and_completed_steps_have_none():
    ev = _forward("subagent.tool", {"subagent_id": "sa-2", "state": "started", "args": {"command": "npm test"}})
    assert ev["args"] == {"command": "npm test"}
    done = _forward("subagent.tool", {"subagent_id": "sa-2", "state": "completed", "result": "ok"},
                    args={"command": "npm test"})
    assert "args" not in done


def test_roster_model_and_provider_override_default_route():
    from tools.delegate_tool_routes import _synus_task_model
    base = {"model": "", "provider": "anthropic", "base_url": "https://x", "api_key": "k", "max_iterations": 9}
    route = _synus_task_model("default", dict(base), {"model": "gpt-5-mini", "provider": "hub-abc"})
    assert route["model"] == "gpt-5-mini" and route["provider"] == "hub-abc"
    assert "base_url" not in route and "api_key" not in route and route["max_iterations"] == 9
    only_model = _synus_task_model("default", dict(base), {"model": "claude-haiku"})
    assert only_model["provider"] == "anthropic" and only_model["base_url"] == "https://x"
    assert _synus_task_model("default", dict(base), {"goal": "g"}) == base
    assert _synus_task_model("other", dict(base), {"model": "m"}) == base
    assert _synus_task_model("default", {"profile": "p"}, {"model": "m"}) == {"profile": "p"}
    with pytest.raises(DelegationRouteError):
        _synus_task_model("default", dict(base), {"model": "m; rm -rf /"})


def test_template_scale_defaults():
    text = (REPO_ROOT / "overlay" / "config" / "config.yaml.tmpl").read_text(encoding="utf-8")
    cfg = YAML(typ="safe").load(text.replace("{{", "").replace("}}", ""))
    assert cfg["delegation"]["max_concurrent_children"] == 16
    assert cfg["delegation"]["max_spawn_depth"] == 2
    assert cfg["gateway"]["api_server"]["max_concurrent_runs"] == 24
