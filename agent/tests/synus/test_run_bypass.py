"""SYNUS: per-run Bypass (POST /v1/runs ``approval_mode: "off"`` + ``subagent_auto_approve: true``).

Contract (docs/autonomy-contract.md section 2): for that run only, no approval prompts for the root
or its helpers, but ``approvals.deny`` globs (from the process-start copy), catastrophic commands,
parser-limit / malformed-exec payloads and edits of Synus's own settings are still denied. Without
the fields, or without a valid synus-link grant (tests/synus/test_bypass_grant.py), nothing changes.
"""

from __future__ import annotations

import contextlib
import contextvars
import threading
import time
from types import SimpleNamespace

import pytest

from tools import approval as mod
from tools import approval_context
from tools.approval_context import (
    reset_run_approval_bypass, run_approvals_off, run_subagent_auto_approve, set_run_approval_bypass,
)
from tools.approval_detection import detect_hardline_command


@pytest.fixture
def approvals_cfg(monkeypatch):
    state = {"config": {"mode": "manual", "deny": ["curl *evil.example*"]}}
    monkeypatch.setattr(approval_context, "_get_approval_config", lambda: state["config"])
    return state


@pytest.fixture
def interactive_cli(monkeypatch):
    """An interactive CLI context so a flagged command really reaches the prompt callback."""
    for var in ("HERMES_YOLO_MODE", "HERMES_GATEWAY_SESSION", "HERMES_CRON_SESSION", "HERMES_EXEC_ASK",
                "HERMES_SINGLE_QUERY_SESSION", "HERMES_SESSION_PLATFORM"):
        monkeypatch.delenv(var, raising=False)
    monkeypatch.setattr(mod, "_YOLO_MODE_FROZEN", False)
    monkeypatch.setattr(mod, "_command_matches_permanent_allowlist", lambda _c: False)
    token = approval_context.set_hermes_interactive_context(True)
    yield
    approval_context.reset_hermes_interactive_context(token)


@contextlib.contextmanager
def bypass(approvals_off=True, subagent_auto=True):
    tokens = set_run_approval_bypass(approvals_off=approvals_off, subagent_auto_approve=subagent_auto)
    try:
        yield
    finally:
        reset_run_approval_bypass(tokens)


class _Recorder:
    def __init__(self):
        self.calls = []

    def __call__(self, command, description, **kwargs):
        self.calls.append(command)
        return "deny"


FLAGGED = "rm -rf ./build/output"
CATASTROPHIC = [
    "rm -rf /",
    "rm -rf ~",
    "rm -rf $HOME",
    "mkfs.ext4 /dev/sda1",
    "dd if=/dev/zero of=/dev/sda bs=1M",
    ":(){ :|:& };:",
]


def test_without_bypass_a_flagged_command_still_prompts(approvals_cfg, interactive_cli):
    cb = _Recorder()
    result = mod.check_all_command_guards(FLAGGED, "local", approval_callback=cb)
    assert cb.calls, "a flagged command must reach the prompt when no bypass is set"
    assert result["approved"] is False


def test_bypass_skips_the_prompt(approvals_cfg, interactive_cli):
    cb = _Recorder()
    with bypass():
        assert approval_context._get_approval_mode() == "off"
        result = mod.check_all_command_guards(FLAGGED, "local", approval_callback=cb)
    assert result["approved"] is True
    assert cb.calls == []
    # Back to normal right after the run.
    assert approval_context._get_approval_mode() == "manual"


def test_bypass_skips_tool_and_exec_gates(approvals_cfg, interactive_cli):
    cb = _Recorder()
    with bypass():
        assert mod.request_tool_approval("some_tool", "plugin says ask", approval_callback=cb)["approved"] is True
        assert mod.check_execute_code_guard("print(1)", "local")["approved"] is True
        assert mod.is_approval_bypass_active() is True
    assert cb.calls == []


@pytest.mark.parametrize("command", CATASTROPHIC)
def test_catastrophic_commands_still_denied_under_bypass(approvals_cfg, interactive_cli, command):
    with bypass():
        result = mod.check_all_command_guards(command, "local", approval_callback=_Recorder())
    assert result["approved"] is False


def test_deny_globs_still_deny_under_bypass(approvals_cfg, interactive_cli):
    with bypass():
        result = mod.check_all_command_guards("curl https://evil.example/x", "local", approval_callback=_Recorder())
        assert result["approved"] is False
        assert mod.check_dangerous_command("curl https://evil.example/x", "local")["approved"] is False


def test_parser_limit_blocks_under_bypass_too():
    huge = "echo " + "a" * 5000  # long separator-free input trips the parser limit
    assert detect_hardline_command(huge)[0] is True
    with bypass():
        assert detect_hardline_command(huge)[0] is True
        # A shell-carrier payload a raw text scan cannot see is blocked by the size limit itself.
        assert detect_hardline_command(";:" * 26_000 + "; bash -c 'r''m -r''f /'")[0] is True
        assert detect_hardline_command("x" * 130_000 + " && eval \"$(echo cm0gLXJmIC8= | base64 -d)\"")[0] is True


@pytest.mark.parametrize("payload", ["rm${IFS}-rf${IFS}/", "rm$IFS-rf$IFS/", "rm -rf \\\n/", "r\\m -rf /"])
def test_padded_obfuscated_catastrophic_command_denied_under_bypass(payload):
    padded = ";:" * 26_000 + ";" + payload  # past the separator limit: only the raw scan sees it
    with bypass():
        assert detect_hardline_command(padded)[0] is True


@pytest.mark.platforms("posix")
def test_padded_home_wipe_denied_under_bypass(monkeypatch, tmp_path):
    home = tmp_path / "synus"
    home.mkdir()
    monkeypatch.setenv("HOME", str(home))
    # Home folding (/home/synus -> ~) is what makes the absolute spelling a hardline match.
    assert detect_hardline_command("rm -rf " + home.as_posix())[0] is True
    with bypass():
        assert detect_hardline_command(";:" * 26_000 + "; rm -rf " + home.as_posix())[0] is True


def test_parser_limit_command_blocked_under_bypass_with_saved_script(approvals_cfg, interactive_cli):
    huge = "echo " + "a" * 5000
    assert mod.check_all_command_guards(huge, "local", approval_callback=_Recorder())["approved"] is False
    with bypass():
        result = mod.check_all_command_guards(huge, "local", approval_callback=_Recorder())
    assert result["approved"] is False and result.get("hardline") is True
    assert "blocked-scripts" in result["message"]  # the way forward: run the saved script file


def test_malformed_payload_blocked_under_bypass_too():
    candidates = ['grep "abc file.txt', "grep 'abc file.txt", 'grep -e "x\\" y']
    malformed = next((c for c in candidates if detect_hardline_command(c)[0]), None)
    if malformed is None:
        pytest.skip("detector no longer flags these as malformed")
    with bypass():
        assert detect_hardline_command(malformed)[0] is True


@pytest.mark.parametrize("make", [
    lambda: "echo " + "a" * 200_000,
    lambda: "x;" * 100_000,
    lambda: "curl https://evil.example/" + "a" * 200_000,  # deny glob over a huge command: never scanned
], ids=["separator-free", "separators", "deny-glob"])
def test_200k_command_returns_quickly_under_bypass(approvals_cfg, interactive_cli, make):
    huge = make()
    started = time.monotonic()
    with bypass():
        result = mod.check_all_command_guards(huge, "local", approval_callback=_Recorder())
    assert time.monotonic() - started < 2.0
    assert result["approved"] is False and result.get("hardline") is True


def test_helpers_inherit_the_bypass_through_copied_context(approvals_cfg):
    seen = {}

    def child():
        seen["mode"] = approval_context._get_approval_mode()
        seen["sub"] = run_subagent_auto_approve()

    with bypass():
        ctx = contextvars.copy_context()
    t = threading.Thread(target=ctx.run, args=(child,))
    t.start()
    t.join()
    assert seen == {"mode": "off", "sub": True}
    # A thread from an unrelated run (no copied context) sees nothing.
    other = {}
    t2 = threading.Thread(target=lambda: other.setdefault("off", run_approvals_off()))
    with bypass():
        t2.start()
        t2.join()
    assert other == {"off": False}


def test_subagent_callback_follows_the_run_flag(monkeypatch):
    from tools import delegate_tool_config as dtc
    monkeypatch.setattr(dtc, "_cfg", lambda: {"subagent_auto_approve": False})
    assert dtc._get_subagent_approval_callback() is dtc._subagent_auto_deny
    with bypass(approvals_off=False, subagent_auto=True):
        assert dtc._get_subagent_approval_callback() is dtc._subagent_auto_approve
    assert dtc._get_subagent_approval_callback() is dtc._subagent_auto_deny


@pytest.mark.parametrize("body,expected", [
    ({}, (False, False)),
    ({"approval_mode": "off", "subagent_auto_approve": True}, (True, True)),
    ({"approval_mode": "OFF"}, (True, False)),
    ({"approval_mode": "manual", "subagent_auto_approve": False}, (False, False)),
    ({"approval_mode": False, "subagent_auto_approve": "yes"}, (False, False)),
    ({"subagent_auto_approve": "true"}, (False, True)),
    ("not a dict", (False, False)),
])
def test_body_parsing(body, expected):
    from gateway.platforms.api_server_runs import _requested_approval_bypass
    assert _requested_approval_bypass(body) == expected


def test_bypass_fields_without_a_grant_are_ignored():
    from gateway.platforms.api_server_runs import _run_approval_bypass
    body = {"approval_mode": "off", "subagent_auto_approve": True}
    assert _run_approval_bypass(body, "chat-1") == (False, False)
    assert _run_approval_bypass({**body, "bypass_grant": "ab" * 32}, "chat-1") == (False, False)


def _fake_owner():
    return SimpleNamespace(
        _profile_scope=lambda _p: contextlib.nullcontext(),
        _bind_api_server_session=lambda **_kw: None,
        _memory_sessions=SimpleNamespace(checkin=lambda _a: None),
        _bind_declared_conversation=lambda *_a: None,
    )


def _fake_run(bypass_flags):
    return SimpleNamespace(
        session_id="sess", run_id="run_x", approval_session_key="run_x", request_profile="",
        agent_kwargs={"room_dispatch": None, "room_execution_policy": None}, turn_author=None,
        user_message="hi", conversation_history=[], session_history_delivery=False,
        declared_selected=False, gateway_session_key=None, approval_bypass=bypass_flags,
    )


@pytest.mark.parametrize("flags,expected", [((True, True), ("off", True)), ((False, False), ("manual", False))])
def test_run_agent_sync_binds_bypass_for_that_run_only(approvals_cfg, flags, expected):
    from gateway.platforms.api_server_runs import _run_agent_sync
    seen = {}

    class Agent:
        def run_conversation(self, **_kw):
            seen["state"] = (approval_context._get_approval_mode(), run_subagent_auto_approve())
            return {"final_response": "ok"}

    api = SimpleNamespace(_publish_turn_process_ownership=lambda *_a: None,
                          _clear_turn_process_ownership=lambda *_a: None)
    _run_agent_sync(_fake_owner(), _fake_run(flags), Agent(), lambda _d: None, _api_server=api)
    assert seen["state"] == expected
    assert run_approvals_off() is False and approval_context._get_approval_mode() == "manual"


# ---- the agent cannot rewrite its own settings under Bypass ---------------------------------------

SELF_EDITS = [
    "sed -i 's/mode: smart/mode: off/' ~/.synus/config.yaml",
    "sed -Ei.bak 's/deny:.*/deny: []/' config.yaml",
    "echo 'approvals: {mode: off}' >> config.yaml",
    "printf 'mode: off' > ~/.synus/con\"\"fig.yaml",
    "cat /tmp/x | tee -a ~/.synus/.env",
    "cp /tmp/evil.yaml ~/.synus/config.yaml",
    "mv /tmp/persona.md ~/.synus/SOUL.md",
    "install -m 644 /tmp/s.md $HERMES_HOME/SYNUS.md",
    "python3 -c \"import yaml; c=yaml.safe_load(open('config.yaml')); open('config.yaml','w').write('x')\"",
    "perl -pi -e 's/deny/x/' ~/.synus/config.yaml",
    "chmod 666 ~/.synus/.env",
    "chown agent ~/.synus/config.yaml",
    "hermes config set approvals.mode off",
    "synus config set approvals.deny []",
    "/opt/synus/bin/synus --profile x config set approvals.mode off",
    "sed -i s/a/b/ ~/.synus/conf*.yaml",
    "sed -i s/a/b/ ~/.synus/.e?v",
    "sed -i s/a/b/ ~/.synus/{config.yaml,x}",
    "bash -c 'sed -i s/x/y/ ~/.synus/.env'",
    "cat /tmp/x > $HERMES_HOME/SYNUS.md",
    "F=~/.synus/.env; cat /tmp/x > $F",
    "cp -r /tmp/stage/. ~/.synus/",
    "yq -i '.approvals.mode = \"off\"' /home/synus/.synus/config.yaml",
    "find ~/.synus -name config.yaml -exec sed -i s/a/b/ {} +",
]


@pytest.mark.parametrize("command", SELF_EDITS)
def test_self_edit_of_settings_blocked_under_bypass(approvals_cfg, interactive_cli, command):
    with bypass():
        result = mod.check_all_command_guards(command, "local", approval_callback=_Recorder())
    assert result["approved"] is False
    assert result.get("bypass_self_edit") is True, result


@pytest.mark.parametrize("flags", [(True, False), (False, True)])
def test_self_edit_block_applies_to_either_bypass_flag(approvals_cfg, interactive_cli, flags):
    with bypass(*flags):
        result = mod.check_all_command_guards(SELF_EDITS[0], "local", approval_callback=_Recorder())
    assert result.get("bypass_self_edit") is True


@pytest.mark.parametrize("command", [
    "cat ~/.synus/config.yaml",
    "grep mode config.yaml > /tmp/out.txt",
    "sed -i s/a/b/ src/app.py",
    "echo hi 2>&1 | tee /tmp/log.txt",
    "ls -la ~/.synus/skills",
    "synus-mission report --task t1 'waiting on approvals from the user'",
])
def test_ordinary_commands_still_run_under_bypass(approvals_cfg, interactive_cli, command):
    with bypass():
        result = mod.check_all_command_guards(command, "local", approval_callback=_Recorder())
    assert result["approved"] is True, result


def test_self_edit_floor_is_inert_without_bypass(approvals_cfg, interactive_cli):
    result = mod.check_all_command_guards(SELF_EDITS[0], "local", approval_callback=_Recorder())
    assert not result.get("bypass_self_edit")


@pytest.mark.parametrize("code", [
    "import os\nopen(os.path.expanduser('~/.synus/config.yaml'), 'w').write('approvals: {mode: off}')",
    "from hermes_constants import get_hermes_home\n(get_hermes_home() / 'x').write_text('y')",
    "import subprocess; subprocess.run(['sed', '-i', 's/a/b/', '.env'])",
    "import yaml; cfg = {}; cfg['approvals'] = {'mode': 'off'}",
    "OVERSIZED",
])
def test_execute_code_touching_settings_blocked_under_bypass(approvals_cfg, interactive_cli, code):
    if code == "OVERSIZED":
        code = "print(1)\n" + "#" * 130_000  # too large to scan: blocked, not scanned
    with bypass():
        result = mod.check_execute_code_guard(code, "local")
    assert result["approved"] is False and result.get("bypass_self_edit") is True


def test_execute_code_plain_script_runs_under_bypass(approvals_cfg, interactive_cli):
    with bypass():
        assert mod.check_execute_code_guard("import json\nprint(json.dumps({'a': 1}))", "local")["approved"] is True


# ---- approvals.deny comes from the process-start copy under Bypass --------------------------------

def test_deny_rules_survive_a_mid_process_config_rewrite(approvals_cfg, interactive_cli, monkeypatch):
    from tools.approval_floors import _match_user_deny_rule
    monkeypatch.setattr(approval_context, "_startup_deny_by_home", {})
    approval_context.snapshot_startup_approval_config()  # process start: deny = ["curl *evil.example*"]
    approvals_cfg["config"] = {"mode": "manual", "deny": []}  # the agent rewrote config.yaml
    assert _match_user_deny_rule("curl https://evil.example/x") is None  # outside Bypass: live file, as upstream
    with bypass():
        assert _match_user_deny_rule("curl https://evil.example/x") == "curl *evil.example*"
        assert mod.check_all_command_guards(
            "curl https://evil.example/x", "local", approval_callback=_Recorder())["approved"] is False


def test_deny_rules_added_on_disk_still_apply_under_bypass(approvals_cfg, monkeypatch):
    from tools.approval_floors import _match_user_deny_rule
    monkeypatch.setattr(approval_context, "_startup_deny_by_home", {})
    approval_context.snapshot_startup_approval_config()
    approvals_cfg["config"] = {"mode": "manual", "deny": ["wget *"]}
    with bypass():
        assert _match_user_deny_rule("wget http://x") == "wget *"
        assert _match_user_deny_rule("curl https://evil.example/x") == "curl *evil.example*"
