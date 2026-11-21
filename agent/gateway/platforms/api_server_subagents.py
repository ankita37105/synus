"""Run-scoped subagent control for ``/v1/runs/{run_id}/subagents`` (Synus agent panel).

Routes (same auth as ``POST /v1/runs/{run_id}/steer``: API key, run owner scope, profile prefix):

- ``GET  /v1/runs/{run_id}/subagents``                   children of the run's root agent, live + recently finished
- ``POST /v1/runs/{run_id}/subagents``                   spawn (or retry with ``retry_of``) a child of the root agent
- ``POST /v1/runs/{run_id}/subagents/{sid}/steer``       queue text for the child's next iteration boundary
- ``POST /v1/runs/{run_id}/subagents/{sid}/pause``       hold the child before its next tool call
- ``POST /v1/runs/{run_id}/subagents/{sid}/resume``      release it
- ``POST /v1/runs/{run_id}/subagents/{sid}/stop``        hard interrupt
- ``POST /v1/runs/{run_id}/subagents/pause-all|resume-all|stop-all``

Also owns the run-stream side of subagent events: ``forward_subagent_event`` turns the root agent's
``subagent.*`` progress callbacks into ``/v1/runs/{id}/events`` payloads (text coalesced, free text
secret-redacted) and keeps a small per-run book so finished children stay listable.
Contract: ``docs/agent-panel-contract.md`` section 6.
"""

from __future__ import annotations

import asyncio
import json
import logging
import re
import sys
import threading
import time
from collections import OrderedDict
from typing import Any, Callable, Optional

try:
    from aiohttp import web
except ImportError:  # same optional-dependency guard as api_server_runs
    web = None  # type: ignore[assignment]

logger = logging.getLogger(__name__)

_ID_RE = re.compile(r"^[A-Za-z0-9_.:-]{1,128}$")
_MODEL_RE = re.compile(r"^[A-Za-z0-9._:/@-]{1,128}$")
_MAX_GOAL_CHARS = 8000
_MAX_CONTEXT_CHARS = 8000
_MAX_NAME_CHARS = 60
_MAX_ROLE_CHARS = 40
_MAX_STEER_BYTES = 16384
_MAX_ROOT_NOTE_CHARS = 4000
_RUN_BOOK_CAP = 256
_AGENTS_PER_RUN_CAP = 64
_META_CAP = 2048
# Child reply text arrives per token; one SSE event per token would flood the run backlog (1000 events)
# and evict approval prompts for late subscribers.
_TEXT_FLUSH_CHARS = 2048
_TEXT_FLUSH_SECONDS = 0.5
# SYNUS: bounds on the `args` a started child tool step carries (link reads paths and titles from it).
_ARGS_MAX_KEYS = 20
_ARG_VALUE_CHARS = 1500
_ARGS_TOTAL_CHARS = 4000

_FINAL_STATUSES = frozenset({"completed", "success", "failed", "error", "timeout", "interrupted", "cancelled"})
_FORWARDED_EVENTS = frozenset({
    "subagent.spawn_requested", "subagent.start", "subagent.complete", "subagent.tool", "subagent.text",
    "subagent.update"})
# Fields beyond api_server_runs._SUBAGENT_EVENT_KEYS this module adds to subagent events.
_EXTRA_EVENT_KEYS = ("state", "tool_call_id", "duration", "error", "paused", "current_step")
_META_KEYS = ("name", "role", "user_spawned", "retry_of")

_lock = threading.Lock()
# run_id -> OrderedDict[subagent_id -> listing row]; bounded, oldest run evicted first.
_books: "OrderedDict[str, OrderedDict[str, dict[str, Any]]]" = OrderedDict()
# subagent_id -> {name, role, user_spawned, retry_of} for children started from the panel.
_meta: "OrderedDict[str, dict[str, Any]]" = OrderedDict()
# (run_id, subagent_id) -> [buffered text, monotonic time of the first buffered chunk, identity kwargs]
_text: dict[tuple[str, str], list[Any]] = {}


# ── events (called from api_server_runs._make_run_event_callback) ─────────────────────────────────

def _remember_meta(subagent_id: str, meta: dict[str, Any]) -> None:
    with _lock:
        _meta[subagent_id] = {k: v for k, v in meta.items() if v not in (None, "")}
        while len(_meta) > _META_CAP:
            _meta.popitem(last=False)


def meta_for(subagent_id: str) -> dict[str, Any]:
    with _lock:
        return dict(_meta.get(subagent_id) or {})


def _book(run_id: str, create: bool) -> Optional["OrderedDict[str, dict[str, Any]]"]:
    """Caller holds ``_lock``."""
    book = _books.get(run_id)
    if book is None and create:
        book = _books[run_id] = OrderedDict()
        while len(_books) > _RUN_BOOK_CAP:
            _books.popitem(last=False)
    elif book is not None:
        _books.move_to_end(run_id)
    return book


def _note(run_id: str, event_type: str, tool_name: Optional[str], kwargs: dict[str, Any]) -> None:
    sid = kwargs.get("subagent_id")
    if not isinstance(sid, str) or not sid:
        return
    with _lock:
        book = _book(run_id, True)
        row = book.get(sid)
        if row is None:
            if len(book) >= _AGENTS_PER_RUN_CAP:
                return
            row = book[sid] = {"subagent_id": sid, "status": "queued", "tool_count": 0}
        for key in ("parent_id", "depth", "goal", "model", "tool_count"):
            if kwargs.get(key) is not None:
                row[key] = kwargs[key]
        row.update({k: v for k, v in (_meta.get(sid) or {}).items()})
        if event_type == "subagent.start":
            row.setdefault("started_at", time.time())
            if row.get("status") not in _FINAL_STATUSES:
                row["status"] = "running"
        elif event_type == "subagent.tool" and kwargs.get("state") != "completed":
            row["last_tool"] = tool_name or ""
        elif event_type == "subagent.update" and isinstance(kwargs.get("status"), str):
            if row.get("status") not in _FINAL_STATUSES:
                row["status"] = kwargs["status"]
        elif event_type == "subagent.complete":
            row["status"] = str(kwargs.get("status") or "completed")
            row["ended_at"] = time.time()


def _book_row(run_id: str, subagent_id: str) -> Optional[dict[str, Any]]:
    with _lock:
        book = _books.get(run_id)
        row = book.get(subagent_id) if book is not None else None
        return dict(row) if row is not None else None


def _event(run_id: str, event_type: str, tool_name, preview, kwargs: dict[str, Any], redact,
           args: Any = None) -> dict[str, Any]:
    from gateway.platforms.api_server_runs import (
        _SUBAGENT_EVENT_KEYS, _SUBAGENT_TEXT_KEYS, _run_event, _tool_completed_preview)
    event = _run_event(run_id, event_type)
    if preview is not None:
        event["preview"] = redact(str(preview), force=True)
    for key in _SUBAGENT_EVENT_KEYS:
        value = kwargs.get(key)
        if value is not None:
            # Free text may carry child tool output: force secret redaction on this public stream.
            redact_it = key in _SUBAGENT_TEXT_KEYS and isinstance(value, str)
            event[key] = redact(value, force=True) if redact_it else value
    if event_type == "subagent.start" or event_type == "subagent.complete":
        # Wire shape of the two historical events is unchanged apart from panel metadata.
        event.update({k: v for k, v in meta_for(str(kwargs.get("subagent_id") or "")).items() if k not in event})
        return event
    for key in _EXTRA_EVENT_KEYS:
        if kwargs.get(key) is not None:
            event[key] = kwargs[key]
    for key in _META_KEYS:
        if kwargs.get(key) is not None:
            event[key] = kwargs[key]
    event.update({k: v for k, v in meta_for(str(kwargs.get("subagent_id") or "")).items() if k not in event})
    if event_type == "subagent.tool":
        event["tool"] = tool_name or ""
        if event.get("state") == "completed":
            event["preview"] = _tool_completed_preview(kwargs.get("result"), redact)
        else:
            # SYNUS: step arguments for the panel (titles, written files); redacted and size-bounded.
            tool_args = _tool_args(args if args is not None else kwargs.get("args"), redact)
            if tool_args:
                event["args"] = tool_args
    return event


def _tool_args(args: Any, redact) -> Optional[dict[str, Any]]:
    """A child tool call's arguments for the run stream: flat, secret-redacted, each string at most
    ``_ARG_VALUE_CHARS`` and the whole object at most ``_ARGS_TOTAL_CHARS`` (later keys dropped)."""
    if isinstance(args, str):
        try:
            args = json.loads(args)
        except ValueError:
            return None
    if not isinstance(args, dict):
        return None
    out: dict[str, Any] = {}
    total = 0
    for key, value in list(args.items())[:_ARGS_MAX_KEYS]:
        if not isinstance(key, str) or not key:
            continue
        if isinstance(value, bool) or isinstance(value, (int, float)) or value is None:
            clean: Any = value
        else:
            text = value if isinstance(value, str) else json.dumps(value, ensure_ascii=False, default=str)
            text = redact(text, force=True)
            clean = text if len(text) <= _ARG_VALUE_CHARS else text[: _ARG_VALUE_CHARS - 1] + "…"
        total += len(key) + len(str(clean))
        if total > _ARGS_TOTAL_CHARS:
            break
        out[key[:64]] = clean
    return out or None


def _flush_text(run_id: str, key: tuple[str, str], push: Callable, redact, *, force: bool) -> None:
    with _lock:
        entry = _text.get(key)
        if entry is None:
            return
        text, first_at, identity = entry
        if not force and len(text) < _TEXT_FLUSH_CHARS and time.monotonic() - first_at < _TEXT_FLUSH_SECONDS:
            return
        _text.pop(key, None)
    if text:
        from gateway.platforms.api_server_runs import _run_event
        event = _run_event(run_id, "subagent.text", text=redact(text, force=True))
        event.update(identity)
        push(event)


def _flush_due(run_id: str, push: Callable, redact) -> None:
    with _lock:
        keys = [k for k in _text if k[0] == run_id]
    for key in keys:
        _flush_text(run_id, key, push, redact, force=False)


def forward_subagent_event(run_id: str, event_type: str, tool_name, preview, kwargs: dict[str, Any], *,
                           push: Callable[[dict[str, Any]], None], redact, args: Any = None) -> bool:
    """Push one ``subagent.*`` progress callback onto the run stream; False for events not handled here."""
    if event_type not in _FORWARDED_EVENTS:
        return False
    sid = str(kwargs.get("subagent_id") or "")
    if event_type == "subagent.text":
        if not sid or not preview:
            return True
        identity = {k: kwargs[k] for k in ("subagent_id", "parent_id", "depth") if kwargs.get(k) is not None}
        key = (run_id, sid)
        with _lock:
            entry = _text.setdefault(key, ["", time.monotonic(), identity])
            entry[0] += str(preview)
        _flush_text(run_id, key, push, redact, force=False)
        _flush_due(run_id, push, redact)
        return True
    if sid:
        _flush_text(run_id, (run_id, sid), push, redact, force=True)  # keep text before the event that follows it
    _flush_due(run_id, push, redact)
    _note(run_id, event_type, tool_name, kwargs)
    push(_event(run_id, event_type, tool_name, preview, kwargs, redact, args))
    if event_type == "subagent.complete" and sid:
        from tools.delegate_tool_pause import clear
        clear(sid)
    return True


def approval_subagent_id() -> Optional[str]:
    """``subagent_id`` of the child whose turn raised the current approval prompt, else None (root agent).
    The prompt is raised on the asking tool's thread, which carries that agent's turn binding."""
    from agent.subagent_lifecycle import get_active_subagent_parent
    sid = getattr(get_active_subagent_parent(), "_subagent_id", None)
    return sid if isinstance(sid, str) and sid else None


# ── HTTP helpers ──────────────────────────────────────────────────────────────────────────────────

def _err(api_server, message: str, code: str, status: int) -> web.Response:
    body = dict(api_server._openai_error(message, code=code))
    body.setdefault("code", code)  # flat code too: the link reads either shape
    body.setdefault("message", message)
    return web.json_response(body, status=status)


def _accepted(**fields: Any) -> web.Response:
    return web.json_response({"object": "hermes.run.subagents", "status": "accepted", **fields}, status=202)


def _authority_root(adapter, run_id: str) -> Any:
    """The adopted agent of an authority-admitted run (no ``_active_run_agents`` entry), or None."""
    if getattr(getattr(adapter, "gateway_runner", None), "session_authority", None) is None:
        return None
    try:
        from gateway.platforms.api_server_authority_runs import run_admission
        owned = run_admission(adapter, run_id)
    except Exception:  # health: allow BLE001 -- unknown admission state answers "not running"
        logger.debug("subagents: admission lookup failed for %s", run_id, exc_info=True)
        return None
    if not owned:
        return None
    authority, row = owned
    generation, agent = getattr(authority, "adopted", {}).get(row["target_session_id"], (None, None))
    return agent if generation == row["generation"] else None


def _live_root(adapter, request, api_server) -> tuple[Optional[str], Any, Optional[web.Response]]:
    """Authenticate + owner-check the run, and return ``(run_id, root_agent, error)``."""
    from gateway.platforms.api_server_runs import TERMINAL_STATUSES, _load_owned_run
    run_id, status, agent, _task, err = _load_owned_run(
        adapter, request, _api_server=api_server, permission=None, active_fallback=True)
    if err is not None:
        return run_id, None, err
    if run_id in getattr(adapter, "_stopping_run_ids", ()) or (status or {}).get("status") in TERMINAL_STATUSES:
        return run_id, None, _err(api_server, f"Run is not running: {run_id}", "not_running", 409)
    root = agent if agent is not None else _authority_root(adapter, run_id)
    if root is None:
        return run_id, None, _err(api_server, f"Run is not active in this gateway process: {run_id}",
                                  "not_running", 409)
    return run_id, root, None


def _owned_records(root) -> list[dict[str, Any]]:
    from tools.delegate_tool_registry import _active_subagents, _active_subagents_lock, _owns_subagent_record
    with _active_subagents_lock:
        records = list(_active_subagents.values())
    return [r for r in records if _owns_subagent_record(r, root)]


def _resolve(adapter, request, api_server):
    """``(run_id, root, sid, live_record, book_row, error)`` for the ``{sid}`` routes."""
    run_id, root, err = _live_root(adapter, request, api_server)
    sid = request.match_info.get("sid", "")
    if err is not None:
        return run_id, root, sid, None, None, err
    if not _ID_RE.match(sid):
        return run_id, root, sid, None, None, _err(api_server, "Invalid subagent id.", "invalid_agent_id", 400)
    record = next((r for r in _owned_records(root) if r.get("subagent_id") == sid), None)
    row = _book_row(run_id, sid)
    if record is None and row is None:
        return run_id, root, sid, None, None, _err(api_server, f"Unknown subagent: {sid}", "agent_not_found", 404)
    if record is None:
        return run_id, root, sid, None, row, _err(api_server, f"Subagent already finished: {sid}", "agent_finished", 409)
    return run_id, root, sid, record, row, None


def _listing(run_id: str, root) -> dict[str, Any]:
    from tools.delegate_tool_pause import is_run_paused, pause_state
    rows: dict[str, dict[str, Any]] = {}
    with _lock:
        book = _books.get(run_id) or {}
        for sid, row in book.items():
            rows[sid] = {**row, "accepting_steer": False, "paused": False}
    for record in _owned_records(root):
        sid = str(record.get("subagent_id") or "")
        if not sid:
            continue
        held = pause_state(sid, record.get("agent"))
        base = rows.get(sid, {})
        rows[sid] = {
            **base,
            **{k: record.get(k) for k in ("subagent_id", "parent_id", "depth", "goal", "model", "started_at",
                                          "tool_count", "last_tool") if record.get(k) is not None},
            "status": held or (base.get("status") if base.get("status") in ("waiting", "queued") else "running"),
            "accepting_steer": bool(record.get("accepting_steer", False)),
            "paused": held is not None,
            **meta_for(sid),
        }
    out = []
    for row in rows.values():
        row.setdefault("role", "leaf")
        row.setdefault("name", "")
        row.setdefault("user_spawned", False)
        row.pop("ended_at", None)
        out.append(row)
    out.sort(key=lambda r: (r.get("started_at") or float("inf"), r.get("subagent_id") or ""))
    return {"object": "hermes.run.subagents", "run_id": run_id, "subagents": out, "all_paused": is_run_paused(root)}


# ── handlers ──────────────────────────────────────────────────────────────────────────────────────

async def handle_list(adapter, request, *, _api_server):
    run_id, root, err = _live_root(adapter, request, _api_server)
    if err is not None:
        return err
    return web.json_response(_listing(run_id, root))


def _text_field(body: dict, name: str, limit: int) -> tuple[Optional[str], Optional[str]]:
    """``(value, error_code)``: stripped string or None; error when not a string or over ``limit`` chars."""
    value = body.get(name)
    if value is None:
        return None, None
    if not isinstance(value, str) or len(value) > limit:
        return None, f"invalid_{name}"
    value = value.strip()
    return value or None, None


def _parse_spawn(body: Any) -> tuple[dict[str, Any], Optional[str]]:
    if not isinstance(body, dict):
        return {}, "invalid_body"
    parsed: dict[str, Any] = {}
    for name, limit in (("goal", _MAX_GOAL_CHARS), ("name", _MAX_NAME_CHARS), ("role", _MAX_ROLE_CHARS),
                        ("context", _MAX_CONTEXT_CHARS), ("model", 128), ("retry_of", 128)):
        parsed[name], code = _text_field(body, name, limit)
        if code:
            return {}, code
    if parsed["model"] is not None and not _MODEL_RE.match(parsed["model"]):
        return {}, "invalid_model"
    if parsed["retry_of"] is not None and not _ID_RE.match(parsed["retry_of"]):
        return {}, "invalid_retry_of"
    return parsed, None


def _launch_child(root, *, goal: str, context: Optional[str], role: str, model: Optional[str]):
    """Build and start one child of ``root`` with the lifecycle builder; ``(subagent_id, model, future, record)``.
    Runs on a worker thread (child construction is blocking)."""
    from agent.subagent_lifecycle import _REGISTRY, SubagentLaunchRequest, SubagentLifecycleService
    service = SubagentLifecycleService(lambda: root)
    handle = service.launch(SubagentLaunchRequest(
        goal=goal, context=context, role="orchestrator" if role == "orchestrator" else "leaf", model=model))
    with _REGISTRY.lock:
        record = _REGISTRY.records.get(handle.subagent_id)
    return handle.subagent_id, handle.model, getattr(record, "future", None), record


def _feed_root_on_finish(adapter, run_id: str, root, sid: str, name: str, future, record) -> None:
    """When a panel-started child finishes, hand its summary to the root agent so the final answer can merge
    it. Only while the run is still live: a late steer would land in nobody's turn."""
    if future is None:
        return

    def _done(_fut) -> None:
        result = getattr(record, "result", None)
        if result is None:
            return
        state = str(getattr(getattr(result, "terminal_state", None), "value", "") or "")
        text = (getattr(result, "summary", None) or getattr(result, "error_message", None) or "").strip()
        verb = {"SUCCEEDED": "finished", "FAILED": "failed", "INTERRUPTED": "was stopped",
                "CANCELLED": "was stopped"}.get(state, "ended")
        if run_id not in getattr(adapter, "_active_run_agents", {}) and _authority_root(adapter, run_id) is not root:
            return
        note = f"[Synus] {name or sid} {verb}: {text}" if text else f"[Synus] {name or sid} {verb}."
        try:
            root.steer(note[:_MAX_ROOT_NOTE_CHARS])
        except Exception:  # health: allow BLE001 -- the summary still reaches the panel via subagent.complete
            logger.debug("subagents: root steer for %s failed", sid, exc_info=True)

    future.add_done_callback(_done)


def _live_direct_children(root) -> int:
    return sum(1 for r in _owned_records(root) if not r.get("parent_id"))


async def handle_spawn(adapter, request, *, _api_server):
    run_id, root, err = _live_root(adapter, request, _api_server)
    if err is not None:
        return err
    body, err = await adapter._read_json_body(request)
    if err:
        return err
    parsed, code = _parse_spawn(body)
    if code:
        return _err(_api_server, f"Invalid spawn request ({code}).", code, 400)
    retry_of = parsed["retry_of"]
    goal = parsed["goal"]
    if retry_of:
        live = next((r for r in _owned_records(root) if r.get("subagent_id") == retry_of), None)
        if live is not None:
            return _err(_api_server, f"Subagent is still running: {retry_of}", "agent_running", 409)
        old = _book_row(run_id, retry_of)
        if old is None:
            return _err(_api_server, f"Unknown subagent: {retry_of}", "agent_not_found", 404)
        goal = goal or str(old.get("goal") or "").strip() or None
        parsed["role"] = parsed["role"] or old.get("role")
        parsed["name"] = parsed["name"] or old.get("name")
    if not goal:
        return _err(_api_server, "Missing non-empty 'goal'.", "invalid_goal", 400)
    from tools.delegate_tool_config import _get_max_concurrent_children
    if _live_direct_children(root) >= _get_max_concurrent_children():
        return _err(_api_server, "Too many subagents are running for this run.", "limit", 409)
    role = parsed["role"] or "leaf"
    from agent.subagent_lifecycle import SubagentLifecycleError
    try:
        sid, model, future, record = await asyncio.to_thread(
            _launch_child, root, goal=goal, context=parsed["context"], role=role, model=parsed["model"])
    except SubagentLifecycleError as exc:
        return _err(_api_server, str(exc)[:200], "invalid_spawn", 400)
    except Exception as exc:  # health: allow BLE001 -- a failed build is reported, never crashes the listener
        logger.exception("[api_server] subagent spawn failed for run %s", run_id)
        return _err(_api_server, _api_server._redact_api_error_text(exc)[:200], "spawn_failed", 500)
    name = parsed["name"] or ""
    meta = {"name": name, "role": role, "user_spawned": True, "retry_of": retry_of}
    _remember_meta(sid, meta)
    _note(run_id, "subagent.spawn_requested", None, {"subagent_id": sid, "goal": goal, "model": model, "depth": 0})
    _feed_root_on_finish(adapter, run_id, root, sid, name, future, record)
    from tools.delegate_tool_pause import emit_extra, is_run_paused
    # The child may already have emitted subagent.start before its metadata was known: one update carries it.
    emit_extra(sid, "subagent.update", agent=getattr(record, "agent", None) or None,
               status="queued" if is_run_paused(root) else None, goal=goal, model=model, **meta)
    return web.json_response({"object": "hermes.run.subagent", "subagent_id": sid, "goal": goal,
                              "model": model or "", "role": role, "name": name}, status=202)


async def handle_steer(adapter, request, *, _api_server):
    run_id, _root, sid, record, _row, err = _resolve(adapter, request, _api_server)
    if err is not None:
        return err
    body, err = await adapter._read_json_body(request)
    if err:
        return err
    raw = (body or {}).get("input") or (body or {}).get("text") or (body or {}).get("message") or ""
    text = raw.strip() if isinstance(raw, str) else ""
    if not text or len(text.encode("utf-8")) > _MAX_STEER_BYTES:
        return _err(_api_server, "Steer text must be 1..16384 bytes.", "invalid_text", 400)
    from tools.delegate_tool_registry import steer_subagent
    queued = steer_subagent(sid, text)
    return web.json_response({"object": "hermes.run.subagent.steer", "subagent_id": sid,
                              "status": "queued" if queued else "rejected"})


async def handle_pause(adapter, request, *, _api_server):
    run_id, _root, sid, _record, _row, err = _resolve(adapter, request, _api_server)
    if err is not None:
        return err
    from tools.delegate_tool_pause import set_paused
    set_paused(sid, True)
    return _accepted(subagent_id=sid, paused=True)


async def handle_resume(adapter, request, *, _api_server):
    run_id, _root, sid, _record, _row, err = _resolve(adapter, request, _api_server)
    if err is not None:
        return err
    from tools.delegate_tool_pause import set_paused
    set_paused(sid, False)
    return _accepted(subagent_id=sid, paused=False)


def _stop(sid: str) -> bool:
    from tools.delegate_tool_pause import set_paused
    from tools.delegate_tool_registry import interrupt_subagent
    # Interrupt first, then wake the gate: a gate woken before the flag is set would report a
    # "running" blip on the way out instead of leaving the outcome to subagent.complete.
    interrupted = interrupt_subagent(sid)
    set_paused(sid, False)
    return interrupted


async def handle_stop(adapter, request, *, _api_server):
    run_id, _root, sid, _record, _row, err = _resolve(adapter, request, _api_server)
    if err is not None:
        return err
    return _accepted(subagent_id=sid, interrupted=_stop(sid))


async def _handle_all(adapter, request, verb: str, *, _api_server):
    run_id, root, err = _live_root(adapter, request, _api_server)
    if err is not None:
        return err
    from tools.delegate_tool_pause import clear, set_run_paused
    sids = [str(r.get("subagent_id")) for r in _owned_records(root) if r.get("subagent_id")]
    if verb == "stop":
        stopped = [sid for sid in sids if _stop(sid)]
        return _accepted(subagents=stopped)
    set_run_paused(root, verb == "pause")
    for sid in sids:
        clear(sid)  # every child follows the run-wide flag now
    return _accepted(subagents=sids, all_paused=verb == "pause")


async def handle_pause_all(adapter, request, *, _api_server):
    return await _handle_all(adapter, request, "pause", _api_server=_api_server)


async def handle_resume_all(adapter, request, *, _api_server):
    return await _handle_all(adapter, request, "resume", _api_server=_api_server)


async def handle_stop_all(adapter, request, *, _api_server):
    return await _handle_all(adapter, request, "stop", _api_server=_api_server)


def _bound(adapter, handler):
    async def _route(request: web.Request) -> web.StreamResponse:
        return await handler(adapter, request, _api_server=sys.modules["gateway.platforms.api_server"])
    _route.__name__ = handler.__name__
    return _route


def http_routes(adapter) -> list[tuple[str, str, Any]]:
    """Route rows for ``api_server_runs._http_routes`` (mirrored under ``/p/{profile}`` by ``connect``).
    The ``*-all`` rows have one segment after ``subagents`` and never collide with ``{sid}/<verb>``."""
    base = "/v1/runs/{run_id}/subagents"
    return [
        ("GET", base, _bound(adapter, handle_list)),
        ("POST", base, _bound(adapter, handle_spawn)),
        ("POST", base + "/pause-all", _bound(adapter, handle_pause_all)),
        ("POST", base + "/resume-all", _bound(adapter, handle_resume_all)),
        ("POST", base + "/stop-all", _bound(adapter, handle_stop_all)),
        ("POST", base + "/{sid}/steer", _bound(adapter, handle_steer)),
        ("POST", base + "/{sid}/pause", _bound(adapter, handle_pause)),
        ("POST", base + "/{sid}/resume", _bound(adapter, handle_resume)),
        ("POST", base + "/{sid}/stop", _bound(adapter, handle_stop)),
    ]
