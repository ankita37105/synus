"""overlay/bin/synus-mission writes the mission_report JSON link picks up; template allows 16 helpers;
install_overlay ships the CLI and merges max_concurrent_children into old configs."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys

import pytest
from ruamel.yaml import YAML

from tests.synus.conftest import REPO_ROOT
from tests.synus.test_preflight_requirements import _posix

CLI = REPO_ROOT / "overlay" / "bin" / "synus-mission"
BASH = shutil.which("bash")


def _run(tmp_path, *args, task_env=None):
    env = {k: v for k, v in os.environ.items() if k != "SYNUS_TASK_ID"}
    env["SYNUS_MISSIONS_DIR"] = str(tmp_path / "missions")
    if task_env:
        env["SYNUS_TASK_ID"] = task_env
    return subprocess.run([sys.executable, str(CLI), *args], env=env, capture_output=True, text=True, encoding="utf-8")


def _read(tmp_path, task):
    return json.loads((tmp_path / "missions" / (task + ".json")).read_text(encoding="utf-8"))


def test_report_then_block_then_report_keeps_block(tmp_path):
    assert _run(tmp_path, "report", "--task", "t-1", "built", "3 pages").returncode == 0
    assert _read(tmp_path, "t-1") == {"task_id": "t-1", "kind": "report", "text": "built 3 pages", "needs": []}
    p = _run(tmp_path, "block", "--task", "t-1", "need access", "--need", "Connect Gmail", "--need", "GitHub token")
    assert p.returncode == 0
    rec = _read(tmp_path, "t-1")
    assert rec["kind"] == "block" and rec["needs"] == ["Connect Gmail", "GitHub token"]
    assert _run(tmp_path, "report", "--task", "t-1", "more").returncode == 0
    assert _read(tmp_path, "t-1")["kind"] == "block"
    assert _run(tmp_path, "done", "--task", "t-1", "all done").returncode == 0
    assert _read(tmp_path, "t-1")["kind"] == "done"
    assert not [p for p in (tmp_path / "missions").iterdir() if p.name.startswith(".mission-")]


def test_task_from_env_and_validation(tmp_path):
    # Report keys are "<task>.<nonce>" (link); ':' is valid on the Linux node but not a Windows file name.
    assert _run(tmp_path, "report", "ok", task_env="abc-1.2_x.9f3e").returncode == 0
    assert _read(tmp_path, "abc-1.2_x.9f3e")["text"] == "ok"
    assert _run(tmp_path, "report", "--task", "../evil", "x").returncode == 2
    assert _run(tmp_path, "report", "--task", "a" * 129, "x").returncode == 2
    assert _run(tmp_path, "report", "x").returncode == 2  # no task
    assert _run(tmp_path, "report", "--task", "t").returncode == 2  # no text
    assert _run(tmp_path, "block", "--task", "t").returncode == 2
    assert _run(tmp_path, "nope", "--task", "t", "x").returncode == 2


def test_text_is_capped(tmp_path):
    assert _run(tmp_path, "report", "--task", "t", "y" * 5000).returncode == 0
    assert len(_read(tmp_path, "t")["text"]) == 4000


def test_template_allows_16_helpers():
    text = (REPO_ROOT / "overlay" / "config" / "config.yaml.tmpl").read_text(encoding="utf-8")
    text = text.replace("{{APPROVAL_TIMEOUT}}", "600")
    for key in ("PROVIDER", "MODEL", "BASE_URL", "SYNUS_HOME", "SYNUS_WORKDIR", "APPROVAL_MODE"):
        text = text.replace("{{%s}}" % key, "x")
    assert YAML(typ="safe").load(text)["delegation"]["max_concurrent_children"] == 16


def test_guides_document_missions():
    doc = (REPO_ROOT / "overlay" / "SYNUS.md").read_text(encoding="utf-8")
    for needle in ("synus-mission report", "synus-mission block", "TRACKER.md"):
        assert needle in doc


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_install_overlay_ships_cli_and_merges_concurrency(tmp_path):
    home, work = tmp_path / "home", tmp_path / "work"
    home.mkdir()
    (home / "config.yaml").write_text("delegation:\n  max_iterations: 99\n", encoding="utf-8", newline="\n")
    env = {"SYNUS_HOME": _posix(home), "SYNUS_WORKDIR": _posix(work), "PATH": os.environ["PATH"],
           "SYNUS_PYTHON": _posix(__import__("pathlib").Path(sys.executable))}
    subprocess.run([BASH, (REPO_ROOT / "scripts" / "synus" / "install_overlay.sh").as_posix()], env=env,
                   check=True, capture_output=True, text=True, encoding="utf-8")
    dl = YAML(typ="safe").load((home / "config.yaml").read_text(encoding="utf-8"))["delegation"]
    assert dl["max_iterations"] == 99 and dl["max_concurrent_children"] == 16
    assert (work / "bin" / "synus-mission").is_file()
    assert (home / "missions").is_dir()
    assert (work / "bin" / "synus-routine").is_file() and (home / "routines").is_dir()


def test_plan_file_appends_fenced_block_within_cap(tmp_path):
    plan = tmp_path / "plan.txt"
    plan.write_text("- [done] Repo | ok\n\n- [running] API ```x\n", encoding="utf-8")
    assert _run(tmp_path, "report", "--task", "t", "--plan-file", str(plan), "built", "api").returncode == 0
    text = _read(tmp_path, "t")["text"]
    assert text == "built api\n\n```plan\n- [done] Repo | ok\n- [running] API x\n```"
    # The whole report is cut at 4000 by the node, so a long text gives way to the plan, never the reverse.
    assert _run(tmp_path, "block", "--task", "t2", "--plan-file", str(plan), "y" * 5000).returncode == 0
    text = _read(tmp_path, "t2")["text"]
    assert len(text) <= 4000 and text.endswith("```") and "- [done] Repo | ok" in text


def test_plan_file_errors_and_stdin(tmp_path):
    assert _run(tmp_path, "report", "--task", "t", "--plan-file", str(tmp_path / "missing"), "x").returncode == 2
    empty = tmp_path / "empty.txt"
    empty.write_text("\n", encoding="utf-8")
    assert _run(tmp_path, "report", "--task", "t", "--plan-file", str(empty)).returncode == 2  # still needs text
    assert _run(tmp_path, "report", "--task", "t", "--plan-file", str(empty), "x").returncode == 0
    assert _read(tmp_path, "t")["text"] == "x"
