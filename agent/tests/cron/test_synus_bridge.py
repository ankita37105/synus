"""Synus cron bridge: run records for synus-link and the queue_to_chat approval wait."""
import contextvars
import json
import os
import threading
import time

import pytest

from cron import jobs, synus_bridge



def _spawn(fn):
    """A thread that sees the test's cron store (use_cron_store is a context variable)."""
    ctx = contextvars.copy_context()
    return threading.Thread(target=lambda: ctx.run(fn))


def _new_job(tmp_path):
    return jobs.create_job(prompt="say hi", schedule="every 1h", name="bridge-job")


def test_mark_job_run_stamps_synus_run_with_the_response(tmp_path):
    with jobs.use_cron_store(tmp_path / "cron"):
        job = _new_job(tmp_path)
        out = "# Cron Job: bridge-job\n\n## Prompt\nsay hi\n\n## Response\nhello there\n"
        jobs.save_job_output(job["id"], out)
        assert jobs.mark_job_run(job["id"], True)
        run = jobs.get_job(job["id"])["synus_run"]
        assert run["seq"] == 1 and run["ok"] is True and run["output"] == "hello there"
        jobs.mark_job_run(job["id"], False, "boom")
        run = jobs.get_job(job["id"])["synus_run"]
        assert run["seq"] == 2 and run["ok"] is False and run["error"] == "boom" and run["output"] == ""


def test_output_is_truncated():
    big = "x" * (synus_bridge.MAX_OUTPUT_CHARS + 500)
    text = synus_bridge.response_text("## Response\n" + big)
    assert len(text) < synus_bridge.MAX_OUTPUT_CHARS + 40 and text.endswith("[output truncated]")


def _wait_pending(job_id, timeout=10):
    end = time.time() + timeout
    while time.time() < end:
        pend = jobs.get_job(job_id).get("synus_pending_approvals") or []
        if pend:
            return pend[0]
        time.sleep(0.05)
    raise AssertionError("no pending approval appeared")


def _answer(d, aid, decision):
    (d / f"{aid}.json").write_text(json.dumps({"decision": decision}), encoding="utf-8")


@pytest.fixture
def decisions(tmp_path, monkeypatch):
    d = tmp_path / "decisions"
    d.mkdir()
    monkeypatch.setenv("SYNUS_CRON_DECISIONS_DIR", str(d))
    monkeypatch.setattr(synus_bridge, "POLL_SECONDS", 0.05)
    return d


def test_decision_file_unblocks_the_wait(tmp_path, decisions):
    with jobs.use_cron_store(tmp_path / "cron"):
        job = _new_job(tmp_path)
        result = {}
        t = _spawn(lambda: result.update(
            d=synus_bridge.request_approval(job["id"], "rm -rf /tmp/x", "delete", timeout=30)))
        t.start()
        card = _wait_pending(job["id"])
        assert card["command"] == "rm -rf /tmp/x"
        # nothing the agent can reach counts: the old signed run prompt is just a run request now
        jobs.trigger_job(job["id"], f"synus-approval:{card['id']}:once:deadbeef")
        # garbage, unknown decisions and other approvals' files change nothing
        (decisions / f"{card['id']}.json").write_text("not json")
        _answer(decisions, "other-card", "once")
        time.sleep(0.3)
        assert t.is_alive()
        _answer(decisions, card["id"], "once")
        t.join(10)
        assert result["d"] == "once"
        assert not jobs.get_job(job["id"]).get("synus_pending_approvals")


def test_deny_and_timeout_fail_closed(tmp_path, decisions):
    with jobs.use_cron_store(tmp_path / "cron"):
        job = _new_job(tmp_path)
        result = {}
        t = _spawn(lambda: result.update(
            d=synus_bridge.request_approval(job["id"], "dd if=/dev/zero of=/dev/sda", "wipe", timeout=30)))
        t.start()
        card = _wait_pending(job["id"])
        _answer(decisions, card["id"], "deny")
        t.join(10)
        assert result["d"] == "deny"
        assert synus_bridge.request_approval(job["id"], "ls", "x", timeout=0) == "deny"
        assert synus_bridge.request_approval("ffffffffffff", "ls", "x", timeout=5) == "deny"


def test_unknown_decision_value_and_bad_ids_are_ignored(decisions):
    _answer(decisions, "abc123", "always")
    assert synus_bridge.read_decision("abc123") is None
    (decisions / "x.json").write_text(json.dumps({"decision": "once"}))
    assert synus_bridge.read_decision("../x") is None
    assert synus_bridge.read_decision("") is None
    assert synus_bridge.read_decision("x") == "once"


def test_missing_dir_denies(tmp_path, monkeypatch):
    monkeypatch.setenv("SYNUS_CRON_DECISIONS_DIR", str(tmp_path / "nope"))
    assert synus_bridge.read_decision("abc123") is None


@pytest.mark.skipif(os.name != "posix", reason="permission check is posix-only")
def test_a_decisions_dir_the_agent_can_write_is_not_trusted(tmp_path, monkeypatch):
    d = tmp_path / "default-dir"
    d.mkdir()
    monkeypatch.delenv("SYNUS_CRON_DECISIONS_DIR", raising=False)
    monkeypatch.setattr(synus_bridge, "DEFAULT_DECISIONS_DIR", str(d))
    _answer(d, "abc123", "once")
    if hasattr(os, "geteuid") and os.geteuid() == 0:
        pytest.skip("root can write everywhere")
    assert synus_bridge.read_decision("abc123") is None  # writable by us: forged answers possible
    d.chmod(0o555)
    try:
        assert synus_bridge.read_decision("abc123") == "once"
    finally:
        d.chmod(0o755)


def test_install_queues_blocked_cron_commands(tmp_path, monkeypatch, decisions):
    from tools import approval
    monkeypatch.setattr(synus_bridge, "queue_mode_enabled", lambda: True)
    monkeypatch.setattr(synus_bridge, "_installed", False)
    seen = {}
    ctx = approval._CRON_CTX
    monkeypatch.setattr(approval, "_unattended_deny",
                        lambda command, c: {"approved": False, "message": "BLOCKED"})
    with jobs.use_cron_store(tmp_path / "cron"):
        job = _new_job(tmp_path)
        synus_bridge.install()
        token = synus_bridge.enter_run(job["id"])
        try:
            # the contextvars are copied into the worker thread, as the scheduler does
            t = _spawn(lambda: seen.update(r=approval._unattended_deny("rm -rf /", ctx)))
            t.start()
            card = _wait_pending(job["id"])
            _answer(decisions, card["id"], "once")
            t.join(10)
            assert seen["r"] is None  # approved once: the command proceeds
        finally:
            synus_bridge.exit_run(token)
