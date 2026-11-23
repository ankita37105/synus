"""A manual run started inline must not hold the calling tool: list and cancel stay answerable."""

import json
import threading
import time

from tools import cronjob_tools


def test_run_returns_while_job_runs_and_list_cancel_answer(monkeypatch):
    from cron.jobs import create_job

    job = create_job(prompt="x", schedule="every 1h", name="loop")
    release = threading.Event()
    entered = threading.Event()

    def blocked_run(claimed, extra_prompt=None):
        entered.set()
        release.wait(120)
        return {"claimed": True, "success": True, "error": None}

    monkeypatch.setattr(cronjob_tools, "_run_claimed_job", blocked_run)
    monkeypatch.setattr(cronjob_tools, "_MANUAL_RUN_WAIT_SECONDS", 0.3)
    # No routable session: the background path declines and the run would have been inline.
    monkeypatch.setattr(cronjob_tools, "_try_dispatch_background_run", lambda *a, **k: None)
    monkeypatch.setattr(cronjob_tools, "_forward_relay_fronted_run", lambda *a, **k: None)
    monkeypatch.setattr(cronjob_tools, "_hand_off_primary_routed_run", lambda *a, **k: None)
    try:
        started = time.monotonic()
        out = json.loads(cronjob_tools.cronjob(action="run", job_id=job["id"]))
        assert time.monotonic() - started < 60
        assert entered.is_set()
        assert out["success"] is True
        assert out["job"]["execution_mode"] == "detached"
        assert out["job"]["execution_success"] is None

        started = time.monotonic()
        listed = json.loads(cronjob_tools.cronjob(action="list"))
        cancelled = json.loads(cronjob_tools.cronjob(action="cancel", job_id=job["id"]))
        assert time.monotonic() - started < 60  # the job is held for 120s
        assert listed["count"] == 1
        assert cancelled["success"] is True
    finally:
        release.set()


def test_finished_inline_run_still_reports_its_result(monkeypatch):
    monkeypatch.setattr(
        cronjob_tools, "_run_claimed_job",
        lambda claimed, extra_prompt=None: {"claimed": True, "success": False, "error": "boom"})
    result = cronjob_tools._run_claimed_job_bounded({"id": "abc12345", "name": "n"})
    assert result == {"claimed": True, "success": False, "error": "boom"}
