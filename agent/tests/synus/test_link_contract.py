"""Contract test: the agent API surface synus-link depends on.

synus-link (``link/internal/hermes/client.go`` + ``link/internal/link/runner.go`` / ``agents.go``) drives
the local agent over ``/v1/runs`` and its SSE stream. An upstream Hermes sync (``scripts/agent-upstream-sync.sh``,
``.github/workflows/hermes-upstream-sync.yml``) must not silently rename an event, drop a field, or move a route
the node daemon reads. This test pins that surface:

* SSE framing: ``id: <seq>`` + ``data: <json>`` frames whose payload carries ``event``, ``run_id``, ``timestamp``
  and ``seq`` (decoded here with a port of ``hermes.ParseSSE``).
* Every event name synus-link switches on (parsed from the Go source when the monorepo is present, plus a
  fixed floor) is still produced somewhere in the agent.
* The fields synus-link reads from the core events (tool.*, message.*, approval.request, run.*).
* The routes and request fields/headers ``client.go`` sends.

Keep the FLOOR lists in step with ``link/internal/hermes/client.go`` and ``link/internal/link/runner.go``.
"""

from __future__ import annotations

import ast
import json
import re
from pathlib import Path

import pytest

AGENT_ROOT = Path(__file__).resolve().parents[2]
MONO_ROOT = AGENT_ROOT.parent
LINK_DIR = MONO_ROOT / "link" / "internal"

# Event names synus-link handles (runner.go mapEvent + agents.go mapAgentEvent). Parsed names from the Go
# source are added on top when the monorepo checkout is available.
EVENT_FLOOR = frozenset({
    "message.delta", "message.interim", "tool.started", "tool.completed", "tool.failed", "tool.progress",
    "reasoning.available", "subagent.start", "subagent.complete", "run.steered", "replay.truncated",
    "approval.request", "clarify.request", "approval.settled", "clarify.settled", "approval.responded",
    "run.completed", "run.failed", "run.cancelled", "run.interrupted",
})
# hermes.Terminal: run statuses synus-link treats as final.
LINK_TERMINAL = frozenset({"completed", "failed", "cancelled", "interrupted"})
# (method, path) pairs client.go calls.
ROUTE_FLOOR = frozenset({
    ("POST", "/v1/runs"), ("GET", "/v1/runs/{run_id}"), ("GET", "/v1/runs/{run_id}/events"),
    ("POST", "/v1/runs/{run_id}/stop"), ("POST", "/v1/runs/{run_id}/approval"),
    ("POST", "/v1/runs/{run_id}/clarify"), ("POST", "/v1/runs/{run_id}/steer"),
    ("GET", "/health"), ("GET", "/health/detailed"), ("GET", "/v1/toolsets"),
    ("GET", "/api/jobs"),
})
# JSON body keys and headers client.go sends; the agent must still read them.
REQUEST_KEYS = frozenset({
    "input", "conversation_history", "instructions", "provider", "model", "model_options",  # RunRequest
    "choice", "request_id", "execution_generation", "answer",  # approval / clarify
    "X-Hermes-Session-Key", "Idempotency-Key", "Last-Event-ID",
})
APPROVAL_CHOICES = frozenset({"once", "session", "always", "deny"})
SOURCE_DIRS = ("gateway", "tools", "agent")


# ---------------------------------------------------------------- helpers


def _py_files():
    for d in SOURCE_DIRS:
        for p in sorted((AGENT_ROOT / d).rglob("*.py")):
            if "tests" not in p.parts:
                yield p


def _scan():
    """String constants, f-string literal prefixes, and keyword names per event-name call, across the agent."""
    consts: set[str] = set()
    fprefixes: set[str] = set()
    call_kwargs: dict[str, set[str]] = {}
    for path in _py_files():
        try:
            tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
        except (SyntaxError, UnicodeDecodeError):
            continue
        for node in ast.walk(tree):
            if isinstance(node, ast.Constant) and isinstance(node.value, str):
                consts.add(node.value)
            elif isinstance(node, ast.JoinedStr) and node.values:
                head = node.values[0]
                if isinstance(head, ast.Constant) and isinstance(head.value, str):
                    fprefixes.add(head.value)
            elif isinstance(node, ast.Call):
                for arg in node.args:
                    if isinstance(arg, ast.Constant) and isinstance(arg.value, str) and "." in arg.value:
                        call_kwargs.setdefault(arg.value, set()).update(k.arg for k in node.keywords if k.arg)
    return consts, fprefixes, call_kwargs


_SCAN = _scan()


def _go_event_names() -> set[str]:
    """``case "x.y"`` names inside ``switch ev.Name {`` blocks of link/internal/link/*.go."""
    names: set[str] = set()
    pkg = LINK_DIR / "link"
    if not pkg.is_dir():
        return names
    for path in sorted(pkg.glob("*.go")):
        if path.name.endswith("_test.go"):
            continue
        lines = path.read_text(encoding="utf-8").splitlines()
        i = 0
        while i < len(lines):
            if re.search(r"switch\s+ev\.Name\s*\{", lines[i]):
                depth = lines[i].count("{") - lines[i].count("}")
                i += 1
                while i < len(lines) and depth > 0:
                    line = lines[i]
                    if depth == 1 and line.strip().startswith("case "):
                        names.update(re.findall(r'"([a-z_]+\.[a-z_.]+)"', line))
                    depth += line.count("{") - line.count("}")
                    i += 1
                continue
            i += 1
    return names


def parse_sse(raw: bytes) -> list[tuple[int, dict]]:
    """Port of link/internal/hermes ParseSSE: (seq, payload) per frame; ``id:`` wins over payload seq."""
    out: list[tuple[int, dict]] = []
    seq, data = -1, []

    def flush():
        nonlocal seq, data
        if data:
            try:
                fields = json.loads("\n".join(data))
            except ValueError:
                fields = None
            if isinstance(fields, dict):
                out.append((seq if seq >= 0 else int(fields.get("seq", 0)), fields))
        seq, data = -1, []

    for line in raw.decode("utf-8").split("\n"):
        line = line.rstrip("\r")
        if line == "":
            flush()
        elif line.startswith(":"):
            continue
        elif line.startswith("id:"):
            try:
                seq = int(line[3:].strip())
            except ValueError:
                pass
        elif line.startswith("data:"):
            data.append(line[5:].removeprefix(" "))
    flush()
    return out


@pytest.fixture(scope="module")
def runs():
    from gateway.platforms import api_server_runs

    return api_server_runs


@pytest.fixture(scope="module")
def api():
    from gateway.platforms import api_server

    return api_server


# ---------------------------------------------------------------- tests


def test_go_event_parser_sees_the_floor():
    parsed = _go_event_names()
    if not parsed:
        pytest.skip("link/ source not present (bundle-only checkout)")
    missing = EVENT_FLOOR - parsed - {"approval.responded"}
    assert not missing, f"link no longer switches on {sorted(missing)}: update EVENT_FLOOR"


@pytest.mark.parametrize("name", sorted(EVENT_FLOOR | _go_event_names()))
def test_event_name_is_still_emitted(name):
    consts, fprefixes, _ = _SCAN
    family, _, suffix = name.partition(".")
    ok = (
        name in consts
        # _finish(): f"run.{status}" for a terminal status (statuses pinned by test_terminal_statuses_*)
        or (family == "run" and suffix in LINK_TERMINAL and "run." in fprefixes)
        # session_pending_controls: prompt["kind"] + ".settled"
        or (family in {"approval", "clarify"} and f".{suffix}" in consts)
    )
    assert ok, f"synus-link handles agent event {name!r} but nothing in agent/{{{','.join(SOURCE_DIRS)}}} emits it"


def test_run_event_envelope(runs):
    ev = runs._run_event("run_x", "message.delta", delta="hi")
    assert list(ev)[:3] == ["event", "run_id", "timestamp"]
    assert ev["event"] == "message.delta" and ev["run_id"] == "run_x" and ev["delta"] == "hi"
    assert isinstance(ev["timestamp"], float)


def test_sse_frame_round_trips_through_link_parser(api, runs):
    frames = b""
    for seq, (name, fields) in enumerate([
        ("message.delta", {"delta": "héllo\nworld"}),
        ("tool.started", {"tool": "terminal", "preview": "ls", "tool_call_id": "c1"}),
        ("run.completed", {"output": "done"}),
    ]):
        payload = dict(runs._run_event("run_x", name, **fields))
        payload["seq"] = seq  # what the /events writer adds
        frames += api._sse_frame(payload, id=seq)
    frames += b": keepalive\n\n"
    got = parse_sse(frames)
    assert [s for s, _ in got] == [0, 1, 2]
    assert [f["event"] for _, f in got] == ["message.delta", "tool.started", "run.completed"]
    assert got[0][1]["delta"] == "héllo\nworld"
    assert got[2][1]["output"] == "done"


def test_tool_event_fields(runs):
    fixed = runs._FIXED_EVENT_FIELDS
    started = fixed["tool.started"]("terminal", "ls -la", {"tool_call_id": "c1"})
    assert {"tool", "preview", "tool_call_id"} <= set(started)
    done = fixed["tool.completed"]("terminal", None, {"tool_call_id": "c1", "duration": 1.25, "is_error": True})
    assert {"tool", "duration", "error", "tool_call_id"} <= set(done)
    assert isinstance(done["duration"], (int, float)) and done["error"] is True
    assert set(fixed["reasoning.available"]("", "thinking", {})) >= {"text"}


@pytest.mark.parametrize("name,fields", [
    ("message.delta", {"delta"}),
    ("message.interim", {"text", "already_streamed"}),
    ("run.steered", {"accepted"}),
])
def test_message_event_fields(name, fields):
    _, _, call_kwargs = _SCAN
    seen = call_kwargs.get(name, set())
    assert fields <= seen, f"{name} is no longer emitted with {sorted(fields - seen)}"


def test_approval_request_event(api):
    ev = api._approval_request_event("run_x", {"command": "ls", "description": "list files"})
    assert ev["event"] == "approval.request" and ev["run_id"] == "run_x"
    assert ev["command"] and ev["description"]
    assert ev["choices"] and set(ev["choices"]) <= APPROVAL_CHOICES
    assert "once" in ev["choices"] and "deny" in ev["choices"]


@pytest.mark.parametrize("result", [
    {"completed": True}, {"failed": True}, {"partial": True}, {"interrupted": True}, {"completed": False},
])
def test_terminal_statuses_are_final_for_link(runs, result):
    status, fields = runs.terminal_run_status(result)
    assert status in LINK_TERMINAL
    assert {"completed", "partial", "interrupted"} <= set(fields)


def test_routes_link_calls_exist(api):
    class _Stub:
        def __getattr__(self, _name):
            return lambda *a, **k: None

    rows = {(r[0], r[1]) for r in api.APIServerAdapter._http_route_table(_Stub())}
    missing = ROUTE_FLOOR - rows
    assert not missing, f"routes synus-link calls are gone: {sorted(missing)}"


def test_request_keys_and_headers_are_read():
    consts, _, _ = _SCAN
    missing = sorted(k for k in REQUEST_KEYS if k not in consts)
    assert not missing, f"the agent no longer reads {missing} (sent by link/internal/hermes/client.go)"
