"""Synus vault broker client: the agent talks to ``synus-vaultd`` and never sees a secret.

The daemon is faked with a TCP server speaking the frozen frame protocol (4-byte big-endian length +
JSON), since AF_UNIX is not available on every dev platform. Sentinel secrets prove nothing the
model can read (tool results, errors, redaction input) carries a value.
"""

from __future__ import annotations

import asyncio
import json
import socket
import struct
import threading
import types

import pytest

from agent import vault_backend as vb

PASSWORD = "S3NT1NEL-pw-9f2c1a"
USERNAME = "sentinel.user@example.test"


class FakeDaemon:
    """Single-threaded-per-connection fake of synus-vaultd on loopback TCP."""

    def __init__(self, handler):
        self.handler = handler
        self.requests: list[dict] = []
        self._srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self._srv.bind(("127.0.0.1", 0))
        self._srv.listen(8)
        self.port = self._srv.getsockname()[1]
        self._stop = False
        threading.Thread(target=self._serve, daemon=True).start()

    def _serve(self):
        while not self._stop:
            try:
                conn, _ = self._srv.accept()
            except OSError:
                return
            threading.Thread(target=self._one, args=(conn,), daemon=True).start()

    def _one(self, conn):
        try:
            def need(n):
                buf = b""
                while len(buf) < n:
                    chunk = conn.recv(n - len(buf))
                    if not chunk:
                        raise OSError
                    buf += chunk
                return buf
            req = json.loads(need(struct.unpack(">I", need(4))[0]))
            self.requests.append(req)
            out = self.handler(req["op"], req["args"])
            if out is None:
                threading.Event().wait(2)  # simulate a hung daemon
                return
            ok, body = out
            resp = {"v": 1, "id": req["id"], "ok": ok}
            resp["result" if ok else "error"] = body
            data = json.dumps(resp).encode()
            conn.sendall(struct.pack(">I", len(data)) + data)
        except OSError:
            pass
        finally:
            conn.close()

    def connector(self, timeout):
        s = socket.create_connection(("127.0.0.1", self.port), timeout=timeout)
        return s

    def backend(self, **kw):
        return vb.SynusBrokerBackend("unused", connector=self.connector, **kw)

    def close(self):
        self._stop = True
        self._srv.close()


ITEMS = [
    {"item_id": "i_shop", "type": "login", "label": "Shop", "fields": ["username", "password", "totp"],
     "origins": ["https://shop.example"], "allowed_hosts": ["api.shop.example"], "node_pending": False, "has_session": True},
    {"item_id": "i_key", "type": "env", "label": "Shop API", "fields": ["value"], "origins": [],
     "allowed_hosts": ["api.shop.example"], "node_pending": False, "has_session": False},
]


@pytest.fixture
def daemon():
    state = {"calls": []}

    def handler(op, args):
        state["calls"].append(op)
        if op == "list":
            return True, {"items": ITEMS}
        if op == "fill":
            return True, {"origin": "https://shop.example", "submitted": False,
                          "filled": [{"field": f["field"], "selector": f["selector"], "ok": True} for f in args["fields"]]}
        if op == "totp_fill":
            return True, {"origin": "https://shop.example", "filled": True, "valid_for_s": 12}
        if op == "save_login":
            return True, {"pending_id": "p_123", "queued_to_inbox": True}
        if op == "http":
            return True, {"status": 200, "headers": {"content-type": "text/plain"}, "body": "hello «vault:Shop API.value»",
                          "truncated": False, "redacted": 1}
        if op == "session_status":
            return True, {"sessions": [{"origin": "https://shop.example", "captured_at": 1, "age_s": 5, "single_session": False}]}
        if op == "session_apply":
            return True, {"applied": True, "cookies": 3, "age_s": 5}
        if op == "session_capture":
            return True, {"origin": "https://shop.example", "captured_at": 2, "cookies": 3, "origins": 1, "synced_to": []}
        return False, {"code": "bad_request", "message": "nope"}

    d = FakeDaemon(handler)
    d.state = state
    yield d
    d.close()


@pytest.fixture
def broker(daemon, monkeypatch):
    b = daemon.backend()
    monkeypatch.setattr(vb, "get_broker", lambda: b)
    monkeypatch.setattr("tools.browser_vault_broker.get_broker", lambda: b)
    return b


# ---------------------------------------------------------------- selection

def test_backend_selection_follows_env_and_default_socket(monkeypatch, tmp_path):
    monkeypatch.delenv("SYNUS_VAULT_SOCK", raising=False)
    monkeypatch.setattr(vb, "DEFAULT_SOCKET_PATH", str(tmp_path / "missing.sock"))
    vb._broker = None
    from agent.vault_store import VaultStore, get_vault_store

    assert vb.get_broker() is None
    assert isinstance(get_vault_store(), VaultStore)  # standalone Hermes: Fernet store, unchanged
    assert isinstance(vb.get_backend(), vb.FernetVaultBackend)

    monkeypatch.setenv("SYNUS_VAULT_SOCK", str(tmp_path / "v.sock"))
    assert isinstance(vb.get_broker(), vb.SynusBrokerBackend)
    assert isinstance(get_vault_store(), vb.BrokerVaultStore)

    monkeypatch.delenv("SYNUS_VAULT_SOCK")
    (tmp_path / "default.sock").write_text("")
    monkeypatch.setattr(vb, "DEFAULT_SOCKET_PATH", str(tmp_path / "default.sock"))
    assert isinstance(vb.get_broker(), vb.SynusBrokerBackend)


def test_fernet_adapter_lists_metadata_only(tmp_path):
    from agent.vault_store import VaultStore

    store = VaultStore(tmp_path / "vault")
    store.add_item("login", "Site", {"identifier_type": "email", "identifier": "a@b.c", "password": PASSWORD},
                   origin="https://site.example")
    items = vb.FernetVaultBackend(store).list_items()
    assert items[0]["label"] == "Site" and items[0]["origins"] == ["https://site.example"]
    assert PASSWORD not in json.dumps(items)


# ---------------------------------------------------------------- wire + errors

def test_list_returns_labels_and_field_names_only(broker):
    items = broker.list_items()
    assert [i["label"] for i in items] == ["Shop", "Shop API"]
    out = json.loads(__import__("tools.browser_vault_broker", fromlist=["x"]).broker_list(broker))
    assert out["items"][0]["handle"] == "i_shop" and out["items"][0]["two_factor"] == "automatic"
    assert "password" in out["items"][0]["fields"]  # a field NAME, never a value


def test_store_view_is_metadata_only(broker):
    store = vb.BrokerVaultStore(broker)
    assert {m.label for m in store.list_items()} == {"Shop", "Shop API"}
    assert store.get_meta("i_shop").has_otp
    from agent.vault_store import VaultError
    with pytest.raises(VaultError):
        store.resolve_secret("i_shop")


def test_error_text_is_fixed_and_ignores_daemon_message(monkeypatch):
    d = FakeDaemon(lambda op, a: (False, {"code": "origin_mismatch", "message": f"leak {PASSWORD}"}))
    try:
        with pytest.raises(vb.VaultBackendError) as ei:
            d.backend().list_items()
        assert ei.value.code == "origin_mismatch" and PASSWORD not in str(ei.value)
    finally:
        d.close()


def test_unknown_error_code_is_generic():
    d = FakeDaemon(lambda op, a: (False, {"code": f"weird-{PASSWORD}", "message": PASSWORD}))
    try:
        with pytest.raises(vb.VaultBackendError) as ei:
            d.backend().status()
        assert ei.value.message == "vault unavailable" and PASSWORD not in ei.value.code
    finally:
        d.close()


def test_unreachable_socket_says_vault_unavailable():
    b = vb.SynusBrokerBackend("x", connector=lambda t: (_ for _ in ()).throw(ConnectionRefusedError()))
    with pytest.raises(vb.VaultUnavailable) as ei:
        b.list_items()
    assert str(ei.value) == "vault unavailable"
    plain = vb.SynusBrokerBackend("/definitely/not/here.sock")
    with pytest.raises(vb.VaultUnavailable):
        plain.list_items()


def test_socket_timeout_is_bounded():
    d = FakeDaemon(lambda op, a: None)
    try:
        with pytest.raises(vb.VaultBackendError) as ei:
            d.backend(op_timeout=0.3).list_items()
        assert ei.value.code == "timeout"
    finally:
        d.close()


# ---------------------------------------------------------------- browser actions

class _Sup:
    cdp_url = "ws://127.0.0.1:9222/devtools/browser/abc"
    _loop = object()
    _state_lock = threading.Lock()
    _page_session_id = "sid"


INSPECTION = json.dumps([
    {"autocomplete": "username", "formIndex": 0, "index": 0, "label": "Email", "name": "email", "type": "text"},
    {"autocomplete": "current-password", "formIndex": 0, "index": 1, "label": "Password", "name": "password", "type": "password"},
])


@pytest.fixture
def page(monkeypatch):
    import tools.browser_vault_tool as bvt
    import tools.browser_vault_broker as bvb

    evals: list[str] = []

    def fake_eval(task_id, expr):
        evals.append(expr)
        if "data-hermes-vault-slot" in expr and "setAttribute" in expr:
            return {"success": True, "result": INSPECTION}
        if "input[type=password]" in expr:
            return {"success": True, "result": "false"}
        return {"success": True, "result": "1"}

    monkeypatch.setattr(bvt, "_eval_js", fake_eval)
    monkeypatch.setattr(bvt, "_focus_bound_origin", lambda *a, **k: "https://shop.example")
    monkeypatch.setattr(bvt, "_ensure_supervisor", lambda tid: _Sup())
    monkeypatch.setattr(bvt, "_current_page_origin", lambda tid: "https://shop.example")
    monkeypatch.setattr(bvb, "_target_id", lambda sup: "TARGET-1")
    return types.SimpleNamespace(evals=evals, mod=bvb)


def test_fill_sends_cdp_url_and_target_and_returns_no_secret(daemon, broker, page):
    out = page.mod.broker_fill(broker, "i_shop", "t1")
    req = next(r for r in daemon.requests if r["op"] == "fill")["args"]
    assert req["cdp_url"] == "http://127.0.0.1:9222" and req["target_id"] == "TARGET-1" and req["item"] == "i_shop"
    assert [f["field"] for f in req["fields"]] == ["username", "password"]
    assert all(f["selector"].startswith('[data-hermes-vault-slot="') for f in req["fields"])
    res = json.loads(out)
    assert res["success"] and res["filled_fields"] == 2 and res["origin"] == "https://shop.example"
    assert PASSWORD not in out and USERNAME not in out
    assert any("removeAttribute" in e for e in page.evals)  # selector stamps cleaned up


def test_fill_refuses_wrong_origin_before_calling_the_daemon(daemon, broker, page, monkeypatch):
    import tools.browser_vault_tool as bvt
    monkeypatch.setattr(bvt, "_current_page_origin", lambda tid: "https://evil.example")
    out = json.loads(page.mod.broker_fill(broker, "i_shop", "t1"))
    assert not out["success"] and out["error"] == "origin mismatch: saved login is for https://shop.example"
    assert "fill" not in daemon.state["calls"]


def test_fill_daemon_origin_mismatch_is_generic_and_lists_saved_origin(daemon, broker, page):
    daemon.handler = lambda op, a: (True, {"items": ITEMS}) if op == "list" else (False, {"code": "origin_mismatch", "message": PASSWORD})
    out = page.mod.broker_fill(broker, "i_shop", "t1")
    assert "origin mismatch: saved login is for https://shop.example" in out and PASSWORD not in out


def test_fill_rejects_non_login_items(broker, page):
    out = json.loads(page.mod.broker_fill(broker, "i_key", "t1"))
    assert not out["success"] and "synus-secrets run" in out["error"]


def test_enter_code_uses_totp_fill_and_never_returns_a_code(daemon, broker, page, monkeypatch):
    import tools.browser_vault_tool as bvt
    monkeypatch.setattr(bvt, "_eval_js", lambda t, e: {"success": True, "result": json.dumps(
        [{"autocomplete": "one-time-code", "formIndex": 0, "index": 4, "label": "Code", "name": "otp", "type": "text"}])})
    out = page.mod.broker_enter_code(broker, "i_shop", "t1")
    req = next(r for r in daemon.requests if r["op"] == "totp_fill")["args"]
    assert req["selector"].endswith(':4"]') and json.loads(out)["success"]


def test_enter_code_without_authenticator_falls_back_to_user_prompt(broker, page):
    assert page.mod.broker_enter_code(broker, "i_key", "t1") == ""


def test_save_login_goes_to_broker_and_tells_model_user_will_confirm(daemon, broker, page, monkeypatch):
    from agent.redact import redact_registered_vault_values
    from agent.vault_backends import unlock

    monkeypatch.setattr(unlock, "get_save_login_prompt_callback",
                        lambda: (lambda origin, host: {"identifier": USERNAME, "password": PASSWORD}))
    monkeypatch.setattr(unlock, "can_prompt_here", lambda: True)
    out = page.mod.broker_save_login(broker, "", "t1")
    req = next(r for r in daemon.requests if r["op"] == "save_login")["args"]
    assert req["origin"] == "https://shop.example" and req["username"] == USERNAME and req["password"] == PASSWORD
    res = json.loads(out)
    assert res["success"] and res["saved"] and "user will be asked to confirm" in res["message"]
    assert PASSWORD not in out and USERNAME not in out
    assert PASSWORD not in redact_registered_vault_values(f"x {PASSWORD}")  # registered for redaction anyway


def test_save_login_declined_and_headless(broker, page, monkeypatch):
    from agent.vault_backends import unlock

    monkeypatch.setattr(unlock, "can_prompt_here", lambda: False)
    assert json.loads(page.mod.broker_save_login(broker, "", "t1"))["error_type"] == "prompt_unavailable"
    monkeypatch.setattr(unlock, "can_prompt_here", lambda: True)
    monkeypatch.setattr(unlock, "get_save_login_prompt_callback", lambda: (lambda o, h: None))
    assert json.loads(page.mod.broker_save_login(broker, "", "t1"))["error_type"] == "save_declined"


def test_tool_handler_routes_through_broker_and_keeps_schema(daemon, broker, page, monkeypatch):
    import tools.browser_vault_tool as bvt

    monkeypatch.setattr(bvt, "_fenced_page_op", lambda tid, fn: fn())
    listed = json.loads(bvt._handle_vault({"action": "list"}, task_id="t1"))
    assert listed["items"][0]["label"] == "Shop"
    filled = json.loads(bvt._handle_vault({"action": "fill", "handle": "i_shop"}, task_id="t1"))
    assert filled["success"]
    assert json.loads(bvt._handle_vault({"action": "fill", "handle": "i_shop", "target": "preview"}, task_id="t1"))["error_type"] == "invalid_target"
    assert set(bvt.BROWSER_VAULT_SCHEMA["parameters"]["properties"]) == {"action", "handle", "backend", "label", "target"}


# ---------------------------------------------------------------- http placeholders + terminal

def test_http_placeholder_is_sent_unexpanded_and_response_is_masked(daemon, broker):
    res = vb.http_with_placeholders("get", "https://api.shop.example/orders",
                                    {"Authorization": "Bearer {{vault:Shop API.value}}"})
    req = next(r for r in daemon.requests if r["op"] == "http")["args"]
    assert req["headers"]["Authorization"] == "Bearer {{vault:Shop API.value}}" and req["method"] == "GET"
    assert req["follow_redirects"] is False and req["max_response_bytes"] <= 1048576
    assert "«vault:Shop API.value»" in res["body"] and res["redacted"] == 1


def test_web_extract_routes_placeholder_urls_through_broker(daemon, broker, monkeypatch):
    from tools.web_tools import web_extract_tool

    monkeypatch.setenv("SYNUS_VAULT_SOCK", "tcp-fake")
    out = asyncio.run(web_extract_tool(["https://api.shop.example/me?key={{vault:Shop API.value}}"]))
    res = json.loads(out)["results"][0]
    assert res["content"].startswith("hello") and res["error"] is None
    req = next(r for r in daemon.requests if r["op"] == "http")["args"]
    assert req["url"].endswith("key={{vault:Shop API.value}}")


def test_web_extract_placeholder_without_vault_fails_closed(monkeypatch):
    from tools.web_tools import web_extract_tool

    monkeypatch.delenv("SYNUS_VAULT_SOCK", raising=False)
    monkeypatch.setattr(vb, "DEFAULT_SOCKET_PATH", "/nonexistent/vault.sock")
    vb._broker = None
    res = json.loads(asyncio.run(web_extract_tool(["https://a.example/?k={{vault:X.value}}"])))["results"][0]
    assert res["content"] == "" and "vault" in res["error"]
    assert vb.web_extract_with_placeholders(["https://a.example/"]) is None


def test_http_error_text_never_carries_values(daemon, broker):
    daemon.handler = lambda op, a: (False, {"code": "host_not_allowed", "message": f"{PASSWORD} https://x?k={PASSWORD}"})
    out = vb.web_extract_with_placeholders(["https://evil.example/?k={{vault:Shop API.value}}"])
    assert PASSWORD not in out and "not allowed" in out


def test_terminal_command_with_placeholder_is_refused_not_executed(monkeypatch):
    import tools.terminal_tool as tt

    monkeypatch.setenv("SYNUS_VAULT_SOCK", "tcp-fake")
    monkeypatch.setattr(tt, "terminal_tool", lambda *a, **k: pytest.fail("command must not execute"))
    out = tt._handle_terminal({"command": "curl -H 'Authorization: Bearer {{vault:Shop API.value}}' https://api.shop.example"})
    assert "synus-secrets run" in out and "{{vault" in out and "Refused" in out


def test_terminal_placeholder_hook_is_inert_without_vault(monkeypatch):
    import tools.terminal_tool as tt

    monkeypatch.delenv("SYNUS_VAULT_SOCK", raising=False)
    monkeypatch.setattr(vb, "DEFAULT_SOCKET_PATH", "/nonexistent/vault.sock")
    assert not vb.broker_configured()
    seen = []
    monkeypatch.setattr(tt, "terminal_tool", lambda *a, **k: seen.append(k.get("command")) or json.dumps({"ok": 1}))
    out = tt._handle_terminal({"command": "echo {{vault:X.y}}"})
    assert "synus-secrets run" not in str(out)  # standalone Hermes: this hook does not intervene


# ---------------------------------------------------------------- session hooks

def test_session_apply_after_navigation_and_note_for_model(daemon, broker, page):
    note = page.mod.session_hooks("t1", 'new_tab("https://shop.example/login")')
    assert note and "Reload the page" in note
    req = next(r for r in daemon.requests if r["op"] == "session_apply")["args"]
    assert req == {"cdp_url": "http://127.0.0.1:9222", "target_id": "TARGET-1", "origin": "https://shop.example"}
    page.mod.session_hooks("t1", 'new_tab("https://shop.example/login")')
    assert [r["op"] for r in daemon.requests].count("session_apply") == 1  # once per origin per task


def test_session_capture_after_login_when_form_is_gone(daemon, broker, page):
    page.mod._note_filled("t9", "https://shop.example")
    page.mod.session_hooks("t9", "print(page_info())")
    assert "session_capture" in [r["op"] for r in daemon.requests]


def test_session_hooks_never_fail_the_task(monkeypatch):
    import tools.browser_vault_broker as bvb

    class Boom:
        def session_status(self, *a):
            raise vb.VaultUnavailable()

        session_apply = session_capture = session_status

    monkeypatch.setattr(bvb, "get_broker", lambda: Boom())
    bvb._session_cache["at"] = 0.0
    assert bvb.session_hooks("t1", 'new_tab("https://shop.example")') is None
    bvb._note_filled("t1", "https://shop.example")
    assert bvb.session_hooks("t1", "x") is None


def test_browser_exec_hook_is_inert_without_vault_and_swallows_errors(monkeypatch):
    import tools.browser_use_cli as cli

    monkeypatch.delenv("SYNUS_VAULT_SOCK", raising=False)
    monkeypatch.setattr(vb, "DEFAULT_SOCKET_PATH", "/nonexistent/vault.sock")
    assert cli._vault_session_note("t", "print(1)") is None
    monkeypatch.setenv("SYNUS_VAULT_SOCK", "x")
    monkeypatch.setattr("tools.browser_vault_broker.session_hooks", lambda *a: (_ for _ in ()).throw(RuntimeError("x")))
    assert cli._vault_session_note("t", "print(1)") is None


# ---------------------------------------------------------------- golden

def test_golden_no_sentinel_in_any_tool_result(daemon, broker, page, monkeypatch):
    from agent.vault_backends import unlock

    monkeypatch.setattr(unlock, "get_save_login_prompt_callback",
                        lambda: (lambda o, h: {"identifier": USERNAME, "password": PASSWORD}))
    monkeypatch.setattr(unlock, "can_prompt_here", lambda: True)
    outs = [page.mod.broker_list(broker), page.mod.broker_fill(broker, "i_shop", "t"),
            page.mod.broker_enter_code(broker, "i_shop", "t"), page.mod.broker_save_login(broker, "", "t"),
            json.dumps(vb.http_with_placeholders("GET", "https://api.shop.example/{{vault:Shop API.value}}")),
            page.mod.session_hooks("t", 'new_tab("https://shop.example")') or ""]
    daemon.handler = lambda op, a: (False, {"code": "internal", "message": PASSWORD})
    outs.append(page.mod.broker_fill(broker, "i_shop", "t"))
    blob = "\n".join(outs)
    assert PASSWORD not in blob and USERNAME not in blob
    import base64
    for variant in (base64.b64encode(PASSWORD.encode()).decode(), PASSWORD.encode().hex()):
        assert variant not in blob


# ---------------------------------------------------------------- single-session sites

def _owned_elsewhere(daemon, owner="vps-2", owner_id="n_2"):
    base = daemon.handler

    def handler(op, args):
        if op in ("fill", "session_apply"):
            return False, {"code": "site_owned_elsewhere", "message": PASSWORD,
                           "data": {"owner": owner, "owner_id": owner_id}}
        return base(op, args)

    daemon.handler = handler


def test_site_owned_elsewhere_tells_the_model_to_delegate_to_the_owner(daemon, broker, page):
    _owned_elsewhere(daemon)
    out = page.mod.broker_fill(broker, "i_shop", "t-own1")
    res = json.loads(out)
    assert not res["success"] and res["error_type"] == "site_owned_elsewhere"
    assert "synus-delegate --target n_2" in res["error"] and "vps-2" in res["error"] and "run_on_server" in res["error"]
    assert PASSWORD not in out  # the daemon's own message is never passed through


def test_site_owned_elsewhere_in_session_apply_hook_is_a_note_once_per_task(daemon, broker, page):
    _owned_elsewhere(daemon)
    note = page.mod.session_hooks("t-own2", 'new_tab("https://shop.example/login")')
    assert note and "synus-delegate --target n_2" in note and PASSWORD not in note
    assert page.mod.session_hooks("t-own2", 'new_tab("https://shop.example/login")') is None
    assert [r["op"] for r in daemon.requests].count("session_apply") == 1


def test_site_owned_elsewhere_owner_name_is_sanitised_and_optional(daemon, broker, page):
    _owned_elsewhere(daemon, owner='vps-2"`; rm -rf /\n', owner_id="")
    err = None
    try:
        broker.fill("i_shop", "http://127.0.0.1:9222", "T", [{"field": "username", "selector": "#u"}], None)
    except vb.VaultBackendError as exc:
        err = exc
    assert err is not None and err.code == "site_owned_elsewhere"
    assert '`;' not in err.message and '; rm' not in err.message and "\n" not in err.message and err.owner == "vps-2 rm -rf"
    _owned_elsewhere(daemon, owner="", owner_id="")
    try:
        broker.fill("i_shop", "http://127.0.0.1:9222", "T", [{"field": "username", "selector": "#u"}], None)
    except vb.VaultBackendError as exc:
        assert exc.message == vb._SAFE_MESSAGES["site_owned_elsewhere"] and "synus-delegate" in exc.message
