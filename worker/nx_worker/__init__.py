"""Nexus 24/7 worker: pulls sub-agent tasks from nx-hub and reports results."""
from .client import AuthError, HubClient, HubError, Task
from .config import Config, ConfigError
from .loop import Worker, amain, main

__all__ = [
    "AuthError",
    "Config",
    "ConfigError",
    "HubClient",
    "HubError",
    "Task",
    "Worker",
    "amain",
    "main",
]
__version__ = "1.0.0"
