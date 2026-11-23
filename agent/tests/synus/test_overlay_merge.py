"""install_overlay.sh on an existing config.yaml adds the keys newer templates carry, never touching user values."""

from __future__ import annotations

import os
import shutil
import subprocess
import sys

import pytest
from ruamel.yaml import YAML

from tests.synus.conftest import REPO_ROOT
from tests.synus.test_preflight_requirements import _posix

BASH = shutil.which("bash")
SCRIPT = (REPO_ROOT / "scripts" / "synus" / "install_overlay.sh").as_posix()

OLD_CONFIG = """\
# my old config
model:
  default: "my/model"
approvals:
  mode: manual   # I like to be asked
  cron_mode: approve
  deny:
    - "rm -rf /"
    - "my custom pattern *"
platform_toolsets:
  api_server:
    - hermes-api-server
    - web
"""


def _run(tmp_path, config_text=None):
    home, work = tmp_path / "home", tmp_path / "work"
    home.mkdir(exist_ok=True)
    cfg = home / "config.yaml"
    if config_text is not None:
        cfg.write_text(config_text, encoding="utf-8", newline="\n")
    env = {"SYNUS_HOME": _posix(home), "SYNUS_WORKDIR": _posix(work), "PATH": os.environ["PATH"],
           "SYNUS_PYTHON": _posix(__import__("pathlib").Path(sys.executable)), "SYNUS_APPROVAL_TIMEOUT": "777"}
    proc = subprocess.run([BASH, SCRIPT], env=env, check=True, capture_output=True, text=True, encoding="utf-8")
    return cfg, proc.stdout


def _load(cfg):
    return YAML(typ="safe").load(cfg.read_text(encoding="utf-8"))


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_existing_config_gains_missing_keys_and_keeps_user_values(tmp_path):
    cfg, out = _run(tmp_path, OLD_CONFIG)
    data = _load(cfg)
    app = data["approvals"]
    # user-set values stay
    assert app["mode"] == "manual" and app["cron_mode"] == "approve"
    assert data["model"]["default"] == "my/model"
    assert "# my old config" in cfg.read_text(encoding="utf-8")
    # missing keys arrive
    assert app["timeout"] == 777 and app["cron_queue_timeout"] > 0
    assert app["unattended_mode"] == "deny" and app["denial_breaker_threshold"] == 3
    deny = app["deny"]
    assert "my custom pattern *" in deny and deny.count("rm -rf /") == 1
    assert any(".synus/.env" in p for p in deny) and any("/proc/*/environ" in p for p in deny)
    # clarify is appended without dropping what the user had
    assert data["platform_toolsets"]["api_server"] == ["hermes-api-server", "web", "clarify", "synus_memory"]
    assert "gained:" in out
    # the skills directory registration still works
    assert any(str(d).endswith("overlay/skills") for d in data["skills"]["external_dirs"])


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_cron_mode_is_added_when_missing_and_rerun_is_a_noop(tmp_path):
    cfg, _ = _run(tmp_path, "approvals:\n  mode: smart\n")
    assert _load(cfg)["approvals"]["cron_mode"] == "queue_to_chat"
    assert _load(cfg)["platform_toolsets"]["api_server"] == ["hermes-api-server", "clarify", "synus_memory"]
    before = cfg.read_bytes()
    _, out = _run(tmp_path)
    assert cfg.read_bytes() == before
    assert "already has the current defaults" in out


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_existing_api_server_list_gains_synus_memory_once(tmp_path):
    """Live VPS 2026-11-22 shape: [hermes-api-server, clarify] gains synus_memory; a re-run adds nothing."""
    cfg, out = _run(tmp_path, "platform_toolsets:\n  api_server:\n    - hermes-api-server\n    - clarify\n")
    assert _load(cfg)["platform_toolsets"]["api_server"] == ["hermes-api-server", "clarify", "synus_memory"]
    assert "platform_toolsets.api_server synus_memory" in out
    before = cfg.read_bytes()
    _, out2 = _run(tmp_path)
    assert cfg.read_bytes() == before and "synus_memory" not in out2


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_fresh_install_is_unchanged_by_the_merge(tmp_path):
    cfg, out = _run(tmp_path)
    assert _load(cfg)["approvals"]["cron_mode"] == "queue_to_chat"
    cfg2, out2 = _run(tmp_path)
    assert "already has the current defaults" in out2


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_existing_config_gains_agent_keys_and_tool_defer_but_keeps_user_choices(tmp_path):
    """Servers installed before a template change still get new agent.* keys (clarify_timeout) and the
    deferred-tool list (seen on a real VPS: neither reached an existing config.yaml)."""
    cfg, out = _run(tmp_path, "agent:\n  max_turns: 42\napprovals:\n  mode: smart\n")
    data = _load(cfg)
    assert data["agent"]["max_turns"] == 42                 # user value kept
    assert data["agent"]["clarify_timeout"] == 1800         # new key added
    assert "kanban_create" in data["tools"]["tool_search"]["defer"]
    assert "agent.clarify_timeout" in out and "tools.tool_search.defer" in out
    # a user's own defer list is never replaced
    (tmp_path / "b").mkdir()
    cfg2, _ = _run(tmp_path / "b", "tools:\n  tool_search:\n    defer: [computer_use]\n")
    assert _load(cfg2)["tools"]["tool_search"]["defer"] == ["computer_use"]


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_existing_config_joins_delegations_in_the_turn(tmp_path):
    """Seen on a real VPS: delegate_task in the defer list (older template) made every delegation detach over the
    API server, so subagent results never reached the user. Updates must undefer it and add gateway_mode."""
    cfg, out = _run(tmp_path, "delegation:\n  max_iterations: 99\ntools:\n  tool_search:\n"
                              "    defer: [kanban_create, delegate_task]\n")
    data = _load(cfg)
    assert data["delegation"]["max_iterations"] == 99            # user value kept
    assert data["delegation"]["gateway_mode"] == "inline"        # new key added
    assert data["tools"]["tool_search"]["defer"] == ["kanban_create"]
    assert "delegation.gateway_mode" in out and "-delegate_task" in out
    # a value the user chose is never changed
    (tmp_path / "b").mkdir()
    cfg2, _ = _run(tmp_path / "b", "delegation:\n  gateway_mode: background\n")
    assert _load(cfg2)["delegation"]["gateway_mode"] == "background"


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_existing_config_gains_compression_cap_and_keeps_user_numbers(tmp_path):
    """Live missions grew one session to 250K tokens (300-1400 s model calls): existing servers must get the
    compression cap; a null cap (the upstream default a config writer copied in) is replaced, a number is kept."""
    cfg, out = _run(tmp_path, "compression:\n  threshold: 0.6\n  threshold_tokens: null\n")
    comp = _load(cfg)["compression"]
    assert comp["threshold"] == 0.6 and comp["threshold_tokens"] == 120000 and comp["enabled"] is True
    assert "compression.threshold_tokens" in out and "compression.threshold," not in out
    (tmp_path / "b").mkdir()
    cfg2, _ = _run(tmp_path / "b", "approvals:\n  mode: smart\n")
    assert _load(cfg2)["compression"]["threshold_tokens"] == 120000
    (tmp_path / "c").mkdir()
    cfg3, _ = _run(tmp_path / "c", "compression:\n  threshold_tokens: 80000\n")
    assert _load(cfg3)["compression"]["threshold_tokens"] == 80000
