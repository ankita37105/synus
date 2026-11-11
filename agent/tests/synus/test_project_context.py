"""Project-context discovery accepts SYNUS.md / .synus.md; install_overlay.sh no longer writes .hermes.md."""

from __future__ import annotations

import shutil
import subprocess
from pathlib import Path

import pytest

from tests.synus.conftest import REPO_ROOT, run_ok

CODE = (
    "import sys\n"
    "from agent.prompt_builder import build_context_files_prompt\n"
    "print(build_context_files_prompt(cwd=sys.argv[1], skip_soul=True))\n"
)


def _prompt(run_py, project, env=None):
    proc = run_py(CODE.replace("sys.argv[1]", repr(str(project))), env)
    return run_ok(proc)


@pytest.mark.parametrize("name", ["SYNUS.md", ".synus.md"])
def test_synus_names_are_project_context(run_py, tmp_path, name):
    project = tmp_path / "proj"
    project.mkdir()
    (project / name).write_text("PROJECT-RULE-ALPHA", encoding="utf-8")
    assert "PROJECT-RULE-ALPHA" in _prompt(run_py, project)


def test_synus_names_ignored_with_brand_off(run_py, tmp_path):
    project = tmp_path / "proj"
    project.mkdir()
    (project / "SYNUS.md").write_text("PROJECT-RULE-ALPHA", encoding="utf-8")
    assert "PROJECT-RULE-ALPHA" not in _prompt(run_py, project, {"SYNUS_BRAND": "0"})


def test_upstream_names_still_win(run_py, tmp_path):
    project = tmp_path / "proj"
    project.mkdir()
    (project / ".hermes.md").write_text("UPSTREAM-NAME", encoding="utf-8")
    (project / ".synus.md").write_text("SYNUS-NAME", encoding="utf-8")
    out = _prompt(run_py, project)
    assert "UPSTREAM-NAME" in out and "SYNUS-NAME" not in out


def test_synus_context_files_are_write_protected(run_py):
    code = (
        "from tools.file_tools_write_guards import _protected_instruction_reason as r\n"
        "print(r('/work/SYNUS.md', enabled=True, extra_patterns=[]), r('/work/.synus.md', enabled=True, extra_patterns=[]))\n"
    )
    assert run_ok(run_py(code)).split() == ["SYNUS.md", ".synus.md"]


BASH = shutil.which("bash")


def _posix(path) -> str:
    """Absolute POSIX spelling (Git Bash wants /c/... style paths); identity on Linux/macOS."""
    text = path.as_posix()
    return f"/{text[0].lower()}{text[2:]}" if len(text) > 2 and text[1] == ":" else text


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_install_overlay_does_not_write_workdir_hermes_md(tmp_path):
    home, work = tmp_path / "home", tmp_path / "work"
    work.mkdir()
    # a stale copy from an earlier install (identical to the guide) must be removed; a user's own file must stay
    env = {"SYNUS_HOME": _posix(home), "SYNUS_WORKDIR": _posix(work), "PATH": __import__("os").environ["PATH"]}
    script = (REPO_ROOT / "scripts" / "synus" / "install_overlay.sh").as_posix()
    subprocess.run([BASH, script], env=env, check=True, capture_output=True)
    assert (home / "SYNUS.md").is_file()
    assert not (work / ".hermes.md").exists()

    (work / ".hermes.md").write_bytes((home / "SYNUS.md").read_bytes())
    subprocess.run([BASH, script], env=env, check=False, capture_output=True)
    assert not (work / ".hermes.md").exists()

    (work / ".hermes.md").write_text("my own notes", encoding="utf-8")
    subprocess.run([BASH, script], env=env, check=False, capture_output=True)
    assert (work / ".hermes.md").read_text(encoding="utf-8") == "my own notes"


def _run_overlay(tmp_path, **extra):
    home, work = tmp_path / "home", tmp_path / "work"
    env = {"SYNUS_HOME": _posix(home), "SYNUS_WORKDIR": _posix(work), "PATH": __import__("os").environ["PATH"], **extra}
    script = (REPO_ROOT / "scripts" / "synus" / "install_overlay.sh").as_posix()
    subprocess.run([BASH, script], env=env, check=True, capture_output=True)
    return home / "config.yaml"


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_install_overlay_leaves_placeholder_comments_alone(tmp_path):
    cfg = _run_overlay(tmp_path, SYNUS_PROVIDER="openrouter", SYNUS_MODEL="some/model").read_text(encoding="utf-8")
    comments = [ln for ln in cfg.splitlines() if ln.lstrip().startswith("#")]
    assert any("{{PROVIDER}}" in ln for ln in comments), "header comments must stay verbatim"
    assert any("{{SYNUS_HOME}}" in ln for ln in comments)
    live = "\n".join(ln for ln in cfg.splitlines() if not ln.lstrip().startswith("#"))
    assert "{{" not in live
    assert 'provider: "openrouter"' in live and 'default: "some/model"' in live
    assert "ssl_ca_cert" in cfg


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_install_overlay_config_paths_are_native(tmp_path):
    import sys

    cfg = _run_overlay(tmp_path).read_text(encoding="utf-8")
    ext = next(ln for ln in cfg.splitlines() if ln.strip().startswith('- "') and "overlay/skills" in ln)
    path = ext.strip()[3:-1]
    if sys.platform == "win32":
        assert path[1:3] == ":/", path  # C:/..., not /c/...
    else:
        assert path.startswith("/")
    assert Path(path).parent.is_dir()
