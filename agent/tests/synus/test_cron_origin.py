"""SYNUS: a cron job created from a Synus API run remembers the chat thread that created it, and
every run record synus-link reads carries that thread as ``origin_thread``."""
import json
from types import SimpleNamespace

import pytest

from agent.subagent_lifecycle import bind_subagent_parent
from cron import jobs, synus_bridge
from gateway.session_context import clear_session_vars, set_session_vars


class _Agent:
    def __init__(self, session_key=None, instructions=None):
        self._gateway_session_key = session_key
        self.ephemeral_system_prompt = instructions


@pytest.fixture
def store(tmp_path):
    with jobs.use_cron_store(tmp_path / "cron"):
        yield


@pytest.fixture
def api_run():
    """Bind an /v1/runs-like session (platform api_server, session key = run id)."""
    tokens = []

    def bind(agent):
        tokens.append(set_session_vars(
            platform="api_server", chat_id="sess-1", session_key="run_abc", session_id="sess-1",
            async_delivery=False, cron_session=""))
        return bind_subagent_parent(agent)

    yield bind
    for t in tokens:
        clear_session_vars(t)


def _create_via_tool():
    from tools.cronjob_tools import cronjob
    out = json.loads(cronjob(action="create", prompt="check the news", schedule="every 2h", name="news"))
    assert out.get("success"), out
    return out["job_id"]


def test_tool_create_records_the_session_key_thread(store, api_run):
    with api_run(_Agent(session_key="thr_42", instructions="Thread id: thr_other")):
        job_id = _create_via_tool()
    assert jobs.get_job(job_id)["synus_origin_thread"] == "thr_42"


def test_instructions_line_is_used_without_a_session_key(store, api_run):
    with api_run(_Agent(instructions="You are Synus.\nThread id: `thr_7`\nMore text")):
        job_id = _create_via_tool()
    assert jobs.get_job(job_id)["synus_origin_thread"] == "thr_7"


def test_run_record_carries_origin_thread(store, api_run):
    with api_run(_Agent(session_key="thr_42")):
        job_id = _create_via_tool()
    jobs.save_job_output(job_id, "## Response\ndone\n")
    assert jobs.mark_job_run(job_id, True)
    run = jobs.get_job(job_id)["synus_run"]
    assert run["origin_thread"] == "thr_42" and run["output"] == "done"


def test_no_thread_outside_api_runs(store):
    job_id = _create_via_tool()
    job = jobs.get_job(job_id)
    assert "synus_origin_thread" not in job
    jobs.mark_job_run(job_id, True)
    assert "origin_thread" not in jobs.get_job(job_id)["synus_run"]


def test_other_platforms_never_record_their_session_key(store):
    tok = set_session_vars(platform="telegram", chat_id="1", session_key="agent:main:telegram:dm:1",
                           async_delivery=False, cron_session="")
    try:
        with bind_subagent_parent(_Agent(session_key="agent:main:telegram:dm:1")):
            job = {"id": "x"}
            assert synus_bridge.record_origin_thread(job) == ""
    finally:
        clear_session_vars(tok)


@pytest.mark.parametrize("bad", ["has space", "a\nb", "x" * 200, ""])
def test_malformed_session_keys_are_ignored(store, api_run, bad):
    with api_run(_Agent(session_key=bad, instructions="Thread id: has space\nThread id:")):
        job_id = _create_via_tool()
    assert "synus_origin_thread" not in jobs.get_job(job_id)


def test_job_created_by_a_cron_run_inherits_the_thread(store):
    parent = jobs.create_job(prompt="parent", schedule="every 1h", name="parent")
    synus_bridge._update_job_record(parent["id"], lambda r: r.update(synus_origin_thread="thr_9"))
    token = synus_bridge.enter_run(parent["id"])
    try:
        child = jobs.create_job(prompt="child", schedule="every 1h", name="child")
        assert synus_bridge.record_origin_thread(child) == "thr_9"
    finally:
        synus_bridge.exit_run(token)
    assert jobs.get_job(child["id"])["synus_origin_thread"] == "thr_9"


def test_stamp_run_drops_a_tampered_field():
    job = {"id": "j", "synus_origin_thread": "bad value\n"}
    synus_bridge.stamp_run(job, True, None, "2026-11-21T00:00:00Z")
    assert "origin_thread" not in job["synus_run"]
