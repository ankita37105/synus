"""skills.py: front-matter parsing, generation round-trip, loading and tools."""
from __future__ import annotations

import pytest

from nx_worker import skills
from nx_worker.skills import Skill, generate_skill, load_all, load_skill, parse_skill
from nx_worker.tools import ToolError, dispatch

DOC = """---
name: daily-digest
description: Summarise overnight news.
tools: browser_scrape, browser_navigate
---
1. Scrape.
2. Summarise.
"""


def test_parse_basic():
    s = parse_skill(DOC)
    assert s.name == "daily-digest"
    assert s.description == "Summarise overnight news."
    assert s.tools == ["browser_scrape", "browser_navigate"]
    assert s.body == "1. Scrape.\n2. Summarise."


def test_parse_crlf_bom_quotes_comments_and_list_tools():
    text = ("﻿---\r\n# a comment\r\nname: \"my-skill\"\r\n"
            "description: 'Quoted desc'\r\ntools: [a, \"b\"]\r\n---\r\nbody\r\n")
    s = parse_skill(text)
    assert (s.name, s.description, s.tools, s.body) == ("my-skill", "Quoted desc", ["a", "b"], "body")


def test_parse_no_body_and_no_tools():
    s = parse_skill("---\nname: x\ndescription: d\n---")
    assert s.body == "" and s.tools == []


@pytest.mark.parametrize("text,msg", [
    ("no front matter", "front matter"),
    ("---\nname: Bad_Name\ndescription: d\n---\nb", "name"),
    ("---\nname: ok\n---\nb", "description"),
    ("---\nname ok\ndescription: d\n---\nb", "bad front matter"),
    ("---\nname: -lead\ndescription: d\n---\nb", "name"),
])
def test_parse_errors(text, msg):
    with pytest.raises(ValueError, match=msg):
        parse_skill(text)


def test_to_markdown_round_trip():
    s = Skill("abc", "multi\nline   desc", "# body\n\n1. one", ["exec_python"])
    back = parse_skill(s.to_markdown())
    assert back.name == "abc"
    assert back.description == "multi line desc"
    assert back.tools == ["exec_python"]
    assert back.body == "# body\n\n1. one"


def test_generate_then_load(tmp_path):
    s = generate_skill("web-check", "Check a site.", ["Open it", " ", "Report"],
                       ["browser_navigate"], skills_dir=tmp_path)
    assert s.path == tmp_path / "web-check" / "SKILL.md"
    loaded = load_skill("web-check", tmp_path)
    assert loaded.description == "Check a site."
    assert loaded.tools == ["browser_navigate"]
    assert "1. Open it" in loaded.body and "2. Report" in loaded.body
    assert "3." not in loaded.body  # blank step dropped


@pytest.mark.parametrize("kwargs,msg", [
    (dict(name="Bad Name", description="d", steps=["s"]), "name must be"),
    (dict(name="ok", description="  ", steps=["s"]), "description"),
    (dict(name="ok", description="d", steps=[" ", ""]), "step"),
    (dict(name="ok", description="d", steps=["s"], tools=["nope_tool"]), "unknown tools: nope_tool"),
])
def test_generate_validation(tmp_path, kwargs, msg):
    with pytest.raises(ToolError, match=msg):
        generate_skill(skills_dir=tmp_path, **kwargs)
    assert list(tmp_path.iterdir()) == []


def test_generate_refuses_overwrite_unless_asked(tmp_path):
    generate_skill("dup", "one", ["a"], skills_dir=tmp_path)
    with pytest.raises(ToolError, match="already exists"):
        generate_skill("dup", "two", ["a"], skills_dir=tmp_path)
    generate_skill("dup", "two", ["a"], skills_dir=tmp_path, overwrite=True)
    assert load_skill("dup", tmp_path).description == "two"


def test_load_skill_errors(tmp_path):
    with pytest.raises(ToolError, match="invalid skill name"):
        load_skill("../etc", tmp_path)
    with pytest.raises(ToolError, match="not found"):
        load_skill("missing", tmp_path)
    (tmp_path / "broken").mkdir()
    (tmp_path / "broken" / "SKILL.md").write_text("garbage", encoding="utf-8")
    with pytest.raises(ToolError, match="malformed skill broken"):
        load_skill("broken", tmp_path)


def test_load_all_sorted_and_skips_malformed(tmp_path):
    generate_skill("b-skill", "B", ["x"], skills_dir=tmp_path)
    generate_skill("a-skill", "A", ["x"], skills_dir=tmp_path)
    (tmp_path / "bad").mkdir()
    (tmp_path / "bad" / "SKILL.md").write_text("nope", encoding="utf-8")
    assert [s.name for s in load_all(tmp_path)] == ["a-skill", "b-skill"]
    assert load_all(tmp_path / "absent") == []


def test_skills_prompt():
    out = skills.skills_prompt([Skill("a", "Alpha", ""), Skill("b", "Beta", "")])
    assert out == "- a: Alpha\n- b: Beta"


def test_skill_tools_end_to_end(run, tmp_path, monkeypatch):
    monkeypatch.setattr(skills, "SKILLS_DIR", tmp_path)
    created = run(dispatch("skill_create", {
        "name": "e2e", "description": "End to end", "steps": ["one", "two"],
        "tools": ["exec_python"]}))
    assert created["ok"] is True and created["name"] == "e2e"
    assert (tmp_path / "e2e" / "SKILL.md").is_file()

    listed = run(dispatch("skill_list", {}))
    assert [s["name"] for s in listed["skills"]] == ["e2e"]

    loaded = run(dispatch("skill_load", {"name": "e2e"}))
    assert loaded["ok"] is True and "1. one" in loaded["body"]

    again = run(dispatch("skill_create", {"name": "e2e", "description": "x", "steps": ["s"]}))
    assert again["ok"] is False and "already exists" in again["error"]

    missing = run(dispatch("skill_load", {"name": "nope"}))
    assert missing["ok"] is False
