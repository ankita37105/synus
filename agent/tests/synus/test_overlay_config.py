"""Rendered overlay config: clarify for api_server, deny patterns, approval timeout, queued cron approvals;
gateway platform allowlist (G34); SYNUS.md documents apps and file return."""

from __future__ import annotations

import re
import shutil

import pytest
from ruamel.yaml import YAML

from tests.synus.conftest import REPO_ROOT
from tests.synus.test_preflight_requirements import _posix

BASH = shutil.which("bash")
OVERLAY = REPO_ROOT / "overlay"


def _render(timeout: str = "600") -> dict:
    text = (OVERLAY / "config" / "config.yaml.tmpl").read_text(encoding="utf-8")
    for key, value in {"PROVIDER": "", "MODEL": "", "BASE_URL": "", "SYNUS_HOME": "/h", "SYNUS_WORKDIR": "/w",
                       "APPROVAL_MODE": "smart", "APPROVAL_TIMEOUT": timeout}.items():
        text = text.replace("{{%s}}" % key, value)
    assert not re.search(r"^[^#\n]*\{\{[A-Z_]+\}\}", text, re.M)
    return YAML(typ="safe").load(text)


def test_clarify_enabled_for_api_server():
    assert _render()["platform_toolsets"]["api_server"] == ["hermes-api-server", "clarify", "synus_memory"]


def test_approval_timeout_and_cron_queue():
    approvals = _render("900")["approvals"]
    assert approvals["mode"] == "smart" and approvals["timeout"] == 900
    assert approvals["cron_mode"] == "queue_to_chat" and approvals["cron_queue_timeout"] > 0


def test_env_file_and_secrets_are_denied():
    text = " ".join(map(str, _render()["approvals"].get("deny_patterns") or _render()["approvals"].get("deny") or []))
    for needle in (".synus/secrets", ".synus/.env", "/proc/*/environ"):
        assert needle in text


def test_synus_md_documents_apps_and_file_return():
    doc = (OVERLAY / "SYNUS.md").read_text(encoding="utf-8")
    for needle in ("/usr/local/bin/synus-app", "synus-send-file", "outbox"):
        assert needle in doc


def test_gateway_allowlist_disables_unlisted_platforms(run_py):
    code = (
        "import types\n"
        "from gateway import run\n"
        "class P:\n    def __init__(s, v): s.value = v\n"
        "C=lambda: types.SimpleNamespace(enabled=True)\n"
        "cfg=types.SimpleNamespace(platforms={P('telegram'):C(),P('discord'):C(),P('api_server'):C()})\n"
        "print(sorted(run._apply_synus_platform_allowlist(cfg)))\n"
        "print(sorted(p.value for p,c in cfg.platforms.items() if c.enabled))\n"
    )
    unset = run_py(code)
    assert unset.returncode == 0, unset.stderr
    assert unset.stdout.split("\n")[0] == "[]"
    empty = run_py(code, env={"SYNUS_GATEWAY_PLATFORMS": ""})
    assert empty.stdout.split("\n")[:2] == ["['discord', 'telegram']", "['api_server']"]
    one = run_py(code, env={"SYNUS_GATEWAY_PLATFORMS": "telegram"})
    assert one.stdout.split("\n")[:2] == ["['discord']", "['api_server', 'telegram']"]


@pytest.mark.skipif(BASH is None, reason="bash required")
def test_preflight_defaults():
    script = (REPO_ROOT / "scripts" / "synus" / "preflight.sh").read_text(encoding="utf-8")
    assert "MIN_MEM_MB=900" in script and "SYNUS_API_SERVER_PORT:-8650" in script
    install = (REPO_ROOT / "scripts" / "synus" / "install_overlay.sh").read_text(encoding="utf-8")
    assert "SYNUS_API_SERVER_PORT:-8650" in install and "SYNUS_GATEWAY_PLATFORMS" in install


def test_compression_safety_net():
    """Compress at ~120K input tokens however big the model's advertised window is."""
    comp = _render()["compression"]
    assert comp["enabled"] is True and comp["threshold"] == 0.50 and comp["threshold_tokens"] == 120000


def test_compression_cap_binds_on_big_windows():
    from agent.context_compressor import ContextCompressor
    for ctx, want in ((1_000_000, 120_000), (262_144, 120_000), (128_000, 96_000)):
        cc = ContextCompressor(model="m", threshold_percent=0.50, config_context_length=ctx, quiet_mode=True,
                               threshold_tokens_cap=120_000)
        assert cc.threshold_tokens <= want, (ctx, cc.threshold_tokens)
