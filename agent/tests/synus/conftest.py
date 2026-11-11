"""Fixtures for the Synus branding tests.

Brand-sensitive behaviour is checked in a fresh interpreter with a scrubbed environment, so the result
never depends on what the surrounding pytest session (or the upstream hermetic fixtures) already imported.
"""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path
from typing import Callable

import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]


@pytest.fixture(scope="session")
def repo_root() -> Path:
    return REPO_ROOT


@pytest.fixture
def run_py(tmp_path: Path) -> Callable[..., subprocess.CompletedProcess]:
    """Run ``code`` in a clean interpreter. ``env`` entries override; a value of None removes the key.

    HOME / USERPROFILE / LOCALAPPDATA point inside ``tmp_path`` so nothing touches the real home.
    """
    fake_home = tmp_path / "home"
    fake_home.mkdir()

    def _run(code: str, env: dict[str, str | None] | None = None, timeout: int = 180) -> subprocess.CompletedProcess:
        base = {k: v for k, v in os.environ.items() if not k.startswith(("HERMES_", "SYNUS_", "API_SERVER_"))}
        base.update({
            "HOME": str(fake_home), "USERPROFILE": str(fake_home), "LOCALAPPDATA": str(fake_home / "AppData" / "Local"),
            "PYTHONPATH": str(REPO_ROOT), "PYTHONUTF8": "1", "PYTHONIOENCODING": "utf-8", "NO_COLOR": "1",
        })
        for key, value in (env or {}).items():
            if value is None:
                base.pop(key, None)
            else:
                base[key] = value
        return subprocess.run(
            [sys.executable, "-c", code], cwd=str(tmp_path), env=base, capture_output=True, text=True,
            encoding="utf-8", timeout=timeout)

    _run.fake_home = fake_home  # type: ignore[attr-defined]
    return _run


def run_ok(proc: subprocess.CompletedProcess) -> str:
    assert proc.returncode == 0, f"exit {proc.returncode}\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr[-3000:]}"
    return proc.stdout
