"""A cron run that makes model calls but never produces a tool call or reply is cancelled."""

import threading
import time

import pytest


class _SilentAgent:
    """Model calls keep 'activity' fresh (as retries do) but nothing productive ever happens."""

    def __init__(self):
        self.tool_start_callback = None
        self.tool_complete_callback = None
        self.released = threading.Event()
        self.interrupted = []
        self.current_tool = None

    def run_conversation(self, prompt, task_id=None):
        self.released.wait(20)
        return {"final_response": "late"}

    def get_activity_summary(self):
        return {"seconds_since_activity": 0.0, "last_activity_desc": "API call #13",
                "api_call_count": 13, "current_tool": self.current_tool}

    def interrupt(self, message, **kwargs):
        self.interrupted.append(message)
        self.released.set()


def _fast_limits(monkeypatch, limit):
    from cron import scheduler, scheduler_no_output
    monkeypatch.setattr(scheduler_no_output, "no_output_limit_seconds", lambda: limit)
    monkeypatch.setattr(scheduler, "_cron_inactivity_seconds", lambda: 600.0)
    # The loop polls on a fixed local constant; shorten Event.wait for the watcher threads instead.
    real_wait = threading.Event.wait

    def wait(event, timeout=None):
        if timeout == 5.0:
            timeout = 0.05
        return real_wait(event, timeout)

    monkeypatch.setattr(threading.Event, "wait", wait)


def test_silent_run_is_cancelled_with_a_clear_error(monkeypatch):
    from cron import scheduler

    _fast_limits(monkeypatch, 0.3)
    agent = _SilentAgent()
    started = time.monotonic()
    with pytest.raises(TimeoutError) as err:
        scheduler._run_agent_with_watchdog(
            agent, "p", {"schedule": {"kind": "every"}}, "j", "seo-loop", "t", None)
    assert time.monotonic() - started < 10
    assert "no output" in str(err.value)
    assert "13 model calls" in str(err.value)
    assert agent.interrupted


def test_tool_progress_and_running_tools_keep_the_run_alive(monkeypatch):
    from cron import scheduler

    _fast_limits(monkeypatch, 0.4)
    agent = _SilentAgent()

    def run(prompt, task_id=None):
        for _ in range(8):  # 0.8s total, longer than the limit, but a tool event lands every 0.1s
            time.sleep(0.1)
            agent.tool_start_callback("c", "terminal", {})
        agent.current_tool = "terminal"  # a long tool call: the inactivity watchdog owns this case
        time.sleep(0.7)
        return {"final_response": "done"}

    agent.run_conversation = run
    result = scheduler._run_agent_with_watchdog(
        agent, "p", {"schedule": {"kind": "every"}}, "j", "seo-loop", "t", None)
    assert result["final_response"] == "done"


def test_limit_zero_disables_and_config_key_is_read(tmp_path, monkeypatch):
    from cron.scheduler_no_output import DEFAULT_NO_OUTPUT_SECONDS, no_output_limit_seconds
    from hermes_constants import get_hermes_home

    assert no_output_limit_seconds() == DEFAULT_NO_OUTPUT_SECONDS
    cfg = get_hermes_home() / "config.yaml"
    cfg.write_text("cron:\n  no_output_timeout_seconds: 0\n", encoding="utf-8")
    assert no_output_limit_seconds() == 0.0
    cfg.write_text("cron:\n  no_output_timeout_seconds: 42\n", encoding="utf-8")
    assert no_output_limit_seconds() == 42.0
