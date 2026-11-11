"""No upstream identity in anything an end user or the LLM persona sees, while the Synus brand is active.

Env var names (HERMES_*) and wire-level headers (X-Hermes-*) are internal and intentionally unchanged;
they are listed in SYNUS_CHANGES.md.
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

import synus_brand
from tests.synus.conftest import REPO_ROOT, run_ok

# Strict (case-insensitive) check for CLI/banner output. Internal identifiers that stay verbatim are
# allow-listed: HERMES_* env vars and the legacy unit name the `migrate-legacy` help refers to.
STRICT = re.compile(r"hermes|nous", re.IGNORECASE)
ALLOWED = re.compile(r"HERMES_[A-Z0-9_]+|hermes\.(?:service|exe)|[A-Za-z]*hermes[A-Za-z]*_[a-z_]+")
# Persona-level check (capitalised names, upstream domains) for prose the LLM reads.
PERSONA = re.compile(r"\b(Hermes|Nous)\b|nousresearch\.com")


def _leaks(text: str) -> list[str]:
    cleaned = ALLOWED.sub("", text)
    return sorted({m.group(0) for m in STRICT.finditer(cleaned)})


def _cli(run_py, *argv: str, env: dict[str, str | None] | None = None) -> str:
    code = (
        "import sys\n"
        f"sys.argv = ['synus', {', '.join(repr(a) for a in argv)}]\n"
        "from hermes_cli.main import main\n"
        "main()\n"
    )
    proc = run_py(code, env)
    return proc.stdout + proc.stderr


@pytest.mark.parametrize("argv", [("--help",), ("gateway", "--help"), ("update", "--help"), ("setup", "--help")])
def test_cli_help_has_no_upstream_identity(run_py, argv):
    out = _cli(run_py, *argv)
    assert "usage: synus" in out
    assert _leaks(out) == []


def test_cli_version_banner(run_py):
    out = _cli(run_py, "--version")
    assert out.startswith("Synus Agent v")
    assert "Hermes" not in out.splitlines()[0]


def test_dashboard_and_upstream_update_are_disabled(run_py):
    for command, message in (("dashboard", synus_brand.DASHBOARD_DISABLED_MESSAGE),
                             ("update", synus_brand.UPDATES_DISABLED_MESSAGE)):
        out = _cli(run_py, command)
        assert message in out


def test_dashboard_and_update_gates_can_be_opened_explicitly():
    assert synus_brand.dashboard_allowed({"SYNUS_ALLOW_DASHBOARD": "1"})
    assert not synus_brand.dashboard_allowed({})
    assert synus_brand.updates_allowed({"SYNUS_ALLOW_UPSTREAM_UPDATE": "1"})
    assert not synus_brand.updates_allowed({})
    assert synus_brand.dashboard_allowed({"SYNUS_BRAND": "0"})


def test_banner_and_skin(run_py):
    code = (
        "from rich.console import Console\n"
        "from hermes_cli import banner\n"
        "from hermes_cli.skin_engine import get_active_skin, list_skins\n"
        "skin = get_active_skin()\n"
        "print(banner.format_banner_version_label())\n"
        "print(skin.branding)\n"
        "print(skin.banner_logo != '')\n"
        "print([s['description'] for s in list_skins() if s['name'] in ('default', 'mono', 'daylight')])\n"
        "c = Console(record=True, width=140, force_terminal=False)\n"
        "banner.build_welcome_banner(c, model='some-model', cwd='/tmp', tools=[], enabled_toolsets=[], "
        "get_toolset_for_tool=lambda n: None, provider='openrouter')\n"
        "print(c.export_text())\n"
    )
    out = run_ok(run_py(code))
    assert out.startswith("Synus Agent v")
    assert _leaks(out) == []
    assert "'agent_name': 'Synus'" in out


def test_api_server_model_name_and_platform(run_py):
    code = (
        "from gateway.platforms.api_server import APIServerAdapter\n"
        "print(APIServerAdapter._resolve_model_name(''))\n"
        "import synus_brand; print(synus_brand.api_platform_name())\n"
    )
    out = run_ok(run_py(code)).split()
    assert out == [synus_brand.API_MODEL_NAME, synus_brand.SERVICE_NAME]


def test_api_server_health_and_models_payloads(run_py):
    code = (
        "import asyncio\n"
        "from aiohttp.test_utils import make_mocked_request\n"
        "from gateway.config import PlatformConfig\n"
        "from gateway.platforms.api_server import APIServerAdapter\n"
        "a = APIServerAdapter(PlatformConfig(enabled=True, extra={'key': 'k'}))\n"
        "async def main():\n"
        "    r = await a._handle_health(make_mocked_request('GET', '/health'))\n"
        "    print('@@' + r.text)\n"
        "    r = await a._handle_models(make_mocked_request('GET', '/v1/models', headers={'Authorization': 'Bearer k'}))\n"
        "    print('@@' + r.text)\n"
        "asyncio.run(main())\n"
    )
    import json
    payloads = [json.loads(line[2:]) for line in run_ok(run_py(code)).splitlines() if line.startswith("@@")]
    health, models = payloads
    assert health["platform"] == synus_brand.SERVICE_NAME
    assert [m["id"] for m in models["data"]] == [synus_brand.API_MODEL_NAME]
    assert {m["owned_by"] for m in models["data"]} == {synus_brand.CLI_NAME}
    assert _leaks(json.dumps(payloads)) == []


def test_api_server_has_no_literal_upstream_platform_or_owner():
    source = (REPO_ROOT / "gateway" / "platforms" / "api_server.py").read_text(encoding="utf-8")
    assert '"platform": "hermes-agent"' not in source
    assert '"owned_by": "hermes"' not in source


def test_outbound_headers_are_branded(run_py):
    code = (
        "from hermes_cli.version_info import hermes_user_agent\n"
        "from agent.anthropic_adapter import _attribution_headers\n"
        "print(hermes_user_agent('HermesAgent')); print(hermes_user_agent())\n"
        "print(_attribution_headers())\n"
    )
    out = run_ok(run_py(code))
    assert out.startswith("SynusAgent/")
    assert "synus-cli/" in out
    assert _leaks(out) == []


def test_version_reports_bundle_when_no_git_or_stamp():
    assert synus_brand.upstream_base_version() == "0.23.1" or synus_brand.version().startswith("v")


def test_api_server_model_name_brand_off(run_py):
    out = run_ok(run_py("from gateway.platforms.api_server import APIServerAdapter\n"
                        "print(APIServerAdapter._resolve_model_name(''))", {"SYNUS_BRAND": "0"}))
    assert out.strip() == "hermes-agent"


def test_systemd_unit_branding(run_py):
    code = (
        "from hermes_cli import gateway as g\n"
        "print(g._SERVICE_BASE); print(g.SERVICE_DESCRIPTION)\n"
        "from hermes_cli.gateway_command_errors import _JOURNAL_HINT; print(_JOURNAL_HINT)\n"
    )
    out = run_ok(run_py(code))
    assert out.splitlines()[0] == "synus-agent"
    assert "hermes" not in out.lower()


def test_deployment_defaults(run_py):
    code = (
        "import json\n"
        "from hermes_cli.config_defaults import DEFAULT_CONFIG as c\n"
        "print(json.dumps({'updates': c['updates']['check'], 'catalog': c['model_catalog']['enabled'],\n"
        "  'telemetry': c['telemetry']['shared_metrics'], 'plugin_updates': c['plugins']['auto_update_check_hours'],\n"
        "  'unattended': c['approvals']['unattended_mode'], 'cron': c['approvals']['cron_mode'],\n"
        "  'single': c['approvals']['single_query_mode']}))\n"
    )
    import json
    got = json.loads(run_ok(run_py(code)).strip().splitlines()[-1])
    assert got["updates"] is False
    assert got["catalog"] is False
    assert got["plugin_updates"] == 0
    assert got["telemetry"]["enabled"] is False and got["telemetry"]["send"] is False
    assert (got["unattended"], got["cron"], got["single"]) == ("deny", "deny", "deny")


def test_deployment_defaults_untouched_when_brand_off(run_py):
    out = run_ok(run_py("from hermes_cli.config_defaults import DEFAULT_CONFIG as c\n"
                        "print(c['updates']['check'], c['model_catalog']['enabled'])", {"SYNUS_BRAND": "0"}))
    assert out.strip().splitlines()[-1] == "True True"


def test_system_prompt_constants_are_clean_after_rebrand(run_py):
    code = (
        "import agent.prompt_builder as pb, synus_brand\n"
        "for name in dir(pb):\n"
        "    v = getattr(pb, name)\n"
        "    if name.isupper() and isinstance(v, str) and len(v) > 40:\n"
        "        print('@@' + name); print(synus_brand.rebrand_text(v))\n"
    )
    out = run_ok(run_py(code))
    leaks = [m.group(0) for m in PERSONA.finditer(out)]
    assert leaks == []


# --- Files an end user, or the persona, reads straight off disk -------------------------------------

USER_FACING_FILES = [
    "overlay/SYNUS.md",
]
# Lines that deliberately mention the upstream name (explicit "you are not X" disclaimers).
ALLOWED_LINE = re.compile(r"not Hermes|not built by Nous|NOTICE|LICENSE|derived from|Hermes Agent by Nous Research", re.I)


def _scan(path: Path) -> list[str]:
    bad = []
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if PERSONA.search(line) and not ALLOWED_LINE.search(line):
            bad.append(f"{path.relative_to(REPO_ROOT)}:{number}: {line.strip()[:100]}")
    return bad


@pytest.mark.parametrize("rel", USER_FACING_FILES)
def test_known_user_facing_files_are_clean(rel):
    path = REPO_ROOT / rel
    assert path.is_file(), f"{rel} missing"
    assert _scan(path) == []


def test_overlay_soul_is_clean_and_templated():
    soul = REPO_ROOT / "overlay" / "SOUL.md"
    text = soul.read_text(encoding="utf-8")
    assert text.strip(), "overlay/SOUL.md must never be empty"
    assert "{{AGENT_NAME}}" in text
    assert _scan(soul) == []


def test_overlay_skills_are_clean():
    bad: list[str] = []
    for skill in sorted((REPO_ROOT / "overlay" / "skills").rglob("SKILL.md")):
        bad.extend(_scan(skill))
    assert bad == []


def test_synus_brand_module_names_no_logo_assets():
    # Branding stays text-only: no upstream logo/art files are referenced from the brand module.
    text = (REPO_ROOT / "synus_brand.py").read_text(encoding="utf-8")
    assert "nous-girl" not in text and "caduceus" not in text.lower()


def test_license_is_untouched_and_notice_present():
    license_text = (REPO_ROOT / "LICENSE").read_text(encoding="utf-8")
    assert "Copyright (c) 2025 Nous Research" in license_text
    assert "MIT License" in license_text
    notice = (REPO_ROOT / "NOTICE").read_text(encoding="utf-8")
    assert "MIT" in notice and "Nous Research" in notice and "Synus" in notice


def test_both_console_scripts_exist():
    text = (REPO_ROOT / "pyproject.toml").read_text(encoding="utf-8")
    assert re.search(r'^synus = "hermes_cli\.main:main"', text, re.M)
    assert re.search(r'^hermes = "hermes_cli\.main:main"', text, re.M)


# --- Runtime messages: API error bodies, run.failed text, tool error text the LLM may echo ----------

def test_user_text_rewrites_prose_and_commands_but_keeps_wire_names():
    text = ("Hermes Agent could not start; run 'hermes setup' (see ~/.hermes/config.yaml). "
            "X-Hermes-Session-Key rejected, set HERMES_HOME, object hermes.session, "
            "docs at https://hermes-agent.nousresearch.com/docs/x, Nous Portal login failed")
    out = synus_brand.user_text(text)
    assert "Synus could not start" in out and "'synus setup'" in out and "~/.synus/config.yaml" in out
    assert "X-Hermes-Session-Key" in out and "HERMES_HOME" in out and "hermes.session" in out
    assert "nousresearch.com" not in out and "Nous" not in out and "Hermes Agent" not in out


def test_user_text_brand_off_in_clean_process(run_py):
    out = run_ok(run_py("import synus_brand; print(synus_brand.user_text('Hermes Agent: run hermes setup'))",
                        {"SYNUS_BRAND": "0"}))
    assert out.strip() == "Hermes Agent: run hermes setup"


def test_tool_error_text_is_branded(run_py):
    code = (
        "from tools.registry import tool_error\n"
        "print(tool_error(\"Refusing to write to Hermes config file: x. Edit ~/.hermes/config.yaml or use 'hermes config'. "
        "Header X-Hermes-Session-Id stays.\"))\n"
    )
    out = run_ok(run_py(code))
    assert "Synus config file" in out and "'synus config'" in out and "X-Hermes-Session-Id" in out
    assert not PERSONA.search(out.replace("X-Hermes-Session-Id", ""))


def test_api_error_bodies_are_branded(run_py):
    code = (
        "import json\n"
        "from gateway.platforms import api_server as m\n"
        "msgs = [m._openai_error('Hermes Agent failed: run hermes doctor')['error']['message'],\n"
        "        m._redact_api_error_text(RuntimeError('Nous Portal login failed; hermes-agent crashed')),\n"
        "        json.loads(m._invalid_request('Hermes could not parse this').text)['error']['message']]\n"
        "print(json.dumps(msgs))\n"
    )
    import json
    msgs = json.loads(run_ok(run_py(code)).strip().splitlines()[-1])
    assert len(msgs) == 3
    for msg in msgs:
        assert _leaks(msg) == [], msg


def test_api_server_error_paths_route_through_brand():
    api = (REPO_ROOT / "gateway" / "platforms" / "api_server.py").read_text(encoding="utf-8")
    assert "_synus_brand.user_text(redact_sensitive_text" in api
    registry = (REPO_ROOT / "tools" / "registry.py").read_text(encoding="utf-8")
    assert "_synus_brand.user_text(text)" in registry


def test_gateway_startup_banner_is_branded(capsys):
    import synus_brand

    synus_brand.print_gateway_banner()
    out = capsys.readouterr().out
    assert "Synus Gateway Starting" in out
    assert _leaks(out) == [] and not PERSONA.search(out)
    assert len({len(line) for line in out.splitlines() if line}) == 1  # box stays rectangular
    assert "Synus" in synus_brand.gateway_start_message()
    assert _leaks(synus_brand.gateway_start_message()) == []


def test_gateway_startup_banner_brand_off(run_py):
    proc = run_py(
        "import synus_brand; synus_brand.print_gateway_banner(); print(synus_brand.gateway_start_message())",
        {"SYNUS_BRAND": "0"},
    )
    assert "Hermes Gateway Starting" in proc.stdout and "Starting Hermes Gateway..." in proc.stdout


def test_gateway_startup_sites_route_through_brand():
    cli = (REPO_ROOT / "hermes_cli" / "gateway.py").read_text(encoding="utf-8")
    startup = (REPO_ROOT / "gateway" / "run_startup.py").read_text(encoding="utf-8")
    assert "_synus_brand.print_gateway_banner()" in cli and "☤ Hermes" not in cli
    assert "_synus_brand.gateway_start_message()" in startup and 'logger.info("Starting Hermes' not in startup
