"""Cron provider resolution on a Synus server.

A run started from the Synus app gets its model route from synus-link per run (base URL + token bound on
the agent), so it never needs ``model.provider``. A cron run has no such binding: it resolves the provider
from config.yaml like any other unattended run. synus-link clears ``model.provider`` when the default
hub route is removed or re-pointed (``repointDefault``) and never makes a per-task route the default, so
a server can sit with a working ``providers.synus-<hex>`` hub entry and an empty ``model.provider``.
Gateway runs keep working (own route); every cron tick then failed with "Hermes is not connected to any
AI provider". When nothing else names a provider, cron falls back to that node-level hub route.

Reads config under the calling thread's bound home, so a served non-launch profile uses its own route.
"""

from __future__ import annotations

import logging
import threading
from typing import Any, Callable, Optional

logger = logging.getLogger(__name__)

_NO_PROVIDER_CODE = "no_provider_configured"
_warned_homes: set[str] = set()
_warned_lock = threading.Lock()


def _warn_once(ref: str) -> None:
    from hermes_constants import get_hermes_home, hermes_home_key
    home = hermes_home_key(get_hermes_home())
    with _warned_lock:
        if home in _warned_homes:
            return
        _warned_homes.add(home)
    logger.warning(
        "Cron: config.yaml names no model provider; using the node's Synus hub route %s "
        "(synus-link cleared model.provider).", ref)


def resolve_with_hub_fallback(resolve: Callable[..., dict], **kwargs: Any) -> dict:
    """``resolve(**kwargs)``; when an unpinned run finds no provider at all, retry on the hub route."""
    from hermes_cli.auth import AuthError
    try:
        return resolve(**kwargs)
    except AuthError as exc:
        if kwargs.get("requested") or getattr(exc, "code", None) != _NO_PROVIDER_CODE:
            raise
        from agent.synus_hub_route import node_hub_route
        route = node_hub_route()
        if route is None:
            raise
        ref = route.provider
    _warn_once(ref)
    return resolve(**{**kwargs, "requested": ref})
