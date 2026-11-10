"""Tool registry for the Nexus worker.

``loop.py`` dispatches tool calls by name::

    from nx_worker.tools import dispatch, tool_specs
    result = await dispatch("browser_navigate", {"url": "https://example.com"})

Each tool is an async callable taking a single ``dict`` of arguments and
returning a JSON-serialisable ``dict``. Tool modules self-register on import.
"""
from __future__ import annotations

import inspect
from dataclasses import dataclass, field
from typing import Any, Awaitable, Callable, Dict, List

ToolFn = Callable[[Dict[str, Any]], Awaitable[Dict[str, Any]]]


@dataclass(frozen=True)
class Tool:
    name: str
    description: str
    parameters: Dict[str, Any] = field(default_factory=dict)  # JSON Schema
    fn: ToolFn | None = None

    def spec(self) -> Dict[str, Any]:
        """OpenAI-compatible function spec for /v1/chat/completions tools."""
        return {
            "type": "function",
            "function": {
                "name": self.name,
                "description": self.description,
                "parameters": self.parameters or {"type": "object", "properties": {}},
            },
        }


class ToolError(Exception):
    """Raised by tools for expected, user-visible failures."""


_REGISTRY: Dict[str, Tool] = {}


def register(name: str, description: str, parameters: Dict[str, Any]) -> Callable[[ToolFn], ToolFn]:
    """Decorator registering an async tool function under ``name``."""

    def deco(fn: ToolFn) -> ToolFn:
        if not inspect.iscoroutinefunction(fn):
            raise TypeError(f"tool {name!r} must be an async function")
        if name in _REGISTRY:
            raise ValueError(f"duplicate tool name: {name}")
        _REGISTRY[name] = Tool(name, description, parameters, fn)
        return fn

    return deco


def get_tool(name: str) -> Tool | None:
    return _REGISTRY.get(name)


def tool_names() -> List[str]:
    return sorted(_REGISTRY)


def tool_specs() -> List[Dict[str, Any]]:
    return [_REGISTRY[n].spec() for n in tool_names()]


async def dispatch(name: str, args: Dict[str, Any] | None = None) -> Dict[str, Any]:
    """Run a tool by name. Never raises; errors come back as ``{"ok": False}``."""
    tool = _REGISTRY.get(name)
    if tool is None or tool.fn is None:
        return {"ok": False, "error": f"unknown tool: {name}"}
    try:
        out = await tool.fn(args or {})
    except ToolError as e:
        return {"ok": False, "error": str(e)}
    except Exception as e:  # noqa: BLE001 - tool boundary
        return {"ok": False, "error": f"{type(e).__name__}: {e}"}
    out.setdefault("ok", True)
    return out


# Import for side effects (registration). Keep at bottom to avoid cycles.
from . import browser, codeexec, cron  # noqa: E402,F401

__all__ = [
    "Tool", "ToolError", "register", "get_tool", "tool_names",
    "tool_specs", "dispatch",
]
