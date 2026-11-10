"""Async HTTP client for nx-hub.

Hub surface used by the worker:
  POST /api/worker/login            {token}                -> {access_token, user_id, expires_in}
  GET  /api/worker/tasks/next?wait= (Bearer)               -> 200 task JSON | 204 no work
  POST /api/worker/events           (Bearer) event JSON    -> 2xx
  POST /api/worker/heartbeat        (Bearer)               -> 2xx
  POST /v1/chat/completions         (Bearer, SSE streaming, OpenAI-compatible)
"""
from __future__ import annotations

import asyncio
import json
import logging
import time
from collections.abc import AsyncIterator
from dataclasses import dataclass, field
from typing import Any

import httpx

from .config import Config

log = logging.getLogger("nx_worker.client")


class HubError(Exception):
    """Generic hub failure. `retryable` hints whether backoff-and-retry makes sense."""

    def __init__(self, message: str, status: int | None = None, retryable: bool = True):
        super().__init__(message)
        self.status = status
        self.retryable = retryable


class AuthError(HubError):
    """Token rejected by the hub (login failed or access token expired)."""

    def __init__(self, message: str, status: int | None = 401):
        super().__init__(message, status=status, retryable=False)


@dataclass(slots=True)
class Task:
    """A sub-agent task assigned to this worker."""

    id: str
    thread_id: str
    goal: str
    model: str = ""
    node_id: str = ""
    context: list[dict[str, str]] = field(default_factory=list)
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_json(cls, data: dict[str, Any]) -> "Task":
        if "id" not in data:
            raise HubError("task payload missing 'id'", retryable=False)
        ctx = data.get("context") or []
        return cls(
            id=str(data["id"]),
            thread_id=str(data.get("thread_id", "")),
            goal=str(data.get("goal", "")),
            model=str(data.get("model", "") or ""),
            node_id=str(data.get("node_id", "") or ""),
            context=[
                {"role": str(m.get("role", "user")), "content": str(m.get("content", ""))}
                for m in ctx
                if isinstance(m, dict)
            ],
            raw=data,
        )


class HubClient:
    def __init__(self, cfg: Config, transport: httpx.AsyncBaseTransport | None = None):
        self._cfg = cfg
        self._http = httpx.AsyncClient(
            base_url=cfg.hub_url,
            timeout=httpx.Timeout(cfg.request_timeout_s),
            transport=transport,
            headers={"User-Agent": "nx-worker/1.0"},
        )
        self._access_token: str | None = None
        self._expires_at: float = 0.0
        self._login_lock = asyncio.Lock()
        self.user_id: str = ""

    async def __aenter__(self) -> "HubClient":
        return self

    async def __aexit__(self, *exc: object) -> None:
        await self.aclose()

    async def aclose(self) -> None:
        await self._http.aclose()

    # ---- auth ----

    async def login(self) -> None:
        """Exchange the long-lived worker API token for a short-lived access token."""
        async with self._login_lock:
            try:
                resp = await self._http.post(
                    "/api/worker/login",
                    json={"token": self._cfg.worker_token, "name": self._cfg.worker_name},
                )
            except httpx.HTTPError as exc:
                raise HubError(f"login transport error: {exc!r}") from exc
            if resp.status_code in (401, 403):
                raise AuthError("hub rejected NX_WORKER_TOKEN", resp.status_code)
            self._raise_for_status(resp)
            data = resp.json()
            tok = data.get("access_token")
            if not tok:
                raise HubError("login response missing access_token", retryable=False)
            self._access_token = str(tok)
            self.user_id = str(data.get("user_id", ""))
            ttl = float(data.get("expires_in", 3600))
            # refresh a little early
            self._expires_at = time.monotonic() + max(ttl - 30.0, 1.0)
            log.info("logged in to hub as user=%s", self.user_id or "?")

    async def _ensure_auth(self) -> dict[str, str]:
        if self._access_token is None or time.monotonic() >= self._expires_at:
            await self.login()
        return {"Authorization": f"Bearer {self._access_token}"}

    async def _request(
        self,
        method: str,
        url: str,
        *,
        json_body: Any = None,
        params: dict[str, Any] | None = None,
        timeout: float | None = None,
    ) -> httpx.Response:
        """Authenticated request; re-logins once on 401."""
        for attempt in (1, 2):
            headers = await self._ensure_auth()
            try:
                resp = await self._http.request(
                    method,
                    url,
                    json=json_body,
                    params=params,
                    headers=headers,
                    timeout=timeout if timeout is not None else httpx.USE_CLIENT_DEFAULT,
                )
            except httpx.HTTPError as exc:
                raise HubError(f"{method} {url} transport error: {exc!r}") from exc
            if resp.status_code == 401:
                self._access_token = None
                if attempt == 1:
                    continue
                raise AuthError(f"{method} {url}: unauthorized")
            return resp
        raise AuthError("unreachable")  # pragma: no cover

    @staticmethod
    def _raise_for_status(resp: httpx.Response) -> None:
        if resp.is_success:
            return
        body = resp.text[:300]
        retryable = resp.status_code >= 500 or resp.status_code in (408, 425, 429)
        raise HubError(f"hub returned {resp.status_code}: {body}", resp.status_code, retryable)

    # ---- worker API ----

    async def claim_task(self) -> Task | None:
        """Long-poll for the next assigned task. Returns None when no work is available."""
        wait = self._cfg.poll_wait_s
        resp = await self._request(
            "GET",
            "/api/worker/tasks/next",
            params={"wait": int(wait)},
            timeout=wait + self._cfg.request_timeout_s,
        )
        if resp.status_code in (204, 404):
            return None
        self._raise_for_status(resp)
        return Task.from_json(resp.json())

    async def post_event(self, task: Task, kind: str, payload: dict[str, Any]) -> None:
        """Post a result/progress event. kind: subagent_delta | status | message | tool_call."""
        body = {
            "task_id": task.id,
            "thread_id": task.thread_id,
            "node_id": task.node_id,
            "kind": kind,
            "payload": payload,
        }
        resp = await self._request("POST", "/api/worker/events", json_body=body)
        self._raise_for_status(resp)

    async def heartbeat(self, running: int) -> None:
        resp = await self._request(
            "POST",
            "/api/worker/heartbeat",
            json_body={"name": self._cfg.worker_name, "running": running},
        )
        self._raise_for_status(resp)

    async def stream_chat(
        self, messages: list[dict[str, Any]], model: str
    ) -> AsyncIterator[str]:
        """Stream text deltas from the hub's OpenAI-compatible /v1/chat/completions."""
        async for kind, value in self.stream_chat_events(messages, model):
            if kind == "text":
                yield value

    async def stream_chat_events(
        self,
        messages: list[dict[str, Any]],
        model: str,
        tools: list[dict[str, Any]] | None = None,
    ) -> AsyncIterator[tuple[str, Any]]:
        """Stream chat as ``("text", str)`` deltas, then one ``("tool_calls", list)`` if the
        model requested tools. Each tool call is ``{"id", "name", "arguments"(str)}``."""
        headers = await self._ensure_auth()
        body: dict[str, Any] = {
            "model": model or self._cfg.default_model,
            "messages": messages,
            "stream": True,
        }
        if tools:
            body["tools"] = tools
        calls: dict[int, dict[str, str]] = {}
        try:
            async with self._http.stream(
                "POST",
                "/v1/chat/completions",
                json=body,
                headers=headers,
                timeout=httpx.Timeout(self._cfg.request_timeout_s, read=self._cfg.task_timeout_s),
            ) as resp:
                if resp.status_code == 401:
                    self._access_token = None
                    raise AuthError("chat: unauthorized")
                if not resp.is_success:
                    text = (await resp.aread()).decode("utf-8", "replace")[:300]
                    # 402 (out of credits) and other 4xx are not retryable.
                    retryable = resp.status_code >= 500 or resp.status_code == 429
                    raise HubError(
                        f"chat returned {resp.status_code}: {text}", resp.status_code, retryable
                    )
                async for line in resp.aiter_lines():
                    if not line.startswith("data:"):
                        continue
                    data = line[5:].strip()
                    if not data:
                        continue
                    if data == "[DONE]":
                        break
                    try:
                        chunk = json.loads(data)
                    except json.JSONDecodeError:
                        log.debug("skipping malformed SSE chunk")
                        continue
                    for choice in chunk.get("choices", []):
                        delta = choice.get("delta") or {}
                        if delta.get("content"):
                            yield "text", delta["content"]
                        for tc in delta.get("tool_calls") or []:
                            slot = calls.setdefault(
                                int(tc.get("index", 0)), {"id": "", "name": "", "arguments": ""}
                            )
                            fn = tc.get("function") or {}
                            slot["id"] = tc.get("id") or slot["id"]
                            slot["name"] += fn.get("name") or ""
                            slot["arguments"] += fn.get("arguments") or ""
        except httpx.HTTPError as exc:
            raise HubError(f"chat stream transport error: {exc!r}") from exc
        if calls:
            yield "tool_calls", [calls[i] for i in sorted(calls)]
