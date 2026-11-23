"""Browser idle cleanup must not fire during a running agent turn, must retire everything attached to the
browser it tears down (CDP supervisors, then the harness daemon), and the stray-daemon sweep must only ever
signal a verified stale daemon of this install."""

import os
from types import SimpleNamespace
from unittest.mock import patch

import pytest

from hermes_cli.process_identity import SPAWN_ENV_VAR, build_spawn_tag
from tools import browser_session as bs
from tools import browser_session_lifecycle as lifecycle
from tools import browser_use_daemons as daemons
from tools.browser_supervisor import _SupervisorRegistry

_STATE = ("_active_sessions", "_session_last_activity", "_session_owner_homes", "_cleanup_failures",
          "_session_tasks")


@pytest.fixture
def janitor_state():
    saved = {name: getattr(bs, name).copy() for name in _STATE}
    timeout = bs.BROWSER_SESSION_INACTIVITY_TIMEOUT
    for name in _STATE:
        getattr(bs, name).clear()
    bs.BROWSER_SESSION_INACTIVITY_TIMEOUT = 100
    lifecycle._active_turns.clear()
    yield
    lifecycle._active_turns.clear()
    bs.BROWSER_SESSION_INACTIVITY_TIMEOUT = timeout
    for name, value in saved.items():
        getattr(bs, name).clear()
        getattr(bs, name).update(value)


def _open_idle_session(key="t1", idle_for=200):
    bs._active_sessions[key] = {"session_name": "s", "bb_session_id": None, "launcher_key": key,
                                "features": {"local": True}, "cdp_url": "http://127.0.0.1:41000"}
    lifecycle.update_session_activity(key)
    bs._session_last_activity[key] -= idle_for


class TestIdleWhileTurnActive:
    def test_session_of_a_running_turn_is_not_cleaned_and_idle_clock_restarts_at_turn_end(self, janitor_state):
        _open_idle_session("t1")
        with patch("tools.browser_launcher.stop_browser") as stop:
            with lifecycle.browser_turn_scope("t1"):
                lifecycle.cleanup_inactive_sessions()  # 200 s silent, but the model call is still running
                assert "t1" in bs._active_sessions
            stop.assert_not_called()

            lifecycle.cleanup_inactive_sessions()  # the turn just ended: the clock restarted
            assert "t1" in bs._active_sessions
            stop.assert_not_called()

            bs._session_last_activity["t1"] -= 200  # genuinely idle after the turn
            lifecycle.cleanup_inactive_sessions()
        assert "t1" not in bs._active_sessions
        stop.assert_called_once_with("t1")

    def test_named_session_follows_the_task_browser_exec_bound_it_to(self, janitor_state):
        _open_idle_session("bu-named-signup")
        lifecycle.bind_session_task("bu-named-signup", "task-7")
        with patch("tools.browser_launcher.stop_browser") as stop, lifecycle.browser_turn_scope("task-7"):
            lifecycle.cleanup_inactive_sessions()
        assert "bu-named-signup" in bs._active_sessions
        stop.assert_not_called()

    def test_other_tasks_sessions_are_still_cleaned(self, janitor_state):
        _open_idle_session("t1")
        with patch("tools.browser_launcher.stop_browser") as stop, lifecycle.browser_turn_scope("someone-else"):
            lifecycle.cleanup_inactive_sessions()
        assert "t1" not in bs._active_sessions
        stop.assert_called_once_with("t1")

    def test_a_wedged_turn_is_reaped_past_the_configured_ceiling(self, janitor_state):
        _open_idle_session("t1", idle_for=500)
        with (patch("tools.browser_session_cloud.turn_active_inactivity_timeout", return_value=400),
              patch("tools.browser_launcher.stop_browser") as stop,
              lifecycle.browser_turn_scope("t1")):
            lifecycle.cleanup_inactive_sessions()
        assert "t1" not in bs._active_sessions
        stop.assert_called_once_with("t1")

    def test_ceiling_is_a_browser_config_key(self, tmp_path, monkeypatch):
        from tools.browser_session_cloud import turn_active_inactivity_timeout
        from tools import browser_session_cloud as cloud
        monkeypatch.setattr(cloud, "browser_section", lambda: {"turn_active_inactivity_timeout": 900})
        assert turn_active_inactivity_timeout() == 900
        monkeypatch.setattr(cloud, "browser_section", lambda: {})
        assert turn_active_inactivity_timeout() >= 900  # shipped default, well above the idle timeout


class TestIdleCleanupTearsDownClientsFirst:
    def test_supervisors_then_daemon_then_browser(self, janitor_state):
        _open_idle_session("t1")
        order = []
        with (patch("tools.browser_session_cdp.stop_cdp_supervisor", lambda key: order.append(("sup", key))),
              patch("tools.browser_session_cdp.stop_cdp_supervisors_for_endpoint",
                    lambda url: order.append(("sup-endpoint", url))),
              patch("tools.browser_use_daemons.stop_session_daemons",
                    lambda match: order.append(("daemons", match("t1"), match("other")))),
              patch("tools.browser_launcher.stop_browser", lambda key: order.append(("browser", key)))):
            lifecycle.cleanup_inactive_sessions()
        assert order == [("sup", "t1"), ("sup-endpoint", "http://127.0.0.1:41000"),
                         ("daemons", True, False), ("browser", "t1")]

    def test_task_cleanup_retires_daemon_of_a_session_that_never_published(self, janitor_state):
        stopped = []
        lifecycle.bind_session_task("bu-named-failed-signup", "task-9")
        with patch("tools.browser_use_daemons.stop_session_daemons",
                   lambda match: stopped.append([k for k in ("task-9", "bu-named-failed-signup", "unrelated")
                                                 if match(k)])):
            lifecycle.cleanup_browser("task-9")
        assert stopped == [["task-9", "bu-named-failed-signup"]]


class _FakeSupervisor:
    def __init__(self, cdp_url):
        self.cdp_url, self.stopped = cdp_url, False

    def stop(self):
        self.stopped = True


class TestSupervisorEndpointStop:
    def test_only_supervisors_dialling_that_loopback_port_stop(self):
        registry = _SupervisorRegistry()
        mine = _FakeSupervisor("ws://127.0.0.1:41000/devtools/browser/abc")
        other_port = _FakeSupervisor("ws://127.0.0.1:41001/devtools/browser/def")
        cloud = _FakeSupervisor("wss://connect.example.com:41000/?token=x")
        registry._by_task.update({"task-a": mine, "task-b": other_port, "task-c": cloud})

        registry.stop_endpoint("http://127.0.0.1:41000")

        assert (mine.stopped, other_port.stopped, cloud.stopped) == (True, False, False)
        assert set(registry._by_task) == {"task-b", "task-c"}

    def test_a_remote_endpoint_stops_nothing(self):
        registry = _SupervisorRegistry()
        cloud = _FakeSupervisor("wss://connect.example.com/?token=x")
        registry._by_task["task-c"] = cloud
        registry.stop_endpoint("wss://connect.example.com/?token=x")
        assert not cloud.stopped


class _FakeProc:
    def __init__(self, pid, *, argv=None, env=None, created=1000.0, uid=None):
        self.pid = pid
        self._argv = argv if argv is not None else ["/venv/bin/python", "-m", "browser_harness.daemon"]
        self._env = {SPAWN_ENV_VAR: build_spawn_tag(daemons.DAEMON_PURPOSE),
                     "BU_CDP_URL": "http://127.0.0.1:41000", **(env or {})}
        self._created = created
        self._uid = os.getuid() if uid is None and hasattr(os, "getuid") else uid

    def cmdline(self):
        return self._argv

    def environ(self):
        return self._env

    def create_time(self):
        return self._created

    def uids(self):
        return SimpleNamespace(real=self._uid)


def _sweep(*procs, endpoint_dead=lambda url: True, now=10_000.0):
    killed = []
    reaped = daemons.reap_stale_harness_daemons(
        processes=procs, endpoint_dead=endpoint_dead, now=now,
        terminate=lambda pid, created: killed.append((pid, created)) or True)
    return reaped, killed


@pytest.fixture(autouse=True)
def _no_records():
    daemons._records.clear()
    yield
    daemons._records.clear()


class TestStaleDaemonReaper:
    def test_verified_stale_daemon_is_stopped_with_its_start_time(self):
        reaped, killed = _sweep(_FakeProc(501, created=1234.5))
        assert reaped == [501]
        assert killed == [(501, 1234.5)]

    @pytest.mark.parametrize("argv", [
        ["python", "-c", "import browser_harness.daemon"],               # substring only
        ["tail", "-f", "browser_harness.daemon.log"],
        ["/venv/bin/python", "-m", "browser_harness.run"],               # a call, not the daemon
        ["/venv/bin/python", "browser_harness.daemon", "-m"],            # tokens in the wrong order
    ])
    def test_argv_lookalikes_are_never_touched(self, argv):
        assert _sweep(_FakeProc(502, argv=argv)) == ([], [])

    def test_daemon_without_this_installs_spawn_tag_is_never_touched(self):
        untagged = _FakeProc(503)
        del untagged._env[SPAWN_ENV_VAR]
        foreign = _FakeProc(504)
        parts = build_spawn_tag(daemons.DAEMON_PURPOSE).split(":")
        parts[1] = "0" * 12
        foreign._env[SPAWN_ENV_VAR] = ":".join(parts)
        other_purpose = _FakeProc(505, env={SPAWN_ENV_VAR: build_spawn_tag("mcp-helper")})
        assert _sweep(untagged, foreign, other_purpose) == ([], [])

    def test_daemon_whose_browser_still_answers_is_kept(self):
        assert _sweep(_FakeProc(506), endpoint_dead=lambda url: False) == ([], [])

    def test_daemon_with_no_cdp_endpoint_is_kept(self):
        no_cdp = _FakeProc(507)
        del no_cdp._env["BU_CDP_URL"]
        assert _sweep(no_cdp) == ([], [])

    def test_young_daemon_is_kept(self):
        assert _sweep(_FakeProc(508, created=9_950.0), now=10_000.0) == ([], [])

    def test_daemon_a_live_session_here_claims_is_kept(self):
        daemons._records["task-1"] = {("id",): daemons.DaemonRecord(("id",), 509, 1000.0)}
        assert _sweep(_FakeProc(509)) == ([], [])

    @pytest.mark.platforms("posix")
    def test_another_users_daemon_is_kept(self):
        assert _sweep(_FakeProc(510, uid=os.getuid() + 1)) == ([], [])

    def test_unreadable_process_is_skipped_not_fatal(self):
        import psutil

        class _Denied(_FakeProc):
            def environ(self):
                raise psutil.AccessDenied(self.pid)

        reaped, killed = _sweep(_Denied(511), _FakeProc(512))
        assert (reaped, killed) == ([512], [(512, 1000.0)])

    def test_kill_rechecks_pid_and_start_time(self):
        proc = SimpleNamespace(terminated=False)
        proc.terminate = lambda: setattr(proc, "terminated", True)
        with patch.object(daemons, "_verified_daemon", return_value=None) as verify:
            assert daemons._terminate(600, 1234.5) is False  # pid reused or gone: no signal
        verify.assert_called_once_with(600, 1234.5)
        assert not proc.terminated


class TestSessionDaemonRecord:
    def test_recorded_daemon_is_reloaded_then_terminated_with_its_session(self):
        proc = SimpleNamespace(create_time=lambda: 77.0)
        env = {"BU_NAME": "r7k2"}
        with (patch("tools.browser_use_cli._published_daemon_pid", return_value=321),
              patch.object(daemons, "_verified_daemon", return_value=proc)):
            daemons.record_session_daemon("task-1", env)
        identity = daemons._records["task-1"][next(iter(daemons._records["task-1"]))].identity
        assert identity[-1] == "r7k2"

        calls = []
        with (patch.object(daemons, "_verified_daemon", return_value=proc),
              patch("tools.browser_use_cli._reload_daemons", lambda ids: calls.append(("reload", ids))),
              patch.object(daemons, "_terminate", lambda pid, created: calls.append(("term", pid, created)))):
            assert daemons.stop_session_daemons(lambda key: key == "task-1") == 1
        assert calls == [("reload", [identity]), ("term", 321, 77.0)]
        assert "task-1" not in daemons._records

    def test_other_sessions_daemons_are_left_recorded(self):
        record = daemons.DaemonRecord(("d", "x"), 322, 1.0)
        daemons._records.update({"task-1": {record.identity: record}, "task-2": {record.identity: record}})
        with patch.object(daemons, "_verified_daemon", return_value=None):
            daemons.stop_session_daemons(lambda key: key == "task-1")
        assert set(daemons._records) == {"task-2"}

    def test_already_dead_daemon_is_not_signalled(self):
        record = daemons.DaemonRecord(("d", "x"), 323, 1.0)
        daemons._records["task-1"] = {record.identity: record}
        with (patch.object(daemons, "_verified_daemon", return_value=None),
              patch("tools.browser_use_cli._reload_daemons") as reload,
              patch.object(daemons, "_terminate") as term):
            daemons.stop_session_daemons(lambda key: True)
        reload.assert_not_called()
        term.assert_not_called()

    def test_unverifiable_pid_is_not_recorded(self):
        with (patch("tools.browser_use_cli._published_daemon_pid", return_value=321),
              patch.object(daemons, "_verified_daemon", return_value=None)):
            daemons.record_session_daemon("task-1", {"BU_NAME": "r7k2"})
        assert daemons._records == {}
