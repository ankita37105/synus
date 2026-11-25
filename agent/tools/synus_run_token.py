"""SYNUS: the run's scoped hub token, sent on connector (MCP) calls as ``X-Synus-Run-Token``.

The hub attributes each connector tool call to the exact task by this header (engine-go
internal/httpapi/mcp.go). The ``synus-connectors`` MCP server is ONE shared connection with static
headers, so the token cannot live in its config: synus-link hands it to ``POST /v1/runs``
(``connector_run_token``), the run binds it in a contextvar, and the tool handler publishes it for
the duration of the call. Calls to one server are serialized by the server's ``_rpc_lock``, so
"the call in flight" is unambiguous when the request hook reads it.

The token is never logged and only ever goes to the hub's own connector endpoint (same origin as
the configured URL); other MCP servers never see it.
"""
from __future__ import annotations

import contextvars
import threading
import time
from typing import Optional

CONNECTORS_SERVER_NAME = "synus-connectors"
HEADER = "X-Synus-Run-Token"
_PREFIX = "snl_"
_MAX_LEN = 512

_run_token: contextvars.ContextVar[str] = contextvars.ContextVar("synus_run_connector_token", default="")


def token_from_body(body) -> str:
    """The well-formed ``connector_run_token`` of a POST /v1/runs body, else ""."""
    raw = body.get("connector_run_token") if isinstance(body, dict) else None
    if not isinstance(raw, str):
        return ""
    raw = raw.strip()
    if not raw.startswith(_PREFIX) or len(raw) <= len(_PREFIX) or len(raw) > _MAX_LEN or not raw.isascii() or not raw.isprintable() or " " in raw:
        return ""
    return raw


def set_run_token(token: str) -> Optional[contextvars.Token]:
    """Bind *token* for the current context; returns the reset token (None when empty)."""
    return _run_token.set(token) if token else None


def reset_run_token(token: Optional[contextvars.Token]) -> None:
    if token is not None:
        _run_token.reset(token)


def current_run_token() -> str:
    return _run_token.get()


# Parked for a turn the session drain executes later, in another task (same shape as the Bypass).
_PENDING_TTL_S = 24 * 3600.0
_pending: dict[str, tuple[str, float]] = {}
_pending_lock = threading.Lock()


def hold_run_token(run_id: str, token: str) -> None:
    if not run_id or not token:
        return
    now = time.monotonic()
    with _pending_lock:
        for key in [k for k, (_, exp) in _pending.items() if exp <= now]:
            del _pending[key]
        _pending[run_id] = (token, now + _PENDING_TTL_S)


def take_run_token(run_id) -> str:
    if not isinstance(run_id, str) or not run_id:
        return ""
    with _pending_lock:
        entry = _pending.pop(run_id, None)
    return entry[0] if entry and entry[1] > time.monotonic() else ""


def drop_run_token(run_id) -> None:
    with _pending_lock:
        _pending.pop(run_id, None)


# server name -> token of the tool call in flight (set under that server's _rpc_lock).
_inflight: dict[str, str] = {}


def publish_call_token(server_name: str, token: str) -> None:
    if server_name == CONNECTORS_SERVER_NAME and token:
        _inflight[server_name] = token


def clear_call_token(server_name: str) -> None:
    _inflight.pop(server_name, None)


def _origin(u) -> tuple:
    scheme = str(u.scheme)
    return scheme, u.host, u.port or (443 if scheme == "https" else 80)


def make_request_hook(server_name: str, url: str):
    """httpx ``request`` event hook adding the in-flight call's token, same origin as *url* only,
    or None for any server but ``synus-connectors``."""
    if server_name != CONNECTORS_SERVER_NAME:
        return None
    from urllib.parse import urlsplit
    base = urlsplit(url)
    origin = (base.scheme, base.hostname, base.port or (443 if base.scheme == "https" else 80))

    async def _hook(request) -> None:
        token = _inflight.get(server_name)
        if token and _origin(request.url) == origin:
            request.headers[HEADER] = token
    return _hook
