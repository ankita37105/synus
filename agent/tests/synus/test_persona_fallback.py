"""The fallback identity (used when SOUL.md is absent/empty) must be Synus, never upstream's."""

from __future__ import annotations

import re

import pytest

import synus_brand
from tests.synus.conftest import run_ok

LEAK = re.compile(r"\b(Hermes|Nous)\b|nousresearch", re.IGNORECASE)


def test_default_identity_is_synus(run_py):
    out = run_ok(run_py("from agent.prompt_builder import DEFAULT_AGENT_IDENTITY as d; print(d)"))
    assert out.startswith("You are Synus, ")
    assert not LEAK.search(out)


def test_default_soul_seed_is_synus(run_py):
    out = run_ok(run_py("from hermes_cli.default_soul import DEFAULT_SOUL_MD as d; print(d)"))
    assert out.startswith("You are Synus, ")
    assert not LEAK.search(out)


def test_renamed_agent_in_fallback(run_py):
    out = run_ok(run_py("from agent.prompt_builder import DEFAULT_AGENT_IDENTITY as d; print(d)",
                        {"SYNUS_AGENT_NAME": "Nova"}))
    assert out.startswith("You are Nova, ")


def test_brand_off_keeps_upstream_identity(run_py):
    out = run_ok(run_py("from agent.prompt_builder import DEFAULT_AGENT_IDENTITY as d; print(d)", {"SYNUS_BRAND": "0"}))
    assert out.startswith("You are Hermes Agent, built by Nous Research")


def test_empty_soul_md_falls_back_to_branded_identity(run_py, tmp_path):
    home = tmp_path / "h"
    home.mkdir()
    (home / "SOUL.md").write_text("", encoding="utf-8")
    code = (
        "from types import SimpleNamespace\n"
        "from agent import system_prompt as sp\n"
        "agent = SimpleNamespace(load_soul_identity=True, skip_context_files=False, _session_db=None)\n"
        "parts, loaded = sp._identity_parts(agent, None)\n"
        "print(parts[0])\n"
    )
    out = run_ok(run_py(code, {"SYNUS_HOME": str(home)}))
    # ensure_hermes_home() may seed the (branded) default into an empty file; either way: Synus, never Hermes.
    assert out.startswith("You are Synus")
    assert not LEAK.search(out)


def test_help_guidance_points_at_synus_not_upstream_docs(run_py):
    out = run_ok(run_py(
        "import agent.prompt_builder as p; print(p.HERMES_AGENT_HELP_GUIDANCE); print(p.HERMES_AGENT_HELP_GUIDANCE_NO_SKILLS)"))
    assert "nousresearch" not in out.lower()
    assert "Synus" in out


def test_global_context_is_loaded_and_deduped(run_py, tmp_path):
    home = tmp_path / "h"
    home.mkdir()
    (home / "SYNUS.md").write_text("# Synus guide\n\nUNIQUE-GUIDE-MARKER " + "x" * 300, encoding="utf-8")
    work = tmp_path / "work"
    work.mkdir()
    code = (
        "from pathlib import Path\n"
        "from agent import prompt_builder as pb\n"
        f"print(pb.build_context_files_prompt(cwd=r'{work}', skip_soul=True, home_override=Path(r'{home}')))\n"
    )
    out = run_ok(run_py(code, {"SYNUS_HOME": str(home)}))
    assert out.count("UNIQUE-GUIDE-MARKER") == 1
    # the same guide installed as <workdir>/.hermes.md must not be injected twice
    (work / ".hermes.md").write_text((home / "SYNUS.md").read_text(encoding="utf-8"), encoding="utf-8")
    out = run_ok(run_py(code, {"SYNUS_HOME": str(home)}))
    assert out.count("UNIQUE-GUIDE-MARKER") == 1


@pytest.mark.parametrize("text, expected", [
    ("You are Hermes Agent, built by Nous Research.", "You are Synus, built by Synus."),
    ("Hermes' own control frames", "Synus' own control frames"),
    ("Active Hermes profile: default", "Active Synus profile: default"),
    ("HERMES_HOME and hermes_cli stay verbatim", "HERMES_HOME and hermes_cli stay verbatim"),
    ("skill_view(name='hermes-agent')", "skill_view(name='hermes-agent')"),
])
def test_rebrand_text(text, expected):
    assert synus_brand.rebrand_text(text) == expected


def test_rebrand_text_is_a_noop_when_brand_off(monkeypatch):
    monkeypatch.setenv("SYNUS_BRAND", "0")
    assert synus_brand.rebrand_text("Hermes Agent") == "Hermes Agent"
