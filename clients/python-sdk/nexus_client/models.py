"""Dataclasses mirroring contracts.go and the JSON shapes in docs/API.md.

Wire names are snake_case (docs/API.md); contracts.go field names (SeqID,
ThreadID, CreatedAt, ...) map to seq_id, thread_id, created_at.
Unknown response fields are ignored so the SDK tolerates additive server changes.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any, Dict, List, Optional, Union


def _ts(value: Union[None, int, float, str]) -> Optional[datetime]:
    """Parse a timestamp: Unix seconds (REST responses) or RFC 3339 UTC (WebSocket frames)."""
    if value is None or value == "":
        return None
    if isinstance(value, (int, float)):
        return datetime.fromtimestamp(value, tz=timezone.utc)
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


@dataclass
class User:  # public user record: id + email only
    id: str
    email: str
    created_at: Optional[datetime] = None  # not returned by the API today

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "User":
        return cls(id=d["id"], email=d["email"], created_at=_ts(d.get("created_at")))


@dataclass
class AuthResult:  # POST /api/register, /api/login
    token: str
    user: User

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "AuthResult":
        return cls(token=d["token"], user=User.from_dict(d["user"]))


@dataclass
class Thread:  # GET /api/threads (derived from the sync log)
    id: str
    title: str
    created_at: Optional[datetime] = None
    updated_at: Optional[datetime] = None

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "Thread":
        return cls(
            id=d["id"],
            title=d.get("title", ""),
            created_at=_ts(d.get("created_at")),
            updated_at=_ts(d.get("updated_at")),
        )


@dataclass
class SyncEvent:  # contracts.SyncEvent
    seq_id: int
    thread_id: str
    kind: str  # "message" | "tool_call" | "subagent_delta" | "status"
    payload: Any = None  # decoded JSON; None when the event has no payload
    created_at: Optional[datetime] = None

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "SyncEvent":
        return cls(
            seq_id=int(d["seq_id"]),
            thread_id=d.get("thread_id", ""),
            kind=d["kind"],
            payload=d.get("payload"),
            created_at=_ts(d.get("created_at")),
        )


@dataclass
class EventsPage:  # GET /api/events
    events: List[SyncEvent]
    head: int  # wire field `head_seq_id`

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "EventsPage":
        head = d.get("head_seq_id", d.get("head", 0))
        return cls(events=[SyncEvent.from_dict(e) for e in d.get("events") or []], head=int(head))


@dataclass
class APIKeyInfo:  # POST/GET /api/keys (secret is never returned)
    id: str
    provider: str
    kind: str  # "byok" | "nexus"
    created_at: Optional[datetime] = None  # not returned by the API today

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "APIKeyInfo":
        return cls(id=d["id"], provider=d["provider"], kind=d["kind"], created_at=_ts(d.get("created_at")))


@dataclass
class VirtualKey:  # GET/POST /api/billing/key
    last4: str
    key: Optional[str] = None  # full sk-nexus- secret; only present on rotate (shown once)
    created_at: Optional[datetime] = None  # only present on rotate

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "VirtualKey":
        return cls(last4=d.get("last4", ""), key=d.get("key"), created_at=_ts(d.get("created_at")))


@dataclass
class Checkout:  # POST /api/billing/checkout
    order_id: str
    gateway: str
    status: str
    granted_microusd: int
    balance_microusd: int
    balance_usd: float
    product_id: str = ""
    verification_note: str = ""

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "Checkout":
        return cls(
            order_id=d["order_id"],
            gateway=d.get("gateway", ""),
            status=d.get("status", ""),
            granted_microusd=int(d.get("granted_microusd", 0)),
            balance_microusd=int(d.get("balance_microusd", 0)),
            balance_usd=float(d.get("balance_usd", 0.0)),
            product_id=d.get("product_id", ""),
            verification_note=d.get("verification_note", ""),
        )


@dataclass
class AgentRun:  # POST /api/agents/run
    thread_id: str
    nodes: int
    status: str  # "done" | "error"

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "AgentRun":
        return cls(thread_id=d["thread_id"], nodes=int(d.get("nodes", 0)), status=d.get("status", ""))


@dataclass
class Balance:  # GET /api/billing/balance (1_000_000 micro-USD = US$1)
    balance_microusd: int
    balance_usd: float

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "Balance":
        micro = int(d["balance_microusd"])
        return cls(balance_microusd=micro, balance_usd=float(d.get("balance_usd", micro / 1_000_000)))


@dataclass
class VPS:  # POST /api/vps response and GET /api/vps `node`
    id: str
    ip: str
    status: str  # "connecting" | "deploying" | "activating" | "active" | "error"
    created_at: Optional[datetime] = None
    detail: str = ""

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "VPS":
        return cls(
            id=d["id"], ip=d["ip"], status=d["status"],
            created_at=_ts(d.get("created_at")), detail=d.get("detail", ""),
        )


@dataclass
class WorkerSession:  # POST /api/worker/login
    access_token: str
    user_id: str
    expires_in: int

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "WorkerSession":
        return cls(access_token=d["access_token"], user_id=d.get("user_id", ""), expires_in=int(d.get("expires_in", 0)))


@dataclass
class WorkerTask:  # GET /api/worker/tasks/next (200)
    id: str
    goal: str
    thread_id: str = ""
    model: str = ""
    node_id: str = ""
    context: List[Dict[str, str]] = field(default_factory=list)

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "WorkerTask":
        return cls(
            id=d["id"], goal=d.get("goal", ""), thread_id=d.get("thread_id", ""),
            model=d.get("model", ""), node_id=d.get("node_id", ""), context=list(d.get("context") or []),
        )


# ---- Chat completions (OpenAI-compatible) ----


@dataclass
class ChatMessage:
    role: str  # "system" | "user" | "assistant"
    content: str

    def to_dict(self) -> Dict[str, str]:
        return {"role": self.role, "content": self.content}

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "ChatMessage":
        return cls(role=d.get("role", ""), content=d.get("content") or "")


@dataclass
class TokenUsage:
    prompt_tokens: int = 0
    completion_tokens: int = 0
    total_tokens: int = 0

    @classmethod
    def from_dict(cls, d: Optional[Dict[str, Any]]) -> Optional["TokenUsage"]:
        if not d:
            return None
        return cls(
            prompt_tokens=int(d.get("prompt_tokens", 0)),
            completion_tokens=int(d.get("completion_tokens", 0)),
            total_tokens=int(d.get("total_tokens", 0)),
        )


@dataclass
class Choice:
    index: int
    message: ChatMessage
    finish_reason: Optional[str] = None


@dataclass
class ChatCompletion:  # non-streaming /v1/chat/completions
    id: str
    model: str
    choices: List[Choice]
    created: int = 0
    object: str = "chat.completion"
    usage: Optional[TokenUsage] = None

    @property
    def text(self) -> str:
        """Content of the first choice ('' if none)."""
        return self.choices[0].message.content if self.choices else ""

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "ChatCompletion":
        return cls(
            id=d.get("id", ""),
            model=d.get("model", ""),
            created=int(d.get("created", 0)),
            object=d.get("object", "chat.completion"),
            choices=[
                Choice(
                    index=int(c.get("index", 0)),
                    message=ChatMessage.from_dict(c.get("message") or {}),
                    finish_reason=c.get("finish_reason"),
                )
                for c in d.get("choices") or []
            ],
            usage=TokenUsage.from_dict(d.get("usage")),
        )


@dataclass
class ChatChunk:  # one SSE `data:` frame of a streamed completion
    id: str
    choices_delta: List[Dict[str, Any]] = field(default_factory=list)  # raw choices array
    finish_reason: Optional[str] = None
    usage: Optional[TokenUsage] = None  # present on the final chunk per docs/API.md
    model: str = ""

    @property
    def delta(self) -> str:
        """Text delta of the first choice ('' if none)."""
        if not self.choices_delta:
            return ""
        return (self.choices_delta[0].get("delta") or {}).get("content") or ""

    @classmethod
    def from_dict(cls, d: Dict[str, Any]) -> "ChatChunk":
        choices = d.get("choices") or []
        return cls(
            id=d.get("id", ""),
            model=d.get("model", ""),
            choices_delta=choices,
            finish_reason=choices[0].get("finish_reason") if choices else None,
            usage=TokenUsage.from_dict(d.get("usage")),
        )
