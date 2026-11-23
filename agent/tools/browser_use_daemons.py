"""Harness daemons behind browser sessions: record, stop with the session, reap strays.

browser-harness starts one ``browser_harness.daemon`` per ``BU_NAME`` and leaves it running between calls
(``browser_use_cli``). Nothing used to tie it to the session it serves, so a session that ended without a
clean ``--reload`` (a failed signup, a janitor sweep) left ~45 MB behind for good.

* ``record_session_daemon`` files the daemon a ``browser_exec`` call drove under the session's cache key as
  ``(pid, start time)``; ``stop_session_daemons`` retires it with the session (the harness's own ``--reload``
  first, then a pid + start-time checked SIGTERM for one that ignored it).
* ``reap_stale_harness_daemons`` sweeps daemons no live session of this process claims. Identity is never the
  argv text alone (HX003): the process must lead with ``-m browser_harness.daemon`` as two exact argv tokens,
  belong to this OS user, carry THIS install's ``HERMES_SPAWN`` tag for ``browser-harness-daemon``, and be
  old enough; it is stale only when the loopback browser it dials refuses connections. The kill re-checks
  pid + start time right before signalling.
"""

from __future__ import annotations

import logging
import os
import socket
import threading
import time
from dataclasses import dataclass
from typing import Callable, Iterable, Optional
from urllib.parse import urlparse

logger = logging.getLogger(__name__)

DAEMON_PURPOSE = "browser-harness-daemon"  # the HERMES_SPAWN purpose browser_use_cli stamps on the CLI env
# A daemon younger than this may still be attaching to a browser a call has not finished starting.
MIN_STALE_AGE_S = 120.0
_TERM_GRACE_S = 2.0
_START_TIME_TOLERANCE_S = 1.0
_LOOPBACK_HOSTS = ("127.0.0.1", "localhost", "::1")


@dataclass(frozen=True)
class DaemonRecord:
    identity: tuple[str, ...]  # ``daemon_identity``: the dirs + BU_NAME, what ``--reload`` is aimed with
    pid: int
    create_time: float


_records: dict[str, dict[tuple[str, ...], DaemonRecord]] = {}  # session cache key -> daemons it drove
_records_lock = threading.Lock()


def is_daemon_argv(argv: Iterable[str]) -> bool:
    """``... -m browser_harness.daemon ...`` as two exact argv elements, never a substring."""
    argv = list(argv)
    return any(flag == "-m" and module == "browser_harness.daemon" for flag, module in zip(argv, argv[1:]))


def _owned_by_this_user(proc) -> bool:
    getuid = getattr(os, "getuid", None)
    return getuid is None or proc.uids().real == getuid()


def _verified_daemon(pid: int, create_time: Optional[float] = None):
    """The ``psutil.Process`` for ``pid`` when it is this user's harness daemon and, if ``create_time`` is
    given, still the incarnation recorded (a reused pid is a stranger); else None."""
    import psutil
    try:
        proc = psutil.Process(pid)
        if create_time is not None and abs(proc.create_time() - create_time) > _START_TIME_TOLERANCE_S:
            return None
        return proc if is_daemon_argv(proc.cmdline()) and _owned_by_this_user(proc) else None
    except (psutil.Error, OSError):
        return None


def record_session_daemon(cache_key: str, env: dict) -> None:
    """File the daemon ``env`` drives under ``cache_key`` once it has published its pid; no-op when it has not
    (or it is not a verifiable harness daemon of this user)."""
    from tools.browser_harness_dirs import daemon_identity
    from tools.browser_use_cli import _published_daemon_pid
    pid = _published_daemon_pid(env)
    proc = _verified_daemon(pid) if pid is not None else None
    if proc is None:
        return
    import psutil
    try:
        record = DaemonRecord(daemon_identity(env), pid, proc.create_time())
    except psutil.Error:
        return
    with _records_lock:
        _records.setdefault(cache_key, {})[record.identity] = record


def _terminate(pid: int, create_time: float) -> bool:
    """SIGTERM, short grace, SIGKILL for the daemon ``pid`` while it is still that incarnation."""
    import psutil
    proc = _verified_daemon(pid, create_time)
    if proc is None:
        return False
    try:
        proc.terminate()
        try:
            proc.wait(timeout=_TERM_GRACE_S)
        except psutil.TimeoutExpired:
            proc.kill()
    except psutil.NoSuchProcess:
        pass
    except (psutil.Error, OSError) as exc:
        logger.debug("harness daemon %s did not stop: %s", pid, exc)
        return False
    return True


def _stop_recorded(record: DaemonRecord) -> None:
    from tools import browser_use_cli
    if _verified_daemon(record.pid, record.create_time) is None:
        return  # already gone, or the pid belongs to a stranger now
    with browser_use_cli._driven_daemons_lock:
        browser_use_cli._driven_daemons.pop(record.identity, None)
    browser_use_cli._reload_daemons([record.identity])
    _terminate(record.pid, record.create_time)


def stop_session_daemons(match: Callable[[str], bool]) -> int:
    """Stop the recorded daemons of every session key ``match`` accepts; returns how many were recorded."""
    with _records_lock:
        taken = [_records.pop(key) for key in [k for k in _records if match(k)]]
    stopped = 0
    for daemons in taken:
        for record in daemons.values():
            try:
                _stop_recorded(record)
            except Exception as exc:  # health: allow BLE001 -- one daemon failing must not strand the rest
                logger.debug("harness daemon %s stop failed: %s", record.pid, exc)
            stopped += 1
    return stopped


def _claimed_pids() -> set[int]:
    with _records_lock:
        return {record.pid for daemons in _records.values() for record in daemons.values()}


def loopback_endpoint_refused(cdp_url: str) -> bool:
    """True only when ``cdp_url`` names a loopback port that REFUSES a connection (twice, 0.3 s apart): the
    browser it served is gone. A remote endpoint, a timeout or an open port is never "dead"."""
    try:
        parsed = urlparse(cdp_url)
        host, port = parsed.hostname, parsed.port
    except ValueError:
        return False
    if host not in _LOOPBACK_HOSTS or port is None:
        return False
    for attempt in range(2):
        try:
            socket.create_connection((host, port), timeout=1.0).close()
            return False
        except ConnectionRefusedError:
            if attempt == 0:
                time.sleep(0.3)
        except OSError:
            return False
    return True


def _stale_start_time(proc, claimed: set[int], endpoint_dead: Callable[[str], bool], now: float) -> Optional[float]:
    """The start time of ``proc`` when it is a stale harness daemon of this install, else None."""
    import psutil
    from hermes_cli.process_identity import SPAWN_ENV_VAR, install_id, parse_spawn_tag
    try:
        if not is_daemon_argv(proc.cmdline()) or not _owned_by_this_user(proc):
            return None
        env = proc.environ()
        tag = parse_spawn_tag(env.get(SPAWN_ENV_VAR))
        if tag is None or tag.purpose != DAEMON_PURPOSE or tag.install != install_id():
            return None
        created = proc.create_time()
    except (psutil.Error, OSError):
        return None
    if proc.pid in claimed or proc.pid == os.getpid() or now - created < MIN_STALE_AGE_S:
        return None
    cdp = env.get("BU_CDP_WS") or env.get("BU_CDP_URL")
    return created if cdp and endpoint_dead(cdp) else None


def reap_stale_harness_daemons(*, processes: Optional[Iterable] = None,
                               endpoint_dead: Callable[[str], bool] = loopback_endpoint_refused,
                               terminate: Callable[[int, float], bool] = _terminate,
                               now: Optional[float] = None) -> list[int]:
    """Stop this install's harness daemons whose browser is gone and that no live session here claims;
    returns the pids stopped. Every other process is left alone. The keyword arguments are test seams."""
    import psutil
    claimed, moment = _claimed_pids(), time.time() if now is None else now
    reaped: list[int] = []
    try:
        candidates = list(psutil.process_iter() if processes is None else processes)
    except (psutil.Error, OSError):
        return reaped
    for proc in candidates:
        created = _stale_start_time(proc, claimed, endpoint_dead, moment)
        if created is not None and terminate(proc.pid, created):
            reaped.append(proc.pid)
    if reaped:
        logger.info("Reaped %d stale browser-harness daemon(s): %s", len(reaped), reaped)
    return reaped
