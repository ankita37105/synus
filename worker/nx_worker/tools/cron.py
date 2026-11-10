"""APScheduler-backed scheduled jobs that fire worker tasks.

Jobs persist in a small SQLite file (``NX_CRON_DB``) so they survive restarts.
When a job fires it calls the registered task runner (set by ``loop.py`` via
``set_task_runner``) with ``{"job_id", "name", "task"}``.
"""
from __future__ import annotations

import asyncio
import json
import logging
import os
import sqlite3
import uuid
from contextlib import closing
from typing import Any, Awaitable, Callable, Dict, List

from . import ToolError, register

log = logging.getLogger("nx_worker.cron")

TaskRunner = Callable[[Dict[str, Any]], Awaitable[Any]]

DB_PATH = os.environ.get("NX_CRON_DB", "nx_cron.db")
MAX_JOBS = int(os.environ.get("NX_CRON_MAX_JOBS", "100"))

_scheduler: Any = None
_runner: TaskRunner | None = None
_bg: set = set()


def set_task_runner(runner: TaskRunner) -> None:
    """Register the coroutine invoked when a job fires."""
    global _runner
    _runner = runner


def _exec(sql: str, params: tuple = ()) -> List[tuple]:
    with closing(sqlite3.connect(DB_PATH)) as conn:
        conn.execute(
            "CREATE TABLE IF NOT EXISTS cron_jobs ("
            "id TEXT PRIMARY KEY, name TEXT, schedule TEXT, task TEXT)"
        )
        rows = conn.execute(sql, params).fetchall()
        conn.commit()
        return rows


def _trigger(schedule: Any):
    from apscheduler.triggers.cron import CronTrigger
    from apscheduler.triggers.interval import IntervalTrigger

    try:
        if isinstance(schedule, str):  # 5-field crontab expression
            return CronTrigger.from_crontab(schedule)
        if isinstance(schedule, dict):
            if "cron" in schedule:
                return CronTrigger.from_crontab(str(schedule["cron"]))
            if "interval_seconds" in schedule:
                secs = int(schedule["interval_seconds"])
                if secs < 10:
                    raise ToolError("interval_seconds must be >= 10")
                return IntervalTrigger(seconds=secs)
    except (ValueError, TypeError) as e:
        raise ToolError(f"invalid schedule: {e}") from e
    raise ToolError("schedule must be a crontab string, {'cron': ...} or {'interval_seconds': N}")


async def _fire(job_id: str, name: str, task: Dict[str, Any]) -> None:
    if _runner is None:
        log.warning("cron job %s fired but no task runner is registered", job_id)
        return
    try:
        await _runner({"job_id": job_id, "name": name, "task": task})
    except Exception:  # noqa: BLE001
        log.exception("cron job %s failed", job_id)


def _add(job_id: str, name: str, schedule: Any, task: Dict[str, Any]) -> None:
    get_scheduler().add_job(
        _fire, _trigger(schedule), args=[job_id, name, task], id=job_id, name=name,
        replace_existing=True, coalesce=True, max_instances=1, misfire_grace_time=60,
    )


def get_scheduler() -> Any:
    """Return the running scheduler, creating it (and restoring jobs) on first use.

    Must be called from within a running event loop.
    """
    global _scheduler
    if _scheduler is None:
        try:
            from apscheduler.schedulers.asyncio import AsyncIOScheduler
        except ImportError as e:
            raise ToolError("apscheduler is not installed (pip install apscheduler)") from e
        _scheduler = AsyncIOScheduler()
        _scheduler.start()
        for jid, name, sch, task in _exec("SELECT id, name, schedule, task FROM cron_jobs"):
            try:
                _add(jid, name, json.loads(sch), json.loads(task))
            except Exception:  # noqa: BLE001
                log.exception("could not restore cron job %s", jid)
    return _scheduler


async def start() -> None:
    """Start the scheduler and restore persisted jobs (call from the worker's main)."""
    get_scheduler()


async def shutdown() -> None:
    global _scheduler
    if _scheduler is not None:
        _scheduler.shutdown(wait=False)
        _scheduler = None


def _describe(job: Any) -> Dict[str, Any]:
    nxt = getattr(job, "next_run_time", None)
    return {"id": job.id, "name": job.name, "trigger": str(job.trigger),
            "next_run": nxt.isoformat() if nxt else None}


@register(
    "cron_schedule",
    "Schedule a recurring worker task. The task payload is run each time the schedule fires.",
    {"type": "object", "properties": {
        "name": {"type": "string"},
        "schedule": {"description": "5-field crontab string, or {'interval_seconds': N}.",
                     "oneOf": [{"type": "string"},
                               {"type": "object", "properties": {
                                   "cron": {"type": "string"},
                                   "interval_seconds": {"type": "integer"}}}]},
        "task": {"type": "object", "description": "Task payload, e.g. {'prompt': '...'}."}},
     "required": ["name", "schedule", "task"]},
)
async def cron_schedule(args: Dict[str, Any]) -> Dict[str, Any]:
    name, schedule, task = args.get("name"), args.get("schedule"), args.get("task")
    if not isinstance(name, str) or not name.strip():
        raise ToolError("'name' is required")
    if not isinstance(task, dict):
        raise ToolError("'task' must be an object")
    sched = get_scheduler()
    if len(sched.get_jobs()) >= MAX_JOBS:
        raise ToolError(f"job limit reached ({MAX_JOBS})")
    job_id = uuid.uuid4().hex[:12]
    _add(job_id, name, schedule, task)
    _exec("INSERT INTO cron_jobs VALUES (?,?,?,?)",
          (job_id, name, json.dumps(schedule), json.dumps(task)))
    return {"job": _describe(sched.get_job(job_id))}


@register("cron_list", "List scheduled jobs.", {"type": "object", "properties": {}})
async def cron_list(args: Dict[str, Any]) -> Dict[str, Any]:
    return {"jobs": [_describe(j) for j in get_scheduler().get_jobs()]}


@register(
    "cron_cancel",
    "Cancel a scheduled job by id.",
    {"type": "object", "properties": {"job_id": {"type": "string"}}, "required": ["job_id"]},
)
async def cron_cancel(args: Dict[str, Any]) -> Dict[str, Any]:
    job_id = args.get("job_id")
    sched = get_scheduler()
    if not isinstance(job_id, str) or sched.get_job(job_id) is None:
        raise ToolError("no such job")
    sched.remove_job(job_id)
    _exec("DELETE FROM cron_jobs WHERE id=?", (job_id,))
    return {"cancelled": job_id}


@register(
    "cron_run_now",
    "Fire a scheduled job immediately, once.",
    {"type": "object", "properties": {"job_id": {"type": "string"}}, "required": ["job_id"]},
)
async def cron_run_now(args: Dict[str, Any]) -> Dict[str, Any]:
    job = get_scheduler().get_job(str(args.get("job_id")))
    if job is None:
        raise ToolError("no such job")
    t = asyncio.create_task(_fire(*job.args))
    _bg.add(t)
    t.add_done_callback(_bg.discard)
    return {"triggered": job.id}
