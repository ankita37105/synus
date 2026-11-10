"""Typed sync and async client for the Nexus hub (docs/API.md)."""

from .client import AsyncNexusClient, NexusAPIError, NexusClient
from .models import (
    AgentRun,
    APIKeyInfo,
    AuthResult,
    Balance,
    ChatChunk,
    ChatCompletion,
    ChatMessage,
    Checkout,
    Choice,
    EventsPage,
    SyncEvent,
    Thread,
    TokenUsage,
    User,
    VirtualKey,
    VPS,
    WorkerSession,
    WorkerTask,
)

__all__ = [
    "AsyncNexusClient",
    "NexusClient",
    "NexusAPIError",
    "AgentRun",
    "APIKeyInfo",
    "AuthResult",
    "Balance",
    "ChatChunk",
    "ChatCompletion",
    "ChatMessage",
    "Checkout",
    "Choice",
    "EventsPage",
    "SyncEvent",
    "Thread",
    "TokenUsage",
    "User",
    "VirtualKey",
    "VPS",
    "WorkerSession",
    "WorkerTask",
]
__version__ = "0.1.0"
