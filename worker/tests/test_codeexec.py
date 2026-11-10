"""codeexec: result shape, timeout kill, output cap, input validation."""
from __future__ import annotations

import os
import time

import pytest

from nx_worker.tools import codeexec, dispatch


def test_exec_python_success(run):
    out = run(dispatch("exec_python", {"code": "print('hi')"}))
    assert out["ok"] is True
    assert out["exit_code"] == 0
    assert out["stdout"].strip() == "hi"
    assert out["timed_out"] is False
    assert out["truncated"] is False


def test_exec_python_nonzero_exit_and_stderr(run):
    out = run(dispatch("exec_python", {"code": "import sys; sys.stderr.write('e'); sys.exit(3)"}))
    assert out["ok"] is False
    assert out["exit_code"] == 3
    assert out["stderr"] == "e"


def test_exec_python_stdin(run):
    out = run(dispatch("exec_python", {"code": "print(input().upper())", "stdin": "abc\n"}))
    assert out["stdout"].strip() == "ABC"


def test_exec_python_exception_traceback(run):
    out = run(dispatch("exec_python", {"code": "raise ValueError('x')"}))
    assert out["ok"] is False
    assert "ValueError" in out["stderr"]


def test_timeout_kills_process(run):
    start = time.monotonic()
    out = run(dispatch("exec_python", {"code": "import time; time.sleep(30)", "timeout": 0.5}))
    assert time.monotonic() - start < 15
    assert out["timed_out"] is True
    assert out["ok"] is False


def test_output_is_capped(run, monkeypatch):
    monkeypatch.setattr(codeexec, "MAX_OUTPUT", 100)
    out = run(dispatch("exec_python", {"code": "print('x' * 5000)"}))
    assert out["truncated"] is True
    assert len(out["stdout"]) == 100


def test_output_under_cap_not_truncated(run, monkeypatch):
    monkeypatch.setattr(codeexec, "MAX_OUTPUT", 100)
    out = run(dispatch("exec_python", {"code": "print('x' * 10)"}))
    assert out["truncated"] is False


def test_timeout_is_clamped_to_max(run, monkeypatch):
    monkeypatch.setattr(codeexec, "MAX_TIMEOUT", 0.5)
    out = run(dispatch("exec_python", {"code": "import time; time.sleep(30)", "timeout": 9999}))
    assert out["timed_out"] is True


def test_invalid_timeout(run):
    out = run(dispatch("exec_python", {"code": "pass", "timeout": "soon"}))
    assert out == {"ok": False, "error": "'timeout' must be a number"}


@pytest.mark.parametrize("tool,key", [("exec_python", "code"), ("exec_shell", "command")])
@pytest.mark.parametrize("value", [None, "", "   ", 5])
def test_required_argument_validation(run, tool, key, value):
    out = run(dispatch(tool, {key: value}))
    assert out["ok"] is False
    assert key in out["error"]


def test_exec_shell_runs_command(run):
    out = run(dispatch("exec_shell", {"command": "echo nx-shell"}))
    assert out["ok"] is True
    assert "nx-shell" in out["stdout"]


def test_exec_shell_failure_exit_code(run):
    out = run(dispatch("exec_shell", {"command": "exit 7"}))
    assert out["ok"] is False
    assert out["exit_code"] == 7


def test_workdir_is_cleaned_up(run, monkeypatch):
    seen = []
    real = codeexec.tempfile.mkdtemp

    def spy(*a, **k):
        d = real(*a, **k)
        seen.append(d)
        return d

    monkeypatch.setattr(codeexec.tempfile, "mkdtemp", spy)
    run(dispatch("exec_shell", {"command": "echo hi"}))
    assert seen and not any(os.path.exists(d) for d in seen)


def test_environment_is_scrubbed(run, monkeypatch):
    monkeypatch.setenv("NX_WORKER_TOKEN", "super-secret")
    out = run(dispatch("exec_python", {"code": "import os; print(os.environ.get('NX_WORKER_TOKEN'))"}))
    assert out["stdout"].strip() == "None"
