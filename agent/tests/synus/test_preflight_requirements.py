"""preflight.sh and REQUIREMENTS.md agree with pyproject.toml about the Python the agent needs."""

from __future__ import annotations

import json
import re
import shutil
import subprocess
import tomllib

import pytest

from tests.synus.conftest import REPO_ROOT

BASH = shutil.which("bash")
SYNUS_DIR = REPO_ROOT / "scripts" / "synus"


def _posix(path) -> str:
    text = path.as_posix()
    return f"/{text[0].lower()}{text[2:]}" if len(text) > 2 and text[1] == ":" else text


def _project() -> dict:
    return tomllib.loads((REPO_ROOT / "pyproject.toml").read_text(encoding="utf-8"))["project"]


def test_core_dependencies_are_gated_to_python_314():
    # If this fails upstream relaxed the gating: revisit REQUIREMENTS.md and preflight.sh (WANT_PY_MINOR).
    deps = _project()["dependencies"]
    gated = [d for d in deps if "python_version >= '3.14'" in d]
    assert len(gated) >= 20 and len(gated) >= len(deps) - 5
    assert re.fullmatch(r">=3\.11,\s*<3\.15", _project()["requires-python"])


def test_requirements_and_preflight_name_the_supported_python():
    doc = (SYNUS_DIR / "REQUIREMENTS.md").read_text(encoding="utf-8")
    assert "CPython 3.14" in doc and "uv sync --locked" in doc and ">=3.11, <3.15" in doc
    script = (SYNUS_DIR / "preflight.sh").read_text(encoding="utf-8")
    assert 'WANT_PY_MINOR="3.14"' in script
    assert (REPO_ROOT / ".python-version").read_text(encoding="utf-8").strip() == "3.14"


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_preflight_json_report_is_well_formed(tmp_path):
    proc = subprocess.run([BASH, _posix(SYNUS_DIR / "preflight.sh"), "--json", "--install-dir", _posix(tmp_path)],
                          capture_output=True, text=True, encoding="utf-8", timeout=120)
    assert proc.returncode in (0, 1), proc.stderr
    report = json.loads(proc.stdout)
    assert report["ok"] == (proc.returncode == 0) and report["failures"] >= 0
    names = {c["name"] for c in report["checks"]}
    assert {"os", "arch", "memory", "disk", "port", "tool:curl"} <= names
    assert {c["status"] for c in report["checks"]} <= {"OK", "INFO", "WARN", "FAIL"}


@pytest.mark.skipif(BASH is None, reason="bash not available")
def test_preflight_rejects_wrong_python_and_bad_usage(tmp_path):
    fake = tmp_path / "fakepy"
    fake.write_text("#!/bin/sh\necho 3.12\n", encoding="utf-8", newline="\n")
    fake.chmod(0o755)
    env = {"PATH": __import__("os").environ["PATH"], "SYNUS_PYTHON": _posix(fake)}
    proc = subprocess.run([BASH, _posix(SYNUS_DIR / "preflight.sh"), "--json", "--install-dir", _posix(tmp_path)],
                          capture_output=True, text=True, encoding="utf-8", env=env, timeout=120)
    report = json.loads(proc.stdout)
    row = next(c for c in report["checks"] if c["name"] == "SYNUS_PYTHON")
    assert row["status"] == "FAIL" and "3.12" in row["detail"] and proc.returncode == 1

    bad = subprocess.run([BASH, _posix(SYNUS_DIR / "preflight.sh"), "--nope"], capture_output=True, text=True, timeout=60)
    assert bad.returncode == 2
