"""Synus bot rules on the node (Phase 4): a BEST-EFFORT ``pre_tool_call`` hook.

Before a side-effect tool runs, the hook asks the hub whether the bot's rules allow it:

    POST {hub}/api/node/review  {tool, args, summary, task_id?}  ->  {action: allow|block|ask, message}

- ``block``: the call is vetoed with the hub's message (the standard ``{"action": "block", "message"}``
  directive of ``hermes_cli.plugins``); the model sees it as the tool result.
- ``allow`` / ``ask``: the hook returns ``None`` and Hermes' normal approvals carry on unchanged (the hook
  never auto-approves anything).

This is best effort by design. Hard enforcement lives on the hub (connector calls) and in the
``approvals.deny`` floor the hub compiles from the block lists. The hook FAILS OPEN on every problem: no
hub route for the run, timeout (2 s total budget), network error, non-200, a reply it cannot read, or an
older hub without the route (404, remembered for the process per hub origin so it is asked only once).

Read-only tools never reach the hub: only the classes in :func:`is_side_effect` are reviewed. Tools of
the hub's own connector MCP server (``mcp__synus*``) are skipped too: the hub already decides those.

Hub origin + auth: the same per-run route the memory provider uses (``tools/synus_memory.py``).
"""

from __future__ import annotations

import json
import logging
import re
import threading
import urllib.error
import urllib.request
from typing import Any, Optional

logger = logging.getLogger(__name__)

REVIEW_PATH = "/api/node/review"
BUDGET_SECONDS = 2.0
MAX_ARG_CHARS = 2000      # per string argument sent to the hub
MAX_BODY_BYTES = 16_000   # whole request body
MAX_SUMMARY = 300
MAX_MESSAGE = 500

# Hub origins that answered 404 for REVIEW_PATH (an older hub): never asked again in this process.
_NO_REVIEW: set[str] = set()
_NO_REVIEW_LOCK = threading.Lock()

# ---------------------------------------------------------------------------------------------- classifier

# Tools that always have side effects: shell / code execution and outbound messages.
EXEC_TOOLS = frozenset({"terminal", "execute_code"})
MESSAGE_TOOLS = frozenset({"send_message"})
# Browser tools: reviewed only when the call looks like it submits, sends or buys something.
BROWSER_TOOLS = frozenset({"browser_exec", "browser_cdp"})
_BROWSER_SUBMIT = re.compile(
    r"(?i)(\.submit\b|requestSubmit|\bsubmit\b|\.click\s*\(|\bclick\s*\(|dispatchMouseEvent|"
    r"dispatchKeyEvent|press\s*\(\s*['\"](?:Enter|Return)|['\"]Enter['\"]|\bsend\b|\bpublish\b|"
    r"\bpurchase\b|\bcheckout\b|\bpay\b|\bdelete\b|method\s*[:=]\s*['\"](?:POST|PUT|PATCH|DELETE))")
# MCP tool names whose words say they change something.
MCP_PREFIX = "mcp__"
HUB_MCP_PREFIX = "mcp__synus"  # the hub's own connector server: decided on the hub already
_MCP_VERBS = frozenset({
    "send", "publish", "post", "pay", "payment", "charge", "transfer", "refund", "purchase", "buy", "order",
    "delete", "remove", "destroy", "drop", "purge", "merge", "create", "update", "edit", "write", "upload",
    "push", "deploy", "approve", "close", "archive", "cancel", "invite", "reply", "comment", "submit",
    "insert", "upsert", "put", "patch", "move", "rename", "set", "add", "execute", "exec", "run",
})
_WORDS = re.compile(r"[A-Z]?[a-z]+|[A-Z]+(?![a-z])|\d+")


def _mcp_words(name: str) -> list[str]:
    remote = name.split("__", 2)[-1] if name.count("__") >= 2 else name[len(MCP_PREFIX):]
    return [w.lower() for w in _WORDS.findall(remote)]


def is_side_effect(tool_name: str, args: Optional[dict] = None) -> bool:
    """True when the call should be reviewed by the hub. Read-only tools are always False."""
    name = str(tool_name or "")
    if name in EXEC_TOOLS or name in MESSAGE_TOOLS:
        return True
    if name in BROWSER_TOOLS:
        try:
            text = json.dumps(args or {}, ensure_ascii=False, default=str)
        except (TypeError, ValueError):
            return False
        return bool(_BROWSER_SUBMIT.search(text))
    if name.startswith(MCP_PREFIX):
        if name.startswith(HUB_MCP_PREFIX):
            return False
        return any(w in _MCP_VERBS for w in _mcp_words(name))
    return False


# ---------------------------------------------------------------------------------------------- request

def _clip(value: Any, limit: int) -> str:
    s = str(value or "")
    return s if len(s) <= limit else s[: limit - 1] + "…"


def _clip_args(value: Any, depth: int = 0) -> Any:
    if depth > 4:
        return "…"
    if isinstance(value, str):
        return _clip(value, MAX_ARG_CHARS)
    if isinstance(value, dict):
        return {str(k)[:64]: _clip_args(v, depth + 1) for k, v in list(value.items())[:40]}
    if isinstance(value, (list, tuple)):
        return [_clip_args(v, depth + 1) for v in list(value)[:40]]
    if value is None or isinstance(value, (bool, int, float)):
        return value
    return _clip(value, 200)


def summarize(tool_name: str, args: Optional[dict]) -> str:
    """One line for the review log: the command, the code's first line, the message target, ..."""
    a = args if isinstance(args, dict) else {}
    if tool_name == "terminal":
        text = a.get("command")
    elif tool_name == "execute_code":
        text = next((ln for ln in str(a.get("code") or "").splitlines() if ln.strip()), "")
    elif tool_name == "send_message":
        target = a.get("target") or a.get("chat_id") or a.get("platform") or ""
        text = f"to {target}: {a.get('message') or a.get('text') or ''}" if target else (a.get("message") or "")
    else:
        try:
            text = tool_name + " " + json.dumps(a, ensure_ascii=False, default=str)
        except (TypeError, ValueError):
            text = tool_name
    return _clip(" ".join(str(text or tool_name).split()), MAX_SUMMARY)


def _body(tool_name: str, args: Optional[dict], task_id: str) -> bytes:
    body: dict[str, Any] = {"tool": tool_name, "args": _clip_args(args or {}), "summary": summarize(tool_name, args)}
    if task_id:
        body["task_id"] = task_id
    raw = json.dumps(body, ensure_ascii=False, default=str).encode("utf-8")
    if len(raw) > MAX_BODY_BYTES:
        body["args"] = {"_truncated": True}
        raw = json.dumps(body, ensure_ascii=False, default=str).encode("utf-8")
    return raw


def _post(auth: Any, data: bytes, timeout: float) -> tuple[int, Optional[dict]]:
    """(HTTP status, parsed JSON object or None). Status 0 on any transport error."""
    from tools import synus_memory as sm

    req = urllib.request.Request(auth.origin + REVIEW_PATH, data=data, method="POST", headers={
        "Authorization": "Bearer " + auth.token, "Accept": "application/json", "Content-Type": "application/json"})
    opener = urllib.request.build_opener(sm._NoRedirect)  # never re-send the bearer elsewhere
    try:
        with opener.open(req, timeout=timeout) as resp:
            status, raw = resp.status, resp.read(64_000)
    except urllib.error.HTTPError as exc:
        return exc.code, None
    except Exception as exc:  # timeouts, refused connections, TLS, ...
        logger.debug("synus review: request failed: %s", exc)
        return 0, None
    try:
        parsed = json.loads(raw.decode("utf-8") or "{}")
    except ValueError:
        return status, None
    return status, parsed if isinstance(parsed, dict) else None


def review(tool_name: str, args: Optional[dict], auth: Any, task_id: str = "",
           budget: float = BUDGET_SECONDS) -> Optional[dict]:
    """Ask the hub; returns the block directive or None (allow / ask / any failure). Never raises."""
    if auth is None:
        return None
    with _NO_REVIEW_LOCK:
        if auth.origin in _NO_REVIEW:
            return None
    try:
        data = _body(tool_name, args, task_id)
    except Exception:
        return None
    out: dict[str, Any] = {}

    def _work() -> None:
        out["reply"] = _post(auth, data, budget)

    # The thread bounds the whole exchange (DNS + connect + read) to the budget, whatever urllib does.
    worker = threading.Thread(target=_work, name="synus-review", daemon=True)
    worker.start()
    worker.join(budget)
    if "reply" not in out:
        logger.debug("synus review: no answer within %.1fs (fail open)", budget)
        return None
    status, reply = out["reply"]
    if status == 404:
        with _NO_REVIEW_LOCK:
            _NO_REVIEW.add(auth.origin)
        return None
    if status != 200 or not reply:
        return None
    if str(reply.get("action") or "").strip().lower() != "block":
        return None
    from tools import synus_memory as sm

    message = " ".join(sm.clean_text(reply.get("message")).split())
    message = _clip(message, MAX_MESSAGE) if message else "this bot's rules do not allow it"
    return {"action": "block", "message": f"Blocked by your Synus rules for this bot: {message}"}


# ---------------------------------------------------------------------------------------------- hook

def pre_tool_call(tool_name: str = "", args: Optional[dict] = None, **_kwargs: Any) -> Optional[dict]:
    """``pre_tool_call`` callback (best effort, fails open)."""
    try:
        if not is_side_effect(tool_name, args):
            return None
        from tools import synus_memory as sm

        chain = sm.agent_chain()
        ids = sm.run_ids(chain)
        auth = sm.resolve_auth(chain, ids)
        return review(tool_name, args, auth, ids.task_id)
    except Exception:
        logger.debug("synus review hook failed (fail open)", exc_info=True)
        return None


def register_hooks(ctx: Any) -> None:
    """Register the hook on a plugin context; a failure never costs the memory provider."""
    try:
        ctx.register_hook("pre_tool_call", pre_tool_call)
    except Exception:
        logger.debug("synus review hook not registered", exc_info=True)


def _reset_cache_for_tests() -> None:
    with _NO_REVIEW_LOCK:
        _NO_REVIEW.clear()
