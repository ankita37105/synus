"""Sandboxed shell / Python execution with hard timeouts and output caps.

Isolation is process-level and lightweight: a throw-away working directory,
scrubbed environment, POSIX rlimits (CPU, memory, file size, procs) where
available, and a wall-clock timeout that kills the whole process group.
"""
from __future__ import annotations

import asyncio
import os
import shutil
import signal
import sys
import tempfile
from pathlib import Path
from typing import Any, Dict, List

from . import ToolError, register

DEFAULT_TIMEOUT = float(os.environ.get("NX_EXEC_TIMEOUT", "30"))
MAX_TIMEOUT = float(os.environ.get("NX_EXEC_MAX_TIMEOUT", "300"))
MAX_OUTPUT = int(os.environ.get("NX_EXEC_MAX_OUTPUT", str(64 * 1024)))
MEM_LIMIT_MB = int(os.environ.get("NX_EXEC_MEM_MB", "512"))
_SAFE_ENV_KEYS = ("PATH", "LANG", "LC_ALL", "TZ", "SYSTEMROOT", "TEMP", "TMP")


def _safe_env(workdir: str) -> Dict[str, str]:
    env = {k: os.environ[k] for k in _SAFE_ENV_KEYS if k in os.environ}
    env.update(HOME=workdir, TMPDIR=workdir, PYTHONDONTWRITEBYTECODE="1")
    return env


def _limits(timeout: float):
    """Return a preexec_fn applying rlimits (POSIX only)."""
    if os.name != "posix":
        return None
    import resource

    def apply() -> None:
        os.setsid()
        cpu = int(timeout) + 1
        resource.setrlimit(resource.RLIMIT_CPU, (cpu, cpu))
        mem = MEM_LIMIT_MB * 1024 * 1024
        try:
            resource.setrlimit(resource.RLIMIT_AS, (mem, mem))
        except (ValueError, OSError):
            pass
        fsz = 50 * 1024 * 1024
        resource.setrlimit(resource.RLIMIT_FSIZE, (fsz, fsz))
        try:
            resource.setrlimit(resource.RLIMIT_NPROC, (128, 128))
        except (ValueError, OSError):
            pass

    return apply


def _kill(proc: asyncio.subprocess.Process) -> None:
    try:
        if os.name == "posix":
            os.killpg(proc.pid, signal.SIGKILL)
        else:
            proc.kill()
    except (ProcessLookupError, PermissionError):
        pass


def _clip(data: bytes) -> tuple[str, bool]:
    return data[:MAX_OUTPUT].decode("utf-8", "replace"), len(data) > MAX_OUTPUT


async def run_process(argv: List[str] | str, *, shell: bool, timeout: float,
                      stdin: str | None = None, workdir: str | None = None) -> Dict[str, Any]:
    try:
        timeout = max(0.1, min(float(timeout), MAX_TIMEOUT))
    except (TypeError, ValueError) as e:
        raise ToolError("'timeout' must be a number") from e
    own_dir = workdir is None
    cwd = workdir or tempfile.mkdtemp(prefix="nx_exec_")
    try:
        kwargs: Dict[str, Any] = dict(
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            cwd=cwd,
            env=_safe_env(cwd),
        )
        pre = _limits(timeout)
        if pre:
            kwargs["preexec_fn"] = pre
        if shell:
            proc = await asyncio.create_subprocess_shell(str(argv), **kwargs)
        else:
            proc = await asyncio.create_subprocess_exec(*argv, **kwargs)
        timed_out = False
        try:
            out, err = await asyncio.wait_for(
                proc.communicate(stdin.encode() if stdin else None), timeout
            )
        except asyncio.TimeoutError:
            timed_out = True
            _kill(proc)
            out, err = await proc.communicate()
        stdout, t1 = _clip(out)
        stderr, t2 = _clip(err)
        return {
            "exit_code": proc.returncode,
            "stdout": stdout,
            "stderr": stderr,
            "timed_out": timed_out,
            "truncated": t1 or t2,
            "ok": proc.returncode == 0 and not timed_out,
        }
    finally:
        if own_dir:
            shutil.rmtree(cwd, ignore_errors=True)


@register(
    "exec_shell",
    "Run a shell command in a throw-away sandbox directory with a timeout.",
    {
        "type": "object",
        "properties": {
            "command": {"type": "string", "description": "Shell command line."},
            "timeout": {"type": "number", "description": "Seconds (default 30, max 300)."},
            "stdin": {"type": "string"},
        },
        "required": ["command"],
    },
)
async def exec_shell(args: Dict[str, Any]) -> Dict[str, Any]:
    cmd = args.get("command")
    if not isinstance(cmd, str) or not cmd.strip():
        raise ToolError("'command' is required")
    return await run_process(cmd, shell=True, timeout=args.get("timeout", DEFAULT_TIMEOUT),
                             stdin=args.get("stdin"))


@register(
    "exec_python",
    "Run a Python 3 snippet in an isolated interpreter (-I) with a timeout.",
    {
        "type": "object",
        "properties": {
            "code": {"type": "string", "description": "Python source."},
            "timeout": {"type": "number"},
            "stdin": {"type": "string"},
        },
        "required": ["code"],
    },
)
async def exec_python(args: Dict[str, Any]) -> Dict[str, Any]:
    code = args.get("code")
    if not isinstance(code, str) or not code.strip():
        raise ToolError("'code' is required")
    workdir = tempfile.mkdtemp(prefix="nx_py_")
    try:
        script = Path(workdir) / "main.py"
        script.write_text(code, encoding="utf-8")
        return await run_process([sys.executable, "-I", str(script)], shell=False,
                                 timeout=args.get("timeout", DEFAULT_TIMEOUT),
                                 stdin=args.get("stdin"), workdir=workdir)
    finally:
        shutil.rmtree(workdir, ignore_errors=True)
