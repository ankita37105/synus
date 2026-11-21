"""Synus bridge for cron: what synus-link reads from ``GET /api/jobs`` to show scheduled runs in
the Synus app, and the queue that carries cron approvals to the chat.

Two things live here, both stored on the job record so they cross process boundaries (the
restart-safe detached worker runs a job in another process than the API server):

* ``synus_run``: written by ``mark_job_run`` after every run: ``{seq, at, ok, status, manual,
  error?, output}``. ``seq`` grows by one per run; synus-link remembers the last seq it forwarded
  and posts each new run into the server's "Scheduled" thread. ``origin_thread`` is added when the
  job was created from a Synus chat (job field ``synus_origin_thread``), so the run can go there.
* ``synus_pending_approvals``: with ``approvals.cron_mode: queue_to_chat`` a cron job that hits a
  dangerous command waits for the user instead of being denied. The pending card is listed on the
  job; synus-link shows it in the chat and writes the answer to ``<decisions dir>/<approval_id>.json``
  (``{"decision": "once"|"deny"}``). That directory belongs to the link account and the agent user
  can read but not write it, so the model cannot approve its own command: every in-band path it
  has (job fields, ``cronjob(action="run")``, its own files) is writable by it, this one is not.
  The directory is ``$SYNUS_CRON_DECISIONS_DIR`` or ``/var/lib/synus-cron-decisions`` (created by
  the installer).

Everything fails closed: a missing or unreadable answer, a timeout, a removed job, or a decisions
directory the agent could write to all deny.
"""

from __future__ import annotations

import contextvars
import json
import logging
import os
import re
import secrets
import threading
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any, Optional

logger = logging.getLogger("cron.synus_bridge")

MAX_OUTPUT_CHARS = 12000
MAX_ERROR_CHARS = 600
MAX_COMMAND_CHARS = 2000
MAX_PENDING = 20
DEFAULT_DECISIONS_DIR = "/var/lib/synus-cron-decisions"
_APPROVAL_ID = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
ORIGIN_THREAD_FIELD = "synus_origin_thread"
_THREAD_ID = re.compile(r"^[A-Za-z0-9_.:-]{1,128}$")
_THREAD_LINE = re.compile(r"(?im)^\s*Thread id:\s*`?([A-Za-z0-9_.:-]{1,128})`?\s*$")
QUEUE_MODE = "queue_to_chat"
DEFAULT_QUEUE_TIMEOUT = 3600
POLL_SECONDS = 2.0

_JOB_ID: contextvars.ContextVar[str] = contextvars.ContextVar("synus_cron_job_id", default="")
_OUTPUTS: dict[str, str] = {}
_OUTPUTS_LOCK = threading.Lock()
_installed = False
_install_lock = threading.Lock()


# --------------------------------------------------------------------------- run output

def note_output(job_id: str, text: str) -> None:
    """Remember the run output ``save_job_output`` just wrote until ``mark_job_run`` stamps it."""
    with _OUTPUTS_LOCK:
        _OUTPUTS[str(job_id)] = text or ""
        while len(_OUTPUTS) > 64:  # a job that never reaches mark_job_run must not leak
            _OUTPUTS.pop(next(iter(_OUTPUTS)))


def _take_output(job_id: str) -> str:
    with _OUTPUTS_LOCK:
        return _OUTPUTS.pop(str(job_id), "")


def response_text(output: str) -> str:
    """The part of a saved cron output file the user wants to read: the response section."""
    text = output or ""
    for marker in ("\n## Response\n", "## Response\n"):
        if marker in text:
            text = text.split(marker, 1)[1]
            break
    text = text.strip()
    if len(text) > MAX_OUTPUT_CHARS:
        text = text[:MAX_OUTPUT_CHARS].rstrip() + "\n\n[output truncated]"
    return text


def stamp_run(job: dict, success: bool, error: Optional[str], now_iso: str, *, manual: bool = False) -> None:
    """Record this run on the job record (called inside ``mark_job_run``'s store transaction)."""
    prev = job.get("synus_run")
    seq = (prev.get("seq", 0) if isinstance(prev, dict) else 0) + 1
    record: dict[str, Any] = {
        "seq": seq, "at": now_iso, "ok": bool(success),
        "status": str(job.get("last_status") or ("ok" if success else "error")),
        "manual": bool(manual), "output": response_text(_take_output(job.get("id", ""))),
    }
    if error:
        record["error"] = str(error)[:MAX_ERROR_CHARS]
    origin_thread = job.get(ORIGIN_THREAD_FIELD)
    if isinstance(origin_thread, str) and _THREAD_ID.match(origin_thread):
        record["origin_thread"] = origin_thread
    job["synus_run"] = record


# --------------------------------------------------------------------------- origin thread
# A job created from a Synus chat remembers that thread so its runs can be posted back there.
# Sources, most trusted first: the run's X-Hermes-Session-Key (synus-link sends the thread id),
# then a "Thread id: <id>" line in the run instructions, then the cron job that is creating it.

def _active_agent() -> Any:
    try:
        from agent.subagent_lifecycle import get_active_subagent_parent
        return get_active_subagent_parent()
    except Exception:
        return None


def _valid_thread(value: Any) -> str:
    text = str(value or "").strip()
    return text if _THREAD_ID.match(text) else ""


def origin_thread_from_context() -> str:
    """The Synus thread the current API run belongs to, or "" when there is none."""
    try:
        from gateway.session_context import get_session_env
        platform = get_session_env("HERMES_SESSION_PLATFORM")
    except Exception:
        platform = ""
    agent = _active_agent()
    if platform == "api_server" and agent is not None:
        found = _valid_thread(getattr(agent, "_gateway_session_key", None))
        if found:
            return found
        match = _THREAD_LINE.search(str(getattr(agent, "ephemeral_system_prompt", "") or ""))
        if match:
            found = _valid_thread(match.group(1))
            if found:
                return found
    creator = current_job_id()
    if creator:
        rec = _read_job(creator) or {}
        return _valid_thread(rec.get(ORIGIN_THREAD_FIELD))
    return ""


def record_origin_thread(job: dict) -> str:
    """Stamp ``synus_origin_thread`` on a just-created job (store and the given dict)."""
    thread = origin_thread_from_context()
    job_id = str(job.get("id") or "")
    if not thread or not job_id or job.get(ORIGIN_THREAD_FIELD):
        return job.get(ORIGIN_THREAD_FIELD) or ""

    def put(rec):
        rec[ORIGIN_THREAD_FIELD] = thread

    try:
        if not _update_job_record(job_id, put):
            return ""
    except Exception:
        logger.debug("could not record the origin thread on job %s", job_id, exc_info=True)
        return ""
    job[ORIGIN_THREAD_FIELD] = thread
    return thread


# --------------------------------------------------------------------------- approval queue

def _queue_timeout() -> int:
    try:
        from hermes_cli.config import cfg_get, load_config_readonly
        raw = cfg_get(load_config_readonly(), "approvals", "cron_queue_timeout", default=DEFAULT_QUEUE_TIMEOUT)
        return max(30, min(int(raw), 7 * 24 * 3600))
    except Exception:
        return DEFAULT_QUEUE_TIMEOUT


def queue_mode_enabled() -> bool:
    try:
        from hermes_cli.config import cfg_get, load_config_readonly
        mode = str(cfg_get(load_config_readonly(), "approvals", "cron_mode", default="deny")).lower().strip()
        return mode == QUEUE_MODE
    except Exception:
        return False


def decisions_dir() -> Path:
    return Path(os.environ.get("SYNUS_CRON_DECISIONS_DIR") or DEFAULT_DECISIONS_DIR)


def _dir_is_trusted(d: Path) -> bool:
    """On an installed node the directory must not be writable by this (agent) process; if it is,
    anything the model writes there would be an approval, so nothing in it counts."""
    if os.name != "posix" or os.environ.get("SYNUS_CRON_DECISIONS_DIR"):
        return True
    return not os.access(d, os.W_OK)


def read_decision(approval_id: str) -> Optional[str]:
    """The user's answer for a queued card ("once" or "deny"), or None while there is none."""
    if not _APPROVAL_ID.match(approval_id or ""):
        return None
    d = decisions_dir()
    try:
        if not _dir_is_trusted(d):
            logger.warning("cron decisions dir %s is writable by the agent; ignoring it", d)
            return None
        with open(d / f"{approval_id}.json", "r", encoding="utf-8") as fh:
            data = json.loads(fh.read(4096))
    except (OSError, ValueError):
        return None
    got = data.get("decision") if isinstance(data, dict) else None
    return got if got in ("once", "deny") else None


def _now() -> datetime:
    return datetime.now(timezone.utc)


def _update_job_record(job_id: str, fn) -> bool:
    from cron import jobs as _jobs

    def apply(jobs, _i, job):
        fn(job)
        _jobs.save_jobs(jobs)
        return True

    return bool(_jobs._with_job(job_id, apply, missing=False))


def _read_job(job_id: str) -> Optional[dict]:
    from cron import jobs as _jobs
    try:
        return _jobs.get_job(job_id)
    except Exception:
        logger.debug("could not read job %s", job_id, exc_info=True)
        return None


def request_approval(job_id: str, command: str, description: str, *, timeout: Optional[int] = None) -> str:
    """Queue a card for ``command`` on the job and wait for the user. Returns "once" or "deny"."""
    aid = secrets.token_hex(6)
    wait = int(timeout if timeout is not None else _queue_timeout())
    expires = _now() + timedelta(seconds=wait)
    entry = {
        "id": aid, "command": (command or "")[:MAX_COMMAND_CHARS],
        "description": (description or "")[:500], "at": _now().isoformat(),
        "expires_at": expires.isoformat(),
    }

    def add(rec):
        pending = list(rec.get("synus_pending_approvals") or [])
        pending = pending[-(MAX_PENDING - 1):]
        pending.append(entry)
        rec["synus_pending_approvals"] = pending

    if not _update_job_record(job_id, add):
        return "deny"

    cb = None
    try:
        from tools.environments.base import get_activity_callback
        cb = get_activity_callback()
    except Exception:
        pass

    decision = "deny"
    deadline = time.monotonic() + wait
    last_touch = 0.0
    try:
        while time.monotonic() < deadline:
            rec = _read_job(job_id)
            if rec is None:  # the job was deleted
                break
            got = read_decision(aid)
            if got is not None:
                decision = got
                break
            if cb is not None and time.monotonic() - last_touch >= 10:
                last_touch = time.monotonic()
                try:
                    cb("waiting for an approval in the Synus app")
                except Exception:
                    pass
            time.sleep(POLL_SECONDS)
    finally:
        def drop(rec):
            rec["synus_pending_approvals"] = [
                p for p in rec.get("synus_pending_approvals") or [] if p.get("id") != aid]
        try:
            _update_job_record(job_id, drop)
        except Exception:
            logger.debug("could not clear the pending approval %s", aid, exc_info=True)
    return decision


# --------------------------------------------------------------------------- wiring

def enter_run(job_id: str):
    """Bind the running job for the approval hook (undo with ``exit_run``)."""
    install()
    return _JOB_ID.set(str(job_id or ""))


def exit_run(token) -> None:
    if token is not None:
        try:
            _JOB_ID.reset(token)
        except ValueError:
            _JOB_ID.set("")


def current_job_id() -> str:
    return _JOB_ID.get()


def install() -> None:
    """Wrap the approval layer's unattended-deny step once per process so a cron job's dangerous
    command is queued to chat instead of denied (``approvals.cron_mode: queue_to_chat``)."""
    global _installed
    with _install_lock:
        if _installed:
            return
        try:
            from tools import approval as _approval
        except Exception:
            logger.debug("approval module unavailable; cron approvals stay denied", exc_info=True)
            return
        original = getattr(_approval, "_unattended_deny", None)
        if original is None:
            return

        def queued(command, ctx):
            blocked = original(command, ctx)
            if blocked is None or getattr(ctx, "name", "") != "cron":
                return blocked
            job_id = current_job_id()
            if not job_id or not queue_mode_enabled():
                return blocked
            description = ""
            try:
                found = _approval._unapproved_findings(command, _approval._is_permanently_approved)
                description = found[1] if found else ""
            except Exception:
                pass
            decision = request_approval(job_id, command, description or "Dangerous command")
            if decision == "once":
                return None
            denied = dict(blocked)
            denied["message"] = (
                "BLOCKED: the user did not approve this command in the Synus app "
                "(declined or no answer in time). Find an alternative approach that avoids it.")
            return denied

        _approval._unattended_deny = queued
        _installed = True
