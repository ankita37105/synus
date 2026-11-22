"""SYNUS: bypass grants for POST /v1/runs.

``approval_mode: "off"`` / ``subagent_auto_approve: true`` only take effect when the body also carries
``bypass_grant: <token>`` that synus-link minted. The agent itself can read API_SERVER_KEY and call
its own API server, so the API key alone must not switch approvals off: the grant is a file only a
different OS user (synus-link) can create, in a directory the agent cannot forge entries in.

Grant file contract (synus-link writes, the agent only reads):
  * token: 32+ random bytes as lowercase hex (64..512 chars), sent once in the run body;
  * dir:   ``$SYNUS_BYPASS_GRANT_DIR`` (default ``/run/synus-link/grants``), readable by the agent;
  * name:  ``sha256(token as ASCII).hexdigest()`` (lowercase hex, no extension);
  * file:  a regular file (not a symlink: opened with O_NOFOLLOW), one hard link, owned by a uid other
           than the agent's, not group/world-writable (0644 or 0640 with the agent's group), <= 4 KiB;
  * body:  JSON ``{"session_key": "<the run's X-Hermes-Session-Key>", "expires_at": <unix seconds>}``.
A grant starts at most one run per agent process (used tokens are remembered in memory until they
expire; the agent cannot delete the file). Any failure ignores the bypass fields with a warning and
the run gets normal approvals.
"""

from __future__ import annotations

import hashlib
import hmac
import json
import logging
import os
import re
import stat
import threading
import time

logger = logging.getLogger("gateway.platforms.api_server")

DEFAULT_GRANT_DIR = "/run/synus-link/grants"
_TOKEN_RE = re.compile(r"^(?:[0-9a-f]{2}){32,256}$")
_MAX_GRANT_BYTES = 4096
# None where the platform has no O_NOFOLLOW (Windows): grants then always fail closed.
_O_NOFOLLOW = getattr(os, "O_NOFOLLOW", None)

_used: dict[str, float] = {}  # sha256(token) -> expires_at
_used_lock = threading.Lock()


def _agent_uid() -> int | None:
    geteuid = getattr(os, "geteuid", None)
    return geteuid() if geteuid is not None else None


def _grant_dir() -> str:
    return os.environ.get("SYNUS_BYPASS_GRANT_DIR", "").strip() or DEFAULT_GRANT_DIR


def _read_grant(path: str) -> tuple[dict | None, str]:
    """Open and validate the grant file -> ``(payload, "")`` or ``(None, reason)``."""
    agent_uid = _agent_uid()
    if _O_NOFOLLOW is None or agent_uid is None:
        return None, "platform cannot verify file ownership"
    try:
        fd = os.open(path, os.O_RDONLY | _O_NOFOLLOW | getattr(os, "O_NONBLOCK", 0))
    except OSError as exc:
        return None, f"grant file not readable ({exc.__class__.__name__})"
    try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode):
            return None, "grant is not a regular file"
        if st.st_uid == agent_uid:
            return None, "grant file is owned by the agent user"
        if st.st_mode & (stat.S_IWGRP | stat.S_IWOTH):
            return None, "grant file is group/world-writable"
        if st.st_nlink != 1:
            return None, "grant file has extra hard links"
        if st.st_size > _MAX_GRANT_BYTES:
            return None, "grant file too large"
        raw = os.read(fd, _MAX_GRANT_BYTES + 1)
    finally:
        os.close(fd)
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, ValueError):
        return None, "grant file is not JSON"
    return (payload, "") if isinstance(payload, dict) else (None, "grant file is not a JSON object")


def verify_bypass_grant(token, session_key) -> str | None:
    """Check *token* for a run with X-Hermes-Session-Key *session_key* and consume it.
    Returns None when the grant is valid (and is now used), else the reason it was refused."""
    if not isinstance(token, str) or not _TOKEN_RE.fullmatch(token):
        return "missing or malformed bypass_grant"
    if not isinstance(session_key, str) or not session_key:
        return "run has no X-Hermes-Session-Key"
    digest = hashlib.sha256(token.encode("ascii")).hexdigest()
    now = time.time()
    with _used_lock:
        for key in [k for k, exp in _used.items() if exp <= now]:
            del _used[key]
        if digest in _used:
            return "bypass grant already used"
    payload, reason = _read_grant(os.path.join(_grant_dir(), digest))
    if payload is None:
        return reason
    expected = payload.get("session_key")
    if not isinstance(expected, str) or not hmac.compare_digest(
            expected.encode("utf-8"), session_key.encode("utf-8")):
        return "grant session_key does not match the run"
    expires_at = payload.get("expires_at")
    if isinstance(expires_at, bool) or not isinstance(expires_at, (int, float)) or expires_at <= now:
        return "grant expired or has no expires_at"
    with _used_lock:
        if digest in _used:  # a concurrent request won the race
            return "bypass grant already used"
        _used[digest] = float(expires_at)
    return None


def granted_approval_bypass(body, session_key, requested: tuple[bool, bool]) -> tuple[bool, bool]:
    """The bypass flags this run really gets: *requested* when a valid grant backs it, else none."""
    if not any(requested):
        return False, False
    token = body.get("bypass_grant") if isinstance(body, dict) else None
    reason = verify_bypass_grant(token, session_key)
    if reason is not None:
        logger.warning("POST /v1/runs: Bypass requested but %s; the run uses normal approvals", reason)
        return False, False
    return requested


def bind_admitted_run_bypass(row) -> tuple | None:
    """Bind the Bypass POST /v1/runs parked for this API admission (its request id is the run id)
    for the executing turn -> reset tokens for ``reset_run_approval_bypass``, or None. Called by the
    session drain right before the turn runs, in the context its executor threads copy."""
    if not isinstance(row, dict) or row.get("principal_id") != "api":
        return None
    from tools.approval_context import set_run_approval_bypass, take_run_approval_bypass
    approvals_off, subagent_auto = take_run_approval_bypass(row.get("request_id"))
    if not (approvals_off or subagent_auto):
        return None
    logger.info("POST /v1/runs: Bypass active for run %s (approvals_off=%s, subagent_auto_approve=%s)",
                row.get("request_id"), approvals_off, subagent_auto)
    return set_run_approval_bypass(approvals_off=approvals_off, subagent_auto_approve=subagent_auto)
