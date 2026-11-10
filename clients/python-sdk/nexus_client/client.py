"""Sync and async httpx clients for the Nexus hub (see docs/API.md)."""

from __future__ import annotations

import json
from urllib.parse import quote
from typing import Any, AsyncIterator, Dict, Iterator, List, Mapping, Optional, Sequence, Tuple, Union

import httpx

from .models import (
    AgentRun,
    APIKeyInfo,
    AuthResult,
    Balance,
    ChatChunk,
    ChatCompletion,
    Checkout,
    ChatMessage,
    EventsPage,
    Thread,
    VirtualKey,
    VPS,
    WorkerSession,
    WorkerTask,
)

MessageLike = Union[ChatMessage, Mapping[str, str]]


class NexusAPIError(Exception):
    """Non-2xx response. `message` comes from the {"error": {"message"}} envelope."""

    def __init__(self, status_code: int, message: str):
        super().__init__(f"HTTP {status_code}: {message}")
        self.status_code = status_code
        self.message = message


def _error_from(resp: httpx.Response) -> NexusAPIError:
    try:
        msg = resp.json()["error"]["message"]
    except Exception:
        msg = resp.text or resp.reason_phrase
    return NexusAPIError(resp.status_code, msg)


def _check(resp: httpx.Response) -> Any:
    if resp.status_code >= 400:
        raise _error_from(resp)
    if resp.status_code == 204 or not resp.content:
        return None
    return resp.json()


def _messages(msgs: Sequence[MessageLike]) -> List[Dict[str, str]]:
    return [m.to_dict() if isinstance(m, ChatMessage) else dict(m) for m in msgs]


def _chat_body(model: str, messages: Sequence[MessageLike], stream: bool,
               thread_id: Optional[str] = None) -> Dict[str, Any]:
    body: Dict[str, Any] = {"model": model, "stream": stream, "messages": _messages(messages)}
    if thread_id:
        body["thread_id"] = thread_id  # Nexus extension: attach the turn to a sync thread
    return body


def _parse_sse_line(line: str) -> Tuple[bool, Optional[ChatChunk]]:
    """Return (done, chunk). Heartbeats (':' lines) and blanks yield (False, None)."""
    if not line.startswith("data:"):
        return False, None
    data = line[5:].strip()
    if data == "[DONE]":
        return True, None
    return False, ChatChunk.from_dict(json.loads(data))


def _key_body(provider: str, kind: str, secret: Optional[str]) -> Dict[str, Any]:
    body: Dict[str, Any] = {"provider": provider, "kind": kind}
    if secret is not None:
        body["secret"] = secret
    return body


def _vps_body(ip: str, secret: str, ssh_user: Optional[str], ssh_port: int) -> Dict[str, Any]:
    body: Dict[str, Any] = {"ip": ip, "ssh_port": ssh_port, "secret": secret}
    if ssh_user:
        body["ssh_user"] = ssh_user
    return body


def _checkout_body(product_id: Optional[str], gateway: Optional[str],
                   amount_microusd: Optional[int]) -> Dict[str, Any]:
    body: Dict[str, Any] = {}
    if product_id:
        body["product_id"] = product_id
    if gateway:
        body["gateway"] = gateway
    if amount_microusd is not None:
        body["amount_microusd"] = amount_microusd
    return body


def _agent_body(goal: str, thread_id: Optional[str]) -> Dict[str, Any]:
    body: Dict[str, Any] = {"goal": goal}
    if thread_id:
        body["thread_id"] = thread_id
    return body


def _worker_event_body(kind: str, payload: Any, task_id: Optional[str], thread_id: Optional[str],
                       node_id: Optional[str]) -> Dict[str, Any]:
    body: Dict[str, Any] = {"kind": kind}
    if payload is not None:
        body["payload"] = payload
    for k, v in (("task_id", task_id), ("thread_id", thread_id), ("node_id", node_id)):
        if v:
            body[k] = v
    return body


def _vps_node(d: Any) -> Optional[VPS]:
    node = (d or {}).get("node")
    return VPS.from_dict(node) if node else None


class NexusClient:
    """Synchronous client. After `register`/`login` the token is stored and sent automatically.

    >>> c = NexusClient("https://hub.example.com")
    >>> c.login("ada@example.com", "pw")
    >>> for chunk in c.chat_stream("openai/gpt-4o-mini", [{"role": "user", "content": "hi"}]):
    ...     print(chunk.delta, end="")
    """

    def __init__(self, base_url: str, token: Optional[str] = None, timeout: float = 60.0,
                 client: Optional[httpx.Client] = None):
        self.token = token
        self._http = client or httpx.Client(base_url=base_url.rstrip("/"), timeout=timeout)

    def _headers(self) -> Dict[str, str]:
        return {"Authorization": f"Bearer {self.token}"} if self.token else {}

    def _req(self, method: str, path: str, **kw: Any) -> Any:
        return _check(self._http.request(method, path, headers=self._headers(), **kw))

    def close(self) -> None:
        self._http.close()

    def __enter__(self) -> "NexusClient":
        return self

    def __exit__(self, *exc: Any) -> None:
        self.close()

    # -- public / auth --
    def health(self) -> bool:
        return self._req("GET", "/api/health").get("status") == "ok"

    def register(self, email: str, password: str) -> AuthResult:
        res = AuthResult.from_dict(self._req("POST", "/api/register", json={"email": email, "password": password}))
        self.token = res.token
        return res

    def login(self, email: str, password: str) -> AuthResult:
        res = AuthResult.from_dict(self._req("POST", "/api/login", json={"email": email, "password": password}))
        self.token = res.token
        return res

    # -- REST --
    def threads(self) -> List[Thread]:
        return [Thread.from_dict(t) for t in self._req("GET", "/api/threads").get("threads") or []]

    def events(self, since: int = 0) -> EventsPage:
        return EventsPage.from_dict(self._req("GET", "/api/events", params={"since": since}))

    def save_key(self, provider: str, kind: str = "byok", secret: Optional[str] = None) -> APIKeyInfo:
        return APIKeyInfo.from_dict(self._req("POST", "/api/keys", json=_key_body(provider, kind, secret)))

    def balance(self) -> Balance:
        return Balance.from_dict(self._req("GET", "/api/billing/balance"))

    def list_keys(self) -> List[APIKeyInfo]:
        """Saved keys (BYOK + the virtual nexus key); never includes secrets."""
        return [APIKeyInfo.from_dict(k) for k in self._req("GET", "/api/keys").get("keys") or []]

    def delete_key(self, key_id: str) -> bool:
        """Delete one of your keys. Raises NexusAPIError(404) if it does not exist."""
        return bool(self._req("DELETE", f"/api/keys/{quote(key_id, safe='')}").get("deleted"))

    def virtual_key(self) -> Optional[VirtualKey]:
        """Masked virtual key (last4 only), or None if the account has none yet."""
        try:
            return VirtualKey.from_dict(self._req("GET", "/api/billing/key"))
        except NexusAPIError as e:
            if e.status_code == 404:
                return None
            raise

    def rotate_virtual_key(self) -> VirtualKey:
        """Generate/rotate the virtual key. `.key` holds the full secret and is shown only once."""
        return VirtualKey.from_dict(self._req("POST", "/api/billing/key"))

    def checkout(self, product_id: Optional[str] = None, gateway: Optional[str] = None,
                 amount_microusd: Optional[int] = None) -> Checkout:
        """Buy credit. NOTE: the hub grants credit immediately, without payment verification (docs/API.md)."""
        return Checkout.from_dict(self._req("POST", "/api/billing/checkout",
                                            json=_checkout_body(product_id, gateway, amount_microusd)))

    def run_agents(self, goal: str, thread_id: Optional[str] = None) -> AgentRun:
        """Plan and run a sub-agent DAG (synchronous). Progress arrives as sync events on the thread."""
        return AgentRun.from_dict(self._req("POST", "/api/agents/run", json=_agent_body(goal, thread_id)))

    def register_vps(self, ip: str, secret: str, ssh_user: Optional[str] = None, ssh_port: int = 22) -> VPS:
        """`secret` is the root password or private key (write-only)."""
        return VPS.from_dict(self._req("POST", "/api/vps", json=_vps_body(ip, secret, ssh_user, ssh_port)))

    def get_vps(self) -> Optional[VPS]:
        return _vps_node(self._req("GET", "/api/vps"))

    # -- worker (used by nx_worker) --
    def worker_login(self, token: str, name: Optional[str] = None) -> WorkerSession:
        """Authenticate with the shared NX_WORKER_TOKEN; stores the returned session token on this client."""
        body: Dict[str, Any] = {"token": token}
        if name:
            body["name"] = name
        res = WorkerSession.from_dict(self._req("POST", "/api/worker/login", json=body))
        self.token = res.access_token
        return res

    def worker_next_task(self, wait: int = 25) -> Optional[WorkerTask]:
        """Long-poll for a task; None on 204 (no work). `wait` is capped at 60s server-side."""
        data = self._req("GET", "/api/worker/tasks/next", params={"wait": wait})
        return WorkerTask.from_dict(data) if data else None

    def worker_event(self, kind: str, payload: Any = None, task_id: Optional[str] = None,
                     thread_id: Optional[str] = None, node_id: Optional[str] = None) -> None:
        """kind: message | tool_call | subagent_delta | status."""
        self._req("POST", "/api/worker/events", json=_worker_event_body(kind, payload, task_id, thread_id, node_id))

    def worker_heartbeat(self, name: Optional[str] = None, running: int = 0) -> None:
        self._req("POST", "/api/worker/heartbeat", json={"name": name or "", "running": running})

    # -- gateway --
    def chat(self, model: str, messages: Sequence[MessageLike], thread_id: Optional[str] = None) -> ChatCompletion:
        return ChatCompletion.from_dict(
            self._req("POST", "/v1/chat/completions", json=_chat_body(model, messages, False, thread_id)))

    def chat_stream(self, model: str, messages: Sequence[MessageLike],
                    thread_id: Optional[str] = None) -> Iterator[ChatChunk]:
        """Yield chunks until `[DONE]`. Raises NexusAPIError on non-2xx. If the upstream drops
        mid-stream (no `[DONE]`), the iterator ends or httpx raises a read error."""
        with self._http.stream("POST", "/v1/chat/completions", headers=self._headers(),
                               json=_chat_body(model, messages, True, thread_id)) as resp:
            if resp.status_code >= 400:
                resp.read()
                raise _error_from(resp)
            for line in resp.iter_lines():
                done, chunk = _parse_sse_line(line)
                if done:
                    return
                if chunk is not None:
                    yield chunk


class AsyncNexusClient:
    """Async twin of `NexusClient` (same methods, awaitable; `chat_stream` is an async generator)."""

    def __init__(self, base_url: str, token: Optional[str] = None, timeout: float = 60.0,
                 client: Optional[httpx.AsyncClient] = None):
        self.token = token
        self._http = client or httpx.AsyncClient(base_url=base_url.rstrip("/"), timeout=timeout)

    def _headers(self) -> Dict[str, str]:
        return {"Authorization": f"Bearer {self.token}"} if self.token else {}

    async def _req(self, method: str, path: str, **kw: Any) -> Any:
        return _check(await self._http.request(method, path, headers=self._headers(), **kw))

    async def aclose(self) -> None:
        await self._http.aclose()

    async def __aenter__(self) -> "AsyncNexusClient":
        return self

    async def __aexit__(self, *exc: Any) -> None:
        await self.aclose()

    async def health(self) -> bool:
        return (await self._req("GET", "/api/health")).get("status") == "ok"

    async def register(self, email: str, password: str) -> AuthResult:
        res = AuthResult.from_dict(await self._req("POST", "/api/register", json={"email": email, "password": password}))
        self.token = res.token
        return res

    async def login(self, email: str, password: str) -> AuthResult:
        res = AuthResult.from_dict(await self._req("POST", "/api/login", json={"email": email, "password": password}))
        self.token = res.token
        return res

    async def threads(self) -> List[Thread]:
        return [Thread.from_dict(t) for t in (await self._req("GET", "/api/threads")).get("threads") or []]

    async def events(self, since: int = 0) -> EventsPage:
        return EventsPage.from_dict(await self._req("GET", "/api/events", params={"since": since}))

    async def save_key(self, provider: str, kind: str = "byok", secret: Optional[str] = None) -> APIKeyInfo:
        return APIKeyInfo.from_dict(await self._req("POST", "/api/keys", json=_key_body(provider, kind, secret)))

    async def balance(self) -> Balance:
        return Balance.from_dict(await self._req("GET", "/api/billing/balance"))

    async def list_keys(self) -> List[APIKeyInfo]:
        return [APIKeyInfo.from_dict(k) for k in (await self._req("GET", "/api/keys")).get("keys") or []]

    async def delete_key(self, key_id: str) -> bool:
        return bool((await self._req("DELETE", f"/api/keys/{quote(key_id, safe='')}")).get("deleted"))

    async def virtual_key(self) -> Optional[VirtualKey]:
        try:
            return VirtualKey.from_dict(await self._req("GET", "/api/billing/key"))
        except NexusAPIError as e:
            if e.status_code == 404:
                return None
            raise

    async def rotate_virtual_key(self) -> VirtualKey:
        return VirtualKey.from_dict(await self._req("POST", "/api/billing/key"))

    async def checkout(self, product_id: Optional[str] = None, gateway: Optional[str] = None,
                       amount_microusd: Optional[int] = None) -> Checkout:
        return Checkout.from_dict(await self._req("POST", "/api/billing/checkout",
                                                  json=_checkout_body(product_id, gateway, amount_microusd)))

    async def run_agents(self, goal: str, thread_id: Optional[str] = None) -> AgentRun:
        return AgentRun.from_dict(await self._req("POST", "/api/agents/run", json=_agent_body(goal, thread_id)))

    async def register_vps(self, ip: str, secret: str, ssh_user: Optional[str] = None, ssh_port: int = 22) -> VPS:
        return VPS.from_dict(await self._req("POST", "/api/vps", json=_vps_body(ip, secret, ssh_user, ssh_port)))

    async def get_vps(self) -> Optional[VPS]:
        return _vps_node(await self._req("GET", "/api/vps"))

    async def worker_login(self, token: str, name: Optional[str] = None) -> WorkerSession:
        body: Dict[str, Any] = {"token": token}
        if name:
            body["name"] = name
        res = WorkerSession.from_dict(await self._req("POST", "/api/worker/login", json=body))
        self.token = res.access_token
        return res

    async def worker_next_task(self, wait: int = 25) -> Optional[WorkerTask]:
        data = await self._req("GET", "/api/worker/tasks/next", params={"wait": wait})
        return WorkerTask.from_dict(data) if data else None

    async def worker_event(self, kind: str, payload: Any = None, task_id: Optional[str] = None,
                           thread_id: Optional[str] = None, node_id: Optional[str] = None) -> None:
        await self._req("POST", "/api/worker/events",
                        json=_worker_event_body(kind, payload, task_id, thread_id, node_id))

    async def worker_heartbeat(self, name: Optional[str] = None, running: int = 0) -> None:
        await self._req("POST", "/api/worker/heartbeat", json={"name": name or "", "running": running})

    async def chat(self, model: str, messages: Sequence[MessageLike],
                   thread_id: Optional[str] = None) -> ChatCompletion:
        return ChatCompletion.from_dict(
            await self._req("POST", "/v1/chat/completions", json=_chat_body(model, messages, False, thread_id)))

    async def chat_stream(self, model: str, messages: Sequence[MessageLike],
                          thread_id: Optional[str] = None) -> AsyncIterator[ChatChunk]:
        async with self._http.stream("POST", "/v1/chat/completions", headers=self._headers(),
                                     json=_chat_body(model, messages, True, thread_id)) as resp:
            if resp.status_code >= 400:
                await resp.aread()
                raise _error_from(resp)
            async for line in resp.aiter_lines():
                done, chunk = _parse_sse_line(line)
                if done:
                    return
                if chunk is not None:
                    yield chunk
