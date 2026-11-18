"""Contract test: the Python vault client against the Go daemon's own examples.

``docs/specs/pvault-node-fixtures.json`` is generated from the real ``synus-vaultd`` by
``link/internal/vaultd`` ``TestContractFixtures``. Here every agent-facing case is replayed through
``SynusBrokerBackend``: the request it encodes must equal the recorded request, the recorded response must
parse to the recorded result (or to fixed error text for the recorded error code), and nothing a model
can read may carry a value.
"""

from __future__ import annotations

import json
import socket
import struct
import threading
from pathlib import Path

import pytest

from agent import vault_backend as vb

FIXTURES = Path(__file__).resolve().parents[3] / "docs" / "specs" / "pvault-node-fixtures.json"
SENTINELS = ("pw-SENTINEL-1234", "pw-PENDING-SENTINEL", "sk-SENTINEL-ENVKEY", "SESSION-SENTINEL", "LS-SENTINEL")


def _load():
    return json.loads(FIXTURES.read_text(encoding="utf-8"))


DOC = _load()
AGENT_CASES = [c for c in DOC["cases"] if c["peer"] == "agent" and c["request"]["op"] != "approval_issue"]


def _recv(sock, n):
    buf = b""
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise OSError
        buf += chunk
    return buf


class Replay:
    """A connector whose far end checks the request frame and answers with the recorded response."""

    def __init__(self, case):
        self.case = case
        self.seen = None

    def connector(self, timeout):
        a, b = socket.socketpair()

        def serve():
            try:
                req = json.loads(_recv(b, struct.unpack(">I", _recv(b, 4))[0]))
                self.seen = req
                resp = dict(self.case["response"])
                resp["id"] = req["id"]
                data = json.dumps(resp).encode()
                b.sendall(struct.pack(">I", len(data)) + data)
            except OSError:
                pass
            finally:
                b.close()

        threading.Thread(target=serve, daemon=True).start()
        return a

    def backend(self):
        return vb.SynusBrokerBackend("unused", connector=self.connector)


def _call(backend, op, a):
    if op == "status":
        return backend.status()
    if op == "list":
        return backend.list_items(a.get("type"))
    if op == "login":
        return backend.login(a["item"], a["cdp_url"], a["target_id"], a.get("start_url"))
    if op == "fill":
        return backend.fill(a["item"], a["cdp_url"], a["target_id"], a["fields"], a["submit"])
    if op == "totp_fill":
        return backend.totp_fill(a["item"], a["cdp_url"], a["target_id"], a["selector"], a.get("submit"))
    if op == "save_login":
        return backend.save_login(a["origin"], a["username"], a["password"], a.get("label", ""))
    if op == "session_capture":
        return backend.session_capture(a["cdp_url"], a["target_id"], a["origin"])
    if op == "session_apply":
        return backend.session_apply(a["cdp_url"], a["target_id"], a["origin"])
    if op == "session_status":
        return backend.session_status(a.get("origin"))
    if op == "http":
        return backend.http(a)
    raise AssertionError(f"no client method for op {op}")


@pytest.mark.parametrize("case", AGENT_CASES, ids=[c["name"] for c in AGENT_CASES])
def test_replay_matches_daemon_examples(case):
    rp = Replay(case)
    req = case["request"]
    resp = case["response"]
    backend = rp.backend()
    if resp["ok"]:
        got = _call(backend, req["op"], req["args"])
        if req["op"] == "list":
            assert got == resp["result"]["items"]
        else:
            assert got == resp["result"]
    else:
        code = resp["error"]["code"]
        with pytest.raises(vb.VaultBackendError) as ei:
            _call(backend, req["op"], req["args"])
        want_code = code if code in vb._SAFE_MESSAGES else "internal"
        assert ei.value.code == want_code
        if code == "site_owned_elsewhere":
            data = resp["error"]["data"]
            assert ei.value.owner == data["owner"]
            assert ei.value.message == vb.site_owned_message(data["owner"], data["owner_id"])
        else:
            assert ei.value.message == vb._SAFE_MESSAGES[want_code]
    # The client sent exactly the recorded frame (the id is the client's own).
    assert rp.seen is not None, "client sent nothing"
    assert rp.seen["v"] == req["v"] and rp.seen["op"] == req["op"]
    assert rp.seen["args"] == req["args"], f"{case['name']}: client encodes different args than the daemon example"


def test_every_daemon_error_code_has_fixed_client_text():
    missing = [c for c in DOC["error_codes"] if c not in vb._SAFE_MESSAGES]
    assert not missing, f"daemon error codes without fixed client text: {missing}"
    for code in DOC["error_codes"]:
        text = vb._SAFE_MESSAGES[code]
        assert text and "{" not in text


def test_fixture_covers_the_ops_the_client_uses():
    ops = {c["request"]["op"] for c in DOC["cases"]}
    assert {"status", "list", "login", "fill", "totp_fill", "http", "save_login", "session_capture", "session_apply",
            "session_status", "exec_run", "approval_issue"} <= ops
    names = {c["name"] for c in DOC["cases"]}
    for n in ("login_pending_item", "session_apply_blank_tab", "login_start_url_origin_mismatch", "login_unsafe_field",
              "login_failed", "fill_alias_ok", "totp_fill_alias_ok", "http_host_not_allowed",
              "exec_run_approval_required", "exec_env_agent_refused"):
        assert n in names


def test_client_never_implements_exec_env():
    # exec_env is gone: no op returns values to the agent. exec_run (run the approved command inside vaultd and
    # return redacted output) belongs to the synus-secrets CLI only.
    assert not hasattr(vb.SynusBrokerBackend, "exec_env")
    assert not hasattr(vb.SynusBrokerBackend, "exec_run")


def _fill_case(name):
    return next(c for c in DOC["cases"] if c["name"] == name)


def test_login_result_maps_to_model_result_without_values():
    from tools.browser_vault_broker import login_tool_result

    ok = json.loads(login_tool_result(_fill_case("login_ok")["response"]["result"], "https://x"))
    assert ok["success"] is True and ok["logged_in"] is True and ok["origin"] == "https://shop.example"
    assert ok["session_cookies"] == 2 and "never see the password" in ok["next"]
    pend = json.loads(login_tool_result(_fill_case("login_pending_item")["response"]["result"], "https://x"))
    assert pend["origin"] == "https://news.example"
    for out in (ok, pend):
        text = json.dumps(out)
        assert not any(s in text for s in SENTINELS)
        assert "bob" not in text and "carol" not in text


def test_login_refusals_have_their_own_fixed_texts():
    for name, code in (("login_start_url_origin_mismatch", "origin_mismatch"), ("login_unsafe_field", "unsafe_field"),
                       ("login_failed", "login_failed"), ("login_not_found", "not_found"), ("login_no_target", "no_target")):
        assert _fill_case(name)["response"]["error"]["code"] == code
        assert vb._SAFE_MESSAGES[code] != vb._SAFE_MESSAGES["internal"]


def test_old_fill_names_are_aliases_that_type_nothing_into_the_agent_browser():
    fill = _fill_case("fill_alias_ok")["response"]["result"]
    assert fill["logged_in"] is True and fill["submitted"] is True
    assert _fill_case("totp_fill_alias_ok")["response"]["result"]["handled_by"] == "login"


def test_pending_item_from_save_login_is_listed_and_fillable_by_id():
    saved = _fill_case("save_login_ok")["response"]["result"]
    assert saved["pending_id"] == "p_FIXTURE-PENDING-ID" and saved["queued_to_inbox"] is True
    listed = _fill_case("list_with_pending")["response"]["result"]["items"]
    pend = next(i for i in listed if i["item_id"] == saved["pending_id"])
    assert pend["node_pending"] is True and pend["type"] == "login"
    fill = _fill_case("login_pending_item")["request"]["args"]
    assert fill["item"] == saved["pending_id"]


def test_nothing_value_bearing_in_agent_visible_responses():
    for c in DOC["cases"]:
        if c["peer"] != "agent" or c["name"] == "save_login_ok":
            continue
        text = json.dumps(c["response"])
        for s in SENTINELS:
            assert s not in text, c["name"]


def test_session_apply_applies_on_blank_tab_and_reports_stale():
    blank = _fill_case("session_apply_blank_tab")["response"]["result"]
    assert blank["applied"] is True and blank["cookies"] == 1
    stale = _fill_case("session_apply_stale")["response"]["result"]
    assert stale["applied"] is False and stale["stale"] is True


# -- pre-navigation apply (browser_exec hook) ------------------------------------------------------------

class _Sup:
    cdp_url = "ws://127.0.0.1:9222/devtools/browser/x"


class _FakeBroker:
    def __init__(self, apply_error=None):
        self.calls = []
        self.apply_error = apply_error

    def session_status(self, origin=None):
        return {"sessions": [{"origin": "https://shop.example", "captured_at": 1, "age_s": 5, "single_session": False}]}

    def session_apply(self, cdp_url, target_id, origin, item=""):
        self.calls.append((cdp_url, target_id, origin))
        if self.apply_error:
            raise vb.VaultBackendError(self.apply_error)
        return {"applied": True, "cookies": 2, "age_s": 5}


@pytest.fixture
def hooks(monkeypatch):
    import tools.browser_vault_broker as bvb
    import tools.browser_vault_tool as bvt

    monkeypatch.setattr(bvt, "_ensure_supervisor", lambda tid: _Sup())
    monkeypatch.setattr(bvt, "_focus_bound_origin", lambda *a, **k: (_ for _ in ()).throw(AssertionError("must not refocus")) )
    monkeypatch.setattr(bvb, "_target_id", lambda sup: "T1")
    bvb._applied.clear()
    bvb._session_cache.update({"at": 0.0, "origins": set()})
    return bvb


def test_pre_hook_applies_before_navigation_and_only_once(hooks, monkeypatch):
    broker = _FakeBroker()
    monkeypatch.setattr(hooks, "get_broker", lambda: broker)
    note = hooks.session_pre_hook("t1", 'new_tab("https://shop.example/login")')
    assert note and "before" in note
    assert broker.calls == [("http://127.0.0.1:9222", "T1", "https://shop.example")]
    # Already applied: neither pass applies it again.
    assert hooks.session_pre_hook("t1", 'new_tab("https://shop.example/login")') is None
    assert hooks._apply_hook(broker, "t1", 'goto_url("https://shop.example")') is None
    assert len(broker.calls) == 1


def test_pre_hook_leaves_origin_for_the_after_run_pass_when_tab_is_elsewhere(hooks, monkeypatch):
    broker = _FakeBroker(apply_error="origin_mismatch")
    monkeypatch.setattr(hooks, "get_broker", lambda: broker)
    assert hooks.session_pre_hook("t2", 'new_tab("https://shop.example")') is None
    assert "https://shop.example" not in hooks._applied.get("t2", set())
    # The after-run pass (page now on the origin) still gets its turn.
    import tools.browser_vault_tool as bvt
    monkeypatch.setattr(bvt, "_focus_bound_origin", lambda *a, **k: None)
    broker.apply_error = None
    note = hooks._apply_hook(broker, "t2", 'new_tab("https://shop.example")')
    assert note and "Reload" in note


def test_pre_hook_never_raises(hooks, monkeypatch):
    broker = _FakeBroker(apply_error="internal")
    monkeypatch.setattr(hooks, "get_broker", lambda: broker)
    assert hooks.session_pre_hook("t3", 'new_tab("https://shop.example")') is None


def test_session_item_for_only_one_account():
    """A saved session is applied on a bare mention of a site only when exactly one account has one."""
    from tools.browser_vault_broker import _session_item_for

    assert _session_item_for({"item_a"}) == "item_a"
    assert _session_item_for({""}) == ""          # legacy account-less session
    assert _session_item_for({"item_a", "item_b"}) is None
    assert _session_item_for(set()) is None
