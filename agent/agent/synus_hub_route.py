"""The node-level Synus hub model route, read from the bound home's config.yaml.

synus-link writes ``providers.synus-<hex>`` (name ``synus-hub``) and normally points ``model.provider`` at
it as ``custom:synus-<hex>``; it clears ``model.provider`` when that default is removed or re-pointed, and
never makes a per-task route (token dies with its task) the default. Runs started from the app carry their
own route, so only unattended callers (cron, auxiliary clients) can find themselves with a working hub
entry and no provider named. They use this to find it.
"""

from __future__ import annotations

from typing import NamedTuple, Optional


class HubRoute(NamedTuple):
    provider: str  # "custom:<providers key>"
    model: str     # the entry's own ``model`` ("" when it names none)


def node_hub_route() -> Optional[HubRoute]:
    """This home's node-level ``synus-hub`` route, or None. Per-task routes are skipped."""
    try:
        from hermes_cli.config import load_config_readonly
        from tools.synus_memory import HUB_PROVIDER_LABEL, LLM_PROXY_MARKER, _is_task_route
        providers = (load_config_readonly() or {}).get("providers")
    except Exception:
        return None
    if not isinstance(providers, dict):
        return None
    for key, entry in providers.items():
        if not isinstance(entry, dict) or _is_task_route(str(key)):
            continue
        base = str(entry.get("api") or entry.get("base_url") or entry.get("url") or "")
        if (str(entry.get("name") or "") == HUB_PROVIDER_LABEL and str(entry.get("api_key") or "").strip()
                and LLM_PROXY_MARKER in base):
            return HubRoute(f"custom:{key}", str(entry.get("model") or "").strip())
    return None
