"""Load and generate SKILL.md task definitions.

A skill is a directory ``<skills_dir>/<name>/SKILL.md`` consisting of YAML-style
front matter (``name``, ``description``, optional ``tools``) followed by a
Markdown body of instructions the agent follows when the skill applies::

    ---
    name: daily-digest
    description: Summarise overnight news into a digest.
    tools: browser_scrape, browser_navigate
    ---
    1. Scrape the sources...
"""
from __future__ import annotations

import os
import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Dict, List

from .tools import ToolError, register, tool_names

SKILLS_DIR = Path(os.environ.get("NX_SKILLS_DIR", "skills"))
_NAME_RE = re.compile(r"^[a-z0-9][a-z0-9-]{0,63}$")
_FM_RE = re.compile(r"\A---[ \t]*\n(.*?)\n---[ \t]*(?:\n(.*))?\Z", re.DOTALL)


def _one_line(s: str) -> str:
    return " ".join(s.split())


@dataclass
class Skill:
    name: str
    description: str
    body: str
    tools: List[str] = field(default_factory=list)
    path: Path | None = None

    def to_markdown(self) -> str:
        fm = [f"name: {self.name}", f"description: {_one_line(self.description)}"]
        if self.tools:
            fm.append("tools: " + ", ".join(self.tools))
        return "---\n" + "\n".join(fm) + "\n---\n" + self.body.strip() + "\n"

    def summary(self) -> Dict[str, Any]:
        return {"name": self.name, "description": self.description, "tools": self.tools}


def parse_skill(text: str, path: Path | None = None) -> Skill:
    m = _FM_RE.match(text.replace("\r\n", "\n").lstrip("﻿"))
    if not m:
        raise ValueError("SKILL.md must start with '---' front matter")
    meta: Dict[str, str] = {}
    for line in m.group(1).split("\n"):
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        key, sep, val = line.partition(":")
        if not sep:
            raise ValueError(f"bad front matter line: {line!r}")
        meta[key.strip().lower()] = val.strip().strip("\"'")
    name = meta.get("name", "")
    if not _NAME_RE.match(name):
        raise ValueError("front matter 'name' must be lowercase letters, digits, hyphens")
    if not meta.get("description"):
        raise ValueError("front matter 'description' is required")
    raw_tools = meta.get("tools", "").strip().strip("[]")
    tools = [t.strip().strip("\"'") for t in raw_tools.split(",") if t.strip()]
    return Skill(name, meta["description"], (m.group(2) or "").strip(), tools, path)


def load_skill(name: str, skills_dir: Path | None = None) -> Skill:
    if not _NAME_RE.match(name):
        raise ToolError("invalid skill name")
    path = (skills_dir or SKILLS_DIR) / name / "SKILL.md"
    if not path.is_file():
        raise ToolError(f"skill not found: {name}")
    try:
        return parse_skill(path.read_text(encoding="utf-8"), path)
    except ValueError as e:
        raise ToolError(f"malformed skill {name}: {e}") from e


def load_all(skills_dir: Path | None = None) -> List[Skill]:
    root = skills_dir or SKILLS_DIR
    skills: List[Skill] = []
    if not root.is_dir():
        return skills
    for p in sorted(root.glob("*/SKILL.md")):
        try:
            skills.append(parse_skill(p.read_text(encoding="utf-8"), p))
        except (ValueError, OSError):
            continue  # skip malformed skills rather than break the worker
    return skills


def generate_skill(name: str, description: str, steps: List[str],
                   tools: List[str] | None = None, skills_dir: Path | None = None,
                   overwrite: bool = False) -> Skill:
    """Create ``<skills_dir>/<name>/SKILL.md`` from structured input."""
    if not _NAME_RE.match(name):
        raise ToolError("name must be lowercase letters, digits, hyphens (max 64)")
    if not description.strip():
        raise ToolError("description is required")
    steps = [s.strip() for s in steps if isinstance(s, str) and s.strip()]
    if not steps:
        raise ToolError("at least one step is required")
    if tools:
        bad = [t for t in tools if t not in set(tool_names())]
        if bad:
            raise ToolError(f"unknown tools: {', '.join(bad)}")
    body = f"# {name}\n\n## Steps\n\n" + "\n".join(f"{i}. {s}" for i, s in enumerate(steps, 1))
    skill = Skill(name, _one_line(description), body, list(tools or []))
    path = (skills_dir or SKILLS_DIR) / name / "SKILL.md"
    if path.exists() and not overwrite:
        raise ToolError(f"skill already exists: {name}")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(skill.to_markdown(), encoding="utf-8")
    skill.path = path
    return skill


def skills_prompt(skills: List[Skill] | None = None) -> str:
    """Compact index suitable for a system prompt."""
    skills = load_all() if skills is None else skills
    return "\n".join(f"- {s.name}: {s.description}" for s in skills)


@register("skill_list", "List available skills (name and description).",
          {"type": "object", "properties": {}})
async def skill_list(args: Dict[str, Any]) -> Dict[str, Any]:
    return {"skills": [s.summary() for s in load_all()]}


@register("skill_load", "Load a skill's full instructions by name.",
          {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"]})
async def skill_load(args: Dict[str, Any]) -> Dict[str, Any]:
    s = load_skill(str(args.get("name", "")))
    return {**s.summary(), "body": s.body}


@register(
    "skill_create",
    "Generate a new SKILL.md task definition from a name, description and ordered steps.",
    {"type": "object", "properties": {
        "name": {"type": "string"}, "description": {"type": "string"},
        "steps": {"type": "array", "items": {"type": "string"}},
        "tools": {"type": "array", "items": {"type": "string"}},
        "overwrite": {"type": "boolean"}},
     "required": ["name", "description", "steps"]},
)
async def skill_create(args: Dict[str, Any]) -> Dict[str, Any]:
    s = generate_skill(str(args.get("name", "")), str(args.get("description", "")),
                       list(args.get("steps") or []), list(args.get("tools") or []),
                       overwrite=bool(args.get("overwrite", False)))
    return {**s.summary(), "path": str(s.path)}
