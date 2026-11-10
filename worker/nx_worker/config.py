"""Environment-driven configuration for the Nexus worker."""
from __future__ import annotations

import os
from dataclasses import dataclass


class ConfigError(ValueError):
    """Raised when required configuration is missing or invalid."""


def _int(env: dict[str, str], key: str, default: int, minimum: int = 0) -> int:
    raw = env.get(key)
    if raw is None or raw.strip() == "":
        return default
    try:
        val = int(raw)
    except ValueError as exc:
        raise ConfigError(f"{key} must be an integer, got {raw!r}") from exc
    if val < minimum:
        raise ConfigError(f"{key} must be >= {minimum}, got {val}")
    return val


def _float(env: dict[str, str], key: str, default: float, minimum: float = 0.0) -> float:
    raw = env.get(key)
    if raw is None or raw.strip() == "":
        return default
    try:
        val = float(raw)
    except ValueError as exc:
        raise ConfigError(f"{key} must be a number, got {raw!r}") from exc
    if val < minimum:
        raise ConfigError(f"{key} must be >= {minimum}, got {val}")
    return val


@dataclass(frozen=True, slots=True)
class Config:
    hub_url: str
    worker_token: str
    worker_name: str = "nx-worker"
    default_model: str = "gpt-4o-mini"
    max_concurrency: int = 2
    poll_wait_s: float = 25.0
    request_timeout_s: float = 30.0
    task_timeout_s: float = 900.0
    heartbeat_s: float = 30.0
    backoff_min_s: float = 1.0
    backoff_max_s: float = 60.0
    shutdown_grace_s: float = 20.0
    log_level: str = "INFO"

    @classmethod
    def from_env(cls, env: dict[str, str] | None = None) -> "Config":
        e = dict(os.environ if env is None else env)
        hub_url = e.get("NX_HUB_URL", "").strip().rstrip("/")
        token = e.get("NX_WORKER_TOKEN", "").strip()
        if not hub_url:
            raise ConfigError("NX_HUB_URL is required (e.g. https://hub.example.com)")
        if not hub_url.startswith(("http://", "https://")):
            raise ConfigError("NX_HUB_URL must start with http:// or https://")
        if not token:
            raise ConfigError("NX_WORKER_TOKEN is required")
        cfg = cls(
            hub_url=hub_url,
            worker_token=token,
            worker_name=e.get("NX_WORKER_NAME", "nx-worker").strip() or "nx-worker",
            default_model=e.get("NX_DEFAULT_MODEL", "gpt-4o-mini").strip() or "gpt-4o-mini",
            max_concurrency=_int(e, "NX_MAX_CONCURRENCY", 2, minimum=1),
            poll_wait_s=_float(e, "NX_POLL_WAIT_S", 25.0, minimum=0.0),
            request_timeout_s=_float(e, "NX_REQUEST_TIMEOUT_S", 30.0, minimum=1.0),
            task_timeout_s=_float(e, "NX_TASK_TIMEOUT_S", 900.0, minimum=1.0),
            heartbeat_s=_float(e, "NX_HEARTBEAT_S", 30.0, minimum=1.0),
            backoff_min_s=_float(e, "NX_BACKOFF_MIN_S", 1.0, minimum=0.1),
            backoff_max_s=_float(e, "NX_BACKOFF_MAX_S", 60.0, minimum=0.1),
            shutdown_grace_s=_float(e, "NX_SHUTDOWN_GRACE_S", 20.0, minimum=0.0),
            log_level=e.get("NX_LOG_LEVEL", "INFO").strip().upper() or "INFO",
        )
        if cfg.backoff_max_s < cfg.backoff_min_s:
            raise ConfigError("NX_BACKOFF_MAX_S must be >= NX_BACKOFF_MIN_S")
        return cfg
