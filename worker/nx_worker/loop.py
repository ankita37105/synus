"""24/7 supervisor loop: poll hub for sub-agent tasks, run them, post results."""
from __future__ import annotations

import asyncio
import logging
import random
import signal
import json
import sys
import time
from typing import Any

from . import tools as nx_tools
from .tools import cron as nx_cron
from .client import AuthError, HubClient, HubError, Task
from .config import Config, ConfigError

log = logging.getLogger("nx_worker.loop")

# Flush streamed text to the hub in batches to keep event volume low.
_FLUSH_CHARS = 400
_FLUSH_SECONDS = 1.0
# Max model <-> tool round trips per task (guards against runaway tool loops).
_MAX_STEPS = 8
_MAX_TOOL_RESULT_CHARS = 8000


class Backoff:
    """Exponential backoff with jitter."""

    def __init__(self, minimum: float, maximum: float):
        self._min = minimum
        self._max = maximum
        self._n = 0

    def reset(self) -> None:
        self._n = 0

    def next_delay(self) -> float:
        ceiling = min(self._max, self._min * (2**self._n))
        self._n += 1
        return random.uniform(ceiling / 2, ceiling)


class Worker:
    def __init__(self, cfg: Config, client: HubClient | None = None):
        self.cfg = cfg
        self.client = client or HubClient(cfg)
        self._stop = asyncio.Event()
        self._sem = asyncio.Semaphore(cfg.max_concurrency)
        self._tasks: set[asyncio.Task[None]] = set()

    def request_stop(self) -> None:
        if not self._stop.is_set():
            log.info("shutdown requested")
            self._stop.set()

    async def _sleep(self, seconds: float) -> None:
        """Sleep that wakes immediately on shutdown."""
        try:
            await asyncio.wait_for(self._stop.wait(), timeout=seconds)
        except asyncio.TimeoutError:
            pass

    # ---- task execution ----

    async def _execute(self, task: Task) -> None:
        """Run one sub-agent task: stream the model, forward deltas, post a final result."""
        log.info("task %s started (thread=%s)", task.id, task.thread_id)
        messages: list[dict[str, Any]] = list(task.context)
        messages.append({"role": "user", "content": task.goal})
        parts: list[str] = []
        pending = ""
        clock = asyncio.get_running_loop().time
        last_flush = clock()
        specs = nx_tools.tool_specs()

        async def flush() -> None:
            nonlocal pending, last_flush
            if pending:
                text, pending = pending, ""
                await self.client.post_event(task, "subagent_delta", {"text": text})
            last_flush = clock()

        try:
            await self.client.post_event(task, "status", {"state": "running"})
            async with asyncio.timeout(self.cfg.task_timeout_s):
                for _step in range(_MAX_STEPS):
                    step_text: list[str] = []
                    calls: list[dict[str, str]] = []
                    async for kind, value in self.client.stream_chat_events(
                        messages, task.model, specs
                    ):
                        if kind == "text":
                            parts.append(value)
                            step_text.append(value)
                            pending += value
                            if len(pending) >= _FLUSH_CHARS or clock() - last_flush >= _FLUSH_SECONDS:
                                await flush()
                        elif kind == "tool_calls":
                            calls = value
                    await flush()
                    if not calls:
                        break
                    messages.append(
                        {
                            "role": "assistant",
                            "content": "".join(step_text) or None,
                            "tool_calls": [
                                {
                                    "id": c["id"] or f"call_{i}",
                                    "type": "function",
                                    "function": {"name": c["name"], "arguments": c["arguments"] or "{}"},
                                }
                                for i, c in enumerate(calls)
                            ],
                        }
                    )
                    for i, c in enumerate(calls):
                        out = await self._run_tool(task, c)
                        messages.append(
                            {"role": "tool", "tool_call_id": c["id"] or f"call_{i}", "content": out}
                        )
                else:
                    log.warning("task %s hit the %d-step tool limit", task.id, _MAX_STEPS)
            result = "".join(parts)
            await self.client.post_event(task, "status", {"state": "done", "result": result})
            log.info("task %s done (%d chars)", task.id, len(result))
        except asyncio.CancelledError:
            await self._report_failure(task, "worker shutting down", shield=True)
            raise
        except TimeoutError:
            await self._report_failure(task, f"timed out after {self.cfg.task_timeout_s:.0f}s")
        except AuthError:
            raise
        except HubError as exc:
            await self._report_failure(task, str(exc))
        except Exception as exc:  # noqa: BLE001 - a task must never kill the supervisor
            log.exception("task %s crashed", task.id)
            await self._report_failure(task, f"worker error: {exc!r}")

    async def _run_tool(self, task: Task, call: dict[str, str]) -> str:
        """Dispatch one model-requested tool call via tools.dispatch; returns JSON text."""
        name = call["name"]
        try:
            args = json.loads(call["arguments"] or "{}")
            if not isinstance(args, dict):
                raise ValueError("arguments must be a JSON object")
        except ValueError as exc:
            result: dict[str, Any] = {"ok": False, "error": f"bad tool arguments: {exc}"}
        else:
            result = await nx_tools.dispatch(name, args)
        text = json.dumps(result, default=str)
        if len(text) > _MAX_TOOL_RESULT_CHARS:
            text = json.dumps(
                {"ok": result.get("ok", False), "truncated": True,
                 "preview": text[:_MAX_TOOL_RESULT_CHARS]}
            )
        try:
            await self.client.post_event(
                task, "tool_call", {"name": name, "ok": bool(result.get("ok")),
                                     "error": result.get("error")}
            )
        except HubError as exc:  # progress event only; never fail the task over it
            log.warning("could not post tool_call event: %s", exc)
        return text

    # ---- cron ----

    async def _run_cron_job(self, job: dict[str, Any]) -> None:
        """Task runner for cron.set_task_runner: execute a scheduled job as a sub-agent task."""
        spec = job.get("task") or {}
        task = Task.from_json(
            {
                "id": f"cron-{job.get('job_id', '')}-{int(time.time())}",
                "thread_id": spec.get("thread_id", ""),
                "goal": spec.get("goal") or spec.get("prompt") or job.get("name", ""),
                "model": spec.get("model", ""),
                "node_id": spec.get("node_id", ""),
                "context": spec.get("context") or [],
            }
        )
        await self._sem.acquire()
        cur = asyncio.current_task()
        if cur is not None:
            self._tasks.add(cur)
        try:
            await self._execute(task)
        except AuthError:
            log.error("auth lost while running cron task %s", task.id)
        finally:
            if cur is not None:
                self._tasks.discard(cur)
            self._sem.release()

    async def _report_failure(self, task: Task, reason: str, shield: bool = False) -> None:
        log.warning("task %s failed: %s", task.id, reason)
        coro = self.client.post_event(task, "status", {"state": "failed", "error": reason})
        try:
            if shield:
                await asyncio.wait_for(asyncio.shield(coro), timeout=5.0)
            else:
                await coro
        except (HubError, asyncio.TimeoutError, asyncio.CancelledError) as exc:
            log.error("could not report failure for task %s: %r", task.id, exc)

    async def _run_task(self, task: Task) -> None:
        try:
            await self._execute(task)
        except AuthError:
            log.error("auth lost while running task %s", task.id)
        finally:
            self._sem.release()

    # ---- background heartbeat ----

    async def _heartbeat_loop(self) -> None:
        backoff = Backoff(self.cfg.backoff_min_s, self.cfg.backoff_max_s)
        while not self._stop.is_set():
            try:
                await self.client.heartbeat(len(self._tasks))
                backoff.reset()
                await self._sleep(self.cfg.heartbeat_s)
            except AuthError:
                await self._sleep(self.cfg.heartbeat_s)
            except HubError as exc:
                delay = backoff.next_delay()
                log.warning("heartbeat failed (%s); retry in %.1fs", exc, delay)
                await self._sleep(delay)

    # ---- main loop ----

    async def run(self) -> int:
        """Run until stopped. Returns a process exit code."""
        backoff = Backoff(self.cfg.backoff_min_s, self.cfg.backoff_max_s)
        hb = asyncio.create_task(self._heartbeat_loop(), name="heartbeat")
        exit_code = 0
        nx_cron.set_task_runner(self._run_cron_job)
        try:
            await nx_cron.start()
        except Exception:  # noqa: BLE001 - cron is optional; the worker still serves hub tasks
            log.exception("cron scheduler failed to start; scheduled jobs disabled")
        try:
            while not self._stop.is_set():
                # Wait for a free slot before claiming, so we never hold unstarted work.
                await self._sem.acquire()
                if self._stop.is_set():
                    self._sem.release()
                    break
                started = False
                idle = False
                try:
                    task = await self._claim_or_stop()
                    if task is not None:
                        started = True
                        t = asyncio.create_task(self._run_task(task), name=f"task-{task.id}")
                        self._tasks.add(t)
                        t.add_done_callback(self._tasks.discard)
                    else:
                        idle = True
                    backoff.reset()
                except AuthError as exc:
                    log.error("authentication failed: %s", exc)
                    exit_code = 2
                    self.request_stop()
                except HubError as exc:
                    delay = backoff.next_delay()
                    log.warning("hub error: %s; retry in %.1fs", exc, delay)
                    await self._sleep(delay)
                except Exception:  # noqa: BLE001 - supervisor must survive anything
                    delay = backoff.next_delay()
                    log.exception("unexpected supervisor error; retry in %.1fs", delay)
                    await self._sleep(delay)
                finally:
                    if not started:
                        self._sem.release()
                if idle and not self._stop.is_set():
                    # Guard against a hot loop when the hub answers instantly with no work.
                    await self._sleep(0.2 if self.cfg.poll_wait_s > 0 else 1.0)
        finally:
            await nx_cron.shutdown()
            await self._drain()
            hb.cancel()
            await asyncio.gather(hb, return_exceptions=True)
            await self.client.aclose()
        return exit_code

    async def _claim_or_stop(self) -> Task | None:
        """claim_task() that is abandoned promptly if shutdown is requested mid-poll."""
        claim = asyncio.create_task(self.client.claim_task())
        stop = asyncio.create_task(self._stop.wait())
        try:
            done, _ = await asyncio.wait({claim, stop}, return_when=asyncio.FIRST_COMPLETED)
            if claim in done:
                return claim.result()
            return None
        finally:
            for t in (claim, stop):
                if not t.done():
                    t.cancel()
            await asyncio.gather(claim, stop, return_exceptions=True)

    async def _drain(self) -> None:
        if not self._tasks:
            return
        log.info(
            "waiting up to %.0fs for %d running task(s)",
            self.cfg.shutdown_grace_s,
            len(self._tasks),
        )
        _, pending = await asyncio.wait(set(self._tasks), timeout=self.cfg.shutdown_grace_s)
        for t in pending:
            t.cancel()
        if pending:
            await asyncio.gather(*pending, return_exceptions=True)


def _install_signals(loop: asyncio.AbstractEventLoop, worker: Worker) -> None:
    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(sig, worker.request_stop)
        except NotImplementedError:  # Windows event loops
            signal.signal(sig, lambda *_: loop.call_soon_threadsafe(worker.request_stop))


async def amain(cfg: Config | None = None) -> int:
    try:
        cfg = cfg or Config.from_env()
    except ConfigError as exc:
        print(f"nx-worker configuration error: {exc}", file=sys.stderr)
        return 78  # EX_CONFIG
    logging.basicConfig(
        level=getattr(logging, cfg.log_level, logging.INFO),
        format="%(asctime)s %(levelname)s %(name)s: %(message)s",
    )
    worker = Worker(cfg)
    _install_signals(asyncio.get_running_loop(), worker)
    log.info("nx-worker %r starting against %s", cfg.worker_name, cfg.hub_url)
    code = await worker.run()
    log.info("nx-worker stopped (exit=%d)", code)
    return code


def main() -> None:
    try:
        code = asyncio.run(amain())
    except KeyboardInterrupt:
        code = 130
    sys.exit(code)
