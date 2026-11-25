"""Synus routines (bot-first plan, Phase 2): the agent's routine_create / routine_list / routine_update tools.

A routine is a hub-scheduled run of this bot (cron schedules with a time zone). The hub owns them; the
tools call the hub's node API with the run's own hub route (``tools/synus_memory.py``: origin from the
hub LLM proxy base URL, the task-scoped ``snl_`` token, never a non-hub key):

    GET   {hub}/api/node/routines        -> {routines:[...]}
    POST  {hub}/api/node/routines        {name, instruction, schedules:[{cron, tz}]} -> 201 routine
    PATCH {hub}/api/node/routines/{id}   {name?, instruction?, schedules?, enabled:false only}

The hub always creates a routine DISABLED and shows the user an Enable choice in the chat; an agent can
pause one (enabled:false) but never turn one on. Everything fails soft: an unreachable hub answers a
clear error the agent can relay.
"""

from __future__ import annotations

import json
import re
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Optional

MAX_NAME = 120
MAX_INSTRUCTION = 8000
MAX_SCHEDULES = 8
MAX_TZ = 64
MAX_LIST = 50
TIMEOUT_SECONDS = 8.0

UNAVAILABLE = ("routines unavailable: the Synus hub could not be reached. Nothing was changed; tell the user "
               "and do not claim a routine exists or changed.")
CREATED_NOTE = ("The routine was created DISABLED. The user now sees an Enable choice in the chat; it only runs "
                "after the user enables it. Do not say it is active or scheduled: tell the user it is ready and "
                "waiting for them to enable it.")

_ID = re.compile(r"^[A-Za-z0-9_.:-]{1,128}$")
_TZ = re.compile(r"^[A-Za-z0-9_+\-/]{1,64}$")
_CRON_FIELD = re.compile(r"^[0-9A-Za-z*/,\-?LW#]{1,64}$")

TOOL_NAMES = ("routine_create", "routine_list", "routine_update")


def _client():
    from tools import synus_memory
    return synus_memory


# --------------------------------------------------------------------------- validation

def check_cron(expr: Any) -> tuple[str, str]:
    """(normalized cron, "") or ("", error). Five fields: minute hour day-of-month month day-of-week."""
    text = " ".join(str(expr or "").split())
    if not text:
        return "", "cron is required (5 fields: minute hour day-of-month month day-of-week, e.g. \"0 8 * * 1-5\")"
    if text.startswith("@"):
        return "", "use a 5-field cron, not a macro like %s (e.g. \"0 8 * * *\" for daily at 08:00)" % text[:20]
    fields = text.split(" ")
    if len(fields) != 5:
        return "", ("cron %r has %d fields; it needs exactly 5 (minute hour day-of-month month day-of-week), "
                    "e.g. \"0 8 * * 1-5\"" % (text[:80], len(fields)))
    if not all(_CRON_FIELD.match(f) for f in fields):
        return "", "cron %r has invalid characters" % text[:80]
    return text, ""


def check_schedules(value: Any) -> tuple[list[dict[str, str]], str]:
    """Normalized [{cron, tz}] or ([], error). Accepts a list of {cron, tz} objects or plain cron strings."""
    if isinstance(value, (str, dict)):
        value = [value]
    if not isinstance(value, list) or not value:
        return [], "schedules must be a non-empty list of {cron, tz}"
    if len(value) > MAX_SCHEDULES:
        return [], "at most %d schedules per routine" % MAX_SCHEDULES
    out: list[dict[str, str]] = []
    for item in value:
        if isinstance(item, str):
            item = {"cron": item}
        if not isinstance(item, dict):
            return [], "each schedule must be an object {cron, tz}"
        cron, err = check_cron(item.get("cron"))
        if err:
            return [], err
        tz = str(item.get("tz") or "").strip() or "UTC"
        if len(tz) > MAX_TZ or not _TZ.match(tz):
            return [], "tz %r is not an IANA time zone name (e.g. Europe/Berlin, America/New_York, UTC)" % tz[:80]
        out.append({"cron": cron, "tz": tz})
    return out, ""


def _text(value: Any, limit: int) -> str:
    return _client().clean_text(value).strip()[:limit]


# --------------------------------------------------------------------------- HTTP

def _request(auth: Any, method: str, path: str, body: Optional[dict] = None) -> Optional[dict]:
    """The hub's JSON reply; {"error": ...} for a hub refusal (4xx); None when the hub is unreachable.

    Same rules as ``synus_memory._request``: the bearer only goes to ``auth.origin`` (taken from the hub
    LLM proxy route) and redirects are refused so it never follows to another host."""
    c = _client()
    data = json.dumps(body).encode("utf-8") if body is not None else None
    req = urllib.request.Request(auth.origin + path, data=data, method=method, headers={
        "Authorization": "Bearer " + auth.token, "Accept": "application/json",
        **({"Content-Type": "application/json"} if data is not None else {}),
    })
    try:
        with urllib.request.build_opener(c._NoRedirect).open(req, timeout=TIMEOUT_SECONDS) as resp:
            raw = resp.read(1_000_000)
        parsed = json.loads(raw.decode("utf-8") or "{}")
        return parsed if isinstance(parsed, dict) else None
    except urllib.error.HTTPError as exc:
        if exc.code >= 500 or exc.code in (301, 302, 303, 307, 308):
            return None
        msg = ""
        try:
            parsed = json.loads(exc.read(64_000).decode("utf-8", "replace") or "{}")
            if isinstance(parsed, dict):
                msg = str(parsed.get("error") or parsed.get("message") or "")
        except Exception:
            pass
        if exc.code == 404 and not msg:
            msg = "not found (unknown routine id, or this hub has no routines yet)"
        return {"error": msg or "HTTP %d" % exc.code, "status": exc.code}
    except Exception:  # unreachable, timeout, bad JSON: fail soft
        return None


def _view(r: Any) -> Optional[dict]:
    """A routine as shown to the model: hub text cleaned, only the fields worth acting on."""
    if not isinstance(r, dict) or not r.get("id"):
        return None
    c = _client()
    scheds = [{"cron": c._clip(s.get("cron"), 64), "tz": c._clip(s.get("tz"), MAX_TZ)}
              for s in (r.get("schedules") or []) if isinstance(s, dict)][:MAX_SCHEDULES]
    out = {
        "id": c._clip(r.get("id"), 128),
        "name": c._clip(r.get("name"), MAX_NAME),
        "instruction": c._clip(r.get("instruction"), 2000),
        "schedules": scheds,
        "enabled": bool(r.get("enabled")),
        "created_by": c._clip(r.get("created_by"), 16),
    }
    for key in ("next_run_at", "last_run_at"):
        if r.get(key):
            out[key] = c._clip(r.get(key), 40)
    return out


def _routine_of(reply: dict) -> dict:
    """The routine in a create/update reply (the routine itself, or wrapped as {"routine": ...})."""
    inner = reply.get("routine")
    return inner if isinstance(inner, dict) else reply


def _ok(data: dict) -> str:
    return json.dumps(data, ensure_ascii=False)


def _fail(message: str) -> str:
    return json.dumps({"error": message}, ensure_ascii=False)


# --------------------------------------------------------------------------- tools

def routine_list(auth: Any, args: dict) -> str:
    reply = _request(auth, "GET", "/api/node/routines") if auth else None
    if reply is None:
        return _fail(UNAVAILABLE)
    if reply.get("error"):
        return _fail("the hub refused: " + _client()._clip(reply.get("error"), 300))
    routines = [v for v in (_view(r) for r in reply.get("routines") or []) if v][:MAX_LIST]
    if not routines:
        return _ok({"routines": [], "result": "This bot has no routines yet."})
    return _ok({"routines": routines,
                "note": "Routines run on the hub's schedule. enabled:false ones wait for the user to enable them."})


def routine_create(auth: Any, args: dict) -> str:
    args = args or {}
    name = _text(args.get("name"), MAX_NAME)
    instruction = _text(args.get("instruction"), MAX_INSTRUCTION)
    if not name:
        return _fail("name is required (a short title, e.g. \"Morning inbox check\")")
    if not instruction:
        return _fail("instruction is required: what each run should do, written so a fresh session can follow it")
    schedules, err = check_schedules(args.get("schedules"))
    if err:
        return _fail(err)
    reply = _request(auth, "POST", "/api/node/routines",
                     {"name": name, "instruction": instruction, "schedules": schedules}) if auth else None
    if reply is None:
        return _fail(UNAVAILABLE)
    if reply.get("error"):
        return _fail("the hub refused the routine: " + _client()._clip(reply.get("error"), 300))
    view = _view(_routine_of(reply)) or {"name": name, "schedules": schedules}
    view["enabled"] = False  # the hub never creates an enabled one; never let the model think otherwise
    return _ok({"result": "Routine created (disabled until the user enables it).", "routine": view,
                "note": CREATED_NOTE})


def routine_update(auth: Any, args: dict) -> str:
    args = args or {}
    rid = str(args.get("id") or "").strip()
    if not _ID.match(rid):
        return _fail("id is required (from routine_list)")
    body: dict[str, Any] = {}
    if args.get("name") is not None:
        name = _text(args.get("name"), MAX_NAME)
        if not name:
            return _fail("name cannot be empty")
        body["name"] = name
    if args.get("instruction") is not None:
        instruction = _text(args.get("instruction"), MAX_INSTRUCTION)
        if not instruction:
            return _fail("instruction cannot be empty")
        body["instruction"] = instruction
    if args.get("schedules") is not None:
        schedules, err = check_schedules(args.get("schedules"))
        if err:
            return _fail(err)
        body["schedules"] = schedules
    if "enabled" in args and args.get("enabled") is not None:
        if args.get("enabled") is not False and str(args.get("enabled")).strip().lower() not in ("false", "0"):
            return _fail("an agent can only pause a routine (enabled: false); only the user can enable one, "
                         "in the chat or the Routines page")
        body["enabled"] = False
    if not body:
        return _fail("nothing to change: give name, instruction, schedules or enabled: false")
    reply = _request(auth, "PATCH", "/api/node/routines/" + urllib.parse.quote(rid, safe=""), body) if auth else None
    if reply is None:
        return _fail(UNAVAILABLE)
    if reply.get("error"):
        return _fail("the hub refused the change: " + _client()._clip(reply.get("error"), 300))
    out: dict[str, Any] = {"result": "Routine updated.", "routine": _view(_routine_of(reply)) or {"id": rid}}
    if body.get("enabled") is False:
        out["result"] = "Routine paused (the user can enable it again)."
    return _ok(out)


HANDLERS = {"routine_create": routine_create, "routine_list": routine_list, "routine_update": routine_update}


def handle(name: str, auth: Any, args: dict) -> str:
    handler = HANDLERS.get(name)
    if handler is None:
        return _fail("unknown routine tool %s" % name)
    try:
        return handler(auth, args if isinstance(args, dict) else {})
    except Exception as exc:  # fail soft, always
        return _fail("routine tool failed: %s" % str(exc)[:200])


# --------------------------------------------------------------------------- schemas

_SCHEDULES_PROP = {
    "type": "array",
    "description": "When it runs. Each entry is a 5-field cron (minute hour day-of-month month day-of-week) "
                   "plus an IANA time zone, e.g. {\"cron\": \"0 8 * * 1-5\", \"tz\": \"Europe/Berlin\"} = "
                   "weekdays 08:00 Berlin time. Use the user's time zone when known.",
    "items": {"type": "object",
              "properties": {"cron": {"type": "string"}, "tz": {"type": "string"}},
              "required": ["cron"]},
}

SCHEMAS = [
    {"name": "routine_create",
     "description": "Create a routine: recurring work this bot does on a schedule (reports, checks, digests, "
                    "reminders). Prefer this over cron/crontab or the cronjob tool for anything recurring. "
                    "It is created DISABLED; the user gets an Enable choice in the chat. Each run starts a fresh "
                    "session with only the instruction, so write the instruction to stand alone.",
     "parameters": {"type": "object", "properties": {
         "name": {"type": "string", "description": "Short title, e.g. \"Morning inbox check\"."},
         "instruction": {"type": "string", "description": "What each run should do, self-contained (files, "
                                                          "sources, what is worth reporting)."},
         "schedules": _SCHEDULES_PROP,
     }, "required": ["name", "instruction", "schedules"]}},
    {"name": "routine_list",
     "description": "List this bot's routines (id, name, schedules, enabled, next run).",
     "parameters": {"type": "object", "properties": {}, "required": []}},
    {"name": "routine_update",
     "description": "Change a routine's name, instruction or schedules, or pause it with enabled: false. "
                    "Only the user can enable a routine.",
     "parameters": {"type": "object", "properties": {
         "id": {"type": "string", "description": "Routine id from routine_list."},
         "name": {"type": "string"},
         "instruction": {"type": "string"},
         "schedules": _SCHEDULES_PROP,
         "enabled": {"type": "boolean", "description": "Only false (pause) is allowed."},
     }, "required": ["id"]}},
]
