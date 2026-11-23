"""browser_vault create_login / fill_new_password (docs/specs/AGENT-SIGNUP.md 1-2)."""

from __future__ import annotations

import json

import pytest

import agent.redact as redact
import tools.browser_vault_broker as bvb
import tools.browser_vault_signup as sig
import tools.browser_vault_tool as bvt
from agent.vault_backend import VaultBackendError
from agent.vault_login_classifier import LoginControl
from agent.vault_signup_classifier import SignupField, SignupForm

PW = "Zq81xT-signup-unique-9917"
ORIGIN = "https://shop.example"


def _form(with_username=True, passwords=2):
    def field(i, t):
        return SignupField(control=LoginControl("", 0, i, "", "", t), minlength=10, maxlength=40, pattern=None,
                           passwordrules=None)
    return SignupForm(username=field(0, "email") if with_username else None,
                      passwords=[field(1 + i, "password") for i in range(passwords)], form_index=0)


class FakeBroker:
    def __init__(self, items=None):
        self.items = items or []
        self.saved: list[dict] = []
        self.on_save = None

    def list_items(self, type=None):
        return list(self.items)

    def save_login(self, origin, username, password, label="", **kw):
        if self.on_save:
            self.on_save()
        self.saved.append({"origin": origin, "username": username, "password": password, "label": label, **kw})
        return {"pending_id": "p_abc"}


@pytest.fixture
def env(monkeypatch):
    sig._cache.clear()
    sig._signup_ids.clear()
    st = {"origin": ORIGIN, "form": _form(), "fills": [], "registered": [], "events": [],
          "fill_result": '{"filled": 3}', "gen": []}
    monkeypatch.setattr(bvt, "_current_page_origin", lambda tid: st["origin"])
    monkeypatch.setattr(bvt, "_focus_bound_origin", lambda *a, **k: st["origin"])
    monkeypatch.setattr(sig, "_snapshot_form", lambda tid: (st["form"], "nonce1"))

    def fill(tid, expr):
        st["events"].append("fill")
        st["fills"].append(expr)
        return {"success": True, "result": st["fill_result"]}

    monkeypatch.setattr(bvt, "_eval_js_secret", fill)
    real = redact.register_vault_redaction_value

    def spy(v):
        st["registered"].append(v)
        st["events"].append("register")
        return real(v)

    monkeypatch.setattr(redact, "register_vault_redaction_value", spy)
    import agent.password_rules as pr

    def gen(origin, **kw):
        st["gen"].append((origin, kw))
        return PW, pr.policy_for(origin)

    monkeypatch.setattr(pr, "generate_password", gen)
    return st


def _run(broker, **kw):
    args = {"task_id": "t1", "url": "", "username": "me@x.io"}
    args.update(kw)
    return sig.create_login(broker, **args)


def test_create_login_order_and_no_password_leak(env):
    broker = FakeBroker()
    broker.on_save = lambda: env["events"].append("save")
    out = _run(broker, purpose="buy things", length=20, symbols=False)
    data = json.loads(out)
    assert data["success"] and data["saved"] and data["handle"] == "p_abc" and data["origin"] == ORIGIN
    assert data["filled"] == {"passwords": 2, "username": True}
    assert PW not in out
    assert env["events"].index("register") < env["events"].index("save") < env["events"].index("fill")
    assert PW in env["registered"]
    assert broker.saved[0]["notes"] == "buy things" and broker.saved[0]["replaces"] == ""
    assert broker.saved[0]["password"] == PW and broker.saved[0]["label"] == "shop.example"
    kw = env["gen"][0][1]
    assert kw["length"] == 20 and kw["symbols"] is False and kw["minlength"] == 10 and kw["maxlength"] == 40
    assert PW not in redact.redact_registered_vault_values(f"x {PW}")
    assert sig._recall("t1", "p_abc") == (PW, ORIGIN)


def test_signup_flag_sent_and_vaultd_signup_id_cached(env):
    class B(FakeBroker):
        def save_login(self, *a, **k):
            super().save_login(*a, **k)
            return {"pending_id": "p_abc", "signup_id": "sid-from-vaultd"}

    broker = B()
    out = _run(broker)
    assert broker.saved[0]["signup"] is True and "signup_id" not in broker.saved[0]
    assert sig._signup_id_of("t1", "p_abc") == "sid-from-vaultd"
    assert "sid-from-vaultd" not in out


def test_username_not_registered_for_redaction(env):
    _run(FakeBroker())
    assert PW in env["registered"] and "me@x.io" not in env["registered"]


def test_weak_policy_surfaces_warning(env, monkeypatch):
    import agent.password_rules as pr
    from dataclasses import replace

    monkeypatch.setattr(pr, "generate_password",
                        lambda origin, **kw: (PW, replace(pr.policy_for(origin), weak=True, max_length=6)))
    data = json.loads(_run(FakeBroker()))
    assert data["warning"] == "the site limits passwords to 6 characters"


def test_page_controlled_fill_result_never_reaches_model(env):
    for bad in ('{"filled": "<script>evil</script>"}', '{"filled": [1]}', '{"filled": -3}', '"x"', "[]"):
        env["fill_result"] = bad
        out = _run(FakeBroker())
        data = json.loads(out)
        assert data["saved"] and data["filled"]["passwords"] == 0 and "evil" not in out


def test_cdp_error_text_replaced_with_fixed_message(env, monkeypatch):
    monkeypatch.setattr(bvt, "_eval_js_secret", lambda tid, expr: {"success": False, "error": "secret-detail-xyz"})
    out = _run(FakeBroker())
    assert "secret-detail-xyz" not in out and json.loads(out)["fill_error"]


def test_label_default_with_existing_login(env):
    broker = FakeBroker([{"item_id": "i1", "type": "login", "label": "shop", "origins": [ORIGIN]}])
    _run(broker)
    assert broker.saved[0]["label"] == "shop.example - me@x.io"
    _run(broker, label="Mine")
    assert broker.saved[1]["label"] == "Mine"


def test_origin_mismatch_and_no_page(env):
    broker = FakeBroker()
    out = json.loads(_run(broker, url="https://other.example/signup"))
    assert out["error_type"] == "origin_mismatch" and not broker.saved
    env["origin"] = ""
    assert json.loads(_run(broker))["error_type"] == "origin_mismatch"
    env["origin"] = ORIGIN
    assert json.loads(_run(broker, url=ORIGIN + "/join"))["success"]


def test_no_password_field_saves_nothing(env):
    broker = FakeBroker()
    env["form"] = None
    out = json.loads(_run(broker))
    assert out["error_type"] == "no_password_field"
    assert not broker.saved and not env["fills"] and not env["registered"]


def test_username_required(env):
    broker = FakeBroker()
    assert json.loads(_run(broker, username="  "))["error_type"] == "username_required" and not broker.saved


def test_backend_error_is_reported_and_nothing_filled(env):
    class Bad(FakeBroker):
        def save_login(self, *a, **k):
            raise VaultBackendError("bad_request", "nope")

    out = json.loads(_run(Bad()))
    assert out["success"] is False and out["error_type"] == "bad_request" and not env["fills"]
    assert PW not in json.dumps(out)


def test_fill_username_false_skips_username(env):
    _run(FakeBroker(), fill_username=False)
    assert "me@x.io" not in env["fills"][0]
    _run(FakeBroker())
    assert "me@x.io" in env["fills"][1]
    assert PW in env["fills"][1]  # the secret only goes to the page script, never the result


def test_fill_failure_still_saved_and_hints_fill_new_password(env):
    env["fill_result"] = '{"refused": "origin_changed"}'
    out = _run(FakeBroker())
    data = json.loads(out)
    assert data["saved"] and data["filled"]["passwords"] == 0 and "fill_new_password" in data["next"]
    assert PW not in out


def test_fill_new_password_roundtrip_origin_and_expiry(env, monkeypatch):
    _run(FakeBroker())
    env["fills"].clear()
    out = sig.fill_new_password("t1", "p_abc")
    assert json.loads(out)["success"] and PW not in out and PW in env["fills"][0]
    env["origin"] = "https://evil.example"
    assert json.loads(sig.fill_new_password("t1", "p_abc"))["error_type"] == "origin_mismatch"
    env["origin"] = ORIGIN
    assert json.loads(sig.fill_new_password("t2", "p_abc"))["error_type"] == "expired"  # other task
    assert json.loads(sig.fill_new_password("t1", "p_zzz"))["error_type"] == "expired"
    real = sig._now()
    monkeypatch.setattr(sig, "_now", lambda: real + sig.CACHE_TTL_S + 5)
    assert json.loads(sig.fill_new_password("t1", "p_abc"))["error_type"] == "expired"
    assert "p_abc" not in sig._cache.get("t1", {})


def test_dispatch_through_broker_handle_and_schema(env, monkeypatch):
    broker = FakeBroker()
    monkeypatch.setattr(bvb, "get_broker", lambda: broker)
    out = json.loads(bvb.handle("create_login", "", "", "t1", "", username="me@x.io", purpose="p", replaces=""))
    assert out["success"]
    assert json.loads(bvb.handle("fill_new_password", "p_abc", "", "t1"))["success"]
    props = bvt.BROWSER_VAULT_SCHEMA["parameters"]["properties"]
    assert {"create_login", "fill_new_password"} <= set(props["action"]["enum"])
    assert {"purpose", "length", "symbols", "replaces", "fill_username"} <= set(props)
    assert "you never see it" in bvt.BROWSER_VAULT_SCHEMA["description"]


def test_tool_handler_routes_new_args_and_local_vault_refuses(monkeypatch):
    import agent.vault_backend as vb

    seen = {}
    monkeypatch.setattr(vb, "get_broker", lambda: object())
    monkeypatch.setattr(bvt, "_fenced_page_op", lambda tid, fn: fn())
    monkeypatch.setattr(bvb, "handle", lambda *a, **k: seen.update(a=a, k=k) or '{"success": true}')
    bvt._handle_vault({"action": "create_login", "username": "u", "length": 20, "symbols": True, "replaces": "p_1",
                       "fill_username": False, "purpose": "why"}, task_id="t1")
    assert seen["k"]["length"] == 20 and seen["k"]["symbols"] is True and seen["k"]["replaces"] == "p_1"
    assert seen["k"]["fill_username"] is False and seen["k"]["purpose"] == "why"
    monkeypatch.setattr(vb, "get_broker", lambda: None)
    for action in ("create_login", "fill_new_password"):
        out = json.loads(bvt._handle_vault({"action": action, "username": "u"}, task_id="t1"))
        assert out["success"] is False and "Synus server vault" in out["error"]


def test_save_login_backend_kwargs_only_sent_when_set():
    from agent.vault_backend import SynusBrokerBackend

    calls = []
    b = SynusBrokerBackend.__new__(SynusBrokerBackend)
    b.call = lambda op, args, **k: calls.append((op, args)) or {"pending_id": "p_1"}
    b.save_login("https://a.io", "u", "pw", "L")
    assert calls[-1][1] == {"origin": "https://a.io", "username": "u", "password": "pw", "label": "L"}
    b.save_login("https://a.io", "u", "pw", "L", replaces="p_1", signup=True, notes="n")
    assert calls[-1][1]["replaces"] == "p_1" and calls[-1][1]["signup"] is True and calls[-1][1]["notes"] == "n"
    assert "signup_id" not in calls[-1][1]
